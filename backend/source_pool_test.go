package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func poolFixture(t *testing.T, rt *router, node int64, device, network, source, band string, st policyState, now time.Time) string {
	t.Helper()
	a := attempt{summary: summary{Node: node, Device: device, Network: network, Source: source, Band: band}}
	st.Group = playbackGroup{Network: network, Source: source, Band: band}
	st.Zone = zoneKey()
	raw, err := json.Marshal(st)
	mustOK(t, err)
	key := rt.stateKey(&a)
	_, err = rt.db.Exec("INSERT OR REPLACE INTO route_state VALUES(?,?,?,?,?)", key, node, device, now.Unix(), string(raw))
	mustOK(t, err)
	return key
}

func TestSourcePoolUpstreamIsolation(t *testing.T) {
	s, rt := routingTest(t)
	_, err := s.db.Exec("INSERT INTO nodes(name,target_url) VALUES('second','https://two.test')")
	mustOK(t, err)
	mustOK(t, migrate(s.db))
	_, err = s.db.Exec("UPDATE node_entries SET policy='smart' WHERE node_id IN (1,2)")
	mustOK(t, err)
	now := time.Now().Truncate(time.Second)
	start := now.Add(-time.Minute * 10)
	// Same CDN, item IDs, device IDs, networks and bitrate on two upstreams.
	for _, node := range []int64{1, 2} {
		for i := 0; i < 3; i++ {
			device, net, item := fmt.Sprint("device", i), fmt.Sprint("network", i), fmt.Sprint("episode", i)
			score := 60 + 2*i
			if node == 2 {
				score += 20
			}
			st := policyState{Failures: 4, LastBad: now.Unix() - 1, ProbeAfter: now.Add(time.Hour).Unix(), BothUntil: now.Add(time.Hour).Unix()}
			st.Habits = []habit{{Item: item, Score: score, Complete: true, At: start, Started: start.Unix()}}
			direct := 52
			if node == 2 {
				direct = 88
			}
			for _, way := range []string{"direct", "vps"} {
				points := direct
				if way == "vps" {
					points = 93
				}
				st.Recent = append(st.Recent, routeSample{Item: item, Score: points, Route: way, At: start.Unix(), Started: start.Unix()})
			}
			poolFixture(t, rt, node, device, net, "cdn", "high", st, now)
		}
	}
	fresh := mediaContext{identity{Node: 1, Device: "new", Item: "film", Session: "first", network: "mobile"}, "high"}
	key := poolFixture(t, rt, 1, "new", "mobile", "cdn", "high", policyState{}, now)
	one, relay := rt.pick(fresh, "cdn", now)
	if !relay || one.Reason != "better" || one.Threshold != 62 || one.DirectStats.Average != 52 || one.RelayStats.Count != 3 || one.shared == nil || one.shared.Devices != 3 || one.shared.Titles != 3 || one.ProbeAfter != 0 {
		t.Fatal(one.summary, one.shared)
	}
	var sim routeDecision
	mustOK(t, json.Unmarshal([]byte(centerRequest(t, rt.simulateAPI, "POST", "simulate", scenario{Node: 1, Key: key, Hour: slot(now)}, 200)), &sim))
	if sim.Route != one.Route || sim.Facts.Threshold != 62 || sim.Facts.Shared == nil || sim.Facts.Shared.Devices != 3 || sim.Facts.Direct != one.DirectStats {
		t.Fatal(sim)
	}
	profile := deviceProfile{Node: 1, Device: "new"}
	mustOK(t, rt.profileGroups(&profile, now))
	if g := profile.Groups[0]; g.Threshold != 62 || g.Shared == nil || g.Direct.Average != 52 {
		t.Fatal(g)
	}
	fresh.Node = 2
	two, relay := rt.pick(fresh, "cdn", now)
	if relay || two.Threshold != 82 || two.DirectStats.Average != 88 || two.QuickReplay {
		t.Fatal(two.summary)
	}
	fresh.Node = 1
	fresh.Session = "other-cdn"
	if a, _ := rt.pick(fresh, "elsewhere", now); a.Threshold != 85 || a.shared != nil {
		t.Fatal(a.summary)
	}
	fresh.Session = "low"
	fresh.Band = "low"
	if a, _ := rt.pick(fresh, "cdn", now); a.Threshold != 85 || a.shared != nil {
		t.Fatal(a.summary)
	}
	mustOK(t, rt.reset(1, "device0"))
	check := func(node int64, want int) {
		a := attempt{summary: summary{Node: node, Device: "x", Source: "cdn", Band: "high", Slot: slot(now)}}
		study, err := rt.loadStudy(&a, now, nil)
		mustOK(t, err)
		var st policyState
		a.describe(&st, now)
		study.apply(&a, &st, now)
		if a.Threshold != want {
			t.Fatal(node, a.summary)
		}
	}
	check(1, 85)
	check(2, 82)
	_, err = s.db.Exec("UPDATE nodes SET target_url='https://replacement.test' WHERE id=2")
	mustOK(t, err)
	check(2, 85)
}

