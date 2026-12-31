package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const renewBefore = 72 * time.Hour

type certificateManager struct {
	current    atomic.Pointer[tls.Certificate]
	shared     atomic.Bool
	sharedHost string
	liveDir    string
	mu         sync.Mutex
	manual     bool
	busy       bool
	failure    string
	retry      time.Time
	dir        string
	issue      func(context.Context, string, string) ([]byte, error)
	roots      *x509.CertPool
}

func publicIPv4(host string) bool {
	a, err := netip.ParseAddr(host)
	if err != nil || !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, block := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4"} {
		if netip.MustParsePrefix(block).Contains(a) {
			return false
		}
	}
	return true
}

func (s *Server) loadCertificates() error {
	m := &s.certs
	m.issue = requestIPCert
	if m.liveDir == "" {
		m.liveDir = "/etc/letsencrypt/live"
	}
	m.dir = filepath.Join(s.dataDir, "managed-tls")
	cert, key := os.Getenv("TLS_CERT_FILE"), os.Getenv("TLS_KEY_FILE")
	if cert != "" || key != "" {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return fmt.Errorf("外部 TLS 证书加载失败: %w", err)
		}
		pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return err
		}
		m.manual = true
		m.current.Store(&pair)
		return nil
	}
	marker, err := os.ReadFile(filepath.Join(m.dir, "shared"))
	if err == nil {
		m.shared.Store(true)
		m.sharedHost = string(marker)
		m.reloadShared(s.setting("publicHost", ""))
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := os.ReadFile(filepath.Join(m.dir, "active.pem"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	pair, err := readPair(data, s.setting("publicHost", ""))
	if err != nil {
		return fmt.Errorf("无法加载已启用的 HTTPS 证书: %w", err)
	}
	m.current.Store(pair)
	return nil
}

func (s *Server) certificateLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		m := &s.certs
		if s.domain() {
			s.checkDomainHealth()
		} else if m.shared.Load() {
			m.mu.Lock()
			if m.shared.Load() {
				m.reloadShared(s.setting("publicHost", ""))
			}
			m.mu.Unlock()
		} else if cert := m.current.Load(); !m.manual && cert != nil && time.Until(cert.Leaf.NotAfter) <= renewBefore {
			_ = s.certificateAction("renew", s.setting("publicHost", ""), false)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) certificateAPI(w http.ResponseWriter, r *http.Request) {
	m := &s.certs
	switch r.Method {
	case http.MethodPost:
		var input struct {
			Action, Host string
			Agree        bool
		}
		if r.Header.Get("X-Panel-Action") != "certificate" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&input) != nil {
			http.Error(w, "无效的证书操作", 400)
			return
		}
		if err := s.certificateAction(input.Action, input.Host, input.Agree); err != nil {
			jsonErr(w, 409, err)
			return
		}
	case http.MethodGet:
	default:
		http.Error(w, "不支持的操作", 405)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	host := s.setting("publicHost", "")
	cert := m.current.Load()
	out := map[string]any{"host": host, "eligible": publicIPv4(host), "enabled": cert != nil || m.shared.Load(), "manual": m.manual, "busy": m.busy, "error": m.failure, "shared": m.shared.Load()}
	if cert == nil && !m.shared.Load() && !m.busy && publicIPv4(host) {
		if candidate := m.matchingCertificate(host, false); candidate != nil {
			out["available"] = true
			out["issuer"] = candidate.Leaf.Issuer.CommonName
			out["expires"] = candidate.Leaf.NotAfter
		}
	}
	if cert != nil {
		out["expires"] = cert.Leaf.NotAfter
		out["issuer"] = cert.Leaf.Issuer.CommonName
		out["expired"] = time.Now().After(cert.Leaf.NotAfter)
		if !m.manual && !m.shared.Load() {
			out["renewAt"] = cert.Leaf.NotAfter.Add(-renewBefore)
		}
	}
	if !m.retry.IsZero() {
		out["retryAt"] = m.retry
	}
	jsonOut(w, out)
}

func (s *Server) certificateAction(action, host string, agree bool) error {
	m := &s.certs
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.configuring() {
		return errors.New("域名模式下由反向代理管理证书")
	}
	if m.manual {
		return errors.New("当前使用外部证书，请在服务器上管理")
	}
	if m.busy {
		return errors.New("证书任务正在进行")
	}
	if host != s.setting("publicHost", "") {
		return errors.New("公网地址已更改，请刷新设置")
	}
	cert := m.current.Load()
	if m.shared.Load() {
		switch action {
		case "reload":
			m.reloadShared(host)
			return nil
		case "disable":
			if err := os.Remove(filepath.Join(m.dir, "shared")); err != nil {
				return err
			}
			m.current.Store(nil)
			m.shared.Store(false)
			m.sharedHost = ""
			m.failure = ""
			s.invalidateSessions()
			return nil
		default:
			return errors.New("已有 Certbot 管理续期，请勿重复签发")
		}
	}
	switch action {
	case "reuse":
		if cert != nil || !publicIPv4(host) {
			return errors.New("请确认公网 IP 和 HTTPS 状态")
		}
		pair := m.matchingCertificate(host, true)
		if pair == nil {
			return errors.New("未找到有效且可读取的配套证书和私钥，请检查 Certbot 和服务权限")
		}
		if err := os.MkdirAll(m.dir, 0700); err != nil {
			return err
		}
		if err := writePrivate(filepath.Join(m.dir, "shared"), []byte(host)); err != nil {
			return err
		}
		m.sharedHost = host
		m.shared.Store(true)
		m.current.Store(pair)
		m.failure = ""
		m.retry = time.Time{}
		s.invalidateSessions()
		return nil
	case "disable":
		if cert == nil {
			return errors.New("尚未启用 HTTPS")
		}
		if err := os.Rename(filepath.Join(m.dir, "active.pem"), filepath.Join(m.dir, "saved.pem")); err != nil {
			return err
		}
		m.current.Store(nil)
		m.failure = ""
		m.retry = time.Time{}
		s.invalidateSessions()
		return nil
	case "enable":
		if cert != nil {
			return errors.New("HTTPS 已启用")
		}
		if m.matchingCertificate(host, false) != nil {
			return errors.New("已发现匹配的 Certbot 证书，请刷新后复用")
		}
		if !agree {
			return errors.New("请先同意 Let's Encrypt 服务条款")
		}
	case "renew":
		if cert == nil {
			return errors.New("尚未启用 HTTPS")
		}
		if time.Until(cert.Leaf.NotAfter) > renewBefore {
			return errors.New("证书尚未进入续期窗口")
		}
	default:
		return errors.New("未知的证书操作")
	}
	if !publicIPv4(host) {
		return errors.New("请先保存本机的公网 IPv4 地址")
	}
	if time.Now().Before(m.retry) {
		return errors.New("请等待下一次重试时间")
	}
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		return err
	}
	m.busy = true
	m.failure = ""
	m.retry = time.Time{}
	s.life.task(func() { m.obtain(s, host, cert == nil) })
	return nil
}

func (s *Server) invalidateSessions() {
	s.authMu.Lock()
	s.sessions = map[string]time.Time{}
	s.authMu.Unlock()
}

func (m *certificateManager) obtain(s *Server, host string, first bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var pair *tls.Certificate
	var data []byte
	var err error
	if first {
		data, err = os.ReadFile(filepath.Join(m.dir, "saved.pem"))
		if err == nil {
			pair, err = verifyNewPair(data, host, m.roots)
		}
	}
	if pair == nil || err != nil {
		data, err = m.issue(ctx, m.dir, host)
		if err == nil {
			pair, err = verifyNewPair(data, host, m.roots)
		}
	}
	if err == nil {
		err = writePrivate(filepath.Join(m.dir, "active.pem"), data)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.busy = false
	if err != nil {
		m.failure = err.Error()
		delay := time.Hour
		if first {
			delay = time.Minute
		}
		m.retry = time.Now().Add(delay)
		log.Printf("IP certificate for %s: %v", host, err)
		return
	}
	m.current.Store(pair)
	if first {
		s.invalidateSessions()
	}
	_ = os.Remove(filepath.Join(m.dir, "saved.pem"))
	log.Printf("HTTPS active for %s until %s", host, pair.Leaf.NotAfter.UTC())
}
