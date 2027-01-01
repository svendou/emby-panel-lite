package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNodeDomainLifecycle(t *testing.T) {
	s := testPanel(t)
	mustOK(t, s.loadAccess())
	c := exampleRoutes()
	body := func(label string) string {
		return fmt.Sprintf(`{"name":"test","targetUrl":"https://example.test","nodeDomain":%q}`, label)
	}
	const nodes = "/api/nodes"
	request(t, s.nodes, "POST", nodes, body(""), 409)
	c.Mode = "custom"
	s.access.active.Store(&c)
	if !c.allowsNode("de.moyun.aerivo.top") || c.allowsNode(c.Panel) {
		t.Fatal("custom domain validation")
	}
	c.Mode = "managed"
	routes := map[string]bool{}
	s.access.helper = func(req gatewayRequest) (string, error) {
		if req.NodeHost == "fail.example.test" {
			return "", errors.New("failed")
		}
		if req.Action == "drop-node" {
			delete(routes, req.NodeHost)
		} else {
			routes[req.NodeHost] = true
		}
		return "", nil
	}
	s.access.probe = func(tr *trial) (time.Time, error) {
		if !routes[tr.NodeHost] {
			t.Error("not prepared")
		}
		r := httptest.NewRequest("GET", "http://"+tr.NodeHost+probePath, nil)
		r.RemoteAddr = "127.0.0.1:1"
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		if !s.domainRequest(w, r, false, nil) || w.Body.String() != tr.Token+"-false" {
			t.Error("probe failed")
		}
		return time.Now().Add(time.Hour), nil
	}
	for _, label := range []string{"", "panel", "panel.example.test", "PANEL.EXAMPLE.TEST", "-x.invalid", "abc.", "*.test", "a..invalid", "abc;", "127.0.0.1", "https://a.test", "a.test:443", "a.test/path", strings.Repeat("a", 64) + ".test"} {
		request(t, s.nodes, "POST", nodes, body(label), 409)
	}
	if len(routes) != 0 {
		t.Fatal(routes)
	}
	var result struct{ Node Node }
	mustOK(t, json.Unmarshal([]byte(request(t, s.nodes, "POST", nodes, body(" De.MoYun.Aerivo.Top "), 200)), &result))
	host := "de.moyun.aerivo.top"
	if result.Node.PublicURL != "https://"+host || !routes[host] {
		t.Fatal(result)
	}
	request(t, s.nodes, "POST", nodes, body("MoYun.example.org"), 200)
	request(t, s.nodes, "POST", nodes, body("moyun.example.org"), 409)
	request(t, s.nodeAction, "PUT", nodes+"/1", body("fail.example.test"), 409)
	if !routes[host] {
		t.Fatal("old route gone")
	}
	request(t, s.nodeAction, "PUT", nodes+"/1", body("renamed.example.test"), 200)
	if routes[host] || !routes["renamed.example.test"] {
		t.Fatal(routes)
	}
	_, err := s.db.Exec("CREATE TRIGGER reject_change BEFORE UPDATE ON nodes BEGIN SELECT RAISE(ABORT,'test'); END")
	mustOK(t, err)
	request(t, s.nodeAction, "PUT", nodes+"/1", body("uncommitted.example.test"), 409)
	if len(routes) != 2 || !routes["renamed.example.test"] {
		t.Fatal("db rollback lost domain")
	}
	_, err = s.db.Exec("DROP TRIGGER reject_change")
	mustOK(t, err)
	request(t, s.nodeAction, "PUT", nodes+"/1", body(""), 409)
	request(t, s.nodeAction, "DELETE", nodes+"/1", "", 200)
	request(t, s.nodeAction, "DELETE", nodes+"/2", "", 200)
	if len(routes) != 0 {
		t.Fatal(routes)
	}
}

func TestNodeDomainRouting(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Forwarded-Proto") != "https" {
			t.Error("wrong protocol")
		}
		switch r.URL.Path {
		case "/emby/System/Info/Public":
			fmt.Fprintf(w, `{"Id":"%s","WanAddress":"https://upstream.test"}`, r.Header.Get("X-Relay-Node"))
		case "/emby/Videos/1/master.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			fmt.Fprint(w, "#EXTM3U\nhttps://cdn.example.test/video.ts\n")
		default:
			fmt.Fprint(w, r.Header.Get("X-Relay-Node"))
		}
	}, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "segment") })
	_, err := s.db.Exec("UPDATE node_entries SET node_domain='n'||node_id||'.example.test',full_proxy=node_id=1")
	mustOK(t, err)
	get := func(host, path, peer string, panel bool, status int) string {
		r := httptest.NewRequest("GET", "http://"+host+path, nil)
		r.RemoteAddr = peer + ":1"
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		s.enforceProtocol(http.NotFoundHandler(), ":58443", panel).ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", host, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	const local = "127.0.0.1"
	const path = "/emby/System/Info/Public"
	const one = "n1.example.test"
	for _, host := range []string{one, "n2.example.test"} {
		if !strings.Contains(get(host, path, local, false, 200), "https://"+host+"\"") {
			t.Fatal(host)
		}
	}
	get(one, path, local, true, 403)
	get(one, path, "192.0.2.1", false, 403)
	get("other.example.test", path, local, false, 403)
	if get(one, "/proxy/2/test", local, false, 200) != "1" {
		t.Fatal("cross-node routing")
	}
	for _, prefix := range []string{"/nabcdef1", "/proxy/1", "/wfc/1", "/wfc/nabcdef1"} {
		get("media.example.test", prefix+path, local, false, 403)
	}
	playlist := get(one, "/emby/Videos/1/master.m3u8", local, false, 200)
	_, link, ok := strings.Cut(strings.TrimSpace(playlist), "https://"+one)
	if !ok || get(one, link, local, false, 200) != "segment" {
		t.Fatal(playlist)
	}
	get("n2.example.test", link, local, false, 403)
}