func TestSourcePoolTimeAndDuplicates(t *testing.T) {
	now := time.Date(2026, 10, 18, 1, 0, 0, 0, viewZone)
	var pool sourcePool
	for i, hour := range []int{0, 0, 22, 10, 10, 10} {
		device := fmt.Sprint(i)
		when := time.Date(2026, 10, 17, hour, 0, 0, 0, viewZone)
		score := 62
		if i > 2 {
			score = 81
		}
		h := habit{Item: device, At: when, Started: when.Unix(), Complete: true, Score: score}
		st := policyState{Habits: []habit{h, h}}
		for j := 0; j < 50; j++ {
			st.Recent = append(st.Recent, routeSample{Item: "same", Started: now.Add(-time.Hour).Unix(), At: now.Add(-time.Minute * 10).Unix(), Score: 70, Route: "direct"})
		}
		pool = append(pool, sourceGroup{device: device, state: st})
	}
	for _, tc := range []struct {
		hour, want int
		scope      string
	}{{0, 62, "adjacent"}, {10, 81, "slot"}, {16, 81, "day"}} {
		s := pool.study(tc.hour, now)
		if s.info.Base != tc.want || s.info.ThresholdScope != tc.scope || s.direct.Count != 6 {
			t.Fatal(tc, s.info, s.direct)
		}
	}
	// Unknown start times go to the all-day pool only.
	for i := range pool {
		for j := range pool[i].state.Habits {
			pool[i].state.Habits[j].Started = 0
		}
	}
	if s := pool.study(10, now); s.info.ThresholdScope != "day" {
		t.Fatal(s.info)
	}
	if s := pool[:2].study(0, now); s.info.ThresholdScope != "" || s.info.Base != 85 {
		t.Fatal(s.info)
	}
}

func TestSharedPeriodDiversity(t *testing.T) {
	for _, split := range []bool{false, true} {
		s, rt := routingTest(t)
		now := time.Now()
		day, hour := localDay(now), slot(now)
		for i := 0; i < 2; i++ {
			d := fmt.Sprint(i)
			net := "home"
			if i == 1 && split {
				net = "mobile"
			}
			key := poolFixture(t, rt, 1, d, net, "cdn", "low", policyState{}, now)
			_, err := s.db.Exec("INSERT INTO route_days VALUES(?,?,1,?,3,2)", fmt.Sprintf("%s/%d", periodKey(key), hour), day-int64(i), d)
			mustOK(t, err)
		}
		key := poolFixture(t, rt, 1, "new", "other", "cdn", "low", policyState{}, now)
		var list []periodStats
		mustOK(t, json.Unmarshal([]byte(request(t, rt.periodAPI, "GET", "/api/routing/periods?node=1&key="+key, "", 200)), &list))
		p := list[hour/2]
		if p.Count != 6 || p.Days != 2 || !p.Shared || p.Risk != split {
			t.Fatal(p)
		}
		a, via := rt.pick(mediaContext{identity{Node: 1, Device: "new", Item: "x", network: "other"}, "low"}, "cdn", now)
		if via != split || a.Risk != split || a.Decision.Facts.Period.Count != 6 {
			t.Fatal(a.summary)
		}
	}
}

