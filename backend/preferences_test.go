package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func assertNodeControls(t *testing.T, s *Server) {
	t.Helper()
	var list struct{ Items []map[string]any }
	mustOK(t, json.Unmarshal([]byte(request(t, s.nodes, "GET", "/api/nodes", "", 200)), &list))
	if len(list.Items) == 0 {
		t.Fatal("no nodes")
	}
	for _, node := range list.Items {
		if _, ok := node["thresholds"]; ok || node["strategy"] == "suggest" {
			t.Fatal("retired controls", node)
		}
	}
}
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
	assertNodeControls(t, s)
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
		m := mediaContext{identity{Node: 1, Device: "player", Variant: "main"}, "low"}
		for i := 0; i < 5; i++ {
			// Isolate threshold learning from the independent short-term route comparison.
			start := at.Add(time.Duration(i) * 15 * time.Minute)
			m.Item = fmt.Sprint(i)
			a := watchFor(rt, m, start, 600, .85)
			if a.Threshold != 85 || a.Route != "direct" || !a.wantsRetry(a.current()) {
				t.Fatalf("insufficient evidence %+v", a.current())
			}
			if reopen {
				b := watchFor(rt, m, start.Add(11*time.Minute), 180, 1)
				if b.Route != "vps" || b.Reason != "retry" || b.FeedbackCount != i {
					t.Fatal(b)
				}
				st := rt.load(a.key)
				st.Recent = nil
				mustOK(t, rt.updateRouteState(a.key, st))
			}
		}
		// Reload the same SQLite database without retry locks.
		rt, err := newRouter(s.db)
		mustOK(t, err)
		now := at.Add(80 * time.Minute)
		m.Item = "next"
		a := watchFor(rt, m, now, 60, .85)
		if a.FeedbackCount != 5 || !a.ThresholdAdjusted || a.Threshold != a.rules.threshold || a.wantsRetry(a.current()) != reopen {
			t.Fatal(reopen, a.current())
		}
		if reopen && a.Threshold != 92 || !reopen && a.Threshold != 74 {
			t.Fatal(a.current())
		}
		// Outside the unconditional replay window only rating evidence applies.
		_, vps := rt.pick(m, "cdn", now.Add(2*time.Minute+time.Second))
		if vps != reopen {
			t.Fatal("threshold had no effect on next route")
		}
		for _, different := range []mediaContext{{m.identity, "high"}, {identity{Node: 1, Device: "other", Item: "item"}, "low"}} {
			b, _ := rt.pick(different, "cdn", now.Add(4*time.Minute))
			if b.FeedbackCount != 0 || b.Threshold != 85 {
				t.Fatal("mixed groups", b)
			}
		}
		m.Item = "evening"
		b, _ := rt.pick(m, "cdn", now.Add(12*time.Hour))
		if b.FeedbackCount != 0 || b.Threshold != 85 {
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
		st.addFeedback(8, viewFeedback{now, -10})
	}
	if len(st.Preferences[8]) != 12 {
		t.Fatal("unbounded")
	}
	for _, tc := range []struct {
		delay time.Duration
		want  int
	}{{time.Minute, 75}, {retryWindow, 75}, {7 * 24 * time.Hour, 80}, {31 * 24 * time.Hour, 85}} {
		if got, _ := st.threshold(8, now.Add(tc.delay)); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	if _, n := st.threshold(8, now.Add(30*24*time.Hour)); n != maxFeedback {
		t.Fatal("premature expiry")
	}
	if _, n := st.threshold(8, now.Add(30*24*time.Hour+time.Nanosecond)); n != 0 {
		t.Fatal("stale samples")
	}
	a := attempt{id: identity{Item: "x"}, summary: summary{Device: "d", Route: "direct", Slot: 12}}
	v := summary{estimate: estimate{Status: "observe", Seconds: 600, Confidence: "high", Ratio: .85, Score: 77}}
	st.learn(&a, v, now, 0)
	a.stopped = true
	v.Seconds = 599
	st.learn(&a, v, now, 0)
	v.Seconds = 600
	v.Status = "degraded"
	st.learn(&a, v, now, 0)
	if len(st.Preferences[12]) != 0 || len(st.Pending) != 0 {
		t.Fatal("weak feedback")
	}
	a.Route = "vps"
	a.Reason = "retry"
	a.previous = retryEvidence{slot: 10, score: 77, paired: true}
	a.stopped = true
	a.PreviousScore = &a.previous.score
	observe := func(id int64) {
		v.Effect = a.evaluate(v)
		st.rememberEffect(&a, v, id, now)
	}
	v.Status = "healthy"
	v.Score = 92
	v.Seconds = 179
	observe(1)
	v.Seconds = 180
	v.Score = 81
	observe(2)
	st.confirmEffects(now.Add(61 * time.Second))
	if len(st.Preferences[10]) != 0 {
		t.Fatal("inconclusive fallback")
	}
	v.Score = 92
	observe(3)
	st.confirmEffects(now.Add(60 * time.Second))
	if len(st.Preferences[10]) != 0 {
		t.Fatal("premature credit")
	}
	st.confirmEffects(now.Add(61 * time.Second))
	if len(st.Preferences[10]) != 1 || len(st.Preferences[12]) != 0 {
		t.Fatal("lost original slot")
	}
}

