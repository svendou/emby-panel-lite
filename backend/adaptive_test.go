package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestThreeDistinctEpisodesAtSixty(t *testing.T) {
	s, rt := routingTest(t)
	start := time.Now().Truncate(time.Second)
	m := mediaContext{identity{Node: 1, Device: "device", network: "net", duration: 480}, "low"}
	var key string
	for i, item := range []string{"a", "a", "b", "c", "d"} {
		m.Item = item
		m.Session = fmt.Sprint(i)
		at := start.Add(time.Duration(i) * 15 * time.Minute)
		a, vps := rt.pick(m, "cdn", at)
		key = a.key
		if vps || (i < 4 && a.Threshold != 85) || (i == 4 && (a.Threshold != 60 || a.CompletedCount != 3 || a.Reason != "completed")) {
			t.Fatal(i, a.summary)
		}
		rt.report(m.identity, observation{kind: "start", valid: true, rate: 1}, at)
		pos := 0.
		for step := 1; step <= 60; step++ {
			pos += 7.5
			if step == 10 || step == 30 {
				pos -= 2.5
			}
			rt.report(m.identity, observation{kind: "progress", rate: 1, valid: true, position: pos}, at.Add(time.Duration(step)*10*time.Second))
		}
		end := at.Add(10 * time.Minute)
		rt.report(m.identity, observation{kind: "stop"}, end)
		v := a.display(end, true)
		if !v.Completed || v.Score != 60 || v.Stalls != 2 || i == 4 && (v.Status != "healthy" || a.wantsRetry(v)) {
			t.Fatal(i, v)
		}
		if i == 3 {
			st := rt.load(key)
			if threshold, _, h := st.personalThreshold(0, end.Add(179*time.Second)); threshold != 85 || h.Finished != 2 {
				t.Fatal(threshold, h.Finished)
			}
			var err error
			rt, err = newRouter(s.db)
			mustOK(t, err)
		}
	}
	st := rt.load(key)
	if v, _, h := st.personalThreshold(0, start.Add(32*24*time.Hour)); v != 85 || h.Finished != 0 {
		t.Fatal(v, h.Finished)
	}
	m.Item = "other"
	m.Session = "other"
	m.network = "another"
	a, _ := rt.pick(m, "cdn", start.Add(2*time.Hour))
	if a.key == key || a.Threshold != 60 || a.CompletedCount != 4 || !a.Tolerance.Inherited || a.DirectStats.Count != 0 {
		t.Fatal(a.summary)
	}
	st.recordQuality(&attempt{summary: summary{Route: "direct"}}, summary{estimate: estimate{Status: "failed"}}, start.Add(2*time.Hour), 0)
	if len(st.Habits) != 4 {
		t.Fatal("one failure erased established viewing habits")
	}
}
func TestFalseCompletions(t *testing.T) {
	a := attempt{id: identity{Item: "a"}, stopped: true, summary: summary{Route: "direct"}}
	now := time.Now()
	for _, v := range []estimate{
		{Duration: 100, Position: 99, Covered: 8}, {Position: 100, Covered: 100},
		{Duration: 100, Position: 79, Covered: 79}, {Duration: 100, Position: 99, Covered: 99, Severe: true},
	} {
		v.Confidence = "high"
		v.Score = 62
		var st policyState
		st.recordQuality(&a, summary{estimate: v}, now, 0)
		if len(st.Habits) > 0 {
			t.Fatal(v)
		}
	}
}
func TestPauseAndReportCadence(t *testing.T) {
	_, rt := routingTest(t)
	t0 := time.Now().Add(-time.Minute)
	m := mediaContext{identity{Node: 1, Device: "d", Item: "a", Session: "s"}, "low"}
	a, _ := rt.pick(m, "cdn", t0)
	rt.report(m.identity, observation{kind: "start", client: "SenPlayer", valid: true, rate: 1}, t0)
	if a.display(t0.Add(19*time.Second), false).Status == loadingStatus {
		t.Fatal("premature stall")
	}
	for i := 1; i <= 3; i++ {
		rt.report(m.identity, observation{kind: "progress", valid: true, rate: 1, position: float64(i * 15)}, t0.Add(time.Duration(i)*15*time.Second))
	}
	if a.q.grace != 35*time.Second || a.display(t0.Add(81*time.Second), false).Phase != "silent" {
		t.Fatal(a.q.grace)
	}
	rt.report(m.identity, observation{kind: "progress", paused: true}, t0.Add(46*time.Second))
	var result struct{ Items, Paused []summary }
	mustOK(t, json.Unmarshal([]byte(request(t, rt.api, "GET", "/api/routing", "", 200)), &result))
	if len(result.Items) != 0 || len(result.Paused) != 1 || result.Paused[0].Phase != "paused" {
		t.Fatal(result)
	}
	rt.expire(t0.Add(3 * time.Minute))
	rt.report(m.identity, observation{kind: "progress", valid: true, rate: 1, position: 45}, t0.Add(4*time.Minute))
	b, vps := rt.pick(m, "cdn", t0.Add(241*time.Second))
	if a != b || vps || b.q.samples != 3 || b.q.paused || len(rt.replays) != 0 {
		t.Fatal(b.summary)
	}
}
func TestCompareAndCapacity(t *testing.T) {
	for _, tc := range []struct {
		count, score int
		busy         bool
		want         string
	}{
		{2, 95, false, "default"}, {3, 82, false, "default"}, {3, 95, false, "better"}, {3, 95, true, "busy"}, {3, 40, false, "relay_poor"},
	} {
		_, rt := routingTest(t)
		m := mediaContext{identity{Node: 1, Device: "d", Item: "a", target: 20}, "low"}
		at := time.Now()
		for i := range tc.count {
			for _, route := range []string{"direct", "vps"} {
				m.Session = fmt.Sprint(i, route)
				a, _ := rt.pick(m, "cdn", at)
				a.Route = route
				score := 75
				if route == "vps" {
					score = tc.score
				}
				v := a.summary
				v.estimate = estimate{Status: "observe", Score: score}
				mustOK(t, rt.save(a, v, at, false))
				rt.active = nil
			}
		}
		if tc.busy {
			rt.capacity = 100
			rt.upload.add(at, 87500000)
		}
		m.Session = "next"
		a, relay := rt.pick(m, "cdn", at)
		if a.Reason != tc.want || relay != (tc.want == "better") {
			t.Fatal(tc, a.summary)
		}
		if rt.upload.mbps(at.Add(10*time.Second)) != 0 {
			t.Fatal("stale load")
		}
		trends, err := rt.trendRows(1, at)
		mustOK(t, err)
		if len(trends) != 2 || trends[0].Plays != tc.count || trends[1].Average != float64(tc.score) {
			t.Fatal(trends)
		}
	}
}
func TestAdaptiveMetadata(t *testing.T) {
	_, rt := routingTest(t)
	if rt.networkKey("192.0.2.10") != rt.networkKey("192.0.2.254") || rt.networkKey("192.0.2.10") == rt.networkKey("192.0.3.10") || rt.networkKey("2001:db8:1:200::1") != rt.networkKey("2001:db8:1:2ff::1") || rt.networkKey("unknown") != "" {
		t.Fatal("network grouping")
	}
	m := routeMedia{rt: rt, mediaContext: mediaContext{identity: identity{Node: 1, Item: "e", Device: "d"}}}
	m.remember(map[string]any{"MediaSources": []any{map[string]any{"Bitrate": json.Number("90000000"), "RunTimeTicks": json.Number("1200000000")}}})
	m.resolve()
	if m.duration != 120 || m.target != 90 || m.Band != "ultra" {
		t.Fatal(m.mediaContext)
	}
	var e observation
	fields := map[string]string{}
	reportField(fields, "RunTimeTicks", "3000000000")
	e.readProgress(fields)
	if e.duration != 300 {
		t.Fatal(e)
	}
}

