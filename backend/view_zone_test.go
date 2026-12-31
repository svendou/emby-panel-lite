package main

import (
	"context"
	"testing"
	"time"
)

func TestViewZoneBoundaries(t *testing.T) {
	old := viewZone
	defer func() { viewZone = old }()
	for _, bad := range []string{"Local", "../UTC", "Bogus/Location", "/etc/localtime"} {
		if _, err := routingZone(bad); err == nil {
			t.Fatal(bad)
		}
	}
	for _, tc := range []struct {
		zone       string
		month      time.Month
		day, hours int
	}{
		{"", 3, 8, 24}, {"UTC", 3, 8, 24}, {"Asia/Kathmandu", 3, 8, 24},
		{"America/New_York", 3, 8, 23}, {"America/New_York", 11, 1, 25},
	} {
		zone, err := routingZone(tc.zone)
		mustOK(t, err)
		viewZone = zone
		noon := time.Date(2026, tc.month, tc.day, 12, 0, 0, 0, zone)
		today := localDay(noon)
		if dayStart(today+1)-dayStart(today) != int64(tc.hours*3600) || nextClean(noon).Unix() != dayStart(today+1) || slot(noon) != 12 {
			t.Fatal(tc)
		}
		if tc.zone == "" && zone.String() != defaultZone {
			t.Fatal(zone)
		}
		s, rt := routingTest(t)
		tx, err := s.db.Begin()
		mustOK(t, err)
		v := summary{Route: "direct", Node: 1}
		for i, at := range []int64{dayStart(today-5) - 1, dayStart(today - 5), dayStart(today), dayStart(today+1) - 1, dayStart(today + 1)} {
			mustOK(t, recordResult(tx, int64(i+1), time.Unix(at, 0), v, 0))
		}
		mustOK(t, tx.Commit())
		report, err := rt.analyze(context.Background(), resultFilter{node: 1}, noon.AddDate(0, 0, 1))
		mustOK(t, err)
		if report.Direct.Plays != 4 || report.Days[0].Direct.Plays != 1 || report.Days[5].Direct.Plays != 2 || report.Days[6].Direct.Plays != 1 {
			t.Fatal(tc, report)
		}
	}
}
func TestViewZoneLearningIsolation(t *testing.T) {
	old := viewZone
	defer func() { viewZone = old }()
	s, rt := routingTest(t)
	now := time.Now()
	a := attempt{key: "key", summary: summary{Slot: 2}}
	_, err := s.db.Exec("INSERT INTO route_days VALUES(?,?,1,'a',5,3)", a.historyKey(), localDay(now))
	mustOK(t, err)
	viewZone = time.UTC
	parts, err := readPeriods(rt.db, a.key, localDay(now))
	mustOK(t, err)
	if len(parts[1]) != 0 {
		t.Fatal("slot contamination")
	}
	st := policyState{Habits: []habit{{Item: "i", Complete: true}}, Failures: 2, Risk: true, Pending: []pendingWatch{{}}}
	st.useZone()
	if len(st.Habits) != 1 || st.Failures != 2 || st.Risk || len(st.Pending) > 0 {
		t.Fatal(st)
	}
}
