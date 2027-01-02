package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBillingUpgrade(t *testing.T) {
	s, _ := routingTest(t)
	tx, err := s.db.Begin()
	mustOK(t, err)
	defer tx.Rollback()
	_, err = tx.Exec(`DROP TRIGGER cleanup_node_month;
 DROP TABLE traffic_node_month; DROP TABLE traffic_month;
 ALTER TABLE traffic_month_utc RENAME TO traffic_month;
 INSERT INTO traffic_month VALUES ('2026-12',512),('2027-01',100);
 INSERT INTO traffic_events(node_id,bytes,created_at) VALUES
 (1,1000,'2026-12-31 15:59:59'),(1,5,'2026-12-31 16:00:00'),(1,9,'2027-01-01 00:01:00');
 INSERT INTO traffic_daily VALUES(1,'2026-12-31',75,6),(1,'2027-01-01',30,1);
 INSERT INTO traffic_hourly VALUES(1,'2026-12-31',15,10),(1,'2026-12-31',16,20);
 INSERT INTO traffic_intervals VALUES(1,unixepoch('2026-12-31 22:00:00'),40,2),(1,unixepoch('2027-01-01 07:00:00'),30,1);
 UPDATE nodes SET traffic_gb=12;`)
	mustOK(t, err)
	now := time.Date(2027, 1, 2, 1, 0, 0, 0, time.UTC)
	for range 2 {
		mustOK(t, migrateTrafficBilling(tx, now))
		b, err := loadBudget(tx, now)
		mustOK(t, err)
		summary, err := readTrafficSummary(tx, now, trafficTrend{}, b)
		mustOK(t, err)
		rec := summary.ByNode[1]
		if b.Used != bytesToGB(165) || rec.Month != bytesToGB(104) || summary.OtherMonth != bytesToGB(61) || summary.Total != 12 || !rec.Partial || !summary.PartialMonth {
			t.Fatal(b, summary)
		}
	}
}

func TestBillingNewYearStream(t *testing.T) {
	s, _ := routingTest(t)
	before := time.Date(2026, 12, 31, 15, 59, 59, 0, time.UTC)
	after := before.Add(time.Second)
	m := responseTraffic{server: s, node: 1, mode: forceRelay, media: true}
	m.add(before, 30)
	m.add(after, 70)
	m.finish()
	m.finish()
	for _, v := range []struct {
		at              time.Time
		bytes, requests int64
	}{{before, 30, 1}, {after, 70, 0}} {
		tx, err := s.db.Begin()
		mustOK(t, err)
		b, err := loadBudget(tx, v.at)
		mustOK(t, err)
		trend, err := readTrend(tx, v.at)
		mustOK(t, err)
		summary, err := readTrafficSummary(tx, v.at, trend, b)
		mustOK(t, err)
		mustOK(t, tx.Commit())
		rec := summary.ByNode[1]
		if trend.Requests != v.requests || b.Used != bytesToGB(v.bytes) || rec.Month != b.Used || rec.Today != b.Used || trend.Today != rec.Today || rec.Total != bytesToGB(100) || rec.RelayBytes != 100 || rec.MediaBytes != 100 || rec.DirectBytes != 0 {
			t.Fatal(v, summary, trend.Requests)
		}
	}
}

func TestBillingLiveResponse(t *testing.T) {
	s, _ := routingTest(t)
	w := &countingResponseWriter{ResponseWriter: httptest.NewRecorder(), meter: responseTraffic{server: s, node: 1, mode: forceDirect, media: true}}
	defer w.meter.finish()
	_, err := w.Write([]byte("one"))
	mustOK(t, err)
	deadline := time.Now().Add(9 * time.Second)
	for {
		var got int64
		mustOK(t, s.db.QueryRow("SELECT direct_bytes FROM node_entries WHERE node_id=1").Scan(&got))
		if got == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no settlement while connection open")
		}
		time.Sleep(50 * time.Millisecond)
	}
	_, err = w.Write([]byte("two"))
	mustOK(t, err)
	w.meter.finish()
	var result struct {
		trafficSummary
		Month, Today float64
		Requests     int64
		Budget       budgetState
	}
	mustOK(t, json.Unmarshal([]byte(request(t, s.traffic, http.MethodGet, "/api/traffic", "", 200)), &result))
	rec := result.ByNode[1]
	if result.Requests != 1 || result.Today != bytesToGB(6) || result.Month != result.Budget.Used || result.Today != result.Month || rec.DirectBytes != 6 || rec.MediaBytes != 6 || result.Total != rec.Total || rec.Total != result.Today {
		t.Fatal(result)
	}
	_, err = s.db.Exec("DELETE FROM nodes WHERE id=1")
	mustOK(t, err)
	var deleted trafficSummary
	mustOK(t, json.Unmarshal([]byte(request(t, s.traffic, http.MethodGet, "/api/traffic", "", 200)), &deleted))
	if deleted.Total != 0 || deleted.OtherMonth != bytesToGB(6) || len(deleted.ByNode) > 0 {
		t.Fatal(deleted)
	}
}

