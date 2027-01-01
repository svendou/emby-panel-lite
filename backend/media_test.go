package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mediaPanel(t *testing.T, h http.HandlerFunc, external http.HandlerFunc) *Server {
	t.Helper()
	s := testPanel(t)
	ts := httptest.NewTLSServer(h)
	t.Cleanup(ts.Close)
	old := http.DefaultTransport
	http.DefaultTransport = ts.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = old })
	_, err := s.db.Exec("INSERT INTO nodes(name,target_url) VALUES('first',?),('second',?)", ts.URL, ts.URL)
	mustOK(t, err)
	mustOK(t, migrate(s.db))
	_, err = s.db.Exec("UPDATE node_entries SET full_proxy=1,short_id='nabcdef'||node_id,node_domain='nabcdef'||node_id||'.example.test'")
	mustOK(t, err)
	c := exampleRoutes()
	s.access.active.Store(&c)
	s.media.external = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		for _, k := range []string{"Cookie", "X-Emby-Token", "X-Forwarded-For", "X-Real-IP", "Authorization", "Referer", "X-Relay-Node"} {
			if r.Header.Get(k) != "" {
				t.Errorf("leaked %s", k)
			}
		}
		if r.Host != r.URL.Host {
			t.Error("wrong Host")
		}
		w := httptest.NewRecorder()
		w.Header().Set("Set-Cookie", "foreign=1")
		external(w, r)
		return w.Result(), nil
	})
	return s
}

// Simulate the loopback gateway on the verified independent domain.
func (s *Server) fixtureMedia(w http.ResponseWriter, r *http.Request) {
	host := r.URL.Hostname()
	if host == "" {
		host = "nabcdef1.example.test"
	}
	if host != "nabcdef1.example.test" && host != "nabcdef2.example.test" {
		http.NotFound(w, r)
		return
	}
	id := int64(1)
	if host == "nabcdef2.example.test" {
		id = 2
	}
	r = r.WithContext(context.WithValue(r.Context(), verifiedHostKey{}, host))
	s.proxyEntry(w, r, id, strings.TrimPrefix(r.URL.Path, "/"), 0)
}

func getMedia(t *testing.T, s *Server, link, span string, status int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", link, nil)
	r.Host = "wrong.example"
	r.Header.Set("Cookie", "a=b")
	r.Header.Set("Authorization", "test")
	r.Header.Set("X-Emby-Token", "test")
	r.Header.Set("Referer", "https://private.invalid")
	if span != "" {
		r.Header.Set("Range", span)
		r.Header.Set("If-Range", "tag")
	}
	w := httptest.NewRecorder()
	s.fixtureMedia(w, r)
	if w.Code != status || status != 302 && (w.Header().Get("Location") != "" || w.Header().Get("Set-Cookie") != "") {
		t.Fatalf("unexpected response %d %v %s", w.Code, w.Header(), w.Body)
	}
	return w
}

func TestMediaRedirectSeekAndTraffic(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "test" {
			t.Error("origin token lost")
		}
		http.Redirect(w, r, "https://a.example/go", 302)
	}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.String() {
		case "https://a.example/go":
			http.Redirect(w, r, "/next", 307)
		case "https://a.example/next":
			http.Redirect(w, r, "https://b.example:8443/a%2Fb.mp4?s=1%2B2&x=2&x=1", 308)
		case "https://b.example:8443/a%2Fb.mp4?s=1%2B2&x=2&x=1":
			if r.Header.Get("Range") != "bytes=2-5" || r.Header.Get("If-Range") != "tag" {
				t.Fatal("range lost")
			}
			w.Header().Set("Content-Range", "bytes 2-5/9")
			w.WriteHeader(206)
			fmt.Fprint(w, "2345")
		default:
			t.Fatal(r.URL)
		}
	})
	for range 4 {
		entry := "https://nabcdef1.example.test"
		w := getMedia(t, s, entry+"/emby/Videos/1/stream.mkv", "bytes=2-5", 206)
		if w.Body.String() != "2345" || w.Header().Get("Content-Range") != "bytes 2-5/9" {
			t.Fatal(w.Body)
		}
	}
	node, err := scanNode(s.db.QueryRow(nodeQuery + " WHERE id=1"))
	mustOK(t, err)
	if node.MediaBytes != 16 || node.Traffic != bytesToGB(16) {
		t.Fatal(node)
	}
	_, err = s.db.Exec("UPDATE node_entries SET full_proxy=0 WHERE node_id=2")
	mustOK(t, err)
	if w := getMedia(t, s, "https://nabcdef2.example.test/Audio/2/stream", "", 302); w.Header().Get("Location") != "https://a.example/go" {
		t.Fatal("compatibility")
	}
}

