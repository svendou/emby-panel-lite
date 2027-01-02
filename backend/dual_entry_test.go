package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDualMigration(t *testing.T) {
	s, _ := routingTest(t)
	_, err := s.db.Exec(`UPDATE node_entries SET policy='schedule',schedule='[{}]',node_domain='old.example.org',full_proxy=1;
 UPDATE nodes SET traffic_gb=12`)
	mustOK(t, err)
	mustOK(t, migrate(s.db))
	mustOK(t, migrate(s.db))
	n, err := scanNode(s.db.QueryRow(nodeQuery + " WHERE id=1"))
	mustOK(t, err)
	if n.NodeDomain != "old.example.org" || n.Strategy != forceDirect || n.RelayDomain != "" || n.Traffic != 12 || n.DirectBytes+n.RelayBytes != 0 || n.FullProxy {
		t.Fatal(n)
	}
	if strings.Contains(request(t, s.nodes, "GET", "/api/nodes", "", 200), "schedule") {
		t.Fatal("legacy fields exposed")
	}
	request(t, s.nodeAction, "POST", "/api/nodes/1/strategy", "{}", 404)
	request(t, s.nodes, "POST", "/api/nodes", `{"strategy":"schedule","name":"bad","targetUrl":"https://origin.example.org"}`, 400)
}

func TestDualDomains(t *testing.T) {
	s := testPanel(t)
	mustOK(t, s.loadAccess())
	c := exampleRoutes()
	c.Mode = "managed"
	s.access.active.Store(&c)
	hosts := map[string]bool{}
	s.access.helper = func(r gatewayRequest) (string, error) {
		if r.NodeHost == "fail.example.org" {
			return "", errors.New("setup failed")
		}
		if r.Action == "drop-node" {
			delete(hosts, r.NodeHost)
		} else {
			if hosts[r.NodeHost] {
				t.Fatal("recreated existing domain")
			}
			hosts[r.NodeHost] = true
		}
		return "", nil
	}
	s.access.probe = func(*trial) (time.Time, error) { return time.Now().Add(time.Hour), nil }
	const a, b = "direct.example.org", "vps.example.org"
	input := func(d, v string) string {
		return fmt.Sprintf(`{"name":"test","targetUrl":"https://origin.example.org","nodeDomain":%q,"relayDomain":%q,"strategy":"dual"}`, d, v)
	}
	request(t, s.nodes, "POST", "/api/nodes", `{"name":"first","targetUrl":"https://origin.example.org","strategy":"vps","nodeDomain":"vps.example.org","credentials":{"username":"demo","password":"shared"}}`, 200)
	edit := func(d, v string, status int) string {
		return request(t, s.nodeAction, "PUT", "/api/nodes/1", input(d, v), status)
	}
	edit(a, "DIRECT.example.org", 400)
	edit(a, "fail.example.org", 409)
	if len(hosts) != 1 || !hosts[b] {
		t.Fatal(hosts)
	}
	var result struct{ Node Node }
	mustOK(t, json.Unmarshal([]byte(edit(a, b, 200)), &result))
	if result.Node.PublicURL != "https://"+a || result.Node.RelayURL != "https://"+b || !result.Node.HasCredentials {
		t.Fatal(result)
	}
	if !strings.Contains(request(t, s.nodeAction, "POST", "/api/nodes/1/credentials", "", 200), "shared") {
		t.Fatal("credential lost")
	}
	request(t, s.nodes, "POST", "/api/nodes", input(b, "alt.example.org"), 409)
	request(t, s.nodes, "POST", "/api/nodes", input("alt.example.org", a), 409)
	edit(b, a, 200)
	_, err := s.db.Exec("CREATE TRIGGER test_reject BEFORE UPDATE ON nodes BEGIN SELECT RAISE(ABORT,'busy');END")
	mustOK(t, err)
	edit("d.example.org", "r.example.org", 409)
	if len(hosts) != 2 || !hosts[a] || !hosts[b] {
		t.Fatal(hosts)
	}
	request(t, s.nodeAction, "DELETE", "/api/nodes/1", "", 200)
	if len(hosts) != 0 {
		t.Fatal(hosts)
	}
}

