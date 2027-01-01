package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReplayAndFailedRelay(t *testing.T) {
	for _, kind := range []string{"start", "progress"} {
		t.Run(kind, func(t *testing.T) {
			_, rt := routingTest(t)
			at := time.Date(2026, 12, 28, 8, 15, 0, 0, viewZone)
			m := mediaContext{identity{Node: 1, Device: "client", Item: "episode", Session: "one"}, "low"}
			rt.pick(m, "cdn", at)
			rt.report(m.identity, observation{kind: kind, failed: true}, at)
			rt.report(m.identity, observation{kind: "stop"}, at)
			m.Session = "two"
			rt.report(m.identity, observation{kind: "start"}, at.Add(time.Second))
			a, relay := rt.pick(m, "cdn", at.Add(2*time.Second))
			if !relay || a.Reason != "replay" || len(rt.active) != 1 {
				t.Fatal("lost retry", a)
			}
			rt.report(m.identity, observation{kind: "stop", failed: true}, at.Add(3*time.Second))
			m.Session = "three"
			a, relay = rt.pick(m, "cdn", at.Add(4*time.Second))
			if relay || a.Recommendation != "both_failed" {
				t.Fatal(a)
			}
		})
	}
}
func TestRangeRenewalAndSparseSamples(t *testing.T) {
	_, rt := routingTest(t)
	m := mediaContext{identity{Node: 1, Device: "device", Item: "item"}, "high"}
	at := time.Now()
	a, _ := rt.pick(m, "cdn", at)
	for _, n := range []int{15, 20, 33} {
		if b, _ := rt.pick(m, "cdn", at.Add(time.Duration(n)*time.Second)); a != b {
			t.Fatal("split Range")
		}
	}
	for i := 0; i <= 2; i++ {
		kind := "progress"
		if i == 0 {
			kind = "start"
		}
		rt.report(m.identity, observation{kind: kind, rate: 1, valid: true, position: float64(i)}, at.Add(time.Duration(34+i*10)*time.Second))
	}
	rt.finish(a, at.Add(time.Minute))
	if rt.load(a.key).Total != 0 {
		t.Fatal("learned from short view")
	}
}
func fillBusyHistory(t *testing.T, s *Server, node int64) {
	t.Helper()
	_, err := s.db.Exec(`WITH RECURSIVE c(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM c WHERE x<42)
 INSERT INTO playback_attempts(node,device,at,summary) SELECT ?,'busy',unixepoch(),? FROM c`, node, fmt.Sprintf(`{"Node":%d}`, node))
	mustOK(t, err)
}

