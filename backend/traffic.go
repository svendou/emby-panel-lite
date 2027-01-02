package main

import (
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"
)

type countingResponseWriter struct {
	http.ResponseWriter
	head    bool
	meter   responseTraffic
	relay   *router
	session *attempt
	flow    *relayFlow
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if w.head {
		return n, err
	}
	if n > 0 {
		w.meter.add(time.Now(), int64(n))
	}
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

// Day, month and chart boundaries use Beijing civil time. Storage stays UTC.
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
	todayByNode     map[int64]int64
	partialByNode   map[int64]bool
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
	out := trafficTrend{todayByNode: make(map[int64]int64), Hourly: make([]float64, now.Hour()+1), Intervals: make([]float64, (now.Unix()-today.Unix())/trafficIntervalSeconds+1)}
	for i := range out.Daily {
		out.Daily[i].Date = first.AddDate(0, 0, i).Format(time.DateOnly)
	}
	// Legacy hourly rows only cover previously compacted events. New compactions
	// write intervals instead. Never fabricate finer timestamps for old records.
	rows, err := tx.Query(`SELECT `+trafficBucketSQL("created_at")+`, sum(bytes), count(*), 0,node_id
 FROM traffic_events WHERE created_at>=?1 AND created_at<=?2 GROUP BY 1,node_id
 UNION ALL SELECT bucket,bytes,requests,0,node_id FROM traffic_intervals WHERE bucket BETWEEN ?3 AND ?4
 UNION ALL SELECT unixepoch(day)+hour*3600,bytes,0,1,node_id FROM traffic_hourly
 WHERE day>=date(?1) AND unixepoch(day)+hour*3600 BETWEEN ?3 AND ?4`,
		first.UTC().Format(time.DateTime), now.UTC().Format(time.DateTime), first.Unix(), now.Unix())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket, b, n, id int64
		var legacy bool
		if err := rows.Scan(&bucket, &b, &n, &legacy, &id); err != nil {
			return out, err
		}
		day := (bucket - first.Unix()) / 86400
		gb := bytesToGB(b)
		out.Daily[day].GB += gb
		if day != 6 {
			continue
		}
		out.todayByNode[id] += b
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
	gaps, err := tx.Query(`WITH grouped AS (
 SELECT node_id,day,sum(bytes) b FROM traffic_daily WHERE day BETWEEN ?1 AND ?3 GROUP BY node_id,day
 UNION ALL SELECT node_id,day,-sum(bytes) FROM traffic_hourly WHERE day BETWEEN ?1 AND ?3 GROUP BY node_id,day
 UNION ALL SELECT node_id,date(bucket,'unixepoch'),-sum(bytes) FROM traffic_intervals
 WHERE bucket>=unixepoch(?1) AND bucket<unixepoch(?3,'+1 day') GROUP BY node_id,2
 )
 SELECT node_id,day>=?2,sum(b) FROM grouped GROUP BY node_id,day HAVING sum(b)>0`,
		first.UTC().Format(time.DateOnly), today.UTC().Format(time.DateOnly), now.UTC().Format(time.DateOnly))
	if err != nil {
		return out, err
	}
	defer gaps.Close()
	out.partialByNode = make(map[int64]bool)
	for gaps.Next() {
		var id, missing int64
		var current bool
		if err = gaps.Scan(&id, &current, &missing); err != nil {
			return out, err
		}
		out.LegacyGB += bytesToGB(missing)
		if current {
			out.partialByNode[id] = true
			out.PartialToday = true
		}
	}
	err = gaps.Err()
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
	summary, err := readTrafficSummary(tx, now, trend, budget)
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
		trafficSummary
		Month  float64     `json:"month"`
		Quota  float64     `json:"quota"`
		Budget budgetState `json:"budget"`
	}{trend, summary, budget.Used, budget.Quota, budget})
}

func bytesToGB(bytes int64) float64 { return float64(bytes) / (1024 * 1024 * 1024) }

// A response may span multiple chart buckets, days or months. Settle only
// deltas, counting one request in the bucket of its first successful write.
type responseTraffic struct {
	mu      sync.Mutex
	flushMu sync.Mutex
	server  *Server
	node    int64
	mode    strategy
	media   bool
	timer   *time.Timer
	closed  bool
	counted bool
	pending []trafficDelta
}
type trafficDelta struct {
	bucket   int64
	bytes    int64
	requests int
}

