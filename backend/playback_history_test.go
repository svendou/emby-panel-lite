package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestEarlyStallRetry(t *testing.T) {
	for _, tc := range []struct {
		name              string
		elapsed, position float64
		score             int
		issue             bool
	}{
		{"slow-load", 56.6177, 1, 11, true}, {"reopen", 15.4273, 2, 16, true}, {"frozen", 16, 0, 4, true},
		{"brief", 14, 1, 20, false}, {"normal", 15, 15, 100, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, rt := routingTest(t)
			t0 := time.Now()
			m := mediaContext{identity{Node: 1, Device: "d", Item: "movie", Session: "one"}, "low"}
			rt.report(m.identity, observation{kind: "start", valid: true, rate: 1}, t0)
			if !strings.Contains(request(t, rt.api, "GET", "/api/routing", "", 200), `"Status":"pending"`) {
				t.Fatal("missing pending session")
			}
			a, _ := rt.pick(m, "cdn", t0.Add(time.Second))
			at := t0.Add(time.Duration(tc.elapsed * 1e9))
			rt.report(m.identity, observation{kind: "progress", valid: true, position: tc.position, rate: 1}, at)
			v := a.current()
			if !v.Provisional || v.Score != tc.score || v.Confidence != "low" || a.hasDirectIssue(v) != tc.issue {
				t.Fatal(v)
			}
			if a2, vps := rt.pick(m, "cdn", at); a2 != a || vps {
				t.Fatal("changed an existing stream")
			}
			rt.report(m.identity, observation{kind: "progress", paused: true, valid: true}, at.Add(time.Second))
			rt.report(m.identity, observation{kind: "stop"}, at.Add(2*time.Second))
			var raw string
			mustOK(t, s.db.QueryRow("SELECT summary FROM playback_attempts").Scan(&raw))
			var saved summary
			mustOK(t, json.Unmarshal([]byte(raw), &saved))
			if saved.Score != tc.score || saved.Status == "short_play_ignored" {
				t.Fatal(raw)
			}
			if st := rt.load(a.key); st.Total != 0 || st.Failures != 0 || st.Risk || len(st.Preferences) > 0 {
				t.Fatal("polluted history", st)
			}
			m.Session = "two"
			second, vps := rt.pick(m, "cdn", at.Add(5*time.Second))
			if !vps || !second.QuickReplay || second.Reason != "replay" {
				t.Fatal(second)
			}
			rt.report(m.identity, observation{kind: "stop"}, at.Add(6*time.Second))
			m.Session = "three"
			if _, vps = rt.pick(m, "cdn", at.Add(7*time.Second)); vps {
				t.Fatal("retry consumed twice")
			}
		})
	}
}

func TestEarlyStallIsolation(t *testing.T) {
	for _, change := range []string{"band", "item", "device", "source", "expired", "missing-stop", "recovered", "pause", "seek", "rate", "missing", "gap"} {
		t.Run(change, func(t *testing.T) {
			_, rt := routingTest(t)
			now := time.Now()
			m := mediaContext{identity{Node: 1, Device: "d", Item: "movie", Session: "a"}, "high"}
			rt.pick(m, "cdn", now)
			rt.report(m.identity, observation{kind: "start", valid: true, rate: 1}, now)
			event := observation{kind: "progress", valid: true, rate: 1, position: 1}
			at := now.Add(16 * time.Second)
			switch change {
			case "pause":
				event.paused = true
			case "seek":
				event.seek = true
			case "rate":
				event.rate = 2
			case "missing":
				event.valid = false
			case "gap":
				at = now.Add(100 * time.Second)
			}
			rt.report(m.identity, event, at)
			if change == "recovered" {
				at = at.Add(10 * time.Second)
				event.position = 11
				rt.report(m.identity, event, at)
			}
			if change != "missing-stop" {
				rt.report(m.identity, observation{kind: "stop"}, at)
			}
			m.Session = "b"
			source := "cdn"
			switch change {
			case "band":
				m.Band = "low"
			case "item":
				m.Item = "other"
			case "device":
				m.Device = "other"
			case "source":
				source = "other"
			case "expired":
				at = at.Add(learningDelay)
			}
			// A weak score cannot extend the explicit replay window.
			_, relay := rt.pick(m, source, at.Add(replayWindow+time.Second))
			if relay {
				t.Fatal(change, relay)
			}
		})
	}
}

