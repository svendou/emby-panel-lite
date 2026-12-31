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

func centerRequest(t *testing.T, handler http.HandlerFunc, method, action string, body any, want int) string {
	t.Helper()
	b, err := json.Marshal(body)
	mustOK(t, err)
	r := httptest.NewRequest(method, "/", strings.NewReader(string(b)))
	r.Header.Set("X-Panel-Action", action)
	w := httptest.NewRecorder()
	handler(w, r)
	if w.Code != want {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}
func TestSimulatorHasNoSideEffects(t *testing.T) {
	s, rt := routingTest(t)
	centerRequest(t, rt.simulateAPI, "POST", "simulate", map[string]any{"node": 1, "threshold": 85, "retry": true}, 400)
	t0 := time.Now().Add(-190 * time.Second)
	m := mediaContext{identity{Node: 1, Device: "phone", Item: "private", network: "home"}, "low"}
	a := watchFor(rt, m, t0, 180, .85)
	state := func() string {
		var raw string
		mustOK(t, s.db.QueryRow("SELECT state FROM route_state WHERE k=?", a.key).Scan(&raw))
		return raw
	}
	original := state()
	if len(rt.replays) != 1 {
		t.Fatal("missing evidence")
	}
	for _, v := range []scenario{
		{Node: 1, Threshold: 85, Hour: 20, Direct: routeStats{Count: 5, Average: 62}, Relay: routeStats{Count: 5, Average: 93}},
		{Node: 1, Hour: 20, Key: a.key, Replay: true},
	} {
		var d routeDecision
		mustOK(t, json.Unmarshal([]byte(centerRequest(t, rt.simulateAPI, "POST", "simulate", v, 200)), &d))
		if d.Route != "vps" || len(d.Steps) == 0 || (v.Replay && d.Reason != "replay") || (!v.Replay && d.Reason != "better") {
			t.Fatal(d)
		}
	}
	var n int
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM playback_attempts").Scan(&n))
	if state() != original || n != 1 || len(rt.active) != 0 || len(rt.replays) != 1 {
		t.Fatal("simulator modified history or live routing")
	}
	b, vps := rt.pick(m, "cdn", time.Now())
	if !vps || b.Reason != "replay" || b.Decision == nil || b.Decision.Route != b.Route || b.Decision.Reason != b.Reason {
		t.Fatal(b.summary)
	}
	f := b.Decision.Facts
	v := scenario{Node: 1, Threshold: f.Threshold, Replay: f.Replay, Direct: f.Direct, Relay: f.Relay, Snapshot: &f}
	var d routeDecision
	mustOK(t, json.Unmarshal([]byte(centerRequest(t, rt.simulateAPI, "POST", "simulate", v, 200)), &d))
	if d.Route != b.Route || d.Reason != b.Reason {
		t.Fatal(d)
	}
}
func TestDevicePoliciesAndProfiles(t *testing.T) {
	s, rt := routingTest(t)
	m := mediaContext{identity{Node: 1, Device: "phone", Item: "secret", network: "home", target: 14}, "low"}
	now := time.Now()
	a := watchFor(rt, m, now.Add(-600*time.Second), 180, 1)
	body := request(t, rt.deviceAPI, "GET", "/api/routing/devices?node=1", "", 200)
	var list struct{ Items []deviceProfile }
	mustOK(t, json.Unmarshal([]byte(body), &list))
	if strings.Contains(body, "secret") || len(list.Items) != 1 || len(list.Items[0].Groups) != 1 {
		t.Fatal(body)
	}
	g := list.Items[0].Groups[0]
	if g.Key != a.key || g.Target != 14 || g.Network != "home" || g.Direct.Count != 1 || g.Threshold != 85 {
		t.Fatal(g)
	}
	save := func(mode string, want int) {
		centerRequest(t, rt.deviceAPI, "PUT", "device-policy", map[string]any{"node": 1, "device": "phone", "alias": "TV", "mode": mode}, want)
	}
	save("vps", 200)
	rt, err := newRouter(s.db)
	mustOK(t, err)
	m.Item = "another"
	m.Session = "one"
	locked, vps := rt.pick(m, "cdn", now)
	if !vps || locked.Reason != "manual" {
		t.Fatal(locked.summary)
	}
	save("direct", 200)
	if again, vps := rt.pick(m, "cdn", now.Add(time.Second)); !vps || again != locked {
		t.Fatal("changed running session")
	}
	m.Session = "two"
	other, vps := rt.pick(m, "cdn", now.Add(2*time.Second))
	if vps || other.Reason != "manual" {
		t.Fatal(other.summary)
	}
	m.Device = "another"
	m.Session = "three"
	third, vps := rt.pick(m, "cdn", now.Add(3*time.Second))
	if vps || third.Reason == "manual" {
		t.Fatal(third.summary)
	}
	save("unknown", 400)
	mustOK(t, rt.reset(1, "phone"))
	if rt.deviceMode(1, "phone") != "" {
		t.Fatal("orphan policy")
	}
	save("vps", 409)
}
func TestSimulationGuards(t *testing.T) {
	s, rt := routingTest(t)
	valid := scenario{Node: 1, Threshold: 85, Hour: 21}
	centerRequest(t, rt.simulateAPI, "POST", "", valid, 400)
	centerRequest(t, rt.simulateAPI, "GET", "simulate", valid, 405)
	centerRequest(t, rt.simulateAPI, "POST", "simulate", scenario{Node: 1, Threshold: 85, Hour: 24}, 400)
	centerRequest(t, rt.simulateAPI, "POST", "simulate", scenario{Node: 1, Threshold: 85, Direct: routeStats{Count: 1, Bad: 2}}, 400)
	centerRequest(t, rt.simulateAPI, "POST", "simulate", scenario{Node: 1, Key: "unknown"}, 409)
	_, err := s.db.Exec("UPDATE node_entries SET policy='direct'")
	mustOK(t, err)
	centerRequest(t, rt.simulateAPI, "POST", "simulate", valid, 409)
}
func TestDecisionPrecedence(t *testing.T) {
	f := decisionFacts{Threshold: 85, Direct: routeStats{Count: 4, Average: 70}, Relay: routeStats{Count: 4, Average: 96}, Verified: 3}
	check := func(reason string) {
		d := chooseRoute(f)
		if d.Reason != reason || d.Steps[len(d.Steps)-1] != reason {
			t.Fatal(d)
		}
	}
	check("no_gain")
	f.Helped = 1
	check("better")
	f.Upload, f.Capacity, f.Target = 80, 100, 10
	check("busy")
	f.Replay = true
	check("replay")
	f.Both = true
	check("both_failed")
	f.Isolated = true
	check("source_issue")
	f.Override = "direct"
	check("manual")
}

func TestDeviceSimulationUsesExactColdMeans(t *testing.T) {
	for _, scores := range [][]int{{61, 61, 61, 85, 85, 85}, {65, 65, 65, 85, 85, 85}, {65, 66, 66, 85, 85, 85}} {
		s, r := routingTest(t)
		now := time.Now()
		a := attempt{summary: summary{Node: 1, Device: "d", Network: "home", Source: "src", Band: "high"}}
		a.key = r.stateKey(&a)
		st := policyState{Group: playbackGroup{Network: "home", Source: "src", Band: "high"}}
		raw, _ := json.Marshal(st)
		_, err := s.db.Exec("INSERT INTO route_state VALUES(?,1,'d',?,?)", a.key, now.Unix(), string(raw))
		mustOK(t, err)
		for i, v := range scores {
			way := "direct"
			if i >= 3 {
				way = "vps"
			}
			row := coldSample{Node: 1, Device: "d", Network: "home", Source: "src", Title: fmt.Sprint(i % 3), Confidence: "high", Score: v, Route: way, Band: "low", Phase: "stopped", Seconds: 600, Status: "observe"}
			if i >= 3 {
				row.Status = "healthy"
			}
			raw, _ := json.Marshal(row)
			_, err = s.db.Exec("INSERT INTO playback_attempts(node,device,at,summary) VALUES(1,'d',?,?)", now.Unix()-400, string(raw))
			mustOK(t, err)
		}
		var d routeDecision
		mustOK(t, json.Unmarshal([]byte(centerRequest(t, r.simulateAPI, "POST", "simulate", scenario{Node: 1, Key: a.key, Hour: slot(now)}, 200)), &d))
		if len(r.active) != 0 || len(r.replays) != 0 {
			t.Fatal("simulation side effects")
		}
		b, _ := r.pick(mediaContext{identity{Node: 1, Device: "d", Item: "i", Session: "a", network: "home"}, "high"}, "src", now)
		if d.Reference == nil || b.Cold == nil || *b.Cold != *d.Reference || b.Route != d.Route || b.Reason != d.Reason || (d.Route == "vps") != (scores[1] <= 65) {
			t.Fatal(scores, d, b.Reason)
		}
		if scores[1] == 66 && d.Reference.DirectMean != 197.0/3 {
			t.Fatal("truncated mean")
		}
	}
}