func TestMediaPlaylistAndPlaybackInfo(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error(r.Method)
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("ETag", "old")
		gz := gzip.NewWriter(w)
		fmt.Fprint(gz, `{"MediaSources":[{"Path":"/mnt/library.mkv","DirectStreamUrl":"https://one.example/start?token=secret","MediaStreams":[{"DeliveryUrl":"https://s.example/sub.srt"}],"RunTimeTicks":99999999999999999}]}`)
		gz.Close()
	}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.String() {
		case "https://one.example/start?token=secret":
			http.Redirect(w, r, "https://two.example/live/master.m3u8", 302)
		case "https://two.example/live/master.m3u8":
			w.Header().Set("Content-Type", "application/x-mpegURL")
			fmt.Fprint(w, "#EXTM3U\r\n#EXT-X-STREAM-INF:BANDWIDTH=1\r\nlow/list?auth=a%2Bb\r\n")
		case "https://two.example/live/low/list?auth=a%2Bb":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"/keys/one?x=1,2\"\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXT-X-PART:DURATION=0.25,URI=\"part.m4s\"\n#EXTINF:1,\n../segment.ts?sig=a%2Fb\n//three.example/clip.ts\n")
		case "https://two.example/keys/one?x=1,2", "https://two.example/live/low/init.mp4", "https://two.example/live/low/part.m4s", "https://two.example/live/segment.ts?sig=a%2Fb", "https://three.example/clip.ts", "https://s.example/sub.srt":
			fmt.Fprint(w, "done")
		default:
			t.Fatal(r.URL)
		}
	})
	body := request(t, s.fixtureMedia, "POST", "https://nabcdef1.example.test/emby/Items/1/PlaybackInfo", "{}", 200)
	if strings.Contains(body, "secret") || !strings.Contains(body, "99999999999999999") || !strings.Contains(body, "/mnt/library.mkv") {
		t.Fatal(body)
	}
	var obj struct {
		MediaSources []struct {
			DirectStreamUrl string
			MediaStreams    []struct{ DeliveryUrl string }
		}
	}
	mustOK(t, json.Unmarshal([]byte(body), &obj))
	first := obj.MediaSources[0]
	if !strings.HasPrefix(first.DirectStreamUrl, "https://nabcdef1.example.test/_media/") {
		t.Fatal(body)
	}
	getMedia(t, s, first.MediaStreams[0].DeliveryUrl, "", 200)
	master := getMedia(t, s, first.DirectStreamUrl, "", 200).Body.String()
	link := strings.TrimSpace(strings.Split(master, "\n")[2])
	low := getMedia(t, s, link, "", 200).Body.String()
	urls := regexp.MustCompile(`https://nabcdef1.example.test/_media/[^"\s]+`).FindAllString(low, -1)
	if len(urls) != 5 || strings.Contains(low, "two.example") || strings.Contains(low, "sig=") {
		t.Fatal(low)
	}
	for _, u := range urls {
		if getMedia(t, s, u+"?url=https://other.invalid", "", 200).Body.String() != "done" {
			t.Fatal(u)
		}
	}
	getMedia(t, s, strings.Replace(link, "nabcdef1", "nabcdef2", 1), "", 403)
	getMedia(t, s, link+".fake", "", 403)
	getMedia(t, s, "https://nabcdef1.example.test/_media/notaticket?url=https://example.com", "", 403)
	_, err := s.db.Exec("UPDATE node_entries SET full_proxy=0 WHERE node_id=1")
	mustOK(t, err)
	getMedia(t, s, link, "", 403)
}

