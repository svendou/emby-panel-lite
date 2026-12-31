package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func replayMedia() mediaContext {
	return mediaContext{identity{Node: 1, Device: "phone", Item: "episode", network: "home", Variant: "main", Session: "direct"}, "low"}
}

func TestReplayCapBoundaries(t *testing.T) {
	for delay, want := range map[time.Duration]int{0: 40, 15 * time.Second: 40, 15*time.Second + 1: 45, 30 * time.Second: 45, 30*time.Second + 1: 50, time.Minute: 50, time.Minute + 1: 0, -1: 0} {
		m := replayMedia()
		a := attempt{summary: summary{Source: "cdn", Network: m.network, Band: m.Band, QuickReplay: true}, id: m.identity, previous: replayEvidence{paired: true, score: 90, row: 1, variant: m.Variant}}
		got := a.replayCandidate(delay)
		if want == 0 && got != nil || want != 0 && (got == nil || got.Effective != want || got.Original != 90) {
			t.Fatal(delay, got)
		}
		a.previous.score = 35
		if a.replayCandidate(delay) != nil {
			t.Fatal("raised a low score")
		}
	}
}

func TestReplayEffectiveScores(t *testing.T) {
	s, rt := routingTest(t)
	start := time.Now().Add(-time.Hour)
	m := replayMedia()
	d := watchFor(rt, m, start, 180, 1)
	raw := d.evidence.score
	m.Session = "relay"
	at := start.Add(190 * time.Second)
	b, relay := rt.pick(m, "cdn", at)
	if !relay || b.display(at, false).Adjustment == nil || b.Adjustment.Effective != 40 {
		t.Fatal(b.summary)
	}
	watchFor(rt, m, at, 180, 1)
	end := at.Add(180 * time.Second)
	next, err := newRouter(s.db)
	mustOK(t, err)
	st := next.load(d.key)
	if len(st.Recent) != 2 || st.Recent[0].Score != raw || st.Recent[0].Adjustment == nil {
		t.Fatal(st.Recent)
	}
	for delay, want := range map[int]int{0: raw, 60: raw, 61: 40} {
		now := end.Add(time.Duration(delay) * time.Second)
		local := st.stats("direct", now)
		peer := &attempt{summary: summary{Node: 1, Device: "TV", Source: "cdn", Band: "low", Slot: d.Slot}}
		study, err := next.loadStudy(peer, now, nil)
		mustOK(t, err)
		if study == nil || local.Count != 1 || local.Average != float64(want) || study.direct != local || (local.Bad == 1) != (delay > 60) {
			t.Fatal(delay, local, study)
		}
	}
	var data struct{ Recent []summary }
	mustOK(t, json.Unmarshal([]byte(request(t, next.api, "GET", "/api/routing", "", 200)), &data))
	if len(data.Recent) != 2 {
		t.Fatal(len(data.Recent))
	}
	v, u := data.Recent[0], data.Recent[1]
	if u.Score != raw || u.Adjustment == nil || !u.Adjustment.Confirmed || v.Adjustment == nil || *v.Adjustment != *u.Adjustment || v.Effect.Gain != v.Score-40 || *v.PreviousScore != raw {
		t.Fatal(v, u)
	}
}

func TestReplayCancelAfterRestart(t *testing.T) {
	s, rt := routingTest(t)
	start := time.Now().Add(-time.Hour)
	m := replayMedia()
	d := watchFor(rt, m, start, 180, 1)
	m.Session = "relay"
	watchFor(rt, m, start.Add(190*time.Second), 180, 1)
	end := start.Add(370 * time.Second)
	st := rt.load(d.key)
	if st.Recent[0].Adjustment == nil {
		t.Fatal("no adjustment")
	}
	st.Effects = nil // A busy group may already have evicted the switch.
	mustOK(t, rt.updateRouteState(d.key, st))
	mustOK(t, rt.checkpoint(context.Background(), end))
	next, err := newRouter(s.db)
	mustOK(t, err)
	now := end.Add(time.Minute)
	mustOK(t, next.restoreCheckpoint(now))
	m.Session = "again"
	next.pick(m, "cdn", now)
	st = next.load(d.key)
	if st.Recent[0].Adjustment != nil || st.stats("direct", now.Add(time.Minute)).Average != float64(d.evidence.score) {
		t.Fatal(st)
	}
	var count int
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM playback_attempts WHERE json_extract(summary,'$.Adjustment') IS NOT NULL").Scan(&count))
	if count != 0 {
		t.Fatal("orphaned adjustment")
	}
}

