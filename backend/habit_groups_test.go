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

func TestGradualNetworkLearning(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Now()
	a := &attempt{key: "new", summary: summary{Node: 1, Device: "d", Source: "src", Band: "high"}}
	sample := func(id string, score int, complete bool) habit {
		return habit{Item: id, At: now.Add(-time.Hour), Score: score, Complete: complete}
	}
	other := []habit{sample("a", 62, true), sample("b", 62, true), sample("c", 62, true)}
	cache := habitCache{{"src", "high"}: {{"old", other}, {"new", []habit{sample("x", 85, true), sample("y", 85, true), sample("z", 85, true)}}}}
	st := policyState{}
	check := func(want int, borrow bool) {
		mustOK(t, rt.borrowHabits(a, &st, now, cache))
		got, _, h := st.personalThreshold(0, now)
		if got != want || h.Inherited != borrow {
			t.Fatal(want, got, h)
		}
	}
	check(62, true)
	for i := 1; i <= 6; i++ {
		st.Habits = append(st.Habits, sample(string(rune('k'+i)), 72, false))
		check(62+i, true)
	}
	st.Failures = 2
	st.LastBad = now.Unix()
	check(73, true)
	st.Failures = 0
	for i := 1; i <= 3; i++ {
		st.Habits = append(st.Habits, sample(string(rune('d'+i)), 74, true))
		check(68+2*i, i < 3)
	}
	if len(st.Habits) != 9 {
		t.Fatal("leaked borrowed evidence")
	}
	st = policyState{}
	a.key = "old"
	check(85, true)
}
func TestHabitsCandidateCache(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	a := &attempt{summary: summary{Node: 1, Device: "d", Source: "src", Band: "high"}}
	cache := make(habitCache)
	_, err := rt.habitCandidates(a, now, cache)
	mustOK(t, err)
	raw, _ := json.Marshal(policyState{Group: playbackGroup{Source: "src", Band: "high"}})
	_, err = s.db.Exec("INSERT INTO route_state VALUES('k',1,'d',?,?)", now.Unix(), string(raw))
	mustOK(t, err)
	rows, err := rt.habitCandidates(a, now, cache)
	mustOK(t, err)
	if len(rows) != 0 {
		t.Fatal("cache miss")
	}
	rows, err = rt.habitCandidates(a, now, nil)
	mustOK(t, err)
	if len(rows) != 1 {
		t.Fatal("cache escaped profile")
	}
}

func TestSameTitlePrioritizesConfirmedCompletions(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Now()
	done := func(item string) habit { return habit{Item: item, Score: 62, Complete: true, At: now.Add(-time.Hour)} }
	cache := habitCache{{"src", "high"}: {{"a", []habit{done("1"), done("2"), done("3")}}, {"b", []habit{{Item: "2", Score: 80, At: now.Add(-8 * time.Minute)}}}}}
	a := attempt{key: "new", summary: summary{Node: 1, Device: "d", Source: "src", Band: "high"}}
	for _, v := range []habit{{Item: "1", Score: 72, At: now.Add(-5 * time.Minute)}, {Item: "1", Score: 88, Complete: true, At: now.Add(-time.Minute)}} {
		st := policyState{Habits: []habit{v}}
		mustOK(t, rt.borrowHabits(&a, &st, now, cache))
		floor, _, h := st.personalThreshold(0, now)
		if floor != 62 || h.Finished != 3 || h.Long != 0 || !h.Inherited {
			t.Fatal(floor, h)
		}
	}
}