func TestNodeGateway(t *testing.T) {
	t.Setenv("PROXY_PORT", "58443")
	t.Setenv("PANEL_PORT", "58442")
	c := exampleRoutes()
	dir := t.TempDir()
	g := newGateway()
	g.state = filepath.Join(dir, "owner.json")
	g.conf = filepath.Join(dir, "nginx.conf")
	g.has = func(string) bool { return true }
	// Use one test authority for all vhosts.
	authorityCA := newTestAuthority(t)
	g.roots = testChainWithAuthority(t, dir, c, authorityCA)
	conf, err := nginxConfig(c, "58442", "58443", dir, true)
	mustOK(t, err)
	conf = withQUIC(conf)
	mustOK(t, g.write(c, conf, true))
	var renewed []string
	var fail, conflict, invalid bool
	g.run = func(name string, args ...string) (string, error) {
		switch name {
		case "nginx":
			if invalid && args[0] == "-t" {
				invalid = false
				return "", errors.New("bad config")
			}
			if conflict {
				return "server_name one.example.test;", nil
			}
			return "# configuration file " + g.conf + ":", nil
		case "certbot":
			if args[0] == "renew" {
				renewed = append(renewed, args[2])
				return "", nil
			}
			if fail {
				return "", errors.New("test")
			}
			for i, v := range args {
				if v == "-d" {
					host := args[i+1]
					if !strings.Contains(strings.Join(args, " "), "--cert-name "+nodeCertName(host)) {
						t.Error("wrong scope")
					}
					testChainWithAuthority(t, g.nodeDir(host), routeConfig{Panel: host}, authorityCA)
				}
			}
		}
		return "", nil
	}
	change := func(action, host string) error {
		return g.nodeSite(gatewayRequest{Action: action, NodeHost: host, Config: c})
	}
	const one = "one.example.test"
	const two = "z.de.moyun.aerivo.top"
	for i := 0; i < 3; i++ {
		fail, conflict, invalid = i == 0, i == 1, i == 2
		if change("add-node", one) == nil {
			t.Fatal("expected failure", i)
		}
		_, body, e := g.owned()
		mustOK(t, e)
		if string(body) != conf {
			t.Fatal("old vhosts changed")
		}
	}
	mustOK(t, change("add-node", one))
	mustOK(t, change("add-node", two))
	_, combined, err := g.owned()
	mustOK(t, err)
	if strings.Count(string(combined), quicListen) != 3 || strings.Count(string(combined), "reuseport") != 1 || strings.Count(string(combined), "proxy_pass http://127.0.0.1:58442;") != 1 ||
		strings.Count(string(combined), "proxy_pass http://127.0.0.1:58443;") != 2 ||
		!strings.Contains(string(combined), "server_name "+two+";") {
		t.Fatal("bad node routing")
	}
	mustOK(t, g.renew())
	if strings.Join(renewed, ",") != "emby-panel-lite,"+nodeCertName(one)+","+nodeCertName(two) {
		t.Fatal(renewed)
	}
	mustOK(t, change("drop-node", one))
	renewed = nil
	mustOK(t, g.renew())
	if len(renewed) != 2 || renewed[1] != nodeCertName(two) {
		t.Fatal(renewed)
	}
	mustOK(t, change("drop-node", two))
	body, err := os.ReadFile(g.conf)
	mustOK(t, err)
	if string(body) != conf {
		t.Fatal("base changed")
	}
}

func TestCustomNodeProbe(t *testing.T) {
	s := testPanel(t)
	mustOK(t, s.loadAccess())
	c := routeConfig{Mode: "custom", Panel: "de.panel.aerivo.top:9443"}
	s.access.active.Store(&c)
	s.access.helper = func(gatewayRequest) (string, error) { t.Fatal("custom mode modified nginx"); return "", nil }
	verified := false
	s.access.probe = func(tr *trial) (time.Time, error) {
		verified = tr.NodeHost == "de.moyun.aerivo.top" && tr.Panel == ""
		return time.Now(), nil
	}
	if c.allowsNode("de.panel.aerivo.top") {
		t.Fatal("panel collision")
	}
	_, err := s.changeDomain("", "de.moyun.aerivo.top", nil)
	mustOK(t, err)
	if !verified {
		t.Fatal("node HTTPS not verified")
	}
}