func TestReplayExclusions(t *testing.T) {
	for _, tc := range []string{"complete", "unknown", "network", "variant", "source", "band", "device", "node", "manual", "late"} {
		t.Run(tc, func(t *testing.T) {
			_, rt := routingTest(t)
			start := time.Now().Add(-time.Hour)
			m := replayMedia()
			if tc == "complete" {
				m.duration = 180
			}
			if tc == "unknown" {
				m.Band = "unknown"
			}
			watchFor(rt, m, start, 180, 1)
			m.Session = "relay"
			at := start.Add(190 * time.Second)
			source := "cdn"
			switch tc {
			case "network":
				m.network = "away"
			case "variant":
				m.Variant = "alternate"
			case "source":
				source = "other"
			case "band":
				m.Band = "high"
			case "device":
				m.Device = "tv"
			case "node":
				m.Node = 2
			case "manual":
				centerRequest(t, rt.deviceAPI, "PUT", "device-policy", map[string]any{"node": 1, "device": "phone", "alias": "TV", "mode": "vps"}, 200)
			case "late":
				at = start.Add(241 * time.Second)
			}
			a, _ := rt.pick(m, source, at)
			if a.Adjustment != nil {
				t.Fatal("unexpected candidate", a.Adjustment)
			}
			if tc == "complete" && a.QuickReplay {
				t.Fatal("completed rewatch")
			}
		})
	}
}

func TestReplayRelayExclusions(t *testing.T) {
	for _, tc := range []string{"short", "failed", "stall", "rollback", "conflict", "brief", "reconnect", "eviction"} {
		t.Run(tc, func(t *testing.T) {
			s, rt := routingTest(t)
			start := time.Now().Add(-time.Hour)
			m := replayMedia()
			d := watchFor(rt, m, start, 180, 1)
			m.Session = "relay"
			at := start.Add(190 * time.Second)
			a, _ := rt.pick(m, "cdn", at)
			if a.Adjustment == nil {
				t.Fatal("no candidate")
			}
			switch tc {
			case "failed":
				rt.report(m.identity, observation{kind: "stop", failed: true}, at.Add(time.Second))
			case "stall":
				watchFor(rt, m, at, 180, .45)
			case "short":
				watchFor(rt, m, at, 170, 1)
			case "brief":
				watchFor(rt, m, at, 0, 1)
			case "reconnect":
				for i := 0; i < 4; i++ {
					f := a.meter.begin(at.Add(time.Duration(20+i)*time.Second), "bytes=4096-")
					a.meter.end(f)
				}
				if a.meter.tracker.hits != 3 {
					t.Fatal("missing range anomaly")
				}
				watchFor(rt, m, at, 180, 1)
			case "eviction":
				a.locked = at
				rt.mu.Lock()
				replaced := rt.replaceIdle(&attempt{summary: summary{Node: 1}}, at.Add(time.Minute))
				rt.mu.Unlock()
				if !replaced {
					t.Fatal("no eviction")
				}
			case "conflict":
				m.Variant = "other"
				rt.touch(a, m.identity, at)
				watchFor(rt, m, at, 180, 1)
			case "rollback":
				_, err := s.db.Exec("CREATE TRIGGER fail_result BEFORE INSERT ON route_results BEGIN SELECT raise(ABORT,'fail'); END")
				mustOK(t, err)
				watchFor(rt, m, at, 180, 1)
				if !rt.writeError.Load() {
					t.Fatal("write did not fail")
				}
			}
			st := rt.load(d.key)
			if len(st.Recent) == 0 || st.Recent[0].Adjustment != nil {
				t.Fatal(st)
			}
			var count int
			mustOK(t, s.db.QueryRow("SELECT count(*) FROM playback_attempts WHERE json_extract(summary,'$.Adjustment') IS NOT NULL").Scan(&count))
			if count != 0 {
				t.Fatal("unexpected adjustment")
			}
		})
	}
}

