package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/acme"
)

const testIP = "11.22.33.44" // Only an identifier. All listeners and connections use loopback.

type testAuthority struct {
	root  *x509.Certificate
	key   *ecdsa.PrivateKey
	roots *x509.CertPool
}

func newTestAuthority(t *testing.T) *testAuthority {
	k, _, err := generateKey()
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{Subject: pkix.Name{CommonName: "Local testing CA"}, SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour), KeyUsage: x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true}
	b, err := x509.CreateCertificate(rand.Reader, root, root, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	root, err = x509.ParseCertificate(b)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(root)
	return &testAuthority{root, k, pool}
}
func (a *testAuthority) issue(pub any, hours int) []byte {
	leaf := &x509.Certificate{SerialNumber: big.NewInt(int64(hours)), IPAddresses: []net.IP{net.ParseIP(testIP)}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Duration(hours) * time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, a.root, pub, a.key)
	if err != nil {
		panic(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
func (a *testAuthority) bundle(hours int) []byte {
	key, data, err := generateKey()
	if err != nil {
		panic(err)
	}
	return append(a.issue(key.Public(), hours), data...)
}

func TestIPOrderHTTP01(t *testing.T) {
	ca := newTestAuthority(t)
	k, _, err := generateKey()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	bind := listener.Addr().String()
	listener.Close()
	var verified atomic.Bool
	var leaf []byte
	challengeToken := "local-test-token"
	client := &acme.Client{Key: k}
	expected, err := client.HTTP01ChallengeResponse(challengeToken)
	if err != nil {
		t.Fatal(err)
	}
	// A miniature ACME directory verifies the requested profile, IP SAN and actual HTTP challenge.
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "https://" + r.Host
		w.Header().Set("Replay-Nonce", rand.Text())
		w.Header().Set("Content-Type", "application/json")
		var jws struct{ Payload string }
		if r.Method == "POST" {
			json.NewDecoder(r.Body).Decode(&jws)
		}
		payload, _ := base64.RawURLEncoding.DecodeString(jws.Payload)
		switch r.URL.Path {
		case "/directory":
			fmt.Fprintf(w, `{"newNonce":"%s/nonce","newAccount":"%s/account","newOrder":"%s/order","meta":{"profiles":{"shortlived":"test"}}}`, base, base, base)
		case "/nonce":
			w.WriteHeader(200)
		case "/account":
			w.Header().Set("Location", base+"/account/1")
			w.WriteHeader(201)
			fmt.Fprint(w, `{"status":"valid"}`)
		case "/order":
			var req struct {
				Profile     string
				Identifiers []acme.AuthzID
			}
			if json.Unmarshal(payload, &req) != nil || req.Profile != "shortlived" || len(req.Identifiers) != 1 || req.Identifiers[0] != acme.IPIDs(testIP)[0] {
				t.Error("wrong profile or IP identifier")
			}
			w.Header().Set("Location", base+"/order/1")
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"status":"pending","authorizations":["%s/auth"]}`, base)
		case "/auth":
			status := "pending"
			if verified.Load() {
				status = "valid"
			}
			fmt.Fprintf(w, `{"identifier":{"type":"ip","value":"%s"},"status":"%s","challenges":[{"type":"http-01","status":"%s","url":"%s/verify","token":"%s"}]}`, testIP, status, status, base, challengeToken)
		case "/verify":
			for _, path := range []string{"/api/health", client.HTTP01ChallengePath(challengeToken)} {
				req, _ := http.NewRequest("GET", "http://"+bind+path, nil)
				req.Host = testIP
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				data, _ := io.ReadAll(res.Body)
				res.Body.Close()
				if path == "/api/health" && res.StatusCode != 404 {
					t.Error("unexpected HTTP-01 route")
				}
				if path != "/api/health" && string(data) != expected {
					t.Error("wrong key authorization")
				}
			}
			verified.Store(true)
			fmt.Fprint(w, `{"status":"valid","type":"http-01"}`)
		case "/order/1":
			fmt.Fprintf(w, `{"status":"ready","finalize":"%s/final"}`, base)
		case "/final":
			var body struct{ CSR string }
			json.Unmarshal(payload, &body)
			raw, _ := base64.RawURLEncoding.DecodeString(body.CSR)
			req, err := x509.ParseCertificateRequest(raw)
			if err != nil || req.CheckSignature() != nil || len(req.IPAddresses) != 1 || req.IPAddresses[0].String() != testIP {
				t.Error("invalid CSR")
				w.WriteHeader(400)
				return
			}
			leaf = ca.issue(req.PublicKey, 160)
			fmt.Fprintf(w, `{"status":"valid","certificate":"%s/cert"}`, base)
		case "/cert":
			w.Header().Set("Content-Type", "application/pem-certificate-chain")
			w.Write(leaf)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer api.Close()
	client.HTTPClient = api.Client()
	client.DirectoryURL = api.URL + "/directory"
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	bundle, err := orderIPCert(ctx, client, testIP, bind)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyNewPair(bundle, testIP, ca.roots); err != nil || !verified.Load() {
		t.Fatal("certificate verification", err)
	}
	if _, err := verifyNewPair(bundle, "11.22.33.45", ca.roots); err == nil {
		t.Fatal("accepted wrong IP")
	}
	ln, err := net.Listen("tcp4", bind)
	if err != nil {
		t.Fatal("challenge listener not released", err)
	}
	defer ln.Close()
	if _, err := orderIPCert(ctx, client, testIP, bind); err == nil {
		t.Fatal("port conflict not reported")
	}
}

func waitForTask(t *testing.T, m *certificateManager) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		busy := m.busy
		m.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for certificate")
}

func TestLiveCertificate(t *testing.T) {
	for _, host := range []string{"localhost", "192.168.0.5", "127.0.0.1", "100.64.0.1", "0.0.0.0", "203.0.113.1", "::1", "example.com", "10.0.0.1"} {
		if publicIPv4(host) {
			t.Fatalf("accepted %s", host)
		}
	}
	t.Setenv("TLS_CERT_FILE", "")
	t.Setenv("TLS_KEY_FILE", "")
	s := testPanel(t)
	if _, err := s.db.Exec("UPDATE settings SET value=? WHERE key='publicHost'", testIP); err != nil {
		t.Fatal(err)
	}
	if err := s.loadCertificates(); err != nil {
		t.Fatal(err)
	}
	request(t, s.withSessionAuth(http.HandlerFunc(s.certificateAPI)).ServeHTTP, "POST", "/api/certificate", "{}", 401)
	ca := newTestAuthority(t)
	m := &s.certs
	m.roots = ca.roots
	m.issue = func(context.Context, string, string) ([]byte, error) { return ca.bundle(160), nil }
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	srv := &http.Server{Handler: s.enforceProtocol(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "alive") }), addr, false)}
	defer srv.Close()
	go srv.Serve(m.listener(ln))
	check := func(scheme string, status int) {
		t.Helper()
		tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{ServerName: testIP, RootCAs: ca.roots}}
		c := &http.Client{Transport: tr, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := c.Get(scheme + "://" + addr + "/nexample/path?x=1")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("got %d want %d", res.StatusCode, status)
		}
		if status == 307 && !strings.HasSuffix(res.Header.Get("Location"), "/nexample/path?x=1") {
			t.Fatal("lost path or query")
		}
	}
	check("http", 200)
	if s.certificateAction("enable", testIP, false) == nil {
		t.Fatal("missing consent accepted")
	}
	if err := s.certificateAction("enable", testIP, true); err != nil {
		t.Fatal(err)
	}
	waitForTask(t, m)
	if m.current.Load() == nil {
		t.Fatal(m.failure)
	}
	check("https", 200)
	check("http", 307)
	for _, mode := range []string{"root", "path", "port"} {
		node := s.nodeShape(Node{Ingress: mode, ShortID: "nexample", PublicPort: 59000})
		if (mode == "port") != strings.HasPrefix(node.PublicURL, "https://"+testIP+":") {
			t.Fatal(node)
		}
	}
	request(t, s.settings, "PUT", "/api/settings", `{"publicHost":"11.22.33.45"}`, 409)
	restart := &Server{db: s.db, dataDir: s.dataDir}
	if err := restart.loadCertificates(); err != nil || restart.certs.current.Load() == nil {
		t.Fatal("restart failed", err)
	}
	if _, err := os.Stat(filepath.Join(m.dir, "active.pem")); err != nil {
		t.Fatal(err)
	}
	short, err := readPair(ca.bundle(48), testIP)
	if err != nil {
		t.Fatal(err)
	}
	m.current.Store(short)
	m.issue = func(context.Context, string, string) ([]byte, error) { return nil, errors.New("simulated outage") }
	if err = s.certificateAction("renew", testIP, false); err != nil {
		t.Fatal(err)
	}
	waitForTask(t, m)
	if m.current.Load() != short || m.failure == "" || m.retry.Before(time.Now()) {
		t.Fatal("lost old certificate on failed renewal")
	}
	check("https", 200)
	m.retry = time.Time{}
	m.issue = func(context.Context, string, string) ([]byte, error) { return ca.bundle(155), nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.certificateLoop(ctx)
	waitForTask(t, m)
	if m.current.Load() == short || m.failure != "" {
		t.Fatal("renewal failed")
	}
	check("https", 200)
	if err = s.certificateAction("disable", testIP, false); err != nil {
		t.Fatal(err)
	}
	check("http", 200)
	if err = s.certificateAction("enable", testIP, true); err != nil {
		t.Fatal(err)
	}
	waitForTask(t, m)
	if m.current.Load().Leaf.SerialNumber.Int64() != 155 {
		t.Fatal("did not reuse unexpired certificate")
	}
}