func TestMediaGuards(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://a.example/"+r.URL.Query().Get("to"), 302)
	}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/loop":
			http.Redirect(w, r, "/loop", 302)
		case "/block":
			http.Redirect(w, r, "http://169.254.169.254/", 302)
		case "/long":
			http.Redirect(w, r, "/long?x="+r.URL.Query().Get("x")+"1", 302)
		case "/denied":
			http.Error(w, "denied", 403)
		default:
			t.Fatal(r.URL)
		}
	})
	for _, target := range []string{"loop", "block", "long"} {
		getMedia(t, s, "https://nabcdef1.example.test/Videos/id/stream?to="+target, "", 502)
	}
	getMedia(t, s, "https://nabcdef1.example.test/Videos/id/stream?to=denied", "", 403)
	for _, addr := range []string{"169.254.169.254", "127.0.0.1", "10.2.2.3", "100.64.0.1", "::1", "::ffff:192.168.0.1", "fd00::1", "fe80::1", "64:ff9b::7f00:1", "2002:7f00:1::"} {
		if publicMediaIP(netip.MustParseAddr(addr)) {
			t.Fatal(addr)
		}
	}
	if _, err := dialMedia(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		t.Fatal("local dial accepted")
	}
	origin, _ := url.Parse("https://origin.example")
	p := &playback{origin: origin, relay: &s.media}
	for _, bad := range []string{"file:///etc/passwd", "http://localhost/", "https://user:pwd@host", "http://192.168.1.1", "https://public.example:22", "http://[::1]/", "http://[::ffff:127.0.0.1]/"} {
		if _, err := p.link(origin, bad, true); err == nil {
			t.Fatal(bad)
		}
	}
	p.relay.init()
	raw := binary.BigEndian.AppendUint64(nil, uint64(time.Now().Add(-time.Hour).Unix()))
	p.ticket = base64.RawURLEncoding.EncodeToString(p.relay.seal.Seal(nil, nil, append(raw, origin.String()...), nil))
	if p.open(httptest.NewRequest("GET", "/", nil)) {
		t.Fatal("expired")
	}
	p.success = true
	manifest, _ := url.Parse("https://origin.example/a.m3u8")
	bad := &http.Response{StatusCode: 200, Request: &http.Request{URL: manifest}, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(make([]byte, maxPlaylist+1)))}
	if p.modify(bad) == nil {
		t.Fatal("oversized playlist")
	}
}

func TestMediaMigration(t *testing.T) {
	s := testPanel(t)
	_, err := s.db.Exec("INSERT INTO nodes(name,target_url,enabled) VALUES('old','https://old.test',0)")
	mustOK(t, err)
	mustOK(t, migrate(s.db))
	old, err := scanNode(s.db.QueryRow(nodeQuery + " WHERE id=1"))
	mustOK(t, err)
	if old.FullProxy {
		t.Fatal("unexpected opt-in")
	}
	body := fmt.Sprintf(`{"ingress":"port","publicPort":%s,"name":"node","targetUrl":"https://old.test","enabled":false}`, freePort(t))
	request(t, s.nodes, "POST", "/api/nodes", body, 200)
	body = fmt.Sprintf(`{"ingress":"port","publicPort":%s,"name":"node","targetUrl":"https://old.test","enabled":false}`, freePort(t))
	request(t, s.nodeAction, "PUT", "/api/nodes/1", strings.TrimSuffix(body, "}")+`,"fullProxy":true}`, 200)
	request(t, s.nodeAction, "PUT", "/api/nodes/1", body, 200)
	mustOK(t, migrate(s.db))
	for _, id := range []int{1, 2} {
		n, err := scanNode(s.db.QueryRow(nodeQuery+" WHERE id=?", id))
		mustOK(t, err)
		if !n.FullProxy || id == 1 && n.ShortID != old.ShortID {
			t.Fatal(n)
		}
	}
}

func TestMediaStreamingWithoutWholeFileBuffer(t *testing.T) {
	release := make(chan struct{})
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/emby/Items/9/PlaybackInfo":
			fmt.Fprint(w, `{"DirectStreamUrl":"Videos/9/stream.mp4?static=true"}`)
		case "/Videos/9/stream.mp4":
			if r.URL.Query().Get("api_key") != "example" || r.URL.Query().Get("static") != "true" {
				t.Error("missing query")
			}
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprint(w, "first")
			w.(http.Flusher).Flush()
			select {
			case <-release:
				fmt.Fprint(w, "last")
			case <-r.Context().Done():
			}
		default:
			t.Error(r.URL.Path)
		}
	}, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected external request") })
	panel := httptest.NewServer(http.HandlerFunc(s.fixtureMedia))
	defer panel.Close()
	out := request(t, s.fixtureMedia, "GET", "https://nabcdef1.example.test/emby/Items/9/PlaybackInfo", "", 200)
	var info struct{ DirectStreamURL string }
	mustOK(t, json.Unmarshal([]byte(out), &info))
	link, err := url.Parse(info.DirectStreamURL)
	mustOK(t, err)
	client := panel.Client()
	client.Timeout = 4 * time.Second
	res, err := client.Get(panel.URL + link.Path + "?api_key=example")
	mustOK(t, err)
	defer res.Body.Close()
	b := make([]byte, 5)
	_, err = io.ReadFull(res.Body, b)
	mustOK(t, err)
	if string(b) != "first" {
		t.Fatalf("initial chunk %q", b)
	}
	close(release)
	last, err := io.ReadAll(res.Body)
	mustOK(t, err)
	if string(last) != "last" {
		t.Fatal("truncated stream")
	}
}
