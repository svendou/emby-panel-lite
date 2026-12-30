package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func diagAction(t *testing.T, d *playbackDiagnostics, action string) string {
	t.Helper()
	method := "POST"
	if action == "" {
		method = "GET"
	}
	r := httptest.NewRequest(method, "/api/diagnostics", strings.NewReader(fmt.Sprintf(`{"action":%q}`, action)))
	r.Header.Set("X-Panel-Action", "diagnostics")
	w := httptest.NewRecorder()
	d.api(w, r)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Body)
	}
	return w.Body.String()
}

func TestDiagnosticsObserveEmby(t *testing.T) {
	body := `{"PlaySessionId":"secret-session","ItemId":"42","MediaSourceId":"secret-source","PositionTicks":"39000000","EventName":"TimeUpdate","Token":"secret-token","Title":"secret-title"}`
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			got, _ := io.ReadAll(r.Body)
			if string(got) != body {
				t.Error("altered report")
			}
			w.WriteHeader(204)
			return
		}
		if !strings.Contains(r.URL.RawQuery, "secret-token") {
			t.Error("altered query")
		}
		http.Redirect(w, r, "https://media-cdn.example/signed?signature=secret-signature", 302)
	}, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })
	_, err := s.db.Exec("UPDATE node_entries SET full_proxy=0 WHERE node_id=1")
	mustOK(t, err)
	d := &s.diagnostics
	request(t, s.withSessionAuth(http.HandlerFunc(d.api)).ServeHTTP, "GET", "/api/diagnostics", "", 401)
	request(t, d.api, "POST", "/api/diagnostics", `{"action":"start"}`, 403)
	request(t, d.api, "DELETE", "/api/diagnostics", "", 405)
	send := func(method, path, span string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		if method == "POST" {
			r = httptest.NewRequest(method, path, strings.NewReader(body))
		}
		r.Header.Set("Authorization", `MediaBrowser Client="Filmly", DeviceId="secret-phone", Token="secret-token"`)
		r.Header.Set("User-Agent", "secret-agent")
		if span != "" {
			r.Header.Set("Range", span)
		}
		w := httptest.NewRecorder()
		s.fixtureMedia(w, r)
		return w
	}
	path := "https://nabcdef1.example.test/emby/Videos/42/stream?api_key=secret-token"
	send("GET", path, "bytes=99-")
	if len(d.rows) != 0 {
		t.Fatal("diagnostics on by default")
	}
	diagAction(t, d, "start")
	defer diagAction(t, d, "clear")
	for _, span := range []string{"bytes=0-1", "bytes=0-1", "bytes=200-", "bytes=500-", "bytes=500-"} {
		w := send("GET", path, span)
		if w.Code != 302 || !strings.Contains(w.Header().Get("Location"), "secret-signature") {
			t.Fatal("redirect changed")
		}
	}
	send("HEAD", path, "bytes=500-")
	for _, part := range []string{"", "/Progress", "/Stopped"} {
		if w := send("POST", "https://nabcdef1.example.test/Emby/Sessions/Playing"+part, ""); w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	if w := send("GET", strings.Replace(path, "nabcdef1", "nabcdef2", 1), "bytes=0-"); w.Code != 200 {
		t.Fatal("proxy mode changed")
	}
	out := diagAction(t, d, "stop")
	if strings.Contains(out, "secret-") || strings.Contains(out, "media-cdn") || strings.Contains(out, "192.0.2.") || !strings.Contains(out, "网易爆米花") {
		t.Fatal(out)
	}
	var snap struct{ Items []playbackStats }
	mustOK(t, json.Unmarshal([]byte(out), &snap))
	if len(snap.Items) != 2 {
		t.Fatal(out)
	}
	full, ordinary := snap.Items[0], snap.Items[1]
	if !full.Full || full.Requests != 1 || full.Redirects != 0 || ordinary.Full || ordinary.Ranges != 5 || ordinary.Repeats != 1 || ordinary.Redirects != 5 || ordinary.Progress != 1 || ordinary.Starts != 1 || ordinary.Stops != 1 || ordinary.Source == "" {
		t.Fatal(out)
	}
	send("GET", path, "bytes=100-")
	if diagAction(t, d, "") != out {
		t.Fatal("observed after stop")
	}
}

