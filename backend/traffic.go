package main

import (
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"time"
)

type countingResponseWriter struct {
	http.ResponseWriter
	bytes   int64
	relay   *router
	session *attempt
	flow    *relayFlow
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	if w.relay != nil && n > 0 {
		now := time.Now()
		w.relay.upload.add(now, n)
		if w.session != nil {
			w.session.meter.writeFlow(w.flow, now, n)
		}
	}
	return n, err
}

func (w *countingResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *countingResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// The chart always uses Beijing civil days. Stored timestamps and the
// monthly quota ledger remain UTC, independent of routing preferences.
var trafficZone = time.FixedZone("UTC+8", 8*3600)

const trafficIntervalSeconds = 5 * 60

// Shared by live queries, overflow inserts and batch compaction.
func trafficBucketSQL(timestamp string) string {
	return fmt.Sprintf("unixepoch(%s)/%d*%d", timestamp, trafficIntervalSeconds, trafficIntervalSeconds)
}

type trafficDay struct {
	Date string  `json:"date"`
	GB   float64 `json:"gb"`
}

type trafficTrend struct {
	Today           float64       `json:"today"`
	Requests        int64         `json:"requests"`
	Daily           [7]trafficDay `json:"daily"`
	Hourly          []float64     `json:"hourly"`
	Intervals       []float64     `json:"intervals,omitempty"`
	LegacyGB        float64       `json:"legacyGB,omitempty"`
	PartialToday    bool          `json:"partialToday,omitempty"`
	PartialRequests bool          `json:"partialRequests,omitempty"`
}

func readTrend(tx *sql.Tx, now time.Time) (trafficTrend, error) {
	now = now.In(trafficZone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, trafficZone)
	first := today.AddDate(0, 0, -6)
	out := trafficTrend{Hourly: make([]float64, now.Hour()+1), Intervals: make([]float64, (now.Unix()-today.Unix())/trafficIntervalSeconds+1)}
	for i := range out.Daily {
		out.Daily[i].Date = first.AddDate(0, 0, i).Format(time.DateOnly)
	}
	// Legacy hourly rows only cover previously compacted events. New compactions
	// write intervals instead. Never fabricate finer timestamps for old records.
	rows, err := tx.Query(`SELECT `+trafficBucketSQL("created_at")+`, sum(bytes), count(*), 0
 FROM traffic_events WHERE created_at>=?1 AND created_at<=?2 GROUP BY 1
 UNION ALL SELECT bucket,sum(bytes),sum(requests),0 FROM traffic_intervals WHERE bucket BETWEEN ?3 AND ?4 GROUP BY bucket
 UNION ALL SELECT unixepoch(day)+hour*3600,sum(bytes),0,1 FROM traffic_hourly
 WHERE day>=date(?1) AND unixepoch(day)+hour*3600 BETWEEN ?3 AND ?4 GROUP BY day,hour`,
		first.UTC().Format(time.DateTime), now.UTC().Format(time.DateTime), first.Unix(), now.Unix())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket, b, n int64
		var legacy bool
		if err := rows.Scan(&bucket, &b, &n, &legacy); err != nil {
			return out, err
		}
		day := (bucket - first.Unix()) / 86400
		gb := bytesToGB(b)
		out.Daily[day].GB += gb
		if day != 6 {
			continue
		}
		elapsed := bucket - today.Unix()
		out.Hourly[elapsed/3600] += gb
		out.Requests += n
		if legacy {
			out.Intervals = nil
			out.PartialRequests = true
		} else if out.Intervals != nil {
			out.Intervals[elapsed/trafficIntervalSeconds] += gb
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.Today = out.Daily[6].GB
	// Daily UTC buckets with no hour cannot be assigned across Beijing midnight.
	// Report them separately, without counting the compacted bytes twice.
	var missing int64
	err = tx.QueryRow(`WITH grouped AS (
 SELECT day,sum(bytes) b FROM traffic_daily WHERE day BETWEEN ?1 AND ?3 GROUP BY day
 UNION ALL SELECT day,-sum(bytes) FROM traffic_hourly WHERE day BETWEEN ?1 AND ?3 GROUP BY day
 UNION ALL SELECT date(bucket,'unixepoch'),-sum(bytes) FROM traffic_intervals
 WHERE bucket>=unixepoch(?1) AND bucket<unixepoch(?3,'+1 day') GROUP BY 1
 ), gaps AS (SELECT day, sum(b) bytes FROM grouped GROUP BY day HAVING sum(b)>0)
 SELECT coalesce(sum(bytes),0),count(*) FILTER (WHERE day>=?2)>0 FROM gaps`,
		first.UTC().Format(time.DateOnly), today.UTC().Format(time.DateOnly), now.UTC().Format(time.DateOnly)).Scan(&missing, &out.PartialToday)
	out.LegacyGB = bytesToGB(missing)
	out.PartialRequests = out.PartialRequests || out.PartialToday
	return out, err
}

func (s *Server) traffic(w http.ResponseWriter, r *http.Request) {
	tx, err := s.db.Begin()
	if err != nil {
		jsonErr(w, 500, err)
		return
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	trend, err := readTrend(tx, now)
	if err != nil {
		jsonErr(w, 500, err)
		return
	}
	budget, err := loadBudget(tx, now)
	if err != nil {
		jsonErr(w, 500, err)
		return
	}
	if err = tx.Commit(); err != nil {
		jsonErr(w, 500, err)
		return
	}
	jsonOut(w, struct {
		trafficTrend
		Month  float64     `json:"month"`
		Quota  float64     `json:"quota"`
		Budget budgetState `json:"budget"`
	}{trend, budget.Used, budget.Quota, budget})
}

func bytesToGB(bytes int64) float64 { return float64(bytes) / (1024 * 1024 * 1024) }

func (s *Server) recordEntryTraffic(nodeID, bytes int64, media bool, mode strategy) {
	if bytes <= 0 {
		return
	}
	if s.smart != nil {
		h := &s.smart.health
		h.traffic.Lock()
		defer h.traffic.Unlock()
		h.trafficError.Store(s.writeEntryTraffic(nodeID, bytes, media, mode) != nil)
		return
	}
	if err := s.writeEntryTraffic(nodeID, bytes, media, mode); err != nil {
		log.Printf("traffic node=%d: write failed", nodeID)
	}
}
func (s *Server) writeEntryTraffic(nodeID, bytes int64, media bool, mode strategy) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO traffic_events(node_id,bytes) SELECT id,? FROM nodes WHERE id=?`, bytes, nodeID); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE nodes SET traffic_gb=traffic_gb+?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, bytesToGB(bytes), nodeID); err != nil {
		return err
	}
	// Only verified streams reach settlement. A node can be removed while
	// the response is in flight. Its bytes still count towards the monthly bill.
	if _, err = tx.Exec(`INSERT INTO traffic_month VALUES(strftime('%Y-%m','now'),?)
 ON CONFLICT(month) DO UPDATE SET bytes=bytes+excluded.bytes`, bytes); err != nil {
		return err
	}
	var direct, relay, video int64
	if mode == forceRelay {
		relay = bytes
	} else {
		direct = bytes
	}
	if media {
		video = bytes
	}
	if _, err = tx.Exec("UPDATE node_entries SET media_bytes=media_bytes+?,direct_bytes=direct_bytes+?,relay_bytes=relay_bytes+? WHERE node_id=?", video, direct, relay, nodeID); err != nil {
		return err
	}
	return tx.Commit()
}