func TestPlaybackHistoryPages(t *testing.T) {
	s, rt := routingTest(t)
	insert := func(n int, offset int) {
		t.Helper()
		for i := range n {
			_, err := s.db.Exec(`INSERT INTO playback_attempts(node,device,at,summary) VALUES(1,'d',unixepoch()+?,?)`, offset, fmt.Sprintf(`{"Node":1,"At":%d,"Score":-1,"Status":"short_play_ignored","Samples":1,"Startup":56.6,"Ratio":0.02}`, i+1))
			mustOK(t, err)
			_, err = s.db.Exec(`INSERT INTO playback_usage(node,at,last,mode,route,client,state) VALUES(1,unixepoch()+?,unixepoch(),'direct','direct','Emby','stopped')`, offset)
			mustOK(t, err)
		}
	}
	insert(1, -86401)
	insert(41, 0)
	for _, path := range []string{"/api/routing", "/api/usage"} {
		handler := rt.api
		if path == "/api/usage" {
			handler = rt.usageAPI
		}
		request(t, handler, "GET", path+"?before=-1", "", 400)
		before := int64(0)
		for page, want := range []int{20, 20, 1} {
			body := request(t, handler, "GET", fmt.Sprintf("%s?node=1&before=%d", path, before), "", 200)
			var data struct {
				NextBefore int64
				Items      []usageRow
				Recent     []summary
			}
			mustOK(t, json.Unmarshal([]byte(body), &data))
			if len(data.Items)+len(data.Recent) != want || (page == 2) != (data.NextBefore == 0) {
				t.Fatal(page, body)
			}
			for i, v := range data.Recent {
				if v.At != int64(41-20*page-i) || !v.Provisional || v.Score != 15 {
					t.Fatal(v)
				}
			}
			for i, v := range data.Items {
				if v.ID != int64(42-20*page-i) {
					t.Fatal(v)
				}
			}
			if page == 0 {
				if path == "/api/routing" {
					_, err := s.db.Exec(`INSERT INTO playback_attempts(node,device,at,summary) VALUES(1,'d',unixepoch(),'{"Node":1}')`)
					mustOK(t, err)
				} else {
					_, err := s.db.Exec(`INSERT INTO playback_usage(node,at,last,mode,route,client,state) VALUES(1,unixepoch(),unixepoch(),'smart','direct','','playing')`)
					mustOK(t, err)
				}
			}
			before = data.NextBefore
		}
	}
	mustOK(t, rt.clean(context.Background()))
	for _, table := range []string{"playback_attempts", "playback_usage"} {
		var count int
		mustOK(t, s.db.QueryRow("SELECT count(*) FROM "+table).Scan(&count))
		if count != 42 {
			t.Fatal(table, count)
		}
	}
	if n := nextClean(time.Date(2026, 12, 31, 23, 59, 55, 0, viewZone)); n.Hour() != 0 || n.Day() != 1 {
		t.Fatal(n)
	}
}

func TestUsageModes(t *testing.T) {
	for _, mode := range []strategy{scheduled, forceRelay, forceDirect} {
		t.Run(string(mode), func(t *testing.T) {
			s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "Sessions") {
					w.WriteHeader(204)
					return
				}
				http.Redirect(w, r, "https://cdn.example.org/v?token=secret", 302)
			}, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(206); fmt.Fprint(w, "media") })
			enableSchedule(t, s)
			policy := ""
			if mode == scheduled {
				policy = string(scheduled)
			}
			_, err := s.db.Exec("UPDATE node_entries SET policy=?,full_proxy=?", policy, mode == forceRelay)
			mustOK(t, err)
			base := "https://nabcdef1.example.test/"
			status := 302
			if mode == forceRelay {
				status = 206
			}
			for range 4 {
				res := getMedia(t, s, base+"Videos/8/stream?DeviceId=private&PlaySessionId=secret", "bytes=0-4095", status)
				if status == 302 && !strings.Contains(res.Header().Get("Cache-Control"), "no-store") {
					t.Fatal("cacheable playback redirect")
				}
			}
			for _, suffix := range []string{"", "/Progress", "/Stopped"} {
				request(t, s.fixtureMedia, "POST", base+"Sessions/Playing"+suffix, `{"DeviceId":"private","PlaySessionId":"secret","ItemId":"8"}`, 204)
			}
			body := request(t, s.smart.usageAPI, "GET", "/api/usage", "", 200)
			var data struct{ Items []usageRow }
			mustOK(t, json.Unmarshal([]byte(body), &data))
			if len(data.Items) != 1 || data.Items[0].Mode != mode || data.Items[0].State != "stopped" || (data.Items[0].Route == "vps") != (mode == forceRelay) || strings.Contains(body, "private") || strings.Contains(body, "secret") {
				t.Fatal(body)
			}
			if len(s.smart.active) != 0 {
				t.Fatal("non-smart learning")
			}
		})
	}
}

