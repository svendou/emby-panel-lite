package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type routeConfig struct {
	Mode  string `json:"mode"`
	Panel string `json:"panel"`
}
type trial struct {
	NodeHost string
	routeConfig
	Token    string
	Deadline time.Time
}
type accessManager struct {
	local        atomic.Bool
	mu           sync.Mutex
	active       atomic.Pointer[routeConfig]
	pending      atomic.Pointer[trial]
	health       atomic.Pointer[trial]
	nodeTrial    atomic.Pointer[trial]
	nodeProgress atomic.Pointer[domainProgress]
	busy         bool
	report       string
	failure      string
	ready        bool
	expires      time.Time
	panel, media *endpoint
	helper       func(gatewayRequest) (string, error)
	dns          func(routeConfig, string) error
	probe        func(*trial) (time.Time, error)
}

const clearDomainAccess = `DELETE FROM access_state; UPDATE node_entries SET node_domain='',relay_domain='',cf_domain='',cf_preferred_domain='',cf_smart=0,policy=CASE WHEN policy='dual' AND relay_port=0 THEN '' ELSE policy END; DELETE FROM cf_reports`

func (s *Server) domain() bool      { return s.access.active.Load() != nil }
func (s *Server) configuring() bool { return s.domain() || s.access.pending.Load() != nil }
func (s *Server) loadAccess() error {
	a := &s.access
	a.helper = gatewayCall
	a.dns = checkDNS
	a.probe = probeHTTPS
	if _, err := s.db.Exec("CREATE TABLE IF NOT EXISTS access_state (id INTEGER PRIMARY KEY CHECK(id=1), config TEXT NOT NULL)"); err != nil {
		return err
	}
	return s.readAccess()
}

func (s *Server) readAccess() error {
	var raw string
	err := s.db.QueryRow("SELECT config FROM access_state WHERE id=1").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var c routeConfig
	if json.Unmarshal([]byte(raw), &c) != nil || c.validate() != nil {
		return errors.New("入口配置损坏，拒绝降级至公网监听")
	}
	s.access.active.Store(&c)
	return nil
}

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func validDomain(host string) bool {
	labels := strings.Split(host, ".")
	if len(host) > 253 || len(labels) < 2 || len(labels[len(labels)-1]) < 2 || net.ParseIP(host) != nil {
		return false
	}
	for _, label := range labels {
		if !domainLabel.MatchString(label) {
			return false
		}
	}
	_, err := strconv.Atoi(labels[len(labels)-1])
	return err != nil
}

// Only accept a hostname and (for external reverse proxies) an optional HTTPS port.
func authority(raw string, custom bool) (string, error) {
	raw = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "https://")
	raw = strings.TrimSuffix(raw, "/")
	h, p, port := strings.Cut(raw, ":")
	if !validDomain(h) {
		return "", errors.New("请输入有效域名，不含路径、通配符或账号")
	}
	if port {
		n, err := strconv.Atoi(p)
		if err != nil || strconv.Itoa(n) != p || n < 1 || n > 65535 || (!custom && n != 443) {
			return "", errors.New("请检查端口，托管模式固定使用 443")
		}
		if n != 443 {
			return h + ":" + p, nil
		}
	}
	return h, nil
}
func (c *routeConfig) validate() error {
	custom := c.Mode == "custom"
	if !custom && c.Mode != "managed" {
		return errors.New("无效的入口模式")
	}
	var err error
	if c.Panel, err = authority(c.Panel, custom); err != nil {
		return err
	}
	return nil
}
func hostname(h string) string { name, _, _ := strings.Cut(h, ":"); return name }

func (t *trial) host(panel bool) string {
	if panel {
		return t.Panel
	}
	return t.NodeHost
}
func (t *trial) forwarded(r *http.Request, panel bool) bool {
	return forwardedTo(r, t.host(panel))
}
func loopback(r *http.Request) bool {
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	return net.ParseIP(peer).IsLoopback()
}
func (c routeConfig) forwarded(r *http.Request, panel bool) bool {
	return panel && forwardedTo(r, c.Panel)
}
func forwardedTo(r *http.Request, host string) bool {
	return host != "" && loopback(r) && strings.EqualFold(strings.TrimSuffix(r.Host, ":443"), host) && r.Header.Get("X-Forwarded-Proto") == "https"
}
func (s *Server) viaHTTPS(r *http.Request, panel bool) bool {
	if r.TLS != nil || (!panel && verifiedNodeHost(r) != "") {
		return true
	}
	if c := s.access.active.Load(); c != nil && c.forwarded(r, panel) {
		return true
	}
	return s.access.matchesTrial(r, panel)
}
func (a *accessManager) matchesTrial(r *http.Request, panel bool) bool {
	t := a.pending.Load()
	return t != nil && t.forwarded(r, panel)
}