func TestDiagnosticsProgress(t *testing.T) {
	s := observedSession{}
	start := time.Now()
	tick := func(sec int, pos, rate float64, paused, skip bool) {
		s.progress(observation{position: pos, rate: rate, paused: paused, skip: skip, valid: true}, start.Add(time.Duration(sec)*time.Second))
	}
	tick(0, 0, 1, false, false)
	tick(10, 10, 1, false, false)
	tick(20, 10, 1, true, false)
	tick(30, 10, 1, false, false)
	tick(40, 220, 1, false, true)
	tick(50, 220, 1, false, false)
	tick(60, 100, 1, false, false)
	tick(70, 105, 0.5, false, false)
	tick(80, 110, 0.5, false, false)
	tick(90, 160, 0.5, false, false)
	tick(100, 160, 2, false, false)
	tick(110, 180, 2, false, false)
	if s.Samples != 3 || s.Ratio != 1 || s.Stalls != 0 || s.Interval != 10 {
		t.Fatal(s)
	}
	tick(120, 184, 2, false, false)
	if s.Stalls != 0 {
		t.Fatal("one slow interval")
	}
	tick(130, 187, 2, false, false)
	tick(140, 187, 2, false, false)
	if s.Stalls != 1 || s.LastStall.IsZero() {
		t.Fatal(s)
	}
	tick(150, 207, 2, false, false)
	tick(160, 207, 2, false, false)
	tick(170, 209, 2, false, false)
	tick(280, 209, 2, false, false)
	if s.Stalls != 2 || s.Samples != 9 {
		t.Fatal(s)
	}
}

func TestDiagnosticsExpiryAndLateReporting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &playbackDiagnostics{}
		diagAction(t, d, "start")
		e := observation{generation: d.active.Load(), node: 1, kind: "stream", item: 3, session: 2}
		d.record(e, time.Now())
		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()
		if d.active.Load() != 0 || !strings.Contains(diagAction(t, d, ""), `"requests":1`) {
			t.Fatal("auto-stop failed")
		}
		time.Sleep(30 * time.Minute)
		synctest.Wait()
		if !strings.Contains(diagAction(t, d, ""), `"items":[]`) {
			t.Fatal("retention expired")
		}
		diagAction(t, d, "start")
		if d.record(e, time.Now()) != nil {
			t.Fatal("late observation crossed generations")
		}
		diagAction(t, d, "clear")
	})
}

func TestDiagnosticsMatchingAndBounds(t *testing.T) {
	d := &playbackDiagnostics{}
	diagAction(t, d, "start")
	defer diagAction(t, d, "clear")
	now := time.Now()
	e := observation{generation: d.active.Load(), kind: "stream", node: 1, item: 1, device: 1, span: 3, hasRange: true}
	first := d.record(e, now)
	e.device = 2
	if d.record(e, now) == first {
		t.Fatal("different devices merged")
	}
	e.device = 1
	e.session = 1
	if d.record(e, now.Add(11*time.Second)) != first || first.Repeats != 0 {
		t.Fatal("late range or wrong link")
	}
	e.session = 2
	if d.record(e, now) == first {
		t.Fatal("different sessions merged")
	}
	e.session = 0
	e.device = 0
	if d.record(e, now).Linked {
		t.Fatal("guessed device")
	}
	e.kind = "progress"
	e.session = 8
	for i := 0; i < 100; i++ {
		d.record(e, now)
	}
	if len(d.rows[0].Events) != 24 {
		t.Fatal("unbounded event history")
	}
	var wg sync.WaitGroup
	for i := 0; i < 80; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ev := e
			ev.session = uint64(i + 1)
			d.record(ev, time.Now())
			d.api(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/diagnostics", nil))
		}(i)
	}
	wg.Wait()
	if len(d.rows) != maxSessions {
		t.Fatal("unbounded sessions")
	}
	d.forget(1)
	if len(d.rows) != 0 {
		t.Fatal("deleted node retained")
	}
}

func TestDiagnosticsBodies(t *testing.T) {
	d := &playbackDiagnostics{}
	diagAction(t, d, "start")
	defer diagAction(t, d, "clear")
	for _, body := range []string{"", `{"IsPaused":true}`, "bad json", strings.Repeat(" ", maxReportSize+1)} {
		req := httptest.NewRequest("POST", "/Sessions/Playing/Progress?PlaySessionId=q&PositionTicks=123", strings.NewReader(body))
		if body != "" {
			req.ContentLength = -1
		}
		d.observe(1, false, "Sessions/Playing/Progress", &playback{}, req, nil)
		got, err := io.ReadAll(req.Body)
		mustOK(t, err)
		if string(got) != body {
			t.Fatal("body changed")
		}
	}
	if len(d.rows) != 1 || d.rows[0].Progress != 4 {
		t.Fatal("lost report")
	}
}