func TestPendingWatchesPreserveConfirmedHistory(t *testing.T) {
	var st policyState
	now := time.Now()
	for i := range maxFeedback {
		st.addFeedback(8, viewFeedback{now.Add(time.Duration(i-maxFeedback) * time.Hour), -6})
	}
	a := attempt{id: identity{Item: "a"}, stopped: true, summary: summary{Device: "d", Route: "direct", Slot: 8}}
	v := summary{estimate: estimate{Status: "observe", Seconds: 600, Confidence: "high", Ratio: .85, Score: 77}}
	first := st.Preferences[8][0]
	st.learn(&a, v, now, 0)
	st.confirmWatches(now.Add(retryWindow - time.Second))
	if _, n := st.threshold(8, now); n != maxFeedback || !st.withdraw("a") || st.Preferences[8][0] != first {
		t.Fatal(st)
	}
	a.id.Item = ""
	st.learn(&a, v, now, 0)
	st.confirmWatches(now.Add(retryWindow))
	if len(st.Pending) != 0 || len(st.Preferences[8]) != maxFeedback || st.Preferences[8][0] == first {
		t.Fatal("watch without item ID failed")
	}
	a.q.update(observation{kind: "start", rate: 1, valid: true}, now)
	for i, pos := range []float64{0, 0, 10, 20} {
		a.q.update(observation{kind: "progress", rate: 1, position: pos, valid: true}, now.Add(time.Duration(i+1)*10*time.Second))
	}
	if a.q.stalled || !a.q.hadDegradation || a.acceptedWatch(v) {
		t.Fatal("recovered stall treated as acceptance")
	}
}

func TestBlockedRelayRevokesWatch(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Date(2026, 12, 28, 8, 0, 0, 0, viewZone)
	m := mediaContext{identity{Node: 1, Device: "d", Item: "movie"}, "low"}
	a := watchFor(rt, m, at, 600, .85)
	st := rt.load(a.key)
	if len(st.Pending) != 1 {
		t.Fatal("missing pending watch")
	}
	st.ProbeAfter = at.Add(15 * time.Minute).Unix()
	mustOK(t, rt.updateRouteState(a.key, st))
	delete(rt.retry, a.override())
	b, relay := rt.pick(m, "cdn", at.Add(11*time.Minute+time.Second))
	if !relay || b.Reason != "blocked" || len(rt.load(a.key).Pending) != 0 {
		t.Fatal(b)
	}
}

func TestMissingRelayStopProtectsRetry(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Now()
	m := mediaContext{identity{Node: 1, Device: "d", Item: "movie", Session: "first"}, "low"}
	rt.pick(m, "cdn", at)
	rt.report(m.identity, observation{kind: "stop", failed: true}, at.Add(time.Second))
	m.Session = "second"
	a, relay := rt.pick(m, "cdn", at.Add(2*time.Second))
	if !relay {
		t.Fatal(a)
	}
	a.q.failed = true
	m.Session = "third"
	b, relay := rt.pick(m, "cdn", at.Add(3*time.Second))
	if relay || b.Reason != "both_failed" || len(rt.active) != 1 {
		t.Fatal(b)
	}
}

func TestSettleMatchingSourceOnly(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Now()
	m := mediaContext{identity{Node: 1, Device: "d", Item: "movie", Session: "a"}, "low"}
	other, _ := rt.pick(m, "other", at)
	m.Session = "b"
	failed, _ := rt.pick(m, "cdn", at.Add(time.Second))
	other.q.failed = true
	failed.Route = "vps"
	failed.q.failed = true
	m.Session = "c"
	a, relay := rt.pick(m, "cdn", at.Add(2*time.Second))
	if relay || a.Reason != "both_failed" || len(rt.active) != 2 || rt.active[0] != other {
		t.Fatal("wrong source settled", a)
	}
}
func TestReleasedRouteStateCompatibility(t *testing.T) {
	s, rt := routingTest(t)
	_, err := s.db.Exec(`INSERT INTO route_state VALUES('previous',1,'device',0,'{"ProbeAfter":98765,"Failures":2,"Backoff":1,"LastBad":96543}')`)
	mustOK(t, err)
	mustOK(t, migrate(s.db))
	st := rt.load("previous")
	if st.ProbeAfter != 98765 || st.Failures != 2 || st.Backoff != 1 || st.LastBad != 96543 {
		t.Fatal(st)
	}
	if threshold, count := st.threshold(8, time.Now()); threshold != 85 || count != 0 {
		t.Fatal(threshold, count)
	}
}