func TestRoutingIsolation(t *testing.T) {
	s, rt := routingTest(t)
	body := fmt.Sprintf(`{"name":"quiet","targetUrl":"https://example.org","ingress":"port","publicPort":%s,"strategy":"smart","thresholds":{"Low":75,"Medium":85,"High":92}}`, freePort(t))
	request(t, s.nodes, "POST", "/api/nodes", body, 400)
	request(t, s.nodes, "POST", "/api/nodes", strings.Replace(body, `"smart"`, `"schedule"`, 1), 200)
	node, err := scanNode(s.db.QueryRow(nodeQuery + " WHERE id=2"))
	mustOK(t, err)
	assertNodeControls(t, s)
	if node.Strategy != scheduled {
		t.Fatal(node)
	}
	_, err = s.db.Exec(`UPDATE nodes SET enabled=1 WHERE id=2; UPDATE node_entries SET policy='smart' WHERE node_id=2; INSERT INTO playback_attempts(node,device,at,summary) VALUES(2,'quiet',unixepoch(),'{"Node":2}');`)
	mustOK(t, err)
	fillBusyHistory(t, s, 1)
	query := func() string { return request(t, rt.api, "GET", "/api/routing?node=2", "", 200) }
	if !strings.Contains(query(), `"Node":2`) {
		t.Fatal("quiet missing")
	}
	mustOK(t, rt.reset(2, ""))
	if strings.Contains(query(), `"Node":2`) || !strings.Contains(request(t, rt.api, "GET", "/api/routing", "", 200), `"Node":1`) {
		t.Fatal("reset across nodes")
	}
	var st policyState
	_, err = s.db.Exec("INSERT INTO route_days VALUES('k/0',2,1,'busy',3,1),('k/0',3,1,'busy',3,1)")
	mustOK(t, err)
	mustOK(t, st.learnPeriod(s.db, &attempt{key: "k"}, 31))
	if !st.Risk {
		t.Fatal(st)
	}
	mustOK(t, st.learnPeriod(s.db, &attempt{key: "k"}, 32))
	if st.Risk || st.Total != 3 {
		t.Fatal("expired risk", st)
	}
}
func TestSmartNodeScope(t *testing.T) {
	s, rt := routingTest(t)
	run := func(sql string) { t.Helper(); _, err := s.db.Exec(sql); mustOK(t, err) }
	run(`INSERT INTO nodes(name,target_url,enabled) VALUES ('direct','https://direct.test',1),('relay','https://relay.test',1),('paused','https://paused.test',0);
 INSERT INTO node_entries(node_id,short_id,policy,full_proxy) VALUES(2,'direct01','',0),(3,'relay001','',1),(4,'paused01','smart',0);
 INSERT INTO playback_attempts(node,device,at,summary) VALUES(1,'one',unixepoch(),'{"Node":1}');`)
	fillBusyHistory(t, s, 2)
	for id := int64(1); id <= 4; id++ {
		rt.pick(mediaContext{identity{Node: id, Device: "test", Item: "item"}, "low"}, "cdn", time.Now())
	}
	type counts struct{ nodes, active, recent int }
	check := func(query string, want counts) {
		t.Helper()
		body := request(t, rt.api, "GET", "/api/routing"+query, "", 200)
		var data struct {
			SmartNodes    []routingNode
			Items, Recent []summary
		}
		mustOK(t, json.Unmarshal([]byte(body), &data))
		if len(data.SmartNodes) != want.nodes || len(data.Items) != want.active || len(data.Recent) != want.recent || want.nodes == 1 && data.SmartNodes[0].ID != 1 {
			t.Fatal(body)
		}
		for _, v := range append(data.Items, data.Recent...) {
			if v.Node != 1 {
				t.Fatal(body)
			}
		}
	}
	post := func(body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/routing", strings.NewReader(body))
		r.Header.Set("X-Panel-Action", "reset-learning")
		w := httptest.NewRecorder()
		rt.api(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	check("", counts{nodes: 1, active: 1, recent: 1})
	check("?node=2", counts{nodes: 1})
	for _, id := range []string{"-1", "abc", "1&node=2"} {
		request(t, rt.api, "GET", "/api/routing?node="+id, "", 400)
	}
	post(`{"node":1,"deivce":"one"}`, 400)
	post(`{"node":2,"device":""}`, 409)
	run("UPDATE node_entries SET policy='' WHERE node_id=1")
	check("", counts{})
	post(`{"node":1,"device":""}`, 409)
	rt.active[0].q.failed = true
	rt.finish(rt.active[0], time.Now())
	run("UPDATE node_entries SET policy='smart' WHERE node_id=1")
	check("", counts{nodes: 1, recent: 1})
	run(`INSERT INTO playback_attempts(node,device,at,summary) VALUES(1,'other',unixepoch(),'{"Node":1,"Device":"other"}')`)
	post(`{"node":1,"device":"one"}`, 200)
	check("", counts{nodes: 1, recent: 1})
	if !strings.Contains(request(t, rt.api, "GET", "/api/routing", "", 200), `"Device":"other"`) {
		t.Fatal("wrong device cleared")
	}
	post(`{"node":1}`, 200)
	check("", counts{nodes: 1})
	rt.pick(mediaContext{identity{Node: 1, Device: "test", Item: "item"}, "low"}, "cdn", time.Now())
	request(t, s.nodeAction, "POST", "/api/nodes/1/toggle", "", 200)
	check("", counts{})
	for _, a := range rt.active {
		if a.Node == 1 {
			t.Fatal("paused node still active")
		}
	}
}

func TestDelayedScheduleCallbacksAfterPause(t *testing.T) {
	cases := []struct {
		path, method, body string
		status             int
		response           string
	}{
		{"Videos/8/stream", "GET", "", 302, ""},
		{"Sessions/Playing", "POST", `{"DeviceId":"device","PlaySessionId":"a","ItemId":"8"}`, 204, ""},
		{"Items/8/PlaybackInfo", "POST", "{}", 200, `{"PlaySessionId":"a","MediaSources":[{"Id":"cut","Bitrate":80000000}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			var s *Server
			s = mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
				// Hold the upstream response until the original schedule configuration is gone.
				req := httptest.NewRequest("POST", "/api/nodes/1/toggle", nil)
				result := httptest.NewRecorder()
				s.nodeAction(result, req)
				if result.Code != 200 {
					t.Error(result.Body.String())
				}
				if _, err := s.db.Exec("UPDATE nodes SET enabled=1 WHERE id=1"); err != nil {
					t.Error(err)
				}
				if tc.status == 302 {
					w.Header().Set("Location", "https://cdn.example.org/video")
				}
				w.WriteHeader(tc.status)
				if tc.response != "" {
					fmt.Fprint(w, tc.response)
				}
			}, nil)
			var err error
			s.smart, err = newRouter(s.db)
			mustOK(t, err)
			_, err = s.db.Exec("UPDATE node_entries SET policy='schedule',full_proxy=0")
			mustOK(t, err)
			link := "https://nabcdef1.example.test/" + tc.path + "?DeviceId=device&PlaySessionId=a&ItemId=8"
			request(t, s.fixtureMedia, tc.method, link, tc.body, tc.status)
			if len(s.smart.active) != 0 || len(s.smart.metadata) != 0 {
				t.Fatal("stale callback recreated learning state")
			}
			if len(s.smart.usage.sessions) != 0 {
				t.Fatal("stale callback recorded usage")
			}
		})
	}
}
func TestRejectedReportIgnored(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }, nil)
	var err error
	s.smart, err = newRouter(s.db)
	mustOK(t, err)
	_, err = s.db.Exec("UPDATE node_entries SET policy='smart'")
	mustOK(t, err)
	request(t, s.fixtureMedia, "POST", "https://nabcdef1.example.test/Sessions/Playing", `{"DeviceId":"D","ItemId":"I","PlaySessionId":"S","Failed":true}`, 401)
	if len(s.smart.active) != 0 {
		t.Fatal("learned from rejected report")
	}
}

func TestIdleWithoutStopDoesNotTriggerReplay(t *testing.T) {
	for _, gap := range []int{19, 31, 119, 179, 181} {
		for _, startFirst := range []bool{true, false} {
			_, rt := routingTest(t)
			m := mediaContext{identity{Node: 1, Device: "device", Item: "same"}, "low"}
			at := time.Now()
			rt.pick(m, "cdn", at)
			rt.report(m.identity, observation{kind: "start", failed: true}, at)
			later := at.Add(time.Duration(gap) * time.Second)
			if startFirst {
				rt.report(m.identity, observation{kind: "start"}, later)
			}
			a, relay := rt.pick(m, "cdn", later)
			if relay || a.QuickReplay || len(rt.active) != 1 {
				t.Fatal(gap, startFirst, a)
			}
		}
	}
}
func TestMissingProgressIsNotDelay(t *testing.T) {
	at := time.Now()
	for _, seek := range []bool{true, false} {
		for _, invalid := range []bool{true, false} {
			var q quality
			q.update(observation{kind: "start", valid: true, rate: 1}, at)
			if seek {
				q.update(observation{kind: "progress", seek: true, valid: true, rate: 1}, at.Add(time.Second))
			}
			delay := 100
			if invalid {
				q.update(observation{kind: "progress"}, at.Add(10*time.Second))
				delay = 40
			}
			for i := 0; i < 4; i++ {
				q.update(observation{kind: "progress", position: float64(i * 10), rate: 1, valid: true}, at.Add(time.Duration(delay+i*10)*time.Second))
			}
			if v := q.assess(rulesFor("low")); v.Status != "healthy" || v.Seek != 0 || v.Startup != 0 {
				t.Fatal(v)
			}
		}
	}
}
func enableSchedule(t *testing.T, s *Server) {
	t.Helper()
	var err error
	s.smart, err = newRouter(s.db)
	mustOK(t, err)
	_, err = s.db.Exec("UPDATE node_entries SET policy='schedule',full_proxy=0")
	mustOK(t, err)
}
func TestSameOriginPlaylistRoutingAndHEAD(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		fmt.Fprintln(w, "#EXTM3U\n#EXTINF:10,\nhttps://cdn.example.org/one.ts")
	}, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(206); fmt.Fprint(w, "segment") })
	enableSchedule(t, s)
	list := request(t, s.fixtureMedia, "GET", "https://nabcdef1.example.test/Videos/7/master.m3u8?DeviceId=device&PlaySessionId=one", "", 200)
	link := strings.Split(list, "\n")[2]
	if link != "https://cdn.example.org/one.ts" {
		t.Fatal("direct playlist was rewritten")
	}
	setRelayAllDay(t, s)
	list = request(t, s.fixtureMedia, "GET", "https://nabcdef1.example.test/Videos/7/master.m3u8?DeviceId=device&PlaySessionId=two", "", 200)
	link = strings.Split(list, "\n")[2]
	if strings.Contains(link, "cdn.example.org") {
		t.Fatal("VPS playlist exposed origin")
	}
	request(t, s.fixtureMedia, "HEAD", link, "", 206)
	getMedia(t, s, link, "bytes=0-1", 206)
	_, err := s.db.Exec("UPDATE node_entries SET schedule='[]'")
	mustOK(t, err)
	if result := getMedia(t, s, link, "", 206); result.Body.String() != "segment" {
		t.Fatal("valid segment lost across boundary")
	}
	getMedia(t, s, link+"invalid", "", 403)
	if len(s.smart.active) != 0 {
		t.Fatal("playlist polluted learning")
	}
}

func TestCrossSlotCooldown(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Date(2026, 12, 28, 9, 57, 0, 0, viewZone)
	pick := func(i int) *attempt {
		m := mediaContext{identity{Node: 1, Device: "device", Item: fmt.Sprint(i)}, "low"}
		a, _ := rt.pick(m, "cdn", at.Add(time.Duration(i)*time.Minute))
		return a
	}
	for _, i := range []int{0, 2, 17, 62} {
		a := pick(i)
		if a.Route != "direct" || i > 2 && !a.probe {
			t.Fatalf("missing probe %d: %+v", i, a)
		}
		a.q.failed = true
		rt.finish(a, a.last)
		if i != 0 {
			b := pick(i + 3)
			if b.Route != "vps" {
				t.Fatal("lost cooldown", i, b)
			}
			rt.finish(b, b.last)
		}
	}
	if a := pick(181); a.Route != "vps" {
		t.Fatal("lost 2 hour backoff", a)
	}
	a := pick(182)
	if !a.probe {
		t.Fatal("missing final probe")
	}
	a.q.failed = true
	failed := a.last.Add(time.Second)
	rt.finish(a, failed)
	if rt.load(a.key).ProbeAfter != failed.Unix()+7200 {
		t.Fatal("shortened repeated backoff")
	}
}
func TestRiskAfterRecovery(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Date(2026, 12, 28, 8, 15, 0, 0, viewZone)
	for i := 0; i < 5; i++ {
		m := mediaContext{identity{Node: 1, Device: "device", Item: fmt.Sprint(i)}, "low"}
		now := at.Add(time.Duration(i) * time.Minute)
		if i == 4 {
			now = now.AddDate(0, 0, 1)
		}
		a, _ := rt.pick(m, "cdn", now)
		a.q = quality{started: now, failed: i == 0 || i == 4, positive: true, advance: 30, expected: 30, seconds: 30, samples: 3, window: [5]interval{{30, 30}}}
		rt.finish(a, now)
		if i == 4 {
			st := rt.load(a.key)
			if !st.Risk || st.ProbeAfter != now.Unix()+900 {
				t.Fatal(st)
			}
		}
	}
}
func TestSourceLockAndLateReport(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Now()
	m := mediaContext{identity{Node: 1, Device: "d", Item: "episode"}, "high"}
	pick := func(source string, sec int) *attempt {
		a, _ := rt.pick(m, source, at.Add(time.Duration(sec)*time.Second))
		return a
	}
	m.Variant = "original"
	first := pick("A", 0)
	first.q.failed = true
	m.Variant = "refreshed"
	pick("B", 1)
	if first != pick("A", 2) || len(rt.active) != 2 {
		t.Fatal("lost first lock")
	}
	rt.report(m.identity, observation{kind: "progress"}, at.Add(22*time.Second))
	if a := pick("A", 23); a == first || a.Route != "direct" || a.QuickReplay {
		t.Fatal(a)
	}
}
func TestSparseHealthyProgress(t *testing.T) {
	var q quality
	at := time.Now()
	q.update(observation{kind: "start", valid: true, rate: 1}, at)
	for _, n := range []int{40, 50, 60} {
		q.update(observation{kind: "progress", valid: true, rate: 1, position: float64(n)}, at.Add(time.Duration(n)*time.Second))
	}
	if got := q.assess(rulesFor("low")); got.Status != "healthy" || got.Startup != 0 {
		t.Fatal(got)
	}
}

func TestProbeRangesBeforeManifestRewrite(t *testing.T) {
	for raw, want := range map[string]bool{
		"bytes=0-0,-0": true, "bytes=-0": false, "bytes=-0,0-1023": false,
		"bytes=0-1": true, "bytes=0-1022": true, "bytes=0-1023": false,
		"bytes=-1023": true, "bytes=-1048576": false, "bytes=0-": false,
		"bytes=0-500, 600-700": true, "bytes=0-500,600-2000": false,
	} {
		if tinyRange(raw) != want {
			t.Errorf("wrong probe decision for %s", raw)
		}
	}
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			t.Error("playlist Range was not normalized")
		}
		http.Redirect(w, r, "https://cdn.example.org/master.m3u8", 302)
	}, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) })
	enableSchedule(t, s)
	setRelayAllDay(t, s)
	link := "https://nabcdef1.example.test/Videos/7/master.m3u8?DeviceId=d&PlaySessionId=id"
	getMedia(t, s, link, "bytes=0-1", 403)
	if len(s.smart.active) != 0 {
		t.Fatal("manifest probe learned")
	}
	getMedia(t, s, link, "bytes=-1048576", 403)
	if len(s.smart.active) != 0 {
		t.Fatal("unexpected learning")
	}
}

func TestSlowStartupDoesNotExtendExplicitReplay(t *testing.T) {
	for _, gap := range []time.Duration{time.Minute, time.Minute + 1, 61 * time.Second, 87 * time.Second, 179 * time.Second} {
		_, rt := routingTest(t)
		start := time.Date(2026, 12, 28, 15, 32, 58, 0, viewZone)
		m := replayMedia()
		a, _ := rt.pick(m, "cdn", start)
		rt.report(m.identity, observation{kind: "start", valid: true, rate: 1}, start)
		stop := start.Add(339 * time.Second)
		for i := 0; i <= 20; i++ {
			rt.report(m.identity, observation{kind: "progress", valid: true, rate: 1, position: float64(16*i + 1)}, start.Add(time.Duration(19+i*16)*time.Second))
		}
		rt.report(m.identity, observation{kind: "stop"}, stop)
		if v := a.current(); v.Status != "observe" || v.Startup < 18 || v.Score >= a.Threshold || v.Recommendation != "direct" {
			t.Fatal(v)
		}
		m.Session = "resume"
		b, relay := rt.pick(m, "cdn", stop.Add(gap))
		want := gap <= time.Minute
		if relay != want || b.QuickReplay != want || (b.Reason == "replay") != want || b.previous.paired != want || !want && (b.Adjustment != nil || b.PreviousScore != nil) {
			t.Fatal(gap, b.summary)
		}
	}
}
