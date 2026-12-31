package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRouteQualityWindows(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Date(2026, 11, 21, 21, 0, 0, 0, viewZone)
	a, b := rt.hash("a"), rt.hash("b")
	v := summary{Node: 1, Route: "direct", Device: "private-device", Source: a, Threshold: 60, Band: "medium"}
	v.Score = 65
	save := func(start time.Time) {
		v.At = start.Unix()
		mustOK(t, rt.saveObservation(v, start.Add(90*time.Minute)))
	}
	report := func(period, src string) qualityReport {
		q, err := rt.qualityReport(context.Background(), 1, period, src, now)
		mustOK(t, err)
		return q
	}
	for i := 0; i < 3; i++ {
		save(now.AddDate(0, 0, -i-1))
	}
	save(now.Add(-2 * time.Hour))
	v.LogOnly = true
	save(now.Add(-4 * time.Hour))
	v.LogOnly = false
	v.Provisional = true
	save(now.Add(-5 * time.Hour))
	v.Provisional = false
	v.Threshold = 85
	save(now.AddDate(0, 0, -7))
	v.Band = "unknown"
	save(now.AddDate(0, 0, -29))
	save(now.AddDate(0, 0, -30))
	v.Source = b
	save(now.AddDate(0, 0, -1))
	q := report("7d", a)
	l := q.Lines["direct"]
	if len(q.Sources) != 2 || q.Slot != 20 || l.Total.Plays != 6 || l.Total.Scored != 4 || l.Total.Passed != 4 || l.Periods[3]["medium"].Plays != 4 || l.Current["medium"].Scored != 3 || q.Advice["medium"] != "qualified" {
		t.Fatal(q, l)
	}
	if report("24h", a).Lines["direct"].Total.Plays != 3 || report("7d", "").Advice["medium"] != "source" {
		t.Fatal("window/source")
	}
	l = report("30d", a).Lines["direct"]
	if l.Total.Plays != 8 || l.Total.Passed != 4 || l.Total.Targets != 6 || l.Periods[3]["unknown"] != nil {
		t.Fatal(l)
	}
	_, err := s.db.Exec("UPDATE playback_attempts SET summary=json_set(summary,'$.Phase','switched')")
	mustOK(t, err)
	mustOK(t, migrateRouting(s.db))
	if report("7d", a).Lines["direct"].Total.Plays != 6 {
		t.Fatal("duplicated")
	}
	_, err = s.db.Exec("UPDATE node_entries SET policy='vps'")
	mustOK(t, err)
	if report("7d", a).Lines["direct"].Total.Plays != 0 {
		t.Fatal("fixed node visible")
	}
	_, err = s.db.Exec("UPDATE node_entries SET policy='smart'")
	mustOK(t, err)
	mustOK(t, rt.reset(1, v.Device))
	if len(report("7d", "").Sources) != 0 {
		t.Fatal("reset")
	}
}

func TestRouteQualityAdvice(t *testing.T) {
	for i, want := range []int{0, 0, 0, 1, 1, 2, 2, 2, 2, 3, 3, 4} {
		if qualityPeriod(i*2) != want {
			t.Fatal(i)
		}
	}
	d := &qualityCount{Scored: 3, Targets: 3, Target: 255, Score: 240}
	v := &qualityCount{Scored: 3, Targets: 3, Target: 255, Score: 270}
	a, b, ab := map[string]bool{"a": true}, map[string]bool{"b": true}, map[string]bool{"a": true, "b": true}
	compare := func(dd, vd map[string]bool) string { d.devices, v.devices = dd, vd; return qualityAdvice(d, v) }
	if compare(a, b) != "devices" || compare(ab, ab) != "better" || compare(a, a) != "better" || qualityAdvice(d, nil) != "few_relay" {
		t.Fatal("evidence")
	}
	v.Score--
	if compare(a, a) != "close" {
		t.Fatal("gain")
	}
	v.Score = 254
	if compare(a, a) != "below" {
		t.Fatal("target")
	}
	d.Score = 255
	if qualityAdvice(d, nil) != "qualified" {
		t.Fatal("qualified")
	}
}

func TestRouteQualityAPI(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	m := mediaContext{identity{Node: 1, Device: "secret-device", Item: "private-title", Session: "1"}, "low"}
	watchFor(rt, m, now.Add(-time.Hour), 180, 1)
	var q qualityReport
	raw := request(t, rt.qualityAPI, "GET", "/api/routing/quality?node=1", "", 200)
	mustOK(t, json.Unmarshal([]byte(raw), &q))
	if q.Lines["direct"].Total.Scored != 1 || strings.Contains(raw, "secret-device") || strings.Contains(raw, "private-title") || strings.Contains(raw, "cdn") {
		t.Fatal(raw)
	}
	for _, params := range []string{"node=-1", "node=1&source=example.org", "source=" + rt.hash("a"), "period=bad", "period=7d&period=30d"} {
		request(t, rt.qualityAPI, "GET", "/api/routing/quality?"+params, "", 400)
	}
	request(t, rt.qualityAPI, "POST", "/api/routing/quality", "", 405)
	_, err := s.db.Exec("UPDATE nodes SET target_url='https://new.example.org'")
	mustOK(t, err)
	var count int
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM route_quality").Scan(&count))
	if count != 0 {
		t.Fatal("source reset")
	}
}

func TestRouteQualityMigrationAndExpiry(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	v := summary{Node: 1, Route: "direct", Source: rt.hash("origin"), Band: "low", Device: "anon", Threshold: 60}
	v.Score = 65
	// Simulate an installation with legacy playback snapshots only.
	_, err := s.db.Exec("DROP TRIGGER quality_observation;DROP TRIGGER quality_result;DROP TRIGGER reset_quality;DROP TRIGGER delete_quality;DROP TABLE route_quality")
	mustOK(t, err)
	for _, start := range []time.Time{now.Add(-time.Hour), now.Add(-25 * time.Hour)} {
		v.At = start.Unix()
		mustOK(t, rt.saveObservation(v, start.Add(time.Minute)))
	}
	mustOK(t, migrateRouting(s.db))
	mustOK(t, migrateRouting(s.db))
	q, err := rt.qualityReport(context.Background(), 1, "7d", "", now)
	mustOK(t, err)
	if q.Lines["direct"].Total.Passed != 1 {
		t.Fatal("backfill")
	}
	for _, day := range []int64{29, 30} {
		v.At = dayStart(localDay(now) - day)
		mustOK(t, rt.saveObservation(v, time.Unix(v.At+300, 0)))
	}
	mustOK(t, rt.clean(context.Background()))
	var n int
	// System SQLite tools predating 3.38 must still be able to parse the schema.
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='trigger' AND name LIKE 'quality_%' AND instr(sql,'->')>0").Scan(&n))
	if n != 0 {
		t.Fatal("incompatible JSON operator in persistent schema")
	}
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM route_quality").Scan(&n))
	if n != 2 {
		t.Fatal(n)
	}
}