func TestBillingDeltaRollback(t *testing.T) {
	s, _ := routingTest(t)
	_, err := s.db.Exec("CREATE TRIGGER refuse_delta BEFORE UPDATE ON node_entries BEGIN SELECT RAISE(ABORT,'test');END")
	mustOK(t, err)
	m := responseTraffic{server: s, node: 1, mode: forceRelay}
	m.add(time.Now(), 50)
	m.flushMu.Lock()
	m.settle()
	m.flushMu.Unlock()
	var total int
	mustOK(t, s.db.QueryRow("SELECT sum(bytes) FROM traffic_month").Scan(&total))
	if total != 0 {
		t.Fatal(total)
	}
	_, err = s.db.Exec("DROP TRIGGER refuse_delta")
	mustOK(t, err)
	m.finish()
	mustOK(t, s.db.QueryRow("SELECT sum(bytes) FROM traffic_month").Scan(&total))
	if total != 50 {
		t.Fatal(total)
	}
}

func TestBillingMissingPreviousMonth(t *testing.T) {
	s, _ := routingTest(t)
	tx, err := s.db.Begin()
	mustOK(t, err)
	defer tx.Rollback()
	_, err = tx.Exec(`DROP TRIGGER cleanup_node_month;DROP TABLE traffic_node_month;DROP TABLE traffic_month;
 ALTER TABLE traffic_month_utc RENAME TO traffic_month;
 INSERT INTO traffic_month VALUES('2026-12',104857600)`)
	mustOK(t, err)
	now := time.Date(2027, 1, 1, 1, 0, 0, 0, trafficZone)
	mustOK(t, migrateTrafficBilling(tx, now))
	b, err := loadBudget(tx, now)
	mustOK(t, err)
	sum, err := readTrafficSummary(tx, now, trafficTrend{}, b)
	mustOK(t, err)
	if !sum.PartialMonth || b.Used != 0 || sum.ByNode[1].Partial {
		t.Fatal(b, sum)
	}
}

func TestBillingPartialDayPerNode(t *testing.T) {
	s, _ := routingTest(t)
	_, err := s.db.Exec(`INSERT INTO nodes(name,target_url) VALUES ('second','https://test.example.org');
 INSERT INTO traffic_daily VALUES(1,'2027-01-02',12,1);`)
	mustOK(t, err)
	mustOK(t, migrate(s.db))
	tx, err := s.db.Begin()
	mustOK(t, err)
	defer tx.Rollback()
	now := time.Date(2027, 1, 2, 16, 0, 0, 0, trafficZone)
	trend, err := readTrend(tx, now)
	mustOK(t, err)
	sum, err := readTrafficSummary(tx, now, trend, budgetState{})
	mustOK(t, err)
	if len(sum.ByNode) != 2 || !trend.PartialToday || !sum.ByNode[1].PartialToday || sum.ByNode[2].PartialToday {
		t.Fatal(sum)
	}
}

func TestBillingErrorResponse(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected upstream") }, nil)
	get := request(t, s.fixtureMedia, "GET", "https://nabcdef1.example.test/_media/expired", "", 403)
	request(t, s.fixtureMedia, "HEAD", "https://nabcdef1.example.test/_media/expired", "", 403)
	var cost, count int
	mustOK(t, s.db.QueryRow("SELECT sum(bytes),sum(requests) FROM traffic_intervals").Scan(&cost, &count))
	if cost != len(get) || count != 1 {
		t.Fatal(cost, count)
	}
}

func TestBillingFinalRetry(t *testing.T) {
	s, _ := routingTest(t)
	_, err := s.db.Exec("CREATE TRIGGER fail_final BEFORE UPDATE ON node_entries BEGIN SELECT RAISE(ABORT,'test');END")
	mustOK(t, err)
	m := responseTraffic{server: s, node: 1, mode: forceDirect}
	m.add(time.Now(), 99)
	done := make(chan struct{})
	go func() { m.finish(); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for !s.smart.health.trafficError.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	_, err = s.db.Exec("DROP TRIGGER fail_final")
	mustOK(t, err)
	<-done
	var total int
	mustOK(t, s.db.QueryRow("SELECT sum(bytes) FROM traffic_month").Scan(&total))
	if total != 99 || s.smart.health.trafficError.Load() {
		t.Fatal(total)
	}
}
