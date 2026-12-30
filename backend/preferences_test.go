package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFormerStrategiesMigrate(t *testing.T) {
	s, _ := routingTest(t)
	_, err := s.db.Exec(`ALTER TABLE node_entries ADD COLUMN low_score INTEGER NOT NULL DEFAULT 75;
 ALTER TABLE node_entries ADD COLUMN medium_score INTEGER NOT NULL DEFAULT 92;
 ALTER TABLE node_entries ADD COLUMN high_score INTEGER NOT NULL DEFAULT 92;
 UPDATE node_entries SET policy='suggest',full_proxy=1;
 INSERT INTO nodes(name,target_url) VALUES('smart','https://smart.test'),('fixed','https://fixed.test');`)
	mustOK(t, err)
	mustOK(t, migrate(s.db))
	_, err = s.db.Exec("UPDATE node_entries SET policy='smart' WHERE node_id=2; UPDATE node_entries SET full_proxy=1 WHERE node_id=3")
	mustOK(t, err)
	mustOK(t, migrate(s.db))
	for i, want := range []strategy{forceDirect, smart, forceRelay} {
		got, err := scanNode(s.db.QueryRow(nodeQuery+" WHERE id=?", i+1))
		mustOK(t, err)
		if got.Strategy != want {
			t.Fatal(got)
		}
	}
	list := request(t, s.nodes, "GET", "/api/nodes", "", 200)
	if strings.Contains(list, "suggest") || strings.Contains(list, "threshold") {
		t.Fatal(list)
	}
	request(t, s.nodes, "POST", "/api/nodes", `{"name":"bad","targetUrl":"https://invalid.test","strategy":"suggest","ingress":"port","publicPort":58450}`, 400)
}

func watchFor(rt *router, m mediaContext, at time.Time, seconds int, speed float64) *attempt {
	a, _ := rt.pick(m, "cdn", at)
	rt.report(m.identity, observation{kind: "start", valid: true, rate: 1}, at)
	for sec := 10; sec <= seconds; sec += 10 {
		rt.report(m.identity, observation{kind: "progress", valid: true, rate: 1, position: float64(sec) * speed}, at.Add(time.Duration(sec)*time.Second))
	}
	rt.report(m.identity, observation{kind: "stop"}, at.Add(time.Duration(seconds)*time.Second))
	return a
}
func TestPersonalThresholdAffectsRetries(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		s, rt := routingTest(t)
		at := time.Date(2026, 12, 28, 8, 0, 0, 0, viewZone)
		m := mediaContext{identity{Node: 1, Device: "player"}, "low"}
		for i := 0; i < 5; i++ {
			start := at.Add(time.Duration(i) * 15 * time.Minute)
			m.Item = fmt.Sprint(i)
			a := watchFor(rt, m, start, 600, .85)
			if a.Threshold != 85 || a.Route != "direct" || !a.wantsRetry(a.current()) {
				t.Fatalf("insufficient evidence %+v", a.current())
			}
			if reopen {
				b := watchFor(rt, m, start.Add(11*time.Minute), 180, 1)
				if b.Route != "vps" || b.Reason != "retry" || b.Feedback != i {
					t.Fatal(b)
				}
			}
		}
		// Reload the same SQLite database without retry locks.
		rt, err := newRouter(s.db)
		mustOK(t, err)
		now := at.Add(80 * time.Minute)
		m.Item = "next"
		a := watchFor(rt, m, now, 60, .85)
		if a.Feedback != 5 || !a.Adapted || a.Threshold != a.rules.threshold || a.wantsRetry(a.current()) != reopen {
			t.Fatal(reopen, a.current())
		}
		if reopen && a.Threshold != 92 || !reopen && a.Threshold != 77 {
			t.Fatal(a.current())
		}
		_, vps := rt.pick(m, "cdn", now.Add(2*time.Minute))
		if vps != reopen {
			t.Fatal("threshold had no effect on next route")
		}
		for _, different := range []mediaContext{{m.identity, "high"}, {identity{Node: 1, Device: "other", Item: "item"}, "low"}} {
			b, _ := rt.pick(different, "cdn", now.Add(4*time.Minute))
			if b.Feedback != 0 || b.Threshold != 85 {
				t.Fatal("mixed groups", b)
			}
		}
		m.Item = "evening"
		b, _ := rt.pick(m, "cdn", now.Add(12*time.Hour))
		if b.Feedback != 0 || b.Threshold != 85 {
			t.Fatal("mixed slots", b)
		}
		mustOK(t, rt.reset(1, "player"))
		if len(rt.load(a.key).Preferences) != 0 {
			t.Fatal("reset left feedback")
		}
	}
}
func TestFeedbackBoundsAndExpiry(t *testing.T) {
	var st policyState
	now := time.Now()
	for range 200 {
		st.addFeedback(8, viewFeedback{now.UnixNano(), -10})
	}
	if len(st.Preferences[8]) != 12 {
		t.Fatal("unbounded")
	}
	for _, tc := range []struct {
		delay time.Duration
		want  int
	}{{time.Minute, 85}, {retryWindow, 75}, {7 * 24 * time.Hour, 80}, {31 * 24 * time.Hour, 85}} {
		if got, _ := st.threshold(8, now.Add(tc.delay)); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	a := attempt{id: identity{Item: "x"}, summary: summary{Device: "d", Route: "direct", Slot: 12}}
	v := summary{estimate: estimate{Status: "observe", Seconds: 600, Confidence: "high", Ratio: .85, Score: 77}}
	st.learn(&a, v, now)
	a.stopped = true
	v.Seconds = 599
	st.learn(&a, v, now)
	v.Seconds = 600
	v.Status = "degraded"
	st.learn(&a, v, now)
	if len(st.Preferences[12]) != 0 {
		t.Fatal("weak feedback")
	}
	a.Route = "vps"
	a.Reason = "retry"
	a.previous = retryEvidence{at: now.UnixNano(), slot: 10, score: 77}
	v.Status = "healthy"
	v.Score = 92
	v.Seconds = 179
	st.learn(&a, v, now)
	v.Seconds = 180
	v.Score = 81
	st.learn(&a, v, now)
	if len(st.Preferences[10]) != 0 {
		t.Fatal("inconclusive fallback")
	}
	v.Score = 92
	st.learn(&a, v, now)
	if len(st.Preferences[10]) != 1 || len(st.Preferences[12]) != 0 {
		t.Fatal("lost original slot")
	}
}