// A different random response on each backend detects swapped vhosts and stale proxy routes.
const probePath = "/.well-known/emby-panel-lite/check"

func (s *Server) domainRequest(w http.ResponseWriter, r *http.Request, panel bool, next http.Handler) bool {
	if r.URL.Path == probePath {
		w.Header().Set("Cache-Control", "no-store")
		t := s.access.pending.Load()
		if t == nil {
			t = s.access.health.Load()
		}
		if nt := s.access.nodeTrial.Load(); nt != nil && nt.forwarded(r, panel) && (t == nil || !t.forwarded(r, panel)) {
			t = nt
		}
		if t != nil && t.forwarded(r, panel) && r.Method == "GET" {
			fmt.Fprintf(w, "%s-%t", t.Token, panel)
		} else {
			http.NotFound(w, r)
		}
		return true
	}
	c := s.access.active.Load()
	if c == nil && !s.access.matchesTrial(r, panel) {
		return false
	}
	if !panel && c != nil && s.routeNodeHost(w, r, *c) {
		return true
	}
	if (panel && isTunnel(r)) || (c != nil && c.forwarded(r, panel)) || (panel && s.access.matchesTrial(r, panel)) {
		next.ServeHTTP(w, r)
	} else {
		w.Header().Set("Connection", "close")
		http.Error(w, "请通过已配置的 HTTPS 域名访问", 403)
	}
	return true
}

func probeHTTPS(t *trial) (time.Time, error) {
	return probeWithRoots(t, nil)
}
func probeWithRoots(t *trial, roots *x509.CertPool) (time.Time, error) {
	var earliest time.Time
	for _, panel := range []bool{true, false} {
		host := t.host(panel)
		if host == "" {
			continue
		}
		// Pin connections to the local reverse proxy. Never let a submitted name select a remote target.
		tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				_, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				return (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:"+port)
			}}
		cl := &http.Client{Timeout: 5 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := cl.Get("https://" + host + probePath)
		if err != nil {
			return earliest, fmt.Errorf("%s 的 HTTPS 检查失败，请检查本机反代和证书：%w", host, err)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 128))
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || string(body) != fmt.Sprintf("%s-%t", t.Token, panel) {
			return earliest, fmt.Errorf("%s 未命中正确服务，请检查转发端口、Host 和 X-Forwarded-Proto", host)
		}
		end := res.TLS.PeerCertificates[0].NotAfter
		if earliest.IsZero() || end.Before(earliest) {
			earliest = end
		}
	}
	return earliest, nil
}

