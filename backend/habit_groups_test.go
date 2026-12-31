package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestNamedCDNGroups(t *testing.T) {
	for _, pair := range [][2]string{{"edge01.cf.example.com", "edge-22.cf.example.com"}, {"CDN23.a.example.org.", "cdn9.a.example.org"}} {
		if sourceHost(pair[0]) != sourceHost(pair[1]) {
			t.Fatal(pair)
		}
	}
	for _, pair := range [][2]string{{"edge01.com", "edge02.com"}, {"hk.example.org", "us.example.org"}, {"edge1.cf.example.org", "edge1.direct.example.org"}, {"01.example.com", "02.example.com"}, {"192.0.2.1", "192.0.2.2"}} {
		if sourceHost(pair[0]) == sourceHost(pair[1]) {
			t.Fatal(pair)
		}
	}
}
func TestBorrowingIsolation(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	add := func(k, device, src, band string, titles ...string) {
		st := policyState{Failures: 4, ProbeAfter: now.Add(time.Hour).Unix(), Group: playbackGroup{Source: src, Band: band, Network: k}}
		for _, item := range titles {
			st.Habits = append(st.Habits, habit{Item: item, Complete: true, Score: 63, At: now.Add(-time.Hour)})
		}
		raw, _ := json.Marshal(st)
		_, err := s.db.Exec("INSERT INTO route_state VALUES(?,1,?,?,?)", k, device, now.Unix(), string(raw))
		mustOK(t, err)
	}
	add("office", "a", "src", "high", "1", "2")
	add("other", "b", "src", "high", "3")
	add("low", "a", "src", "low", "3")
	add("wrong", "a", "other", "high", "3")
	add("repeat", "a", "src", "high", "1")
	a := attempt{key: "mobile", summary: summary{Node: 1, Device: "a", Band: "high", Source: "src", Network: "mobile"}}
	check := func(want int) {
		st := policyState{}
		mustOK(t, rt.inheritHabits(&a, &st, now))
		a.describe(&st, now)
		if a.Threshold != want || a.ProbeAfter != 0 || len(st.Habits) != 0 || a.Tolerance.Inherited != (want == 63) {
			t.Fatal(a.summary)
		}
	}
	check(85)
	add("home", "a", "src", "high", "3")
	check(63)
	add("mobile", "a", "src", "high")
	profile := deviceProfile{Node: 1, Device: "a"}
	mustOK(t, rt.profileGroups(&profile, now))
	for _, g := range profile.Groups {
		if g.Key == "mobile" && (!g.Tolerance.Inherited || g.Threshold != 63) {
			t.Fatal(g)
		}
	}
	mustOK(t, rt.reset(1, "a"))
	check(85)
}