func (m *responseTraffic) add(now time.Time, bytes int64) {
	bucket := now.Unix() / trafficIntervalSeconds * trafficIntervalSeconds
	m.mu.Lock()
	defer m.mu.Unlock()
	last := len(m.pending) - 1
	if last >= 0 && m.pending[last].bucket == bucket {
		m.pending[last].bytes += bytes
	} else {
		m.pending = append(m.pending, trafficDelta{bucket, bytes, boolInt(!m.counted)})
		m.counted = true
	}
	if m.timer == nil {
		m.timer = time.AfterFunc(5*time.Second, m.tick)
	}
}

func (m *responseTraffic) tick() {
	m.flushMu.Lock()
	defer m.flushMu.Unlock()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.timer = nil
	m.mu.Unlock()
	m.settle()
	m.mu.Lock()
	if len(m.pending) > 0 && m.timer == nil {
		m.timer = time.AfterFunc(5*time.Second, m.tick)
	}
	m.mu.Unlock()
}

func (m *responseTraffic) finish() {
	m.flushMu.Lock()
	defer m.flushMu.Unlock()
	m.mu.Lock()
	m.closed = true
	if m.timer != nil {
		m.timer.Stop()
	}
	m.mu.Unlock()
	// The last delta has no future tick. Retry transient failures here.
	for _, delay := range []time.Duration{0, 50 * time.Millisecond, 200 * time.Millisecond} {
		time.Sleep(delay)
		if m.settle() {
			return
		}
	}
	log.Printf("traffic node=%d: final write failed after retries", m.node)
}

// Serialize flushes, but never hold the streaming writer's lock during SQLite I/O.
func (m *responseTraffic) settle() bool {
	m.mu.Lock()
	batch := m.pending
	m.pending = nil
	m.mu.Unlock()
	if len(batch) == 0 {
		return true
	}
	if err := m.server.commitTraffic(m.node, batch, m.media, m.mode); err != nil {
		m.mu.Lock()
		m.pending = append(batch, m.pending...)
		m.mu.Unlock()
		return false
	}
	return true
}

func (s *Server) commitTraffic(nodeID int64, deltas []trafficDelta, media bool, mode strategy) (err error) {
	if s.smart != nil {
		h := &s.smart.health
		h.traffic.Lock()
		defer h.traffic.Unlock()
		defer func() { h.trafficError.Store(err != nil) }()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var bytes int64
	for _, d := range deltas {
		if err = applyTrafficDelta(tx, nodeID, d); err != nil {
			return err
		}
		bytes += d.bytes
	}
	if _, err = tx.Exec(`UPDATE nodes SET traffic_gb=traffic_gb+?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, bytesToGB(bytes), nodeID); err != nil {
		return err
	}
	var direct, relay, cf, video int64
	switch mode {
	case forceRelay:
		relay = bytes
	case cloudflareEntry:
		cf = bytes
	default:
		direct = bytes
	}
	if media {
		video = bytes
	}
	if _, err = tx.Exec("UPDATE node_entries SET media_bytes=media_bytes+?,direct_bytes=direct_bytes+?,relay_bytes=relay_bytes+?,cf_bytes=cf_bytes+? WHERE node_id=?", video, direct, relay, cf, nodeID); err != nil {
		return err
	}
	return tx.Commit()
}

func applyTrafficDelta(tx *sql.Tx, id int64, d trafficDelta) error {
	at := time.Unix(d.bucket, 0).UTC()
	month := billingMonth(at)
	// The quota includes bytes already sent even if the node was deleted mid-response.
	if _, err := tx.Exec(`INSERT INTO traffic_month(month,bytes) VALUES(?,?)
 ON CONFLICT(month) DO UPDATE SET bytes=bytes+excluded.bytes`, month, d.bytes); err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO traffic_node_month(month,node_id,bytes) SELECT ?,id,? FROM nodes WHERE id=?
 ON CONFLICT(month,node_id) DO UPDATE SET bytes=bytes+excluded.bytes`, month, d.bytes, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	// Write both resolutions directly. Five-second ticks are not HTTP requests.
	if _, err = tx.Exec(`INSERT INTO traffic_intervals VALUES(?,?,?,?)
 ON CONFLICT(bucket,node_id) DO UPDATE SET bytes=bytes+excluded.bytes,requests=requests+excluded.requests`, id, d.bucket, d.bytes, d.requests); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO traffic_daily VALUES(?,?,?,?)
 ON CONFLICT(node_id,day) DO UPDATE SET bytes=bytes+excluded.bytes,requests=requests+excluded.requests`, id, at.Format(time.DateOnly), d.bytes, d.requests)
	return err
}