func checkDNS(c routeConfig, ip string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if c.Mode == "managed" && !publicIPv4(ip) {
		return errors.New("请先在直连设置保存本机公网 IPv4")
	}
	name := c.Panel
	addrs, err := net.DefaultResolver.LookupHost(ctx, hostname(name)+".")
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("%s 未解析，请检查 DNS 和域名状态", name)
	}
	if c.Mode == "managed" {
		for _, addr := range addrs {
			if addr != ip {
				return fmt.Errorf("%s 解析到 %s，请只保留指向 %s 的 A 记录，关闭代理并检查 AAAA 记录", name, addr, ip)
			}
		}
	}
	return nil
}
func (s *Server) accessAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		var in struct {
			routeConfig
			Action  string `json:"action"`
			Agree   bool   `json:"agree"`
			Install bool   `json:"install"`
		}
		if r.Header.Get("X-Panel-Action") != "access" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil {
			http.Error(w, "无效的入口操作", 400)
			return
		}
		if err := s.accessAction(r, in.Action, in.routeConfig, in.Agree, in.Install); err != nil {
			jsonErr(w, 409, err)
			return
		}
	} else if r.Method != "GET" {
		http.Error(w, "不支持的操作", 405)
		return
	}
	a := &s.access
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]any{"active": a.active.Load(), "busy": a.busy, "message": a.report, "error": a.failure, "ready": a.ready}
	if t := a.pending.Load(); t != nil {
		out["pending"] = t.routeConfig
		out["deadline"] = t.Deadline
		out["here"] = t.forwarded(r, true)
	}
	if !a.expires.IsZero() {
		out["expires"] = a.expires
	}
	_, err := os.Stat(gatewaySocket)
	out["helper"] = err == nil
	if c := a.active.Load(); c != nil && c.Mode == "managed" {
		if raw, e := os.ReadFile(gatewayRoot + "/owner.json"); e == nil {
			var own ownership
			if json.Unmarshal(raw, &own) == nil && own.Config == *c {
				out["managedCert"] = own.Local
			}
		}
		out["renewal"] = lastRenewal()
	}
	out["tunnel"] = isTunnel(r)
	out["localOnly"] = a.local.Load()
	scheme := "http"
	if s.certs.shared.Load() || s.certs.current.Load() != nil {
		scheme = "https"
	}
	out["directPanel"] = scheme + "://" + net.JoinHostPort(s.setting("publicHost", "127.0.0.1"), panelPort())
	jsonOut(w, out)
}
func (s *Server) accessAction(r *http.Request, action string, c routeConfig, agree, install bool) error {
	a := &s.access
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		return errors.New("入口检查正在进行")
	}
	switch action {
	case "check", "prepare":
		if s.configuring() {
			return errors.New("请先取消待确认的配置或恢复直连")
		}
		if err := c.validate(); err != nil {
			return err
		}
		if os.Getenv("PROXY_ADDR") == "" {
			return errors.New("请先配置影视监听端口")
		}
		if action == "prepare" && !agree {
			return errors.New("请先确认域名和切换说明")
		}
		s.certs.mu.Lock()
		defer s.certs.mu.Unlock()
		if s.certs.busy {
			return errors.New("请等待当前 IP 证书任务完成")
		}
		t := &trial{routeConfig: c, Token: rand.Text(), Deadline: time.Now().Add(20 * time.Minute)}
		a.busy = true
		a.failure = ""
		a.report = "正在检查域名解析和服务环境"
		if action == "prepare" {
			a.pending.Store(t)
		}
		host := s.setting("publicHost", "")
		s.life.task(func() { s.prepareAccess(t, action, install, host) })
		return nil
	case "cancel":
		if a.pending.Load() == nil {
			return errors.New("没有待确认的入口")
		}
		return s.cancelTrial("")
	case "confirm":
		t := a.pending.Load()
		if !a.ready || t == nil || time.Now().After(t.Deadline) || !t.forwarded(r, true) {
			return errors.New("请在新的 HTTPS 面板登录后确认切换")
		}
		return s.switchAccess(&t.routeConfig)
	case "direct":
		if !agree || !s.domain() {
			return errors.New("请确认恢复原有监听地址")
		}
		return s.switchAccess(nil)
	default:
		return errors.New("未知的入口操作")
	}
}