func TestReplayRetryCancellation(t *testing.T) {
	s, rt := routingTest(t)
	start := time.Now().Add(-time.Hour)
	m := replayMedia()
	d := watchFor(rt, m, start, 180, 1)
	m.Session = "relay"
	watchFor(rt, m, start.Add(190*time.Second), 180, 1)
	end := start.Add(370 * time.Second)
	_, err := s.db.Exec("CREATE TRIGGER fail_undo BEFORE UPDATE ON route_results BEGIN SELECT raise(ABORT,'fail'); END")
	mustOK(t, err)
	m.Session = "again"
	rt.pick(m, "cdn", end.Add(10*time.Second))
	if !rt.hasCancellation(1) {
		t.Fatal("lost cancellation")
	}
	now := end.Add(65 * time.Second)
	st := rt.load(d.key)
	if st.stats("direct", now).Average != float64(d.evidence.score) {
		t.Fatal("rollback affected local learning")
	}
	pool, err := rt.readSource(d, now)
	mustOK(t, err)
	study := pool.study(d.Slot, now)
	if study.direct.Average != float64(d.evidence.score) || study.helped != 0 {
		t.Fatal("rollback affected shared learning")
	}
	release := rt.guardChange(1)
	_, err = s.db.Exec("UPDATE nodes SET enabled=0 WHERE id=1")
	release(err == nil)
	mustOK(t, err)
	if !rt.hasCancellation(1) {
		t.Fatal("lost cancellation on disable")
	}
	mustOK(t, rt.checkpoint(context.Background(), now))
	next, err := newRouter(s.db)
	mustOK(t, err)
	now = now.Add(31 * time.Minute)
	mustOK(t, next.restoreCheckpoint(now))
	if !next.hasCancellation(1) {
		t.Fatal("lost cancellation at shutdown")
	}
	_, err = s.db.Exec("DROP TRIGGER fail_undo")
	mustOK(t, err)
	next.expire(now)
	if next.hasCancellation(1) {
		t.Fatal("did not retry")
	}
	var grade string
	mustOK(t, s.db.QueryRow("SELECT grade FROM route_results WHERE route='vps'").Scan(&grade))
	st = next.load(d.key)
	if grade != "reopened" || st.Recent[0].Adjustment != nil {
		t.Fatal(grade, st)
	}
}

func TestReplayFixedDirect(t *testing.T) {
	for _, gap := range []int{10, 90} {
		s, rt := routingTest(t)
		start := time.Now().Add(-time.Hour)
		m := replayMedia()
		_, err := s.db.Exec("INSERT INTO route_devices(node,device,alias,mode) VALUES(1,'phone','','direct')")
		mustOK(t, err)
		d := watchFor(rt, m, start, 180, .65)
		if d.Reason != "manual" || !d.evidence.fixed || d.evidence.provisional {
			t.Fatal(d.evidence)
		}
		_, err = s.db.Exec("DELETE FROM route_devices")
		mustOK(t, err)
		m.Session = "relay"
		a := watchFor(rt, m, start.Add(time.Duration(180+gap)*time.Second), 180, 1)
		st := rt.load(d.key)
		if a.Adjustment != nil || st.Recent[0].Adjustment != nil || (len(st.Effects) == 1) != (gap == 10) || (a.Route == "vps") != (gap == 10) {
			t.Fatal(gap, a.summary, st)
		}
	}
}