func TestDiagnosticSocket(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux installer")
	}
	path := filepath.Join(t.TempDir(), "diagnostics.sock")
	ln, err := listenDiagnosticSocket(path)
	mustOK(t, err)
	defer ln.Close()
	st, err := os.Stat(path)
	mustOK(t, err)
	if st.Mode().Perm() != 0600 {
		t.Fatal("socket permissions")
	}
	if _, err = listenDiagnosticSocket(path); err == nil {
		t.Fatal("replaced live socket")
	}
}

func TestSenPlayerClient(t *testing.T) {
	for _, tc := range []struct{ header, value, want string }{
		{"X-Emby-Client", "SenPlayer", "SenPlayer"},
		{"User-Agent", "senplayer/1.0 (iOS) secret-agent", "SenPlayer"},
		{"X-Emby-Authorization", `MediaBrowser Client="SenPlayer", DeviceId="phone", Token="secret"`, "SenPlayer"},
		{"X-MediaBrowser-Authorization", `MediaBrowser Client="SenPlayer iOS", DeviceId="phone"`, "SenPlayer"},
		{"Authorization", `MediaBrowser Client="SenPlayer", DeviceId="phone"`, "SenPlayer"},
		{"Authorization", `MediaBrowser Client="Unlisted", Token="SenPlayer"`, ""},
		{"User-Agent", "AVFoundation/1.0 CFNetwork/1 Darwin/1", ""},
		{"X-Emby-Client", "Infuse", "Infuse"},
	} {
		r := httptest.NewRequest("GET", "/Videos/42/stream?PlaySessionId=one", nil)
		r.Header.Set(tc.header, tc.value)
		client, fields := requestFields(r, &playback{path: "Videos/42/stream"})
		if client != tc.want || fields["itemid"] != "42" || fields["playsessionid"] != "one" {
			t.Errorf("%s: got %q, want %q or session fields lost", tc.header, client, tc.want)
		}
		if strings.Contains(tc.value, "DeviceId=") && fields["deviceid"] != "phone" {
			t.Errorf("%s: device ID lost", tc.header)
		}
	}
}

func TestSmartPlaybackClientHistory(t *testing.T) {
	for _, tc := range []struct{ name, header, query, client string }{
		{"senplayer-header", "SenPlayer/1.0 iOS", "", "SenPlayer"},
		{"senplayer-query", "AVPlayer", "&X-Emby-Client=SenPlayer", "SenPlayer"},
		{"other", "Infuse/1.0", "", "Infuse"},
		{"unknown", "secret-agent", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					w.WriteHeader(204)
					return
				}
				http.Redirect(w, r, "https://cdn.example.org/file", 302)
			}, nil)
			enableSmartRouting(t, s)
			base := "https://nabcdef1.example.test/"
			stream := httptest.NewRequest("GET", base+"Videos/42/stream?PlaySessionId=secret-play&DeviceId=secret-phone"+tc.query, nil)
			stream.Header.Set("User-Agent", tc.header)
			w := httptest.NewRecorder()
			s.fixtureMedia(w, stream)
			if w.Code != 302 {
				t.Fatal(w.Code)
			}
			post := func(suffix string) {
				request(t, s.fixtureMedia, "POST", base+"Sessions/Playing"+suffix, `{"PlaySessionId":"secret-play","DeviceId":"secret-phone","ItemId":"42","PositionTicks":0}`, 204)
			}
			check := func(live bool) {
				t.Helper()
				raw := request(t, s.smart.api, "GET", "/api/routing", "", 200)
				var v struct{ Items, Recent []summary }
				mustOK(t, json.Unmarshal([]byte(raw), &v))
				rows, other := v.Items, v.Recent
				if !live {
					rows, other = other, rows
				}
				if strings.Contains(raw, "secret-") || len(rows) != 1 || len(other) != 0 || rows[0].Client != tc.client || rows[0].Route != "direct" {
					t.Fatal(raw)
				}
			}
			post("")
			check(true)
			post("/Stopped")
			check(false)
			var name string
			mustOK(t, s.db.QueryRow("SELECT client FROM playback_usage").Scan(&name))
			if name != tc.client {
				t.Fatal(name)
			}
		})
	}
}