func (s *Server) prepareAccess(t *trial, action string, install bool, ip string) {
	a := &s.access
	msg := "DNS 解析正常，请确保本机反代已配置 HTTPS"
	err := a.dns(t.routeConfig, ip)
	if err == nil && t.Mode == "managed" {
		a.mu.Lock()
		a.report = "正在检查 Nginx、Certbot 和端口"
		if action == "prepare" {
			a.report = "正在配置 Nginx 和证书，请勿重复提交"
		}
		a.mu.Unlock()
		msg, err = a.helper(gatewayRequest{Action: action, Config: t.routeConfig, Install: install, IP: ip})
	}
	var expires time.Time
	if err == nil && action == "prepare" {
		a.mu.Lock()
		a.report = "正在验证面板 HTTPS 入口"
		a.mu.Unlock()
		for i := 0; i < 5; i++ {
			expires, err = a.probe(t)
			if err == nil || t.Mode != "managed" {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if err != nil && t.Mode == "managed" {
			if _, e := a.helper(gatewayRequest{Action: "remove", Config: t.routeConfig}); e != nil {
				err = errors.Join(err, e)
			}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.busy = false
	if err != nil {
		a.pending.Store(nil)
		a.failure = err.Error()
		a.report = ""
		return
	}
	a.report = msg
	if action == "prepare" {
		a.ready = true
		a.expires = expires
		a.report = "面板 HTTPS 入口验证通过，请在新面板登录并确认切换"
		if t.Mode == "managed" && msg != "" {
			a.report += "。" + msg
		}
		time.AfterFunc(time.Until(t.Deadline), func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.pending.Load() == t {
				if e := s.cancelTrial("确认已超时，原入口保持不变"); e != nil {
					log.Print(e)
				}
			}
		})
	}
}
func (s *Server) cancelTrial(reason string) error {
	a := &s.access
	t := a.pending.Load()
	if t.Mode == "managed" {
		if _, err := a.helper(gatewayRequest{Action: "remove", Config: t.routeConfig}); err != nil {
			return err
		}
	}
	a.pending.Store(nil)
	a.ready = false
	a.expires = time.Time{}
	a.failure = ""
	a.report = reason
	return nil
}

func (s *Server) switchAccess(target *routeConfig) error {
	a := &s.access
	old := a.active.Load()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.certs.mu.Lock()
	defer s.certs.mu.Unlock()
	if target == nil && (s.certs.shared.Load() || s.certs.current.Load() != nil) {
		if s.certs.shared.Load() {
			s.certs.reloadShared(s.setting("publicHost", ""))
		}
		if pair := s.certs.current.Load(); pair == nil || time.Until(pair.Leaf.NotAfter) <= 0 {
			return errors.New("原直连证书不可用，请通过 SSH 检查证书后再恢复")
		}
	}
	wasLocal := s.localOnly()
	if wasLocal != (target != nil) {
		if err := s.bindPair(target != nil); err != nil {
			return err
		}
	}
	rollback := func(cause error) error {
		a.active.Store(old)
		if wasLocal == (target != nil) {
			return cause
		}
		return errors.Join(cause, s.bindPair(wasLocal))
	}
	a.active.Store(target)
	if target != nil {
		if _, err := a.probe(a.pending.Load()); err != nil {
			return rollback(err)
		}
		raw, _ := json.Marshal(target)
		if _, err := s.db.Exec("INSERT OR REPLACE INTO access_state(id,config) VALUES(1,?)", string(raw)); err != nil {
			return rollback(err)
		}
	} else {
		tx, err := s.db.Begin()
		if err != nil {
			return rollback(err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(clearDomainAccess); err != nil {
			return rollback(err)
		}
		if old.Mode == "managed" {
			if _, err := a.helper(gatewayRequest{Action: "remove", Config: *old}); err != nil {
				return rollback(err)
			}
		}
		if err := tx.Commit(); err != nil {
			return rollback(err)
		}
		a.expires = time.Time{}
	}
	a.pending.Store(nil)
	a.local.Store(false)
	_ = os.Remove(s.setupFile("local"))
	a.ready = false
	a.failure = ""
	a.report = ""
	s.reconcilePortProxies()
	s.invalidateSessions()
	return nil
}

func (s *Server) displayPanel() string {
	if c := s.access.active.Load(); c != nil {
		return "https://" + c.Panel
	}
	base, err := url.Parse(s.publicBase())
	if err != nil {
		return ""
	}
	return base.Scheme + "://" + net.JoinHostPort(base.Hostname(), panelPort())
}
func panelPort() string {
	_, p, err := net.SplitHostPort(os.Getenv("LISTEN_ADDR"))
	if err != nil {
		return "8788"
	}
	return p
}

func (s *Server) checkDomainHealth() {
	a := &s.access
	c := a.active.Load()
	if c == nil {
		return
	}
	t := &trial{routeConfig: *c, Token: rand.Text()}
	a.health.Store(t)
	expires, err := a.probe(t)
	a.health.Store(nil)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active.Load() != c {
		return
	}
	if err != nil {
		a.failure = err.Error()
		return
	}
	a.expires = expires
	a.failure = ""
}
func (s *Server) domainWarning() string {
	a := &s.access
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failure != "" {
		return "域名 HTTPS 检测失败，请检查反代和证书。"
	}
	if c := a.active.Load(); c != nil && c.Mode == "managed" {
		if last := lastRenewal(); last != nil && (last.Failed || time.Since(last.Time) > 26*time.Hour) {
			return "域名证书续期检查异常，请检查续期定时器和服务日志。"
		}
	}
	if !a.expires.IsZero() && time.Until(a.expires) < 72*time.Hour {
		return "域名证书即将过期，请检查反代续期任务。"
	}
	return ""
}

func lastRenewal() *renewalStatus {
	var r renewalStatus
	if b, e := os.ReadFile(renewReport); e == nil && json.Unmarshal(b, &r) == nil {
		return &r
	}
	return nil
}
