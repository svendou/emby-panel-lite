package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTrafficHoursAndCompaction(t *testing.T) {
	s, _ := routingTest(t)
	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	hour := now.Hour()
	_, err := s.db.Exec(`INSERT INTO traffic_events(node_id,bytes,created_at) VALUES(1,11,?1||' 00:00:00'),(1,17,?2),(1,32,datetime(?1,'-1 day'));
 `, date, now.Format("2006-01-02 15:04:05"))
	mustOK(t, err)
	check := func(extra int64) {
		t.Helper()
		var v struct {
			Today, Unassigned float64
			Hourly            []float64
			Daily             []struct{ GB float64 }
		}
		mustOK(t, json.Unmarshal([]byte(request(t, s.traffic, "GET", "/api/traffic", "", 200)), &v))
		if len(v.Hourly) != hour+1 || len(v.Daily) != 7 || v.Daily[5].GB != bytesToGB(32) || v.Daily[6].GB != v.Today || v.Today != bytesToGB(28+extra) || v.Unassigned != 0 {
			t.Fatalf("%+v", v)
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
	check(0)
	_, err = compactTraffic(s.db, true)
	mustOK(t, err)
	check(0)
	_, err = s.db.Exec("UPDATE traffic_size SET n=200000")
	mustOK(t, err)
	mustOK(t, s.writeTraffic(1, 83, false))
	check(83)
	mustOK(t, migrateRouting(s.db))
	check(83)
	_, err = s.db.Exec("DELETE FROM traffic_hourly WHERE day=?", date)
	mustOK(t, err)
	var legacy struct{ Unassigned float64 }
	mustOK(t, json.Unmarshal([]byte(request(t, s.traffic, "GET", "/api/traffic", "", 200)), &legacy))
	if legacy.Unassigned != bytesToGB(111) {
		t.Fatal(legacy)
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
	mustOK(t, s.writeTraffic(1, 2<<30, true))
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
	mustOK(t, s.writeTraffic(1, 10*1024*1024*1024, true))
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
