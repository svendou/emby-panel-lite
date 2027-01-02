package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTrafficHoursAndCompaction(t *testing.T) {
	s, _ := routingTest(t)
	now := time.Now().In(trafficZone)
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, trafficZone)
	hour := now.Hour()
	_, err := s.db.Exec(`INSERT INTO traffic_events(node_id,bytes,created_at) VALUES(1,11,?1),(1,17,?2),(1,32,datetime(?1,'-1 day'))`, midnight.UTC().Format(time.DateTime), now.UTC().Format(time.DateTime))
	mustOK(t, err)
	check := func(extra, requests int64) {
		t.Helper()
		tx, err := s.db.Begin()
		mustOK(t, err)
		defer tx.Rollback()
		v, err := readTrend(tx, now)
		mustOK(t, err)
		if len(v.Hourly) != hour+1 || v.Daily[5].GB != bytesToGB(32) || v.Daily[6].GB != v.Today || v.Today != bytesToGB(28+extra) {
			t.Fatalf("totals: %+v", v)
		}
		if v.LegacyGB != 0 || v.PartialRequests || v.Requests != requests || len(v.Intervals) != now.Hour()*12+now.Minute()/5+1 || v.Intervals[0] < bytesToGB(11) {
			t.Fatalf("intervals: %+v", v)
		}
		for i, x := range v.Hourly {
			want := int64(0)
			if i == 0 {
				want += 11
			}
			if i == hour {
				want += 17 + extra
			}
			if x != bytesToGB(want) {
				t.Fatal(i, x, want)
			}
		}
	}
	check(0, 2)
	_, err = compactTraffic(s.db, true)
	mustOK(t, err)
	check(0, 2)
	_, err = s.db.Exec("UPDATE traffic_size SET n=200000")
	mustOK(t, err)
	_, err = s.db.Exec("INSERT INTO traffic_events(node_id,bytes,created_at) VALUES(1,83,?)", now.UTC().Format(time.DateTime))
	mustOK(t, err)
	check(83, 3)
	mustOK(t, migrateRouting(s.db))
	check(83, 3)
	_, err = s.db.Exec("DELETE FROM nodes WHERE id=1")
	mustOK(t, err)
	var n int
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM traffic_intervals").Scan(&n))
	if n != 0 {
		t.Fatal("orphaned intervals")
	}
}
func TestTrafficBeijingBoundaries(t *testing.T) {
	s, _ := routingTest(t)
	_, err := s.db.Exec(`INSERT INTO traffic_events(node_id,bytes,created_at) VALUES
 (1,128,'2026-12-25 15:59:59'),(1,64,'2026-12-25 16:00:00'),
 (1,32,'2026-12-31 15:59:59'),(1,1,'2026-12-31 16:00:00'),(1,2,'2026-12-31 16:04:59'),
 (1,4,'2026-12-31 16:05:00'),(1,8,'2027-01-01 07:05:00'),(1,16,'2027-01-01 07:05:01')`)
	mustOK(t, err)
	tx, err := s.db.Begin()
	mustOK(t, err)
	defer tx.Rollback()
	now := time.Date(2027, 1, 1, 7, 5, 0, 0, time.UTC)
	v, err := readTrend(tx, now)
	mustOK(t, err)
	if v.Daily[0].GB != bytesToGB(64) || v.Daily[5].GB != bytesToGB(32) || v.Daily[6].Date != "2027-01-01" || v.Today != bytesToGB(15) || v.Requests != 4 || len(v.Intervals) != 182 || v.Intervals[0] != bytesToGB(3) || v.Intervals[1] != bytesToGB(4) || v.Intervals[181] != bytesToGB(8) || len(v.Hourly) != 16 {
		t.Fatal(v)
	}
	_, err = tx.Exec(`INSERT INTO traffic_hourly VALUES(1,'2026-12-31',16,20);
 INSERT INTO traffic_daily VALUES(1,'2026-12-31',21,5)`)
	mustOK(t, err)
	v, err = readTrend(tx, now)
	mustOK(t, err)
	if v.Intervals != nil || !v.PartialRequests || !v.PartialToday || v.LegacyGB != bytesToGB(1) || v.Hourly[0] != bytesToGB(27) || v.Today != bytesToGB(35) {
		t.Fatal(v)
	}
	_, err = tx.Exec("DELETE FROM traffic_hourly")
	mustOK(t, err)
	v, err = readTrend(tx, now)
	mustOK(t, err)
	if !v.PartialToday || !v.PartialRequests || v.LegacyGB != bytesToGB(21) || v.Today != bytesToGB(15) {
		t.Fatal(v)
	}
}
func TestOptionalTrafficBudget(t *testing.T) {
	s, rt := routingTest(t)
	b, err := loadBudget(s.db, time.Now())
	mustOK(t, err)
	if b.Quota != 0 {
		t.Fatal(b)
	}
	for _, input := range []budgetState{{Quota: 2000}, {Quota: 0.003}, {Quota: 1.25e9}, {}} {
		var got budgetState
		mustOK(t, json.Unmarshal([]byte(centerRequest(t, rt.budgetAPI, "PUT", "budget", input, 200)), &got))
		if input != got {
			t.Fatal(input, got)
		}
		mustOK(t, migrateRouting(s.db))
		again, err := loadBudget(s.db, time.Now())
		mustOK(t, err)
		if again != got {
			t.Fatal(again)
		}
	}
	centerRequest(t, rt.budgetAPI, "PUT", "budget", budgetState{Quota: -1}, 400)
}
func TestRetiredBudgetDoesNotOverrideRoutes(t *testing.T) {
	s, rt := routingTest(t)
	_, err := s.db.Exec("ALTER TABLE route_budget ADD COLUMN enabled INTEGER;ALTER TABLE route_budget ADD COLUMN price REAL;UPDATE route_budget SET quota=1,enabled=1,price=0.1")
	mustOK(t, err)
	mustOK(t, migrateRouting(s.db))
	mustOK(t, s.writeEntryTraffic(1, 2<<30, true, forceDirect))
	b, err := loadBudget(s.db, time.Now())
	mustOK(t, err)
	if b.Quota != 1 || b.Used != 2 {
		t.Fatal(b)
	}
	m := mediaContext{identity{Node: 1, Device: "tablet", Item: "show", network: "home"}, "low"}
	now := time.Now()
	a := watchFor(rt, m, now.Add(-600*time.Second), 180, 1)
	st := rt.load(a.key)
	st.ProbeAfter = now.Add(5 * time.Minute).Unix()
	mustOK(t, rt.updateRouteState(a.key, st))
	m.Item = "episode"
	picked, via := rt.pick(m, "cdn", now)
	if !via || picked.Reason != "blocked" {
		t.Fatal(picked.summary)
	}
	got := centerRequest(t, rt.simulateAPI, "POST", "simulate", scenario{Node: 1, Key: a.key}, 200)
	var result routeDecision
	mustOK(t, json.Unmarshal([]byte(got), &result))
	if result.Route != "vps" || result.Reason != "blocked" {
		t.Fatal(result)
	}
}

func TestTrafficLedgerSurvivesNodeRemoval(t *testing.T) {
	s, _ := routingTest(t)
	mustOK(t, s.writeEntryTraffic(1, 10*1024*1024*1024, true, forceDirect))
	read := func(today float64) {
		t.Helper()
		var out struct {
			Month, Today float64
			Budget       budgetState
		}
		mustOK(t, json.Unmarshal([]byte(request(t, s.traffic, "GET", "/api/traffic", "", 200)), &out))
		if out.Month != 10 || out.Month != out.Budget.Used || out.Today != today {
			t.Fatalf("%+v", out)
		}
	}
	read(10)
	_, err := s.db.Exec("DELETE FROM nodes WHERE id=1")
	mustOK(t, err)
	read(0)
}

func (s *Server) writeEntryTraffic(nodeID, bytes int64, media bool, mode strategy) error {
	bucket := time.Now().Unix() / trafficIntervalSeconds * trafficIntervalSeconds
	return s.commitTraffic(nodeID, []trafficDelta{{bucket, bytes, 1}}, media, mode)
}
