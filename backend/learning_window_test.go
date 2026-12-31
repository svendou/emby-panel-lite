package main

import (
	"testing"
	"time"
)

func TestCompletedReplaySurvivesExpiry(t *testing.T) {
	for _, gap := range []int{45, 60, 61, 90, 179, 180, 200} {
		s, rt := routingTest(t)
		m := mediaContext{identity{Node: 1, Device: "a", Item: "episode", Session: "one", duration: 180, network: "net"}, "low"}
		start := time.Now().Add(-time.Hour)
		a := watchFor(rt, m, start, 180, 1)
		now := start.Add(time.Duration(180+gap) * time.Second)
		rt.expire(now)
		if gap == 179 {
			var err error
			rt, err = newRouter(s.db)
			mustOK(t, err)
		}
		m.Session = "two"
		b, relay := rt.pick(m, "cdn", now)
		st := rt.load(a.key)
		if relay || b.QuickReplay || len(st.Habits) != 1 || !st.Habits[0].Complete {
			t.Fatal(gap, b.summary, st.Habits)
		}
	}
}

func TestFaultPressureWithoutAmnesia(t *testing.T) {
	now := time.Now()
	st := policyState{}
	for _, title := range []string{"a", "b", "c"} {
		st.Habits = append(st.Habits, habit{Item: title, Complete: true, Score: 60, At: now.Add(-time.Hour)})
	}
	a := &attempt{summary: summary{Route: "direct"}}
	check := func(at time.Time, want int) {
		score, _, h := st.personalThreshold(0, at)
		if score != want || h.Finished != 3 {
			t.Fatalf("got %d (%+v), want %d", score, h, want)
		}
	}
	for _, status := range []string{"suspected_stall", loadingStatus, "failed", "degraded"} {
		v := summary{estimate: estimate{Status: status}}
		st.update(a, v, v.bad(), now)
		st.learn(a, v, now, 0)
		if status == "degraded" {
			check(now, 65)
		} else {
			check(now, 60)
		}
	}
	check(now.Add(2*time.Hour), 60)
	st.update(a, summary{estimate: estimate{Status: "healthy"}}, false, now.Add(time.Minute))
	check(now.Add(time.Minute), 60)
}