func TestProvisionalRetryNeverTrainsThreshold(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Now()
	m := mediaContext{identity{Node: 1, Device: "d", Session: "first", Item: "item"}, "high"}
	a, _ := rt.pick(m, "cdn", at)
	rt.report(m.identity, observation{kind: "start", rate: 1, valid: true}, at)
	rt.report(m.identity, observation{kind: "progress", rate: 1, valid: true, position: 45}, at.Add(45*time.Second))
	rt.report(m.identity, observation{kind: "progress", rate: 1, valid: true, position: 48}, at.Add(time.Minute))
	if v := a.current(); !v.Provisional || v.Score != 45 || !a.hasDirectIssue(v) {
		t.Fatal(v)
	}
	rt.report(m.identity, observation{kind: "stop"}, at.Add(61*time.Second))
	m.Session = "retry"
	b := watchFor(rt, m, at.Add(62*time.Second), 180, 1)
	if b.Route != "vps" || b.current().Status != "healthy" || len(rt.load(b.key).Preferences) > 0 {
		t.Fatal(b.current(), rt.load(b.key))
	}
}

func TestProgressWithoutExternalRoute(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Now()
	id := identity{Node: 1, Device: "d", Session: "s", Item: "episode"}
	rt.report(id, observation{kind: "start", rate: 1, valid: true}, at)
	rt.report(id, observation{kind: "progress", rate: 1, valid: true, position: 1}, at.Add(56*time.Second))
	for _, stopped := range []bool{false, true} {
		if stopped {
			rt.report(id, observation{kind: "stop"}, at.Add(time.Minute))
		}
		body := request(t, rt.api, "GET", "/api/routing", "", 200)
		if !strings.Contains(body, `"Score":11`) || !strings.Contains(body, `"Provisional":true`) || !strings.Contains(body, `"Route":""`) || (len(rt.replays) == 1) != stopped {
			t.Fatal(body)
		}
	}
	legacy := estimate{Status: "unknown", Score: -1, Samples: 2}
	legacy.restoreReference()
	if !legacy.Provisional || legacy.Score != 6 {
		t.Fatal(legacy)
	}
}

func TestUsageFailure(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) }, nil)
	enableSchedule(t, s)
	_, err := s.db.Exec(`CREATE TRIGGER reset_node_usage AFTER UPDATE OF target_url ON nodes BEGIN DELETE FROM playback_usage WHERE node=old.id; END;`)
	mustOK(t, err)
	mustOK(t, migrateRouting(s.db))
	getMedia(t, s, "https://nabcdef1.example.test/Videos/8/stream?PlaySessionId=S", "", 403)
	body := request(t, s.smart.usageAPI, "GET", "/api/usage", "", 200)
	if !strings.Contains(body, `"State":"failed"`) {
		t.Fatal(body)
	}
	_, err = s.db.Exec("UPDATE nodes SET target_url='https://example.test' WHERE id=1")
	mustOK(t, err)
	if !strings.Contains(request(t, s.smart.usageAPI, "GET", "/api/usage", "", 200), `"State":"failed"`) {
		t.Fatal("target edit lost history")
	}
}

func TestUsageAfterFailure(t *testing.T) {
	for _, recovered := range []bool{false, true} {
		s := usageSession{row: usageRow{ID: 1, State: usageFailed}}
		if recovered {
			if !s.update(observation{kind: "stream"}, "vps", 5) || s.row.State != usageRequest {
				t.Fatal(s.row)
			}
		}
		if !s.update(observation{kind: "stop"}, "", 7) || (s.row.State == usageFailed) == recovered {
			t.Fatal(s.row)
		}
	}
}

func TestIncompleteSmartHistory(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	for i, kind := range []string{"stream", "progress", "start"} {
		id := identity{Node: 1, Session: fmt.Sprint(i)}
		if kind == "start" {
			rt.pick(mediaContext{identity: id}, "cdn", now)
		}
		rt.report(id, observation{kind: kind, client: "SenPlayer"}, now)
		if kind != "stream" {
			rt.report(id, observation{kind: "stop"}, now.Add(time.Second))
		}
	}
	rt.report(identity{Node: 1}, observation{kind: "start"}, now)
	rt.expire(now.Add(3 * time.Minute))
	raw := request(t, rt.api, "GET", "/api/routing", "", 200)
	var v struct{ Items, Recent []summary }
	mustOK(t, json.Unmarshal([]byte(raw), &v))
	// Pure stream requests stay in usage and do not consume a history slot.
	if len(v.Items) != 0 || len(v.Recent) != 2 {
		t.Fatal(raw)
	}
	for _, row := range v.Recent {
		if row.Client != "SenPlayer" || !row.LogOnly ||
			(row.Route == "" && (row.Status != "insufficient" || row.Score != -1)) ||
			(row.Route != "" && (row.Status != "insufficient" || row.Score != -1)) {
			t.Fatal(row)
		}
	}
	for _, table := range []string{"route_days", "route_state"} {
		var count int
		mustOK(t, s.db.QueryRow("SELECT count(*) FROM "+table).Scan(&count))
		if count != 0 {
			t.Fatal(table, count)
		}
	}
	if len(rt.replays) != 0 {
		t.Fatal("retry armed")
	}
}