func TestCloudflareDomainConfiguration(t *testing.T) {
	s := testPanel(t)
	mustOK(t, s.loadAccess())
	c := exampleRoutes()
	c.Mode = "custom"
	s.access.active.Store(&c)
	s.access.probe = func(*trial) (time.Time, error) { return time.Now().Add(time.Hour), nil }

	base := `{"name":"cf","targetUrl":"https://origin.example.org","nodeDomain":"direct.example.org","relayDomain":"vps.example.org","strategy":"dual","cfDomain":"cf.example.org"`
	var result struct{ Node Node }
	mustOK(t, json.Unmarshal([]byte(request(t, s.nodes, "POST", "/api/nodes", base+"}", 200)), &result))
	if result.Node.CFURL != "https://cf.example.org" || result.Node.CFPreferredDomain != "" {
		t.Fatal(result)
	}
	edit := func(extra string, status int) string {
		return request(t, s.nodeAction, "PUT", "/api/nodes/1", base+extra+"}", status)
	}
	edit(`,"cfPreferredDomain":"https://not-a-dns-name.example"`, 400)
	mustOK(t, json.Unmarshal([]byte(edit(`,"cfPreferredDomain":"BESTCF.TOP."`, 200)), &result))
	if result.Node.CFPreferredDomain != "bestcf.top" || result.Node.RelayURL != "https://vps.example.org" {
		t.Fatal(result)
	}
	conflict := `{"name":"other","targetUrl":"https://origin.example.org","nodeDomain":"cf.example.org","strategy":"direct"}`
	request(t, s.nodes, "POST", "/api/nodes", conflict, 409)
	request(t, s.nodeAction, "DELETE", "/api/nodes/1", "", 200)
	request(t, s.nodes, "POST", "/api/nodes", conflict, 200)
}

func TestDualProxyAndTraffic(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://cdn.example.org/video")
		w.WriteHeader(302)
		fmt.Fprint(w, "go")
	}, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(206); fmt.Fprint(w, "relay") })
	enableDirectEntry(t, s)
	_, err := s.db.Exec("UPDATE node_entries SET policy='dual',relay_domain='vps.example.org',cf_domain='cf.example.org' WHERE node_id=1")
	mustOK(t, err)
	mustOK(t, migrate(s.db))
	for _, tc := range []struct {
		host   string
		status int
		body   string
	}{{"nabcdef1.example.test", 302, "go"}, {"vps.example.org", 206, "relay"}, {"cf.example.org", 206, "relay"}} {
		req := httptest.NewRequest("GET", "http://"+tc.host+"/Videos/8/stream?DeviceId=device&PlaySessionId=one&strategy=vps", nil)
		req.RemoteAddr = "127.0.0.1:1"
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		if !s.routeNodeHost(w, req, *s.access.active.Load()) || w.Code != tc.status || w.Body.String() != tc.body {
			t.Fatal(w.Code, w.Body)
		}
	}
	n, err := scanNode(s.db.QueryRow(nodeQuery + " WHERE id=1"))
	mustOK(t, err)
	if n.DirectBytes != 2 || n.RelayBytes != 5 || n.CFBytes != 5 || n.MediaBytes != 10 || n.Traffic != bytesToGB(12) {
		t.Fatal(n)
	}
	var total int
	mustOK(t, s.db.QueryRow("SELECT sum(bytes) FROM traffic_month").Scan(&total))
	if total != 12 {
		t.Fatal(total)
	}
	for _, probePath := range []string{cfProbePath, cfPublicProbePath} {
		for _, host := range []string{"cf.example.org", "vps.example.org"} {
			probe := httptest.NewRequest("GET", "http://"+host+probePath, nil)
			probe.RemoteAddr = "127.0.0.1:1"
			probe.Header.Set("X-Forwarded-Proto", "https")
			result := httptest.NewRecorder()
			if !s.routeNodeHost(result, probe, *s.access.active.Load()) {
				t.Fatal("probe host did not route", host)
			}
			if host == "cf.example.org" && (result.Code != 200 || result.Body.String() != string(cfProbeBody(host))) {
				t.Fatal(result.Code, result.Body.String())
			}
			if host == "vps.example.org" && result.Code != 404 {
				t.Fatal(result.Code)
			}
		}
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	s.proxyEntry(w, req.WithContext(context.WithValue(req.Context(), verifiedHostKey{}, "retired.example.org")), 1, "", 0)
	if w.Code != 404 {
		t.Fatal("stale dispatch")
	}
}

