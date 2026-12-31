package main

import (
	"log"
	"net/http"
	"time"
)

type countingResponseWriter struct {
	http.ResponseWriter
	bytes   int64
	relay   *router
	session *attempt
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	if w.relay != nil && n > 0 {
		now := time.Now()
		w.relay.upload.add(now, n)
		if w.session != nil {
			w.session.meter.add(now, n)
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

func (s *Server) traffic(w http.ResponseWriter, r *http.Request) {
	var todayBytes, monthBytes, todayRequests int64
	rows, err := s.db.Query(`WITH RECURSIVE days(day) AS (
 SELECT min(date('now','start of month'), date('now','-6 days')) UNION ALL SELECT date(day,'+1 day') FROM days WHERE day<date('now')
 ), totals AS (
 SELECT date(created_at) day,sum(bytes) b,count(*) n FROM traffic_events WHERE created_at>=min(date('now','start of month'),date('now','-6 days')) GROUP BY date(created_at)
 UNION ALL SELECT day,bytes,requests FROM traffic_daily WHERE day>=min(date('now','start of month'),date('now','-6 days')))
 SELECT days.day,coalesce(sum(b),0),coalesce(sum(n),0),days.day>=date('now','start of month'),days.day>=date('now','-6 days')
 FROM days LEFT JOIN totals USING(day) GROUP BY days.day ORDER BY days.day`)
	if err != nil {
		jsonErr(w, 500, err)
		return
	}
	defer rows.Close()
	daily := make([]map[string]any, 0, 7)
	for rows.Next() {
		var day string
		var bytes int64
		var month, week bool
		if err := rows.Scan(&day, &bytes, &todayRequests, &month, &week); err != nil {
			jsonErr(w, 500, err)
			return
		}
		if month {
			monthBytes += bytes
		}
		todayBytes = bytes
		if !week {
			continue
		}
		daily = append(daily, map[string]any{"date": day, "gb": bytesToGB(bytes)})
	}
	if err := rows.Err(); err != nil {
		jsonErr(w, 500, err)
		return
	}
	budget, err := loadBudget(s.db, time.Now())
	if err != nil {
		jsonErr(w, 500, err)
		return
	}
	jsonOut(w, map[string]any{"today": bytesToGB(todayBytes), "month": bytesToGB(monthBytes), "quota": budget.Quota, "budget": budget, "requests": todayRequests, "daily": daily})
}

func bytesToGB(bytes int64) float64 { return float64(bytes) / (1024 * 1024 * 1024) }

func (s *Server) recordTraffic(nodeID, bytes int64, media bool) {
	if bytes <= 0 {
		return
	}
	if s.smart != nil {
		h := &s.smart.health
		h.traffic.Lock()
		defer h.traffic.Unlock()
		h.trafficError.Store(s.writeTraffic(nodeID, bytes, media) != nil)
		return
	}
	if err := s.writeTraffic(nodeID, bytes, media); err != nil {
		log.Printf("traffic node=%d: write failed", nodeID)
	}
}
func (s *Server) writeTraffic(nodeID, bytes int64, media bool) error {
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
	// Record the cost once even when the events table spills into daily aggregates.
	if _, err = tx.Exec(`INSERT INTO traffic_month SELECT strftime('%Y-%m','now'),? FROM nodes WHERE id=?
 ON CONFLICT(month) DO UPDATE SET bytes=bytes+excluded.bytes`, bytes, nodeID); err != nil {
		return err
	}
	if media {
		if _, err = tx.Exec("UPDATE node_entries SET media_bytes=media_bytes+? WHERE node_id=?", bytes, nodeID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
