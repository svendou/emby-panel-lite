package main

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/pquerna/otp/totp"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func exampleRoutes() routeConfig {
	return routeConfig{"managed", "panel.example.test"}
}

func TestAccess(t *testing.T) {
	s := testPanel(t)
	mustOK(t, s.loadAccess())
	for _, host := range []string{"a.co;", "*.x.co", "a.b\ninclude /etc/", "https://192.0.2.1", "a..test", "localhost", "one.test/xx", "one.test:99999", "user@one.test", "one.test:8888", "a.b$test"} {
		if _, err := authority(host, false); err == nil {
			t.Fatalf("accepted %s", host)
		}
	}
	c := exampleRoutes()
	c.Mode = "custom"
	c.Panel = "HTTPS://PANEL.example.test:443/"
	mustOK(t, c.validate())
	if c.Panel != "panel.example.test" {
		t.Fatal(c)
	}
	a := &s.access
	a.pending.Store(&trial{routeConfig: c, Token: "token", Deadline: time.Now().Add(time.Minute)})
	a.ready = true
	a.probe = func(*trial) (time.Time, error) { return time.Time{}, errors.New("failed test handshake") }
	req := httptest.NewRequest("POST", "http://"+c.Panel+"/api/access", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	confirm := func() error { return s.accessAction(req, "confirm", c, false, false) }
	if confirm() == nil {
		t.Fatal("trusted a public forwarding header")
	}
	req.RemoteAddr = "127.0.0.1:43650"
	if confirm() == nil || s.domain() {
		t.Fatal("failed probe changed access mode")
	}
	a.probe = func(*trial) (time.Time, error) { return time.Now().Add(time.Hour * 240), nil }
	s.sessions["old"] = time.Now()
	mustOK(t, confirm())
	if !s.domain() || len(s.sessions) > 0 || a.pending.Load() != nil {
		t.Fatal("activation state")
	}
	for _, mode := range []string{"root", "port", "path"} {
		n := s.nodeShape(Node{ShortID: "nabcdefg", Ingress: mode, PublicPort: 58100})
		if n.PublicURL != "" || n.Ingress == "path" {
			t.Fatal(n)
		}
	}
	restarted := &Server{db: s.db}
	mustOK(t, restarted.loadAccess())
	if restarted.publicBase() != s.publicBase() {
		t.Fatal("route lost after restart")
	}
	request(t, s.settings, "PUT", "/api/settings", `{"publicHost":"test.org"}`, 409)
	request(t, s.nodes, "POST", "/api/nodes", `{"name":"port","targetUrl":"https://example.test","ingress":"port","enabled":true,"publicPort":58100}`, 409)
	request(t, s.enforceProtocol(http.NotFoundHandler(), ":58442", true).ServeHTTP, "GET", "/api/health", "", 403)
	mustOK(t, s.accessAction(req, "direct", c, true, false))
	if s.domain() || !strings.HasPrefix(s.publicBase(), "http://") {
		t.Fatal("did not restore")
	}
}

func TestDiscovery(t *testing.T) {
	s := testPanel(t)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("If-None-Match") != "" {
			t.Error("unexpected headers")
		}
		w.Header().Set("ETag", "stale")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"Id":"a","ServerName":"Demo","WanAddress":"https://origin.test","LocalAddress":"http://192.168.0.2","LocalAddresses":["bad"],"RemoteAddresses":["bad"],"Other":9999999999999999999}`)
	}))
	defer upstream.Close()
	old := http.DefaultTransport
	http.DefaultTransport = upstream.Client().Transport
	defer func() { http.DefaultTransport = old }()
	_, err := s.db.Exec("INSERT INTO nodes(name,target_url) VALUES('test',?)", upstream.URL)
	mustOK(t, err)
	c := exampleRoutes()
	s.access.active.Store(&c)
	mustOK(t, migrate(s.db))
	_, err = s.db.Exec("UPDATE node_entries SET node_domain='de.moyun.example.test'")
	mustOK(t, err)
	for _, p := range []string{"emby/System/Info/Public", "system/info/public", "Emby/System/Info"} {
		req := httptest.NewRequest("GET", "http://untrusted.test/"+p, nil)
		req.Header.Set("Origin", "https://panel.example.test")
		req.Header.Set("If-None-Match", "stale")
		w := httptest.NewRecorder()
		s.proxyEntry(w, req.WithContext(context.WithValue(req.Context(), verifiedHostKey{}, "de.moyun.example.test")), 1, p, 0)
		body := w.Body.String()
		if w.Code != 200 || strings.Count(body, "https://de.moyun.example.test") != 4 || !strings.Contains(body, "9999999999999999999") || w.Header().Get("ETag") != "" {
			t.Fatal(body)
		}
		if strings.Contains(strings.ToLower(p), "public") && w.Header().Get("Access-Control-Allow-Origin") != "https://panel.example.test" {
			t.Fatal("missing browser check header")
		}
	}
}

func TestGuard(t *testing.T) {
	s := testPanel(t)
	t.Setenv("PANEL_USER", "qa")
	t.Setenv("PANEL_PASSWORD", "temporary-qa-only")
	_, _, _, err := ensurePanelAccount(s.db)
	mustOK(t, err)
	if !permits("192.0.2.0/24, ::1", "192.0.2.5") || permits("192.0.2.1", "192.0.2.5") || permits("bad", "192.0.2.5") {
		t.Fatal("bad allowlist handling")
	}
	var g loginGuard
	for i := 0; i < 5; i++ {
		if !g.attempt("ip") {
			t.Fatal("early block")
		}
	}
	if g.attempt("ip") || !g.attempt("other") {
		t.Fatal("limit")
	}
	security := func(action, code, allow string, status int) string {
		raw, _ := json.Marshal(map[string]string{"action": action, "password": "temporary-qa-only", "code": code, "allowlist": allow})
		r := httptest.NewRequest("POST", "https://example.test/api/security", strings.NewReader(string(raw)))
		r.AddCookie(&http.Cookie{Name: "relay_session", Value: "local-test"})
		r.Header.Set("X-Panel-Action", "security")
		w := httptest.NewRecorder()
		s.securityAPI(w, r)
		if w.Code != status {
			t.Fatalf("action %s returned %d", action, w.Code)
		}
		return w.Body.String()
	}
	security("allow", "", "192.0.2.2", 409)
	security("allow", "", "192.0.2.1", 200)
	var setup struct{ Key string }
	mustOK(t, json.Unmarshal([]byte(security("setup", "", "", 200)), &setup))
	code, err := totp.GenerateCode(setup.Key, time.Now())
	mustOK(t, err)
	security("enable", code, "", 200)
	if ok, wants := s.checkCode(""); ok || !wants {
		t.Fatal("missing OTP accepted")
	}
	if ok, _ := s.checkCode(code); !ok {
		t.Fatal("correct OTP rejected")
	}
	if ok, _ := s.checkCode(code); ok {
		t.Fatal("OTP replay accepted")
	}
	if strings.Contains(request(t, s.settings, "GET", "/api/settings", "", 200), setup.Key) {
		t.Fatal("secret exposed")
	}
}

func testChain(t *testing.T, dir string, c routeConfig) *x509.CertPool {
	return testChainWithAuthority(t, dir, c, newTestAuthority(t))
}
func testChainWithAuthority(t *testing.T, dir string, c routeConfig, ca *testAuthority) *x509.CertPool {
	mustOK(t, os.MkdirAll(dir, 0700))
	key, k, err := generateKey()
	mustOK(t, err)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(11), DNSNames: []string{hostname(c.Panel)}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(30 * 24 * time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca.root, key.Public(), ca.key)
	mustOK(t, err)
	mustOK(t, os.WriteFile(filepath.Join(dir, "privkey.pem"), k, 0600))
	mustOK(t, os.WriteFile(filepath.Join(dir, "fullchain.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600))
	return ca.roots
}
func TestGatewayOwnership(t *testing.T) {
	t.Setenv("PANEL_PORT", "58442")
	t.Setenv("PROXY_PORT", "58443")
	c := exampleRoutes()
	dir := t.TempDir()
	g := newGateway()
	g.conf = filepath.Join(dir, "own.conf")
	g.live = filepath.Join(dir, "live")
	g.state = filepath.Join(dir, "owner.json")
	g.roots = testChain(t, filepath.Join(g.live, "test-1"), c)
	g.has = func(string) bool { return true }
	fail, duplicate := false, false
	g.run = func(name string, args ...string) (string, error) {
		if name == "certbot" {
			t.Fatal("unexpected ACME order")
		}
		if name == "nginx" && args[0] == "-T" {
			out := "include /etc/nginx/conf.d/*.conf;\n# configuration file " + g.conf + ":\n"
			if duplicate {
				out += "server_name " + c.Panel + ";"
			}
			return out, nil
		}
		if fail && args[0] == "-t" {
			fail = false
			return "", errors.New("bad nginx config")
		}
		return "", nil
	}
	duplicate = true
	if _, err := g.configure(c, true, false); err == nil {
		t.Fatal("did not refuse conflict")
	}
	duplicate = false
	fail = true
	if _, err := g.configure(c, true, false); err == nil {
		t.Fatal("failed nginx check ignored")
	}
	if _, err := os.Stat(g.conf); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("no rollback")
	}
	_, err := g.configure(c, true, false)
	mustOK(t, err)
	mustOK(t, g.renew())
	mustOK(t, g.remove(&c))
	mustOK(t, os.WriteFile(g.conf, []byte("user file"), 0600))
	if err = g.remove(nil); err == nil {
		t.Fatal("foreign file removed")
	}
	if _, err = g.configure(c, true, false); err == nil {
		t.Fatal("foreign file overwritten")
	}
}

func freePort(t *testing.T) string {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	mustOK(t, err)
	defer ln.Close()
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	return p
}

// Optional integration suite: run a disposable, unprivileged Nginx instance.
func TestLocalNginx(t *testing.T) {
	binary := os.Getenv("EPL_TEST_NGINX")
	if binary == "" {
		t.Skip("set EPL_TEST_NGINX for local integration test")
	}
	dir := t.TempDir()
	c := exampleRoutes()
	authorityCA := newTestAuthority(t)
	ca := testChainWithAuthority(t, dir, c, authorityCA)
	const nodeHost = "de.moyun.aerivo.top"
	nodeDir := filepath.Join(dir, "node")
	testChainWithAuthority(t, nodeDir, routeConfig{Panel: nodeHost}, authorityCA)
	s := testPanel(t)
	mustOK(t, s.loadAccess())
	a := &s.access
	panel, media, front := freePort(t), freePort(t), freePort(t)
	a.panel = &endpoint{addr: "0.0.0.0:" + panel, panel: true, handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "panel") })}
	a.media = &endpoint{addr: "0.0.0.0:" + media, handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "media") })}
	mustOK(t, s.bindPair(false))
	defer func() { a.panel.ln.Close(); a.media.ln.Close() }()
	cfg, err := nginxConfig(c, panel, media, dir, false)
	mustOK(t, err)
	if strings.Contains(cfg, ":"+media+";") || strings.Count(cfg, "server_name ") != 1 {
		t.Fatal("panel setup registered a media host")
	}
	var nodeSite strings.Builder
	writeTLSHost(&nodeSite, nodeHost, nodeDir, media)
	cfg += nodeSite.String()
	cfg = strings.ReplaceAll(cfg, "listen 443 ssl;", "listen 127.0.0.1:"+front+" ssl;")
	cfg = strings.ReplaceAll(cfg, "Host $host;", "Host $http_host;")
	cfg = "pid " + dir + "/pid; error_log stderr; events {} http { access_log off; client_body_temp_path client; proxy_temp_path proxy; fastcgi_temp_path fastcgi; scgi_temp_path scgi; uwsgi_temp_path uwsgi;\n" + cfg + "\n}"
	file := filepath.Join(dir, "nginx.conf")
	mustOK(t, os.WriteFile(file, []byte(cfg), 0600))
	cmd := exec.Command(binary, "-c", file, "-p", dir, "-g", "daemon off;")
	cmd.Stderr = os.Stderr
	mustOK(t, cmd.Start())
	defer func() { _ = cmd.Process.Signal(os.Interrupt); _ = cmd.Wait() }()
	c.Mode = "custom"
	c.Panel += ":" + front
	pending := &trial{routeConfig: c, Token: "private", Deadline: time.Now().Add(time.Minute)}
	a.pending.Store(pending)
	a.ready = true
	a.probe = func(tr *trial) (time.Time, error) { return probeWithRoots(tr, ca) }
	for i := 0; i < 20; i++ {
		_, err = a.probe(pending)
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	mustOK(t, err)
	req := httptest.NewRequest("POST", "http://"+c.Panel+"/api/access", nil)
	req.RemoteAddr = "127.0.0.1:51111"
	req.Header.Set("X-Forwarded-Proto", "https")
	mustOK(t, s.accessAction(req, "confirm", c, true, false))
	if !strings.HasPrefix(a.panel.ln.Addr().String(), "127.0.0.1:") || !strings.HasPrefix(a.media.ln.Addr().String(), "127.0.0.1:") {
		t.Fatal("nonlocal listener left active")
	}
	nodeCheck := &trial{NodeHost: nodeHost + ":" + front, Token: "node-check"}
	a.nodeTrial.Store(nodeCheck)
	_, err = a.probe(nodeCheck)
	a.nodeTrial.Store(nil)
	mustOK(t, err)
	s.checkDomainHealth()
	if a.failure != "" {
		t.Fatal(a.failure)
	}
	resp, err := http.Get("http://127.0.0.1:" + panel + "/")
	mustOK(t, err)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "panel" {
		t.Fatal("recovery via SSH unavailable")
	}
	mustOK(t, s.accessAction(req, "direct", c, true, false))
	if strings.HasPrefix(a.panel.ln.Addr().String(), "127.0.0.1:") {
		t.Fatal("direct listener not restored")
	}
}