func TestSilentReplacementAndRelayProtection(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Now()
	m := mediaContext{identity{Node: 1, Device: "d", Item: "i", Session: "a"}, "low"}
	rt.pick(m, "cdn", at)
	rt.report(m.identity, observation{kind: "start", client: "SenPlayer"}, at)
	m.Session = "b"
	a, vps := rt.pick(m, "cdn", at.Add(50*time.Second))
	if !vps || a.Reason != "retry" || a.ReplaySeconds != 50 || a.PreviousScore == nil || *a.PreviousScore != 20 {
		t.Fatal(a.summary)
	}
	rt.report(m.identity, observation{kind: "start"}, at.Add(51*time.Second))
	rt.report(m.identity, observation{kind: "stop"}, at.Add(70*time.Second))
	m.Session = "c"
	b, vps := rt.pick(m, "cdn", at.Add(71*time.Second))
	if vps || b.Reason != "both_failed" || !b.QuickReplay || b.ReplaySeconds != 1 {
		t.Fatal(b.summary)
	}
}
func TestRevocationAndMeter(t *testing.T) {
	now := time.Now()
	st := policyState{Habits: []habit{{Item: "a", Score: 60, At: now}, {Item: "b", Score: 60, At: now.Add(-time.Hour)}}}
	if !st.revokeReplay("a", now.Add(20*time.Second)) || st.revokeReplay("b", now) || len(st.Habits) != 1 {
		t.Fatal(st)
	}
	t.Setenv("VPS_UPLINK_MBPS", "NaN")
	if uplinkCapacity() != 0 {
		t.Fatal("invalid capacity")
	}
	t.Setenv("VPS_UPLINK_MBPS", "100")
	if uplinkCapacity() != 100 {
		t.Fatal("capacity ignored")
	}
}
