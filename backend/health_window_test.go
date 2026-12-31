package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func recordLine(h *healthWindow, d, item, route string, bad bool, t time.Time) {
	a := &attempt{id: identity{Item: item}, summary: summary{Node: 1, Device: d, Network: "home", Source: "cdn", Band: "low", Route: route}}
	v := summary{estimate: estimate{Confidence: "high", Status: "healthy", Score: 96}}
	if bad {
		v.Status = "failed"
		v.Score = 0
	}
	h.observe(a, v, t)
}
func TestHealthDiversityExpiryAndReset(t *testing.T) {
	var h healthWindow
	now := time.Now()
	k := healthKey{1, "home", "cdn", "low"}
	for i := range 12 {
		recordLine(&h, "only", fmt.Sprint(i), "direct", true, now)
	}
	for _, d := range []string{"d", "e"} {
		recordLine(&h, d, "x", "vps", false, now)
	}
	if v := h.read(k, now); v.Alert || v.Direct != 1 {
		t.Fatal(v)
	}
	for _, d := range []string{"only", "d", "e"} {
		recordLine(&h, d, "same", "direct", true, now)
	}
	if h.read(k, now).Alert {
		t.Fatal("single title")
	}
	recordLine(&h, "only", "new", "direct", true, now)
	if !h.read(k, now).Alert || h.read(k, now.Add(16*time.Minute)).Alert || h.read(k, now.Add(31*time.Minute)) != nil {
		t.Fatal("expiry")
	}
	for _, other := range []healthKey{{2, "home", "cdn", "low"}, {1, "other", "cdn", "low"}, {1, "home", "src", "low"}, {1, "home", "cdn", "high"}} {
		if h.read(other, now) != nil {
			t.Fatal(other)
		}
	}
	h.clear(1, "only")
	if h.read(k, now).Alert {
		t.Fatal("reset")
	}
}
func TestRegionalDecisionsAndRecovery(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Now()
	m := mediaContext{identity{Node: 1, Device: "fresh", Item: "start", network: "home"}, "low"}
	for i := range 3 {
		recordLine(&rt.lines, fmt.Sprint(i), fmt.Sprint(i), "direct", true, now)
	}
	for i := range 2 {
		recordLine(&rt.lines, fmt.Sprint(i), "ok", "vps", false, now)
	}
	a, via := rt.pick(m, "cdn", now)
	if !via || a.Reason != "regional" {
		t.Fatal(a.summary)
	}
	rt.finish(a, now)
	m.Item = "probe"
	b, via := rt.pick(m, "cdn", now.Add(5*time.Minute))
	if via || b.Reason != "health_probe" {
		t.Fatal(b.summary)
	}
	var d routeDecision
	v := scenario{Node: 1, Threshold: 85, Snapshot: &b.Decision.Facts}
	mustOK(t, json.Unmarshal([]byte(centerRequest(t, rt.simulateAPI, "POST", "simulate", v, 200)), &d))
	if d.Reason != "health_probe" {
		t.Fatal(d)
	}
	m.Device = "next"
	if c, via := rt.pick(m, "cdn", now.Add(6*time.Minute)); !via || c.Reason != "regional" {
		t.Fatal(c.summary)
	}
	for _, d := range []string{"0", "1"} {
		recordLine(&rt.lines, d, "ok", "direct", false, now.Add(7*time.Minute))
	}
	m.Item = "recovered"
	if c, via := rt.pick(m, "cdn", now.Add(8*time.Minute)); via || c.Reason == "health_probe" {
		t.Fatal(c.summary)
	}
}
func TestBenefitRateAndEmergencyPriority(t *testing.T) {
	f := decisionFacts{Verified: 10, Helped: 9, Threshold: 85, Direct: routeStats{Average: 80, Count: 5}, Relay: routeStats{Average: 86, Count: 5}}
	check := func(want string) {
		t.Helper()
		if d := chooseRoute(f); d.Reason != want {
			t.Fatal(d)
		}
	}
	check("proven")
	f.Helped = 5
	check("default")
	f.Relay.Average = 95
	check("better")
	f.Helped = 1
	check("no_gain")
	f.Replay = true
	check("replay")
	f.Retry = true
	check("retry")
	f.Override = "direct"
	check("manual")
	f.Override = ""
	f.Replay = false
	f.Retry = false
	f.Helped = 9
	f.Capacity = 100
	f.Target = 90
	check("busy")
}

func TestRelayHealthRecencyWeight(t *testing.T) {
	now := time.Now()
	for _, sec := range []int{299, 300} {
		var h healthWindow
		for _, d := range []string{"1", "2", "3"} {
			recordLine(&h, d, d, "direct", true, now)
			recordLine(&h, d, d, "vps", false, now.Add(-6*time.Minute))
		}
		recordLine(&h, "4", "4", "vps", true, now.Add(-time.Duration(sec)*time.Second))
		v := h.read(healthKey{1, "home", "cdn", "low"}, now)
		if v.Alert != (sec == 300) || v.Relay != 4 || v.Healthy != 3 {
			t.Fatal(sec, v)
		}
	}
}