func TestSharedRealPlaybackAndProtection(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Date(2026, 10, 18, 21, 30, 0, 0, viewZone)
	for i, device := range []string{"phone", "tv", "tablet"} {
		m := mediaContext{identity{Node: 1, Device: device, network: "net" + device, Session: device, Item: fmt.Sprint(i), duration: 480}, "low"}
		at := now.Add(time.Duration(i-4) * 15 * time.Minute)
		a, _ := rt.pick(m, "cdn", at)
		rt.report(m.identity, observation{kind: "start", valid: true, rate: 1}, at)
		pos := 0.
		for n := 1; n <= 60; n++ {
			pos += 7.5
			if n == 10 || n == 30 {
				pos -= 2.5
			}
			rt.report(m.identity, observation{kind: "progress", rate: 1, valid: true, position: pos}, at.Add(time.Duration(n)*10*time.Second))
		}
		rt.report(m.identity, observation{kind: "stop"}, at.Add(10*time.Minute))
		if !a.current().Completed && !a.completed(a.current()) {
			t.Fatal(a.summary)
		}
	}
	// Reload the database with no session cache. A fresh device learns from
	// three other devices without an account or individual history.
	rt, err := newRouter(s.db)
	mustOK(t, err)
	m := mediaContext{identity{Node: 1, Device: "fresh", Item: "next", network: "home", Session: "first"}, "low"}
	a, relay := rt.pick(m, "cdn", now)
	if relay || a.Threshold != 60 || a.Decision.Facts.Basis != "shared" || a.shared.Devices != 3 || a.shared.ThresholdScope != "slot" || a.DirectStats.Count != 3 {
		t.Fatal(a.summary, a.shared)
	}
	rt.report(m.identity, observation{kind: "start", valid: true, rate: 1}, now)
	rt.report(m.identity, observation{kind: "stop"}, now.Add(time.Second))
	m.Session = "second"
	b, relay := rt.pick(m, "cdn", now.Add(61*time.Second))
	if !relay || b.Reason != "replay" || !b.QuickReplay {
		t.Fatal(b.summary)
	}
	m.Device = "other"
	m.Session = "third"
	c, relay := rt.pick(m, "cdn", now.Add(61*time.Second))
	if relay || c.QuickReplay || c.Threshold != 60 {
		t.Fatal(c.summary)
	}
}

func TestSourcePoolFailedDeviceAndManualPolicy(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	st := policyState{}
	for i := 0; i < 10; i++ {
		for _, route := range []string{"direct", "vps"} {
			score := 90
			if route == "direct" {
				score = 10
			}
			st.Recent = append(st.Recent, routeSample{Route: route, At: now.Unix() - 300, Item: fmt.Sprint(i), Score: score})
		}
	}
	poolFixture(t, rt, 1, "loop", "mobile", "src", "medium", st, now)
	m := mediaContext{identity{Node: 1, Device: "tv", Item: "film", network: "home", Session: "1"}, "medium"}
	a, relay := rt.pick(m, "src", now)
	if relay || a.DirectStats.Count != 6 || a.Decision.Facts.Shared.DirectDevices != 1 {
		t.Fatal(a.summary)
	}
	poolFixture(t, rt, 1, "second", "office", "src", "medium", st, now)
	_, err := s.db.Exec("INSERT INTO route_devices VALUES(1,'tv','','direct')")
	mustOK(t, err)
	m.Session = "2"
	m.Item = "other"
	b, relay := rt.pick(m, "src", now)
	if relay || b.Reason != "manual" || b.DirectStats.Count != 12 {
		t.Fatal(b.summary)
	}
}

