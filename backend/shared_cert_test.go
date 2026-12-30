package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCertbotReuse(t *testing.T) {
	t.Setenv("TLS_CERT_FILE", "")
	t.Setenv("TLS_KEY_FILE", "")
	s := testPanel(t)
	setHost := func(host string) {
		if _, err := s.db.Exec("UPDATE settings SET value=? WHERE key='publicHost'", host); err != nil {
			t.Fatal(err)
		}
	}
	setHost(testIP)
	ca := newTestAuthority(t)
	live := t.TempDir()
	load := func(server *Server) {
		server.certs.liveDir = live
		server.certs.roots = ca.roots
		if err := server.loadCertificates(); err != nil {
			t.Fatal(err)
		}
		server.certs.issue = func(context.Context, string, string) ([]byte, error) {
			t.Error("unexpected ACME order")
			return nil, fmt.Errorf("unexpected ACME order")
		}
	}
	load(s)
	m := &s.certs
	put := func(name string, authority *testAuthority, hours int) []byte {
		dir := filepath.Join(live, name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		k, key, err := generateKey()
		if err != nil {
			t.Fatal(err)
		}
		if err = writePrivate(filepath.Join(dir, "fullchain.pem"), authority.issue(k.Public(), hours)); err != nil {
			t.Fatal(err)
		}
		return key
	}
	saveKey := func(name string, key []byte) {
		if err := writePrivate(filepath.Join(live, name, "privkey.pem"), key); err != nil {
			t.Fatal(err)
		}
	}
	saveKey("unknown", put("unknown", newTestAuthority(t), 200))
	saveKey("expired", put("expired", ca, 0))
	if m.matchingCertificate(testIP, false) != nil {
		t.Fatal("untrusted or expired certificate accepted")
	}
	key := put("ip", ca, 17)
	if m.matchingCertificate("11.22.33.45", false) != nil {
		t.Fatal("wrong host")
	}
	if m.matchingCertificate(testIP, true) != nil {
		t.Fatal("missing key")
	}
	status := request(t, s.certificateAPI, "GET", "/api/certificate", "", 200)
	if !strings.Contains(status, `"available":true`) {
		t.Fatal(status)
	}
	if s.certificateAction("reuse", testIP, false) == nil {
		t.Fatal("no private key")
	}
	saveKey("ip", key)
	saveKey("older", put("older", ca, 10))
	s.sessions["example"] = time.Now().Add(time.Hour)
	req := httptest.NewRequest("POST", "/api/certificate", strings.NewReader(`{"action":"reuse","host":"`+testIP+`"}`))
	req.Header.Set("X-Panel-Action", "certificate")
	w := httptest.NewRecorder()
	s.certificateAPI(w, req)
	var result struct{ Shared, Enabled bool }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || !result.Shared || !result.Enabled || len(s.sessions) != 0 {
		t.Fatal(w.Body.String())
	}
	if !strings.Contains(m.warning(), "24") || !strings.HasPrefix(s.publicBase(), "https://") {
		t.Fatal(m.warning())
	}
	if err := s.certificateAction("renew", testIP, true); err == nil {
		t.Fatal("duplicate order allowed")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.NotFoundHandler()}
	defer srv.Close()
	go srv.Serve(m.listener(ln))
	handshake := func(serial int64) {
		t.Helper()
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", ln.Addr().String(), &tls.Config{RootCAs: ca.roots, ServerName: testIP})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if conn.ConnectionState().PeerCertificates[0].SerialNumber.Int64() != serial {
			t.Fatal("incorrect certificate presented")
		}
	}
	handshake(17)
	key = put("ip", ca, 160)
	if err := s.certificateAction("reload", testIP, false); err != nil || m.failure == "" {
		t.Fatal("certificate rollback not reported", err)
	}
	handshake(17)
	if err := os.Remove(filepath.Join(live, "older", "privkey.pem")); err != nil {
		t.Fatal(err)
	}
	if err := s.certificateAction("reload", testIP, false); err != nil || m.failure == "" {
		t.Fatal("key mismatch not reported", err)
	}
	handshake(17)
	restart := &Server{db: s.db, dataDir: s.dataDir}
	load(restart)
	if !restart.certs.shared.Load() || restart.certs.current.Load() != nil {
		t.Fatal("expected recovery mode")
	}
	panel := restart.enforceProtocol(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }), ":58442", true)
	request(t, panel.ServeHTTP, "GET", "/api/settings", "", 503)
	tunnel := httptest.NewRequest("GET", "http://127.0.0.1:58442/", nil)
	tunnel.RemoteAddr = "127.0.0.1:12345"
	local := httptest.NewRecorder()
	panel.ServeHTTP(local, tunnel)
	if local.Code != 200 {
		t.Fatal("SSH recovery unavailable")
	}
	saveKey("ip", key)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.certificateLoop(ctx)
	if m.warning() != "" {
		t.Fatal(m.warning())
	}
	handshake(160)
	restart = &Server{db: s.db, dataDir: s.dataDir}
	load(restart)
	if restart.certs.current.Load() == nil {
		t.Fatal("failed restart")
	}
	setHost("11.22.33.45")
	mismatched := &Server{db: s.db, dataDir: s.dataDir}
	load(mismatched)
	if mismatched.certs.current.Load() != nil || mismatched.certs.warning() == "" {
		t.Fatal("unexpected certificate after restore")
	}
	setHost(testIP)
	if err = s.certificateAction("disable", testIP, false); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(m.dir)
	if err != nil || len(files) != 0 || m.matchingCertificate(testIP, true) == nil || !strings.HasPrefix(s.publicBase(), "http://") {
		t.Fatal("unexpected file changes", err)
	}
}
