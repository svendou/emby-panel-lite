package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"
)

func routingTest(t *testing.T) (*Server, *router) {
	t.Helper()
	s := testPanel(t)
	_, err := s.db.Exec("INSERT INTO nodes(name,target_url) VALUES('test','https://example.test')")
	mustOK(t, err)
	mustOK(t, migrate(s.db))
	_, err = s.db.Exec("UPDATE node_entries SET policy='smart' WHERE node_id=1")
	mustOK(t, err)
	rt, err := newRouter(s.db)
	mustOK(t, err)
	s.smart = rt
	return s, rt
}
func TestRoutingExternal(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "Sessions") {
			w.WriteHeader(204)
			return
		}
		if strings.Contains(r.URL.Path, "PlaybackInfo") {
			fmt.Fprint(w, `{"PlaySessionId":"a","MediaSources":[{"Id":"cut","Bitrate":80000000,"RunTimeTicks":20000000000,"DirectStreamUrl":"https://bj-01.example.org/file?token=private"}]}`)
			return
		}
		http.Redirect(w, r, "https://bj-02.example.org/movie?key=private", 302)
	}, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(206); fmt.Fprint(w, "via VPS") })
	var err error
	s.smart, err = newRouter(s.db)
	mustOK(t, err)
	_, err = s.db.Exec("UPDATE node_entries SET full_proxy=0,policy='smart'")
	mustOK(t, err)
	info := request(t, s.fixtureMedia, "POST", "https://nabcdef1.example.test/Items/7/PlaybackInfo?DeviceId=secretDevice", "{}", 200)
	var data struct {
		MediaSources []struct{ DirectStreamUrl string }
	}
	mustOK(t, json.Unmarshal([]byte(info), &data))
	link := data.MediaSources[0].DirectStreamUrl
	for range 3 {
		w := getMedia(t, s, link, "bytes=0-4095", 302)
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("cache")
		}
	}
	if len(s.smart.active) != 1 || s.smart.active[0].Band != "high" || s.smart.active[0].q.duration != 2000 || s.smart.active[0].TargetMbps != 80 {
		t.Fatal("Range aggregation", s.smart.active)
	}
	for _, action := range []string{"", "/Stopped"} {
		request(t, s.fixtureMedia, "POST", "https://nabcdef1.example.test/Sessions/Playing"+action, `{"DeviceId":"secretDevice","ItemId":"7","PlaySessionId":"a","Failed":true}`, 204)
	}
	if len(s.smart.active) != 0 {
		t.Fatal("stale lock")
	}
	body := request(t, s.smart.api, "GET", "/api/routing", "", 200)
	if strings.Contains(body, "private") || strings.Contains(body, "secretDevice") || !strings.Contains(body, "failed") {
		t.Fatal(body)
	}
	if w := getMedia(t, s, link, "bytes=0-4095", 206); w.Body.String() != "via VPS" {
		t.Fatal(w.Body)
	}
	getMedia(t, s, "https://nabcdef1.example.test/Videos/8/stream?DeviceId=secretDevice&PlaySessionId=b", "", 302)
}
func TestRouteWindows(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Date(2026, 12, 27, 20, 0, 0, 0, viewZone)
	id := identity{Node: 1, Device: "device", Item: "episode"}
	pick := func(band string, at time.Time) *attempt {
		a, _ := rt.pick(mediaContext{id, band}, "cdn", at)
		return a
	}
	for day := 0; day < 2; day++ {
		for i := 0; i < 3-day; i++ {
			t0 := now.AddDate(0, 0, day).Add(time.Duration(i) * 11 * time.Minute)
			id.Item = fmt.Sprint(day, i)
			a := pick("high", t0)
			a.q.failed = true
			if a.Route != "direct" {
				t.Fatal("premature relay")
			}
			rt.finish(a, t0)
		}
	}
	next := now.AddDate(0, 0, 1).Add(23 * time.Minute)
	id.Item = "new"
	if a := pick("low", next); a.Route != "direct" {
		t.Fatal("mixed bitrate")
	} else {
		rt.finish(a, next)
	}
	a := pick("high", next)
	if a.Route != "vps" || !a.Risk || a.Days != 2 || a.Total != 5 {
		t.Fatalf("%+v", a)
	}
	rt.finish(a, next)
	id.Item = "morning"
	morning := next.Add(12 * time.Hour)
	if a := pick("high", morning); a.Route != "direct" || a.Slot != 8 {
		t.Fatal(a)
	} else {
		rt.finish(a, morning)
	}
	id.Item = "probe"
	probeAt := time.Unix(a.ProbeAfter, 0)
	a = pick("high", probeAt)
	if a.Reason != "probe" || a.Route != "direct" {
		t.Fatal(a)
	}
	a.q.failed = true
	rt.finish(a, probeAt)
	st := rt.load(a.key)
	if st.ProbeAfter-probeAt.Unix() != 2700 {
		t.Fatal(st)
	}
	id.Item = "retry"
	recoverAt := time.Unix(st.ProbeAfter, 0)
	a = pick("high", recoverAt)
	if !a.probe {
		t.Fatal("probe starved")
	}
	for i := 0; i <= 6; i++ {
		k := "progress"
		if i == 0 {
			k = "start"
		}
		rt.report(id, observation{kind: k, valid: true, position: float64(i * 10), rate: 1}, recoverAt.Add(time.Duration(i)*time.Second*10))
	}
	rt.finish(a, recoverAt.Add(time.Minute))
	if st = rt.load(a.key); st.Risk || st.ProbeAfter != 0 {
		t.Fatal(st)
	}
	mustOK(t, rt.reset(1, "device"))
	if rt.load(a.key).Total != 0 {
		t.Fatal("reset")
	}
}
func TestQualityIsolation(t *testing.T) {
	var q quality
	start := time.Now()
	step := func(s int, p float64, paused, seek bool) {
		kind := "progress"
		if s == 0 {
			kind = "start"
		}
		q.update(observation{kind: kind, valid: true, position: p, paused: paused, seek: seek, rate: 1}, start.Add(time.Duration(s)*time.Second))
	}
	step(0, 0, false, false)
	step(10, 10, false, false)
	step(22, 20, false, false)
	step(30, 30, false, false)
	if q.smooth() != 1 || q.assess(rulesFor("high")).Status != "unknown" || q.assess(rulesFor("low")).Status != "healthy" {
		t.Fatal(q)
	}
	step(40, 30, true, false)
	step(50, 30, false, false)
	step(60, 600, false, true)
	step(65, 601, false, false)
	if q.stalled || q.seek != 5 || q.samples != 3 {
		t.Fatal(q)
	}
	step(75, 601, false, false)
	step(85, 601, false, false)
	if !q.stalled || q.assess(rulesFor("low")).Status != "degraded" {
		t.Fatal(q)
	}
	step(95, 611, false, false)
	step(105, 621, false, false)
	if q.stalled {
		t.Fatal(q)
	}
}
func TestBoundedLearning(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Now()
	u, _ := url.Parse("https://cn-01.example.org/video")
	if rt.source(u) == rt.source(&url.URL{Scheme: "https", Host: "other.test"}) {
		t.Fatal("merged origins")
	}
	for i := range 50000 {
		rt.report(identity{Node: 1, Device: "device", Item: fmt.Sprint(i)}, observation{kind: "start"}, now)
	}
	if len(rt.active) != maxActive {
		t.Fatal(len(rt.active))
	}
	rt.expire(now.Add(3 * time.Minute))
	if len(rt.active) != 0 || len(rt.replays) != 0 {
		t.Fatal("retained sessions")
	}
	var stats runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&stats)
	t.Logf("50000 starts, active=%d, heap after GC=%d", len(rt.active), stats.HeapAlloc)
}
func TestTrafficRetention(t *testing.T) {
	s, rt := routingTest(t)
	_, err := s.db.Exec(`WITH RECURSIVE counter(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM counter WHERE x<200005)
 INSERT INTO traffic_events(node_id,bytes) SELECT 1,10 FROM counter`)
	mustOK(t, err)
	var n int
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM traffic_events").Scan(&n))
	if n != 200000 {
		t.Fatal(n)
	}
	_, err = s.db.Exec("UPDATE traffic_events SET created_at=datetime('now','-91 days') WHERE id<=1500")
	mustOK(t, err)
	_, err = s.db.Exec("UPDATE traffic_events SET created_at=datetime('now','-200 days') WHERE id=1")
	mustOK(t, err)
	// Bulk fixture bypasses writeTraffic. Seed the corresponding month ledger.
	_, err = s.db.Exec("UPDATE traffic_month SET bytes=1985050 WHERE month=strftime('%Y-%m','now')")
	mustOK(t, err)
	done := make(chan bool)
	go func() {
		for range 100 {
			s.recordTraffic(1, 10, true)
		}
		close(done)
	}()
	mustOK(t, rt.clean(context.Background()))
	<-done
	mustOK(t, rt.clean(context.Background()))
	var v struct {
		Requests     int
		Today, Month float64
		Daily        []struct{ GB float64 }
	}
	mustOK(t, json.Unmarshal([]byte(request(t, s.traffic, "GET", "/api/traffic", "", 200)), &v))
	if v.Requests != 198605 || v.Today != bytesToGB(1986050) || v.Month != v.Today || v.Daily[6].GB != v.Today {
		t.Fatal(v)
	}
	mustOK(t, s.db.QueryRow("SELECT n FROM traffic_size").Scan(&n))
	size, used, err := databaseSize(s.db)
	mustOK(t, err)
	t.Logf("200005 + 100 writes, detail=%d size=%d used=%d", n, size, used)
	var old int
	mustOK(t, s.db.QueryRow("SELECT sum(requests) FROM traffic_daily WHERE day<date('now')").Scan(&old))
	if n > 180000 || old != 1499 {
		t.Fatal(n, old)
	}
}

func TestDailyRetentionBoundary(t *testing.T) {
	s, rt := routingTest(t)
	for _, age := range []int{179, 180} {
		_, err := s.db.Exec("INSERT INTO traffic_daily VALUES(1,date('now',?),10,1)", fmt.Sprintf("-%d days", age))
		mustOK(t, err)
		_, err = s.db.Exec("INSERT INTO route_days VALUES('source',?,1,'d',1,1)", localDay(time.Now())-int64(age))
		mustOK(t, err)
	}
	mustOK(t, rt.clean(context.Background()))
	for _, table := range []string{"traffic_daily", "route_days"} {
		var n int
		mustOK(t, s.db.QueryRow("SELECT count(*) FROM "+table).Scan(&n))
		if n != 1 {
			t.Fatal(table, n)
		}
	}
}