func TestDualDeleteDuringPlayback(t *testing.T) {
	var s *Server
	s = mediaPanel(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "video") }, nil)
	c := exampleRoutes()
	c.Mode = "custom"
	s.access.active.Store(&c)
	// Delete after the gateway writes the bytes but before it settles traffic.
	w := &deleteOnWrite{ResponseRecorder: httptest.NewRecorder(), remove: func() {
		request(t, s.nodeAction, "DELETE", "/api/nodes/1", "", 200)
	}}
	s.fixtureMedia(w, httptest.NewRequest("GET", "https://nabcdef1.example.test/Videos/8/stream", nil))
	if w.Code != 200 || w.Body.String() != "video" {
		t.Fatal(w.Code, w.Body)
	}
	var bytes, events int
	mustOK(t, s.db.QueryRow("SELECT sum(bytes) FROM traffic_month").Scan(&bytes))
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM traffic_events").Scan(&events))
	if bytes != 5 || events != 0 {
		t.Fatal(bytes, events)
	}
}

type deleteOnWrite struct {
	*httptest.ResponseRecorder
	remove func()
}

func (w *deleteOnWrite) Write(b []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(b)
	if w.remove != nil {
		w.remove()
		w.remove = nil
	}
	return n, err
}

func TestDualPortLifecycle(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://cdn.example.org/video", 302)
	}, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "relay") })
	s.access.active.Store(nil)
	a, b := freePort(t), freePort(t)
	for b == a {
		b = freePort(t)
	}
	var upstream string
	mustOK(t, s.db.QueryRow("SELECT target_url FROM nodes WHERE id=1").Scan(&upstream))
	payload := func(d, v string) string {
		return fmt.Sprintf(`{"name":"ports","targetUrl":%q,"ingress":"port","strategy":"dual","publicPort":%s,"relayPort":%s}`, upstream, d, v)
	}
	request(t, s.nodes, "POST", "/api/nodes", payload(a, a), 400)
	request(t, s.nodes, "POST", "/api/nodes", payload(a, b), 200)
	request(t, s.nodes, "POST", "/api/nodes", payload(b, freePort(t)), 409)
	toggle := func(code int) { request(t, s.nodeAction, "POST", "/api/nodes/3/toggle", "", code) }
	busy, err := net.Listen("tcp4", "127.0.0.1:"+b)
	mustOK(t, err)
	toggle(409)
	busy.Close()
	toggle(200)
	check := func(port, spoof string, status int) {
		req, err := http.NewRequest("GET", "http://127.0.0.1:"+port+"/Videos/8/stream", nil)
		mustOK(t, err)
		req.Host = "wrong.example.org:" + spoof
		client := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Do(req)
		mustOK(t, err)
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		mustOK(t, err)
		if res.StatusCode != status || status == 200 && string(body) != "relay" {
			t.Fatal(res.StatusCode, string(body))
		}
	}
	check(a, b, 302)
	check(b, a, 200)
	request(t, s.nodeAction, "PUT", "/api/nodes/3", payload(b, a), 200)
	check(a, b, 200)
	check(b, a, 302)
	toggle(200)
	toggle(200)
	request(t, s.nodeAction, "DELETE", "/api/nodes/3", "", 200)
	for _, p := range []string{a, b} {
		ln, err := net.Listen("tcp4", "127.0.0.1:"+p)
		mustOK(t, err)
		ln.Close()
	}
}
