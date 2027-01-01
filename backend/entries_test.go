package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testPanel(t *testing.T) *Server {
	t.Helper()
	t.Setenv("PUBLIC_HOST", "example.test")
	t.Setenv("PROXY_ADDR", ":58443")
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "panel.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	return &Server{db: db, dataDir: dir, client: &http.Client{Timeout: time.Second}, portServers: map[int]*http.Server{}, sessions: map[string]time.Time{}}
}

func request(t *testing.T, fn http.HandlerFunc, method, path, body string, status int) string {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-Panel-Action", "reveal")
	w := httptest.NewRecorder()
	fn(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: %d, expected %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w.Body.String()
}

func TestCredentialLifecycle(t *testing.T) {
	s := testPanel(t)
	body := `{"ingress":"port","publicPort":%s,"name":"First","targetUrl":"https://example.test","enabled":false,"credentials":{"username":"example-user","password":"example-pass"}}`
	port := freePort(t)
	a := request(t, s.nodes, "POST", "/api/nodes", fmt.Sprintf(body, port), 200)
	b := request(t, s.nodes, "POST", "/api/nodes", fmt.Sprintf(body, freePort(t)), 200)
	var first, second struct{ Node Node }
	json.Unmarshal([]byte(a), &first)
	json.Unmarshal([]byte(b), &second)
	if len(first.Node.ShortID) != 8 || first.Node.ShortID == second.Node.ShortID || !first.Node.HasCredentials {
		t.Fatal("bad short IDs or missing secret")
	}
	list := request(t, s.nodes, "GET", "/api/nodes", "", 200)
	var data []byte
	if err := s.db.QueryRow("SELECT secret FROM node_entries WHERE node_id=1").Scan(&data); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{a, b, list, string(data)} {
		if strings.Contains(value, "example-pass") || strings.Contains(value, "example-user") {
			t.Fatal("credentials exposed")
		}
	}
	path := "/api/nodes/1"
	request(t, s.withSessionAuth(http.HandlerFunc(s.nodeAction)).ServeHTTP, "POST", path+"/credentials", "", 401)
	request(t, s.nodeAction, "PUT", path, fmt.Sprintf(`{"ingress":"port","publicPort":%s,"name":"edited","targetUrl":"https://new.example.test","enabled":true}`, port), 200)
	node, err := scanNode(s.db.QueryRow(nodeQuery + " WHERE id=1"))
	if err != nil || node.ShortID != first.Node.ShortID || node.Enabled || node.Name != "edited" {
		t.Fatal("edited node lost ID, name or paused state", err)
	}
	if !strings.Contains(request(t, s.nodeAction, "POST", path+"/credentials", "", 200), "example-pass") {
		t.Fatal("credential lost")
	}
	request(t, s.nodeAction, "PUT", path, fmt.Sprintf(`{"ingress":"port","publicPort":%s,"name":"updated","targetUrl":"https://new.example.test","credentials":{"password":"replacement"}}`, port), 200)
	if !strings.Contains(request(t, s.nodeAction, "POST", path+"/credentials", "", 200), "replacement") {
		t.Fatal("replacement failed")
	}
	request(t, s.nodeAction, "PUT", path, fmt.Sprintf(`{"ingress":"port","publicPort":%s,"name":"updated","targetUrl":"https://new.example.test","credentials":{}}`, port), 200)
	request(t, s.nodeAction, "POST", path+"/credentials", "", 404)
	node, _ = scanNode(s.db.QueryRow(nodeQuery + " WHERE id=1"))
	if node.HasCredentials {
		t.Fatal("cleared credentials still visible")
	}
	request(t, s.nodeAction, "DELETE", "/api/nodes/2", "", 200)
	request(t, s.nodeAction, "POST", "/api/nodes/2/credentials", "", 404)
}

func TestMigrationRefreshAndProxy(t *testing.T) {
	s := testPanel(t)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/System/Info/Public" {
			fmt.Fprint(w, "ok")
			return
		}
		if r.URL.Path != "/emby/test" || r.Header.Get("Range") != "bytes=0-1" || r.URL.Query().Get("x") != "1" || r.Header.Get("Cookie") != "other=yes" {
			http.Error(w, "bad proxy", 400)
			return
		}
		w.WriteHeader(206)
		fmt.Fprint(w, "ok")
	}))
	defer upstream.Close()
	s.client = upstream.Client()
	old := http.DefaultTransport
	http.DefaultTransport = upstream.Client().Transport
	defer func() { http.DefaultTransport = old }()
	if _, err := s.db.Exec("INSERT INTO nodes(name,target_url,traffic_gb) VALUES('test',?,5)", upstream.URL); err != nil {
		t.Fatal(err)
	}
	if err := migrate(s.db); err != nil {
		t.Fatal(err)
	}
	var slug string
	if err := s.db.QueryRow("SELECT short_id FROM node_entries").Scan(&slug); err != nil {
		t.Fatal(err)
	}
	if err := migrate(s.db); err != nil {
		t.Fatal(err)
	}
	body := request(t, s.refreshNodes, "POST", "/api/nodes/refresh", "", 200)
	if !strings.Contains(body, slug) || !strings.Contains(body, `"status":"online"`) || !strings.Contains(body, `"traffic":5`) {
		t.Fatal(body)
	}
	r := httptest.NewRequest("GET", "/emby/test?x=1", nil)
	r.Header.Set("Range", "bytes=0-1")
	r.Header.Set("Cookie", "other=yes; relay_session=not-for-emby")
	w := httptest.NewRecorder()
	_, err := s.db.Exec("UPDATE node_entries SET node_domain='nabcdef1.example.test'")
	mustOK(t, err)
	s.proxyEntry(w, r.WithContext(context.WithValue(r.Context(), verifiedHostKey{}, "nabcdef1.example.test")), 1, "emby/test", 0)
	if w.Code != 206 || w.Body.String() != "ok" {
		t.Fatal(w.Code)
	}
	var traffic struct {
		Daily    []struct{ GB float64 }
		Requests int
	}
	if err := json.Unmarshal([]byte(request(t, s.traffic, "GET", "/api/traffic", "", 200)), &traffic); err != nil || len(traffic.Daily) != 7 || traffic.Requests != 1 || traffic.Daily[6].GB != bytesToGB(2) {
		t.Fatal(traffic, err)
	}
	request(t, s.nodeAction, "POST", "/api/nodes/1/toggle", "", 200)
	request(t, s.fixtureMedia, "GET", "/emby/test", "", 503)
	request(t, s.nodeAction, "PUT", "/api/nodes/1", `{"name":"test","targetUrl":"https://test.local","ingress":"port","publicPort":58443}`, 400)
}
