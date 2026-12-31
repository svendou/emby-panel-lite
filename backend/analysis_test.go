package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAnalysisSwitch(t *testing.T) {
	_, rt := routingTest(t)
	at := time.Now().Add(-time.Hour)
	m := mediaContext{identity{Node: 1, Device: "abc", Item: "private_title", network: "net", Variant: "v", Session: "1"}, "low"}
	watchFor(rt, m, at, 180, .85)
	m.Session = "2"
	relay, _ := rt.pick(m, "cdn", at.Add(190*time.Second))
	relay.meter.add(at, 17000)
	relay.meter.add(at.Add(15*time.Second), 500)
	watchFor(rt, m, at.Add(190*time.Second), 180, 1)
	query := func(sec int) routingAnalysis {
		x, err := rt.analyze(context.Background(), resultFilter{}, at.Add(time.Duration(sec)*time.Second))
		mustOK(t, err)
		return x
	}
	x := query(430)
	if x.Direct.Plays != 1 || x.Relay.Pending != 1 || x.Relay.Verified != 0 || x.Relay.Pairs != 0 || x.Relay.Bytes != 17500 {
		t.Fatal(x)
	}
	x = query(431)
	if x.Relay.Pending != 0 || x.Relay.Verified != 1 || x.Relay.Helped != 1 || x.Relay.Pairs != 1 || x.Relay.Gain != x.Relay.Score-40 || len(x.Groups) != 1 {
		t.Fatal(x)
	}
	m.Session = "3"
	rt.pick(m, "cdn", at.Add(385*time.Second))
	x = query(440)
	if x.Relay.Helped != 0 || x.Relay.Reopened != 1 || x.Relay.Verified != 1 || x.Relay.Pairs != 0 || x.Relay.Gain != 0 {
		t.Fatal(x)
	}
	path := fmt.Sprintf("/api/routing/analysis?group=%d", x.Groups[0].ID)
	raw := request(t, rt.analysisAPI, "GET", path, "", 200)
	if !strings.Contains(raw, "reopened") || strings.Contains(raw, "private_title") || !strings.Contains(raw, "Facts") {
		t.Fatal(raw)
	}
	mustOK(t, rt.reset(1, "abc"))
	if query(440).Relay.Plays != 0 || strings.TrimSpace(request(t, rt.analysisAPI, "GET", path, "", 200)) != "[]" {
		t.Fatal("reset")
	}
}

func TestAnalysisWindowAndGroups(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	first := dayStart(localDay(now) - 6)
	tx, err := s.db.Begin()
	mustOK(t, err)
	defer tx.Rollback()
	v := summary{Route: "vps", Node: 1, Device: "a", Network: "net", Source: "src", Band: "medium", Reason: "retry"}
	v.Score = 90
	for i, g := range []string{"strong", "effective", "flat", "failed", "worse", "below_target", "slight", "reopened", "insufficient", ""} {
		v.Effect = &switchResult{Grade: g, Gain: 3}
		if g == "" {
			v.Effect = nil
		}
		mustOK(t, recordResult(tx, int64(i), time.Unix(first, 0), v, 1024))
	}
	v.Isolated = true
	mustOK(t, recordResult(tx, 15, time.Unix(first+86400, 0), v, 1024))
	v.Isolated = false
	v.LogOnly = true
	mustOK(t, recordResult(tx, 16, now, v, 1024))
	v.LogOnly = false
	v.Route = "direct"
	v.Provisional = true
	for _, at := range []int64{first - 1, first, now.Unix() + 3600} {
		mustOK(t, recordResult(tx, 25, time.Unix(at, 0), v, 1024))
	}
	v.Route = "vps"
	v.Band = "high"
	for i := 0; i < 11; i++ {
		v.Device = fmt.Sprint(i)
		mustOK(t, recordResult(tx, int64(i+30), now, v, 0))
	}
	mustOK(t, tx.Commit())
	run := func(q string) { _, err := s.db.Exec(q); mustOK(t, err) }
	run("INSERT INTO route_devices VALUES(1,'a','Living Room','auto')")
	read := func(params string) routingAnalysis {
		raw := request(t, rt.analysisAPI, "GET", "/api/routing/analysis?"+params, "", 200)
		var x routingAnalysis
		mustOK(t, json.Unmarshal([]byte(raw), &x))
		return x
	}
	x := read("node=1")
	r := x.Relay
	if x.Direct.Plays != 1 || x.Direct.Scored != 0 || x.Direct.Bytes != 0 || r.Plays != 22 || r.Scored != 11 || r.Verified != 8 || r.Helped != 2 || r.Pairs != 7 || r.Gain != 21 || r.Insufficient != 1 || r.Isolated != 1 || r.Reopened != 1 || x.Reasons["retry"] != 22 {
		t.Fatal(x)
	}
	if x.Days[0].Relay.Plays != 10 || x.Days[1].Relay.Isolated != 1 || len(x.Groups) != 10 || !x.More || x.Groups[0].Device != "a" || x.Groups[0].Bytes != 11264 {
		t.Fatal(x)
	}
	if len(read("page=1").Groups) != 2 || len(read("search=living&band=medium").Groups) != 1 || len(read("band=high&search=room").Groups) != 0 || read("node=2").Relay.Plays != 0 {
		t.Fatal("filter")
	}
	request(t, rt.analysisAPI, "POST", "/api/routing/analysis", "", 405)
	request(t, rt.analysisAPI, "GET", "/api/routing/analysis?node=-1", "", 400)
	run("UPDATE node_entries SET policy='vps'")
	if read("").Relay.Plays > 0 {
		t.Fatal("fixed route escaped scope")
	}
	run("UPDATE node_entries SET policy='smart'")
	mustOK(t, rt.clean(context.Background()))
	var n int
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM route_results WHERE at<?", first).Scan(&n))
	if n != 0 || read("").Relay.Plays != 22 {
		t.Fatal("retention")
	}
	run("UPDATE nodes SET target_url='https://new.test'")
	if read("").Relay.Plays > 0 {
		t.Fatal("source reset")
	}
}

type countingDays struct {
	*sql.DB
	queries int
}

func (d *countingDays) Query(query string, args ...any) (*sql.Rows, error) {
	d.queries++
	return d.DB.Query(query, args...)
}
func TestPeriodSingleRead(t *testing.T) {
	s, _ := routingTest(t)
	db := &countingDays{DB: s.db}
	_, err := db.Exec("INSERT INTO route_days VALUES('k/2',10,1,'d',2,1),('k/2/loading',10,1,'d',2,0),('k/2',3,1,'d',3,1),('k/4',10,1,'d',8,1)")
	mustOK(t, err)
	var st policyState
	mustOK(t, st.learnPeriod(db, &attempt{key: "k", summary: summary{Slot: 2}}, 10))
	if db.queries != 1 || st.Days != 2 || st.Total != 7 || st.Weight != 4 || st.Decayed != 2 || !st.Risk {
		t.Fatal(db.queries, st)
	}
}

func BenchmarkColdDecode(b *testing.B) {
	v := storedPlay{summary: summary{Decision: &routeDecision{Steps: []string{"better", "busy"}}, Device: "demo", Source: "cdn", Route: "direct", Band: "high"}, Title: "example"}
	raw, _ := json.Marshal(v)
	b.Run("full", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var row storedPlay
			if err := json.Unmarshal(raw, &row); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("projected", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var row coldSample
			if err := json.Unmarshal(raw, &row); err != nil {
				b.Fatal(err)
			}
		}
	})
}
