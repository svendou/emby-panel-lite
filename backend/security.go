package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/pquerna/otp/totp"
)

type attempts struct {
	count int
	until time.Time
}
type loginGuard struct {
	mu                        sync.Mutex
	limits                    map[string]attempts
	setupSecret, setupSession string
	setupUntil                time.Time
}

func (s *Server) clientIP(r *http.Request) string {
	addr, _, _ := net.SplitHostPort(r.RemoteAddr)
	if loopback(r) && !isTunnel(r) && (s.access.matchesTrial(r, true) || s.domain()) {
		addr = r.Header.Get("X-Real-IP")
	}
	if ip, err := netip.ParseAddr(addr); err == nil {
		return ip.Unmap().String()
	}
	return "unknown"
}
func ipRanges(input string) ([]netip.Prefix, error) {
	var ranges []netip.Prefix
	parts := strings.FieldsFunc(input, func(c rune) bool { return c == ',' || c == '，' || c == ' ' || c == '\n' || c == '\t' || c == '\r' })
	if len(parts) > 64 {
		return nil, errors.New("最多填写 64 条 IP 规则")
	}
	for _, part := range parts {
		p, err := netip.ParsePrefix(part)
		if err != nil {
			ip, e := netip.ParseAddr(part)
			if e != nil || ip.Zone() != "" {
				return nil, errors.New("请填写有效 IP 或 CIDR 网段")
			}
			ip = ip.Unmap()
			p = netip.PrefixFrom(ip, ip.BitLen())
		}
		ranges = append(ranges, p.Masked())
	}
	return ranges, nil
}
func permits(input, ip string) bool {
	ranges, err := ipRanges(input)
	if err != nil {
		return false
	}
	if len(ranges) == 0 {
		return true
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	for _, p := range ranges {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
func (s *Server) allowedPanel(r *http.Request) bool {
	if isTunnel(r) {
		return true
	}
	var allow string
	return s.db.QueryRow("SELECT allowlist FROM panel_security WHERE id=1").Scan(&allow) == nil && permits(allow, s.clientIP(r))
}
func (g *loginGuard) attempt(ip string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.limits == nil {
		g.limits = map[string]attempts{}
	}
	now := time.Now()
	if len(g.limits) >= 4096 {
		for k, v := range g.limits {
			if !now.Before(v.until) {
				delete(g.limits, k)
			}
		}
	}
	v := g.limits[ip]
	if !now.Before(v.until) {
		if len(g.limits) >= 4096 {
			return false
		}
		v = attempts{until: now.Add(10 * time.Minute)}
	}
	if v.count >= 5 {
		return false
	}
	v.count++
	g.limits[ip] = v
	return true
}
func (g *loginGuard) success(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.limits, ip)
}

var secondFactorPurpose = []byte("emby-panel-lite/totp/v1")

func (s *Server) checkCode(code string) (bool, bool) {
	var secret []byte
	var last int64
	if s.db.QueryRow("SELECT secret,last_step FROM panel_security WHERE id=1").Scan(&secret, &last) != nil {
		return false, false
	}
	if len(secret) == 0 {
		return true, false
	}
	if code == "" {
		return false, true
	}
	aead, err := s.vault(false)
	if err != nil || len(secret) < aead.Overhead() {
		return false, false
	}
	plain, err := aead.Open(nil, nil, secret, secondFactorPurpose)
	if err != nil {
		return false, false
	}
	now := time.Now().Unix() / 30
	for _, step := range []int64{now, now - 1, now + 1} {
		if step <= last {
			continue
		}
		expected, err := totp.GenerateCode(string(plain), time.Unix(step*30, 0))
		if err != nil || subtle.ConstantTimeCompare([]byte(expected), []byte(code)) != 1 {
			continue
		}
		result, err := s.db.Exec("UPDATE panel_security SET last_step=? WHERE id=1 AND last_step<? AND secret=?", step, step, secret)
		if err != nil {
			return false, false
		}
		n, err := result.RowsAffected()
		return err == nil && n == 1, false
	}
	return false, false
}
func (s *Server) securityAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := s.clientIP(r)
	g := &s.guard
	var input struct{ Action, Allowlist, Code, Password string }
	if r.Method == "POST" {
		cookie, e := r.Cookie("relay_session")
		if e != nil || r.Header.Get("X-Panel-Action") != "security" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input) != nil {
			http.Error(w, "无效的安全设置请求", 400)
			return
		}
		if !s.viaHTTPS(r, true) && !isTunnel(r) {
			http.Error(w, "请通过 HTTPS 或 SSH 隧道设置安全选项", 403)
			return
		}
		if !g.attempt(ip) {
			http.Error(w, "尝试过于频繁，请在 10 分钟后重试", 429)
			return
		}
		salt := s.setting("panel_password_salt", "")
		if salt == "" || digestPassword(salt, input.Password) != s.setting("panel_password_hash", "") {
			http.Error(w, "当前密码不正确", 403)
			return
		}
		var err error
		switch input.Action {
		case "allow":
			if _, err = ipRanges(input.Allowlist); err != nil {
				jsonErr(w, 400, err)
				return
			}
			if !isTunnel(r) && !permits(input.Allowlist, ip) {
				http.Error(w, "请包含当前来源 IP，以免无法登录", 409)
				return
			}
			_, err = s.db.Exec("UPDATE panel_security SET allowlist=? WHERE id=1", strings.TrimSpace(input.Allowlist))
		case "setup":
			var enabled bool
			if s.db.QueryRow("SELECT secret IS NOT NULL FROM panel_security WHERE id=1").Scan(&enabled) != nil || enabled {
				http.Error(w, "请先停用已绑定的验证器", 409)
				return
			}
			key, e := totp.Generate(totp.GenerateOpts{Issuer: "Emby Panel Lite", AccountName: s.setting("panel_username", "admin")})
			if e != nil {
				http.Error(w, "生成密钥失败", 500)
				return
			}
			img, e := key.Image(210, 210)
			var buf bytes.Buffer
			if e != nil || png.Encode(&buf, img) != nil {
				http.Error(w, "生成二维码失败", 500)
				return
			}
			g.mu.Lock()
			g.setupSecret = key.Secret()
			g.setupUntil = time.Now().Add(5 * time.Minute)
			g.setupSession = cookie.Value
			g.mu.Unlock()
			g.success(ip)
			jsonOut(w, map[string]string{"qr": base64.StdEncoding.EncodeToString(buf.Bytes()), "key": key.Secret()})
			return
		case "enable":
			g.mu.Lock()
			key := g.setupSecret
			ok := key != "" && g.setupSession == cookie.Value && time.Now().Before(g.setupUntil) && totp.Validate(input.Code, key)
			if ok {
				g.setupSecret = ""
				g.setupSession = ""
			}
			g.mu.Unlock()
			if !ok {
				http.Error(w, "动态码无效或二维码已过期", 403)
				return
			}
			s.writeMu.Lock()
			aead, e := s.vault(true)
			s.writeMu.Unlock()
			if e != nil {
				http.Error(w, "无法保存验证器密钥", 500)
				return
			}
			sealed := aead.Seal(nil, nil, []byte(key), secondFactorPurpose)
			result, e := s.db.Exec("UPDATE panel_security SET secret=?,last_step=0 WHERE id=1 AND secret IS NULL", sealed)
			if e != nil {
				err = e
			} else if n, _ := result.RowsAffected(); n != 1 {
				http.Error(w, "请刷新后重试", 409)
				return
			}
		case "disable":
			if ok, _ := s.checkCode(input.Code); !ok {
				http.Error(w, "请使用未使用过的新动态码", 403)
				return
			}
			_, err = s.db.Exec("UPDATE panel_security SET secret=NULL,last_step=0 WHERE id=1")
		default:
			http.Error(w, "未知安全操作", 400)
			return
		}
		if err != nil {
			http.Error(w, "无法保存安全设置", 500)
			return
		}
		g.success(ip)
		s.authMu.Lock()
		for token := range s.sessions {
			if token != cookie.Value {
				delete(s.sessions, token)
			}
		}
		s.authMu.Unlock()
	} else if r.Method != "GET" {
		http.Error(w, "请求方式错误", 405)
		return
	}
	var allow string
	var enabled bool
	if s.db.QueryRow("SELECT allowlist,secret IS NOT NULL FROM panel_security WHERE id=1").Scan(&allow, &enabled) != nil {
		http.Error(w, "读取安全设置失败", 500)
		return
	}
	jsonOut(w, map[string]any{"ip": ip, "allowlist": allow, "enabled": enabled, "secure": s.viaHTTPS(r, true) || isTunnel(r), "tunnel": isTunnel(r)})
}
