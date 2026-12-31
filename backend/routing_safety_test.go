package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestBriefExitGraceAndFailure(t *testing.T) {
	for _, tc := range []struct {
		client  string
		seconds int
		failed  bool
		status  string
	}{
		{"SenPlayer", 2, false, "insufficient"}, {"SenPlayer", 44, false, "insufficient"}, {"SenPlayer", 45, false, loadingStatus}, {"Emby", 9, false, "insufficient"}, {"Emby", 15, false, loadingStatus}, {"SenPlayer", 1, true, "failed"},
	} {
		s, rt := routingTest(t)
		now := time.Now()
		m := mediaContext{identity{Node: 1, Device: "d", Item: "i", Session: "s"}, "low"}
		rt.pick(m, "cdn", now)
		rt.report(m.identity, observation{kind: "start", client: tc.client}, now)
		end := now.Add(time.Duration(tc.seconds) * time.Second)
		rt.report(m.identity, observation{kind: "stop", failed: tc.failed}, end)
		var raw string
		var v summary
		mustOK(t, s.db.QueryRow("SELECT summary FROM playback_attempts").Scan(&raw))
		mustOK(t, json.Unmarshal([]byte(raw), &v))
		if v.Status != tc.status || v.LogOnly != (tc.status == "insufficient") {
			t.Fatal(tc, v)
		}
		m.Session = "new"
		if _, vps := rt.pick(m, "cdn", end.Add(time.Second)); !vps {
			t.Fatal("lost replay")
		}
	}
}
func TestAnonymousNetworkPolicy(t *testing.T) {
	s, rt := routingTest(t)
	for i, mode := range []string{"vps", "direct", "auto"} {
		_, err := s.db.Exec("INSERT OR REPLACE INTO route_networks VALUES(1,'net','',?)", mode)
		mustOK(t, err)
		now := time.Now()
		m := mediaContext{identity{Node: 1, network: "net", Session: fmt.Sprint(i)}, "low"}
		a, vps := rt.pick(m, "cdn", now)
		if vps != (mode == "vps") || a.Decision.Facts.NetworkMode != mode {
			t.Fatal(a.summary)
		}
		rt.finish(a, now)
	}
	var n int
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM route_state").Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}
func TestStartupReservations(t *testing.T) {
	s, rt := routingTest(t)
	rt.capacity = 100
	now := time.Now()
	rt.upload.add(now, 37500000)
	_, err := s.db.Exec("INSERT INTO route_networks VALUES(1,'net','','vps')")
	mustOK(t, err)
	m := mediaContext{identity{Node: 1, Device: "d", Item: "i", Session: "one", network: "net", target: 40}, "medium"}
	a, _ := rt.pick(m, "cdn", now)
	rt.pick(m, "cdn", now.Add(time.Second))
	if rt.reserved(now) != 40 || rt.reserved(now.Add(10*time.Second)) != 0 {
		t.Fatal(rt.reserved(now))
	}
	m.network = "other"
	m.Session = "two"
	m.Device = "second"
	k := rt.stateKey(&attempt{summary: summary{Device: m.Device, Node: 1, Network: m.network, Band: m.Band, Source: "cdn"}})
	raw, _ := json.Marshal(policyState{ProbeAfter: now.Add(time.Hour).Unix()})
	_, err = s.db.Exec("INSERT INTO route_state VALUES(?,1,'second',?,?)", k, now.Unix(), string(raw))
	mustOK(t, err)
	b, vps := rt.pick(m, "cdn", now.Add(time.Second))
	if vps || b.Reason != "busy" || b.Decision.Facts.Reserved != 40 {
		t.Fatal(b.summary)
	}
	a.meter.add(now, 25000000)
	if rt.reserved(now) != 20 {
		t.Fatal("double counted bytes")
	}
	rt.finish(a, now)
	if rt.reserved(now) != 0 {
		t.Fatal("leaked capacity")
	}
}
func TestRenditionEvidence(t *testing.T) {
	for _, variant := range []string{"", "v"} {
		_, rt := routingTest(t)
		now := time.Now()
		m := mediaContext{identity{Node: 1, Device: "d", Item: "i", Session: "s"}, "low"}
		rt.report(m.identity, observation{kind: "start"}, now)
		m.Variant = variant
		a, _ := rt.pick(m, "cdn", now)
		if a.id.Variant != variant {
			t.Fatal("lost rendition")
		}
		rt.report(m.identity, observation{kind: "stop", failed: true}, now.Add(time.Second))
		m.Session = "2"
		b, vps := rt.pick(m, "cdn", now.Add(3*time.Second))
		if !vps || b.previous.paired != (variant != "") {
			t.Fatal(b.previous)
		}
	}
}
func TestCompletedRewatch(t *testing.T) {
	_, rt := routingTest(t)
	m := mediaContext{identity{Node: 1, Device: "d", Item: "episode", Session: "a", duration: 180}, "low"}
	t0 := time.Now()
	watchFor(rt, m, t0, 180, 1)
	m.Session = "b"
	b, vps := rt.pick(m, "cdn", t0.Add(190*time.Second))
	if vps || b.QuickReplay {
		t.Fatal(b.summary)
	}
}
