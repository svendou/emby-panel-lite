package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSwitchGrades(t *testing.T) {
	for gain, want := range map[int]string{-10: "worse", -5: "worse", -4: "flat", 0: "flat", 4: "flat", 5: "slight", 9: "slight", 10: "effective", 19: "effective", 20: "strong"} {
		if got := gradeSwitch(gain); got != want {
			t.Fatal(gain, got)
		}
	}
}
func TestSwitchOutcomeEndToEnd(t *testing.T) {
	for _, tc := range []string{"improved", "reopened", "different_network", "variant", "short", "vps_again"} {
		t.Run(tc, func(t *testing.T) {
			_, rt := routingTest(t)
			at := time.Now().Add(-time.Hour)
			m := mediaContext{identity{Node: 1, Device: "a", Item: "private_title", network: "net", Variant: "v", Session: "1"}, "low"}
			d := watchFor(rt, m, at, 180, .85)
			if tc == "different_network" {
				m.network = "other"
			}
			if tc == "variant" {
				m.Variant = "other"
			}
			m.Session = "2"
			length := 180
			if tc == "short" {
				length = 60
			}
			relay := watchFor(rt, m, at.Add(190*time.Second), length, 1)
			if relay.Route != "vps" || !relay.QuickReplay {
				t.Fatal(relay.summary)
			}
			if tc == "reopened" || tc == "vps_again" {
				m.Session = "3"
				next, vps := rt.pick(m, "cdn", at.Add(385*time.Second))
				if !vps {
					t.Fatal(next.summary)
				}
				if tc == "vps_again" {
					// Repeating a VPS play is never a fresh direct -> relay comparison.
					if next.previous.paired {
						t.Fatal("double counted a retry")
					}
				}
			}
			raw := request(t, rt.api, "GET", "/api/routing", "", 200)
			if strings.Contains(raw, "private_title") {
				t.Fatal("title leaked")
			}
			var body struct {
				Recent []summary
				Trends []trend
			}
			mustOK(t, json.Unmarshal([]byte(raw), &body))
			if len(body.Recent) != 2 || len(body.Trends) != 2 || body.Recent[0].Effect == nil {
				t.Fatal(raw)
			}
			effect := body.Recent[0].Effect
			r := body.Trends[1]
			st := rt.load(d.key)
			n, good := st.switchHistory(at.Add(500 * time.Second))
			switch tc {
			case "improved":
				if n != 1 || good != 1 || r.Verified != 1 || r.Helped != 1 || effect.Grade != "effective" || effect.Gain != 19 {
					t.Fatal(effect, r, n, good)
				}
				if n, _ := st.switchHistory(at.Add(430 * time.Second)); n != 0 {
					t.Fatal("unconfirmed result counted")
				}
			case "reopened", "vps_again":
				if n != 1 || good != 0 || r.Verified != 1 || r.Helped != 0 || effect.Grade != "reopened" {
					t.Fatal(effect, r, n, good)
				}
				st.confirmEffects(at.Add(500 * time.Second))
				if len(st.Preferences[d.Slot]) != 0 {
					t.Fatal("revoked benefit still used")
				}
			default:
				if n != 0 || r.Verified != 0 || r.Uncertain != 1 || effect.Grade != "insufficient" {
					t.Fatal(effect, r, n, good)
				}
			}
		})
	}
}
func TestSeparateSourceFault(t *testing.T) {
	s, rt := routingTest(t)
	at := time.Now().Add(-time.Hour)
	m := mediaContext{identity{Node: 1, Device: "a", Variant: "main", duration: 180, network: "net"}, "low"}
	for i := 0; i < 3; i++ {
		m.Item = fmt.Sprint(i)
		watchFor(rt, m, at.Add(time.Duration(i)*400*time.Second), 180, 1)
	}
	m.Item = "fault"
	now := at.Add(1250 * time.Second)
	a, _ := rt.pick(m, "cdn", now)
	rt.report(m.identity, observation{kind: "stop", failed: true}, now.Add(time.Second))
	b, vps := rt.pick(m, "cdn", now.Add(5*time.Second))
	if !vps {
		t.Fatal(b.summary)
	}
	rt.report(m.identity, observation{kind: "stop", failed: true}, now.Add(6*time.Second))
	rt, err := newRouter(s.db)
	mustOK(t, err)
	st := rt.load(a.key)
	if !st.flagged("fault", "main", now.Add(time.Minute)) || st.BothUntil != 0 || st.Failures != 0 || len(st.Recent) != 3 || len(st.Watches) != 3 || len(st.Habits) != 3 {
		t.Fatal(st)
	}
	if st.flagged("fault", "main", now.Add(7*time.Hour)) {
		t.Fatal("source quarantine did not expire")
	}
	var failures int
	mustOK(t, s.db.QueryRow("SELECT coalesce(sum(failed),0) FROM route_days").Scan(&failures))
	if st.flagged("fault", "other", now.Add(time.Minute)) {
		t.Fatal("different rendition incorrectly isolated")
	}
	if failures != 0 {
		t.Fatal("source issue changed device risk")
	}
	m.Item = "new"
	c, vps := rt.pick(m, "cdn", now.Add(time.Minute))
	if vps || c.Isolated || c.Reason == "both_failed" {
		t.Fatal(c.summary)
	}
	m.Item = "fault"
	failed, vps := rt.pick(m, "cdn", now.Add(time.Minute))
	if vps || !failed.Isolated || failed.Reason != "source_issue" {
		t.Fatal(failed.summary)
	}
	raw := request(t, rt.api, "GET", "/api/routing", "", 200)
	if !strings.Contains(raw, "\"Isolated\":true") {
		t.Fatal(raw)
	}
	mustOK(t, rt.reset(1, "a"))
	if st := rt.load(a.key); len(st.Flags)+len(st.Effects)+len(st.Habits) > 0 {
		t.Fatal(st)
	}
}
func TestColdStartFallback(t *testing.T) {
	for _, tc := range []string{"network", "device", "slot", "node", "weak", "cross_node", "anonymous", "isolated", "personal", "capacity"} {
		t.Run(tc, func(t *testing.T) {
			_, rt := routingTest(t)
			now := time.Now()
			for i := 0; i < 6; i++ {
				for _, route := range []string{"direct", "vps"} {
					v := storedPlay{summary: summary{Node: 1, Source: "cdn", Network: "net", Slot: slot(now), Device: fmt.Sprint(i % 4), Phase: "stopped", Band: "low", Route: route, estimate: estimate{Status: "healthy", Score: 95, Seconds: 300, Confidence: "high"}}, Title: fmt.Sprint(i)}
					if route == "direct" {
						v.Score = 50
						v.Status = "degraded"
					}
					switch tc {
					case "device":
						v.Device = "d"
						v.Band = "medium"
					case "slot":
						v.Network = "remote"
					case "node":
						v.Network = "remote"
						v.Slot = (slot(now) + 2) % 24
					case "weak":
						v.Device = "one"
					case "cross_node":
						v.Node = 2
					case "isolated":
						v.Isolated = true
					}
					data, err := json.Marshal(v)
					mustOK(t, err)
					_, err = rt.db.Exec("INSERT INTO playback_attempts(node,device,at,summary) VALUES(?,?,?,?)", v.Node, v.Device, now.Unix()-600, string(data))
					mustOK(t, err)
				}
			}
			m := mediaContext{identity{Node: 1, Device: "d", Item: "x", network: "net", target: 30}, "low"}
			if tc == "anonymous" {
				m.network = ""
			}
			if tc == "capacity" {
				rt.capacity = 31
			}
			if tc == "personal" {
				a := attempt{summary: summary{Node: 1, Device: "d", Band: "low", Source: "cdn", Network: "net"}}
				st := policyState{Recent: []routeSample{{Route: "direct", Score: 99, At: now.Unix() - 10}}}
				data, _ := json.Marshal(st)
				_, err := rt.db.Exec("INSERT INTO route_state VALUES(?,?,?,?,?)", rt.stateKey(&a), 1, "d", now.Unix()-10, string(data))
				mustOK(t, err)
			}
			a, vps := rt.pick(m, "cdn", now)
			switch tc {
			case "network", "device", "slot", "node":
				if !vps || a.Cold == nil || a.Cold.Scope != tc || a.Threshold != 85 || a.Reason != "cold" {
					t.Fatal(tc, a.summary)
				}
			case "capacity":
				if vps || a.Reason != "busy" {
					t.Fatal(a.summary)
				}
			default:
				if vps || a.Cold != nil {
					t.Fatal(a.summary)
				}
			}
		})
	}
}
func TestToleranceFromLongPlays(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Now()
	m := mediaContext{identity{Node: 1, Device: "a", network: "net"}, "low"}
	for i := 0; i < 6; i++ {
		m.Item = fmt.Sprint(i)
		a := watchFor(rt, m, at.Add(time.Duration(i)*3*time.Hour), 1800, .85)
		if a.Threshold != 85 {
			t.Fatal(a.summary)
		}
	}
	m.Item = "next"
	a, _ := rt.pick(m, "cdn", at.Add(18*time.Hour))
	if a.Tolerance.Long != 6 || a.Tolerance.Finished != 0 || a.Threshold != 76 || a.Tolerance.Startup != 10 {
		t.Fatal(a.summary)
	}
	st := rt.load(a.key)
	if st.tolerance(at.Add(32*24*time.Hour)).Long != 0 {
		t.Fatal("expired evidence")
	}
}