func TestSourcePoolFrameRate(t *testing.T) {
	var src map[string]any
	src = map[string]any{"MediaStreams": []any{map[string]any{"Type": "Audio", "RealFrameRate": json.Number("50")}, map[string]any{"Type": "Video", "RealFrameRate": json.Number("24"), "AverageFrameRate": json.Number("23.97602")}}}
	if got := videoFPS(src); got != 23.976 || videoFPS(nil) != 0 {
		t.Fatal(got)
	}
}

func TestSourcePoolColdSourceFallback(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	a := attempt{summary: summary{Node: 1, Device: "fresh", Source: "cdn", Network: "home", Band: "high", Slot: slot(now)}}
	for i := 0; i < 7; i++ {
		for _, way := range []string{"direct", "vps"} {
			score := 50
			if way == "vps" {
				score = 93
			}
			v := coldSample{Node: 1, Device: fmt.Sprint(i), Title: fmt.Sprint(i), Route: way, Score: score, Confidence: "high", Source: "cdn", Network: "mobile", Band: "medium", Status: "healthy", Phase: "stopped", Seconds: 500}
			raw, _ := json.Marshal(v)
			_, err := s.db.Exec("INSERT INTO playback_attempts(node,device,at,summary) VALUES(1,?,?,?)", v.Device, now.Unix()-600, string(raw))
			mustOK(t, err)
		}
	}
	hint, ok := rt.coldStart(&a, now)
	if !ok || hint == nil || hint.Scope != "source" {
		t.Fatal(hint)
	}
	a.Node = 2
	if hint, ok = rt.coldStart(&a, now); ok || hint != nil {
		t.Fatal("cross-node reference")
	}
}

func TestSourcePoolIndexedHistory(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	_, err := s.db.Exec(`WITH RECURSIVE series(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM series WHERE x<100000)
 INSERT INTO route_days SELECT printf('old-%d/0',x),?,1,'other',1,1 FROM series`, localDay(now))
	mustOK(t, err)
	for i := 0; i < 130; i++ {
		poolFixture(t, rt, 1, fmt.Sprint(i), "wifi", "cdn", "high", policyState{}, now)
	}
	a := attempt{summary: summary{Node: 1, Device: "new", Source: "cdn", Band: "high"}}
	start := time.Now()
	groups, err := rt.readSource(&a, now)
	mustOK(t, err)
	if len(groups) != 128 {
		t.Fatal(len(groups))
	}
	var study sourceStudy
	mustOK(t, study.loadPeriods(rt.db, groups, 1, localDay(now)))
	if study.period(0, localDay(now), false).Count != 0 {
		t.Fatal("unrelated rows were included")
	}
	t.Logf("128 groups with 100000 unrelated rows: %s", time.Since(start))
}

