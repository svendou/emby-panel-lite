package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestBudgetPriority(t *testing.T) {
	f := decisionFacts{Cold: true, Budget: budgetState{Enabled: true, Quota: 100, Used: 79}}
	check := func(route, reason string) {
		t.Helper()
		if d := chooseRoute(f); d.Route != route || d.Reason != reason {
			t.Fatalf("%s %s: %+v", route, reason, d)
		}
	}
	check("vps", "cold")
	f.Budget.Used = 80
	check("direct", "budget")
	f.Risk = true
	check("vps", "peak")
	f.Budget.Used = 100
	check("direct", "budget")
	f.Replay = true
	check("vps", "replay")
	f.Retry = true
	check("vps", "retry")
	f.NetworkMode = "direct"
	check("direct", "network")
	f.Override = "vps"
	check("vps", "manual")
}
func TestMeterAndBudgetAPI(t *testing.T) {
	s, rt := routingTest(t)
	b := budgetState{Enabled: true, Quota: 2, Price: .25}
	centerRequest(t, rt.budgetAPI, "PUT", "", b, 400)
	centerRequest(t, rt.budgetAPI, "PUT", "budget", budgetState{Enabled: true}, 400)
	centerRequest(t, rt.budgetAPI, "PUT", "budget", b, 200)
	mustOK(t, s.writeTraffic(1, 1<<30, true))
	mustOK(t, s.writeTraffic(123, 1<<30, true))
	_, err := s.db.Exec("UPDATE traffic_size SET n=200000")
	mustOK(t, err)
	mustOK(t, s.writeTraffic(1, 1<<30, false))
	mustOK(t, migrateRouting(s.db))
	var got budgetState
	mustOK(t, json.Unmarshal([]byte(request(t, rt.budgetAPI, "GET", "/", "", 200)), &got))
	b.Used = 2
	if got != b {
		t.Fatalf("meter %+v", got)
	}
	next, err := loadBudget(s.db, time.Now().UTC().AddDate(0, 2, 0))
	mustOK(t, err)
	if next.Used != 0 || !next.Enabled {
		t.Fatal(next)
	}
	var d routeDecision
	v := scenario{Node: 1, Threshold: 85, Risk: true}
	mustOK(t, json.Unmarshal([]byte(centerRequest(t, rt.simulateAPI, "POST", "simulate", v, 200)), &d))
	if d.Reason != "budget" {
		t.Fatal(d)
	}
	v.Snapshot = &decisionFacts{Budget: budgetState{Quota: 10, Used: 1, Enabled: true}}
	mustOK(t, json.Unmarshal([]byte(centerRequest(t, rt.simulateAPI, "POST", "simulate", v, 200)), &d))
	if d.Reason != "peak" {
		t.Fatal(d)
	}
}
func TestNetworkEnvironment(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	m := mediaContext{identity{Node: 1, Device: "tablet", network: rt.networkKey("192.0.2.123"), Item: "a"}, "low"}
	a := watchFor(rt, m, now.Add(-600*time.Second), 180, 1)
	p := networkPolicy{Node: 1, Network: m.network, Mode: "vps", Alias: "Home"}
	centerRequest(t, rt.networkAPI, "PUT", "", p, 400)
	centerRequest(t, rt.networkAPI, "PUT", "network", p, 200)
	var list struct{ Items []networkRow }
	mustOK(t, json.Unmarshal([]byte(request(t, rt.networkAPI, "GET", "/?node=1", "", 200)), &list))
	if len(list.Items) != 1 || list.Items[0].networkPolicy != p || list.Items[0].Devices != 1 {
		t.Fatal(list)
	}
	var d routeDecision
	mustOK(t, json.Unmarshal([]byte(centerRequest(t, rt.simulateAPI, "POST", "simulate", scenario{Node: 1, Key: a.key}, 200)), &d))
	if d.Reason != "network" || d.Route != "vps" {
		t.Fatal(d)
	}
	m.Device = "other"
	m.Item = "second"
	m.network = rt.networkKey("192.0.2.6")
	picked, via := rt.pick(m, "cdn", now)
	if !via || picked.Reason != "network" {
		t.Fatal(picked.summary)
	}
	m.Item = "third"
	m.network = rt.networkKey("192.0.3.6")
	if _, via = rt.pick(m, "cdn", now); via {
		t.Fatal("cross-network override")
	}
	p.Node = 2
	centerRequest(t, rt.networkAPI, "PUT", "network", p, 409)
	_, err := s.db.Exec("UPDATE node_entries SET policy='direct'")
	mustOK(t, err)
	p.Node = 1
	centerRequest(t, rt.networkAPI, "PUT", "network", p, 409)
}
func TestDynamicPeriodPooling(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	m := mediaContext{identity{Node: 1, Device: "phone", Item: "a", network: "home"}, "low"}
	a := watchFor(rt, m, now.Add(-600*time.Second), 180, 1)
	_, err := s.db.Exec("DELETE FROM route_days;UPDATE route_state SET state='{}'")
	mustOK(t, err)
	day := localDay(now)
	insert := func(suffix string, d int64, total, failed int) {
		_, err := s.db.Exec("INSERT INTO route_days VALUES(?,?,1,'phone',?,?)", a.key+"/"+suffix, d, total, failed)
		mustOK(t, err)
	}
	insert("0", day, 2, 1)
	insert("22", day-1, 6, 3)
	insert("2/loading", day-1, 4, 0)
	insert("0", day-31, 200, 0)
	var list []periodStats
	mustOK(t, json.Unmarshal([]byte(request(t, rt.periodAPI, "GET", fmt.Sprintf("/?node=1&key=%s", a.key), "", 200)), &list))
	if len(list) != 12 || !list[0].Risk || list[0].Span != 6 || list[0].Count != 2 || list[1].Risk || list[11].Risk {
		t.Fatal(list)
	}
	var d routeDecision
	mustOK(t, json.Unmarshal([]byte(centerRequest(t, rt.simulateAPI, "POST", "simulate", scenario{Node: 1, Key: a.key, Hour: 1}, 200)), &d))
	if d.Reason != "peak" || d.Facts.Period == nil || !d.Facts.Period.Risk {
		t.Fatal(d)
	}
	localMidnight := time.Date(now.In(viewZone).Year(), now.In(viewZone).Month(), now.In(viewZone).Day(), 0, 0, 0, 0, viewZone)
	m.Item = "new"
	picked := watchFor(rt, m, localMidnight, 180, 1)
	if picked.Route != "vps" || picked.Reason != "peak" {
		t.Fatal(picked.summary)
	}
	if rt.load(a.key).ProbeAfter == 0 {
		t.Fatal("adaptive risk did not schedule recovery")
	}
	m.Item = "check"
	if probe, via := rt.pick(m, "cdn", localMidnight.Add(19*time.Minute)); via || !probe.probe {
		t.Fatal("no recovery probe", probe.summary)
	}
	insert("0", day-1, 6, 0)
	parts, err := readPeriods(s.db, a.key, day)
	mustOK(t, err)
	if p := parts.evaluate(0, day, false); p.Span != 2 || p.Risk {
		t.Fatal(p)
	}
	if parts.evaluate(22, day, true).Risk {
		t.Fatal("recovered period")
	}
	request(t, rt.periodAPI, "GET", "/?node=2&key="+a.key, "", 409)
}