func TestSharedReviewSparseProtection(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		local, shared, devices int
		reason                 string
	}{
		{0, 3, 1, "blocked"}, {3, 2, 2, "better"},
	} {
		s := sourceStudy{info: sourceFacts{DirectDevices: tc.devices, RelayDevices: tc.devices, RouteScope: "day"}, direct: routeStats{Average: 55, Count: tc.shared}, relay: routeStats{Average: 20, Count: tc.shared, Bad: tc.shared}}
		a := attempt{summary: summary{Threshold: 85, DirectStats: routeStats{Count: tc.local, Average: 60}, RelayStats: routeStats{Count: tc.local, Average: 90}}}
		s.apply(&a, &policyState{}, now)
		f := decisionFacts{Blocked: tc.local == 0, Threshold: 85, Shared: a.shared, Direct: a.DirectStats, Relay: a.RelayStats}
		if d := chooseRoute(f); d.Reason != tc.reason || d.Route != "vps" {
			t.Fatal(tc, d)
		}
	}
}
func TestSharedReviewPriority(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Now()
	for _, dev := range []string{"a", "b"} {
		st := policyState{Flags: []flaggedTitle{{Item: "title", Variant: "cut", Until: now.Unix() + 300}}}
		poolFixture(t, rt, 1, dev, "home", "cdn", "low", st, now)
	}
	m := mediaContext{identity{Node: 1, Device: "c", network: "mobile", Item: "title", Variant: "cut", Session: "one"}, "low"}
	first, _ := rt.pick(m, "cdn", now)
	if first.Reason != "source_issue" {
		t.Fatal(first.summary)
	}
	rt.report(m.identity, observation{kind: "stop"}, now.Add(time.Second))
	m.Session = "two"
	next, via := rt.pick(m, "cdn", now.Add(61*time.Second))
	if !via || next.Reason != "replay" {
		t.Fatal(next.summary)
	}
	m.Device = "another"
	m.Session = "start"
	first, _ = rt.pick(m, "cdn", now.Add(2*time.Minute))
	if first.Reason != "source_issue" || first.Isolated {
		t.Fatal(first.summary)
	}
	rt.report(m.identity, observation{kind: "stop", failed: true}, now.Add(121*time.Second))
	m.Session = "resume"
	retry, via := rt.pick(m, "cdn", now.Add(211*time.Second))
	if via || retry.Reason != "source_issue" || retry.QuickReplay {
		t.Fatal(retry.summary)
	}
	f := retry.Decision.Facts
	f.Isolated = true
	if d := chooseRoute(f); d.Reason != "source_issue" {
		t.Fatal(d)
	}
}

func TestSharedReviewRecovery(t *testing.T) {
	for _, delay := range []time.Duration{19 * time.Minute, 24 * time.Hour} {
		t.Run(delay.String(), func(t *testing.T) {
			s, rt := routingTest(t)
			now := time.Date(2026, 10, 18, 20, 10, 0, 0, viewZone)
			for i, d := range []string{"a", "b"} {
				k := poolFixture(t, rt, 1, d, d, "cdn", "low", policyState{}, now)
				_, err := s.db.Exec("INSERT INTO route_days VALUES(?,?,1,?,3,2)", periodKey(k)+"/20", localDay(now)-int64(i), d)
				mustOK(t, err)
			}
			m := mediaContext{identity{Node: 1, Device: "fresh", network: "home", Item: "e1", Session: "one"}, "low"}
			first := watchFor(rt, m, now, 180, 1)
			if first.Reason != "peak" || rt.load(first.key).ProbeAfter != now.Unix()+1080 {
				t.Fatal(first.summary)
			}
			m.Item = "e2"
			m.Session = "two"
			probe := watchFor(rt, m, now.Add(delay), 180, 1)
			if probe.Reason != "probe" || probe.Route != "direct" {
				t.Fatal(probe.summary)
			}
			m.Item = "e3"
			m.Session = "three"
			recovered, via := rt.pick(m, "cdn", now.Add(delay+6*time.Minute))
			if via || recovered.Risk {
				t.Fatal(recovered.summary)
			}
		})
	}
}

func TestSharedReviewSimulationAndPrecision(t *testing.T) {
	_, rt := routingTest(t)
	f := decisionFacts{Basis: "shared", Threshold: 85, Shared: &sourceFacts{RouteScope: "day", DirectDevices: 3, RelayDevices: 3}, Direct: routeStats{Count: 7, Average: 562. / 7}, Relay: routeStats{Count: 4, Average: 361. / 4}, Verified: 13, Helped: 4}
	for _, tc := range []struct {
		avg    float64
		reason string
	}{{361. / 4, "default"}, {362. / 4, "better"}} {
		f.Relay.Average = tc.avg
		if got := chooseRoute(f); got.Reason != tc.reason {
			t.Fatal(got)
		}
		v := scenario{Node: 1, Threshold: 85, Snapshot: &f, Direct: f.Direct, Relay: f.Relay}
		var sim routeDecision
		mustOK(t, json.Unmarshal([]byte(centerRequest(t, rt.simulateAPI, "POST", "simulate", v, 200)), &sim))
		if sim.Reason != tc.reason || sim.Facts.Verified != 13 {
			t.Fatal(sim)
		}
	}
}
