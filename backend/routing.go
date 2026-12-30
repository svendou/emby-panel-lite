package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"golang.org/x/net/publicsuffix"
	"math"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Session locks and overrides are process-local. Never retain client headers,
// signed media URLs or individual progress reports after parsing.
const maxActive = 128

var viewZone = time.FixedZone("UTC+8", 8*3600)

type identity struct {
	Node                           int64
	Device, Item, Session, Variant string
}
type mediaContext struct {
	identity
	Band string
}
type summary struct {
	estimate
	Node                                                int64
	Device, Source, Band, Route, Reason, Recommendation string
	Slot, Threshold                                     int
	At, ProbeAfter                                      int64
	Risk                                                bool
	Total, Days                                         int
	Upstream, FirstByteMS                               int
}
type attempt struct {
	summary
	id  identity
	key string

	q            quality
	last, locked time.Time
	probe        bool
}
type overrideKey struct {
	node                       int64
	device, item, source, band string
}
type router struct {
	db         *sql.DB
	secret     string
	mu         sync.Mutex
	active     []*attempt
	retry      map[overrideKey]time.Time
	metadata   map[identity]hint
	health     storageHealth
	writeError atomic.Bool
}
type hint struct {
	band  string
	until time.Time
}

func newRouter(db *sql.DB) (*router, error) {
	rt := &router{db: db, retry: make(map[overrideKey]time.Time), metadata: make(map[identity]hint)}
	_, err := db.Exec("INSERT OR IGNORE INTO settings VALUES('panel_route_key',?)", rand.Text())
	if err == nil {
		err = db.QueryRow("SELECT value FROM settings WHERE key='panel_route_key'").Scan(&rt.secret)
	}
	return rt, err
}
func (rt *router) hash(parts ...string) string {
	if len(parts) == 1 && parts[0] == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(rt.secret))
	for _, p := range parts {
		fmt.Fprintf(mac, "%d:", len(p))
		mac.Write([]byte(p))
	}
	return hex.EncodeToString(mac.Sum(nil)[:12])
}
func (rt *router) source(u *url.URL) string {
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if root, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil && net.ParseIP(host) == nil {
		host = root
	}
	return rt.hash(host, mediaPort(u))
}
func slot(t time.Time) int       { return t.In(viewZone).Hour() / 2 * 2 }
func localDay(t time.Time) int64 { return (t.Unix() + 28800) / 86400 }
func (a *attempt) override() overrideKey {
	return overrideKey{a.Node, a.Device, a.id.Item, a.Source, a.Band}
}
func (a *attempt) current() summary {
	v := a.summary
	v.estimate = a.q.assess(a.Band, a.Threshold)
	if a.Route == "direct" && (v.Status == "degraded" || v.Status == "failed") {
		v.Recommendation = "vps"
	}
	return v
}
func (rt *router) find(id identity, now time.Time) *attempt {
	var match *attempt
	for _, a := range rt.active {
		if a.Node != id.Node || id.Device != "" && a.Device != "" && id.Device != a.Device || id.Item != "" && a.id.Item != "" && id.Item != a.id.Item {
			continue
		}
		if id.Session != "" && a.id.Session != "" {
			if id.Session == a.id.Session {
				return a
			}
			continue
		}
		if id.Device != "" && id.Item != "" && a.Device == id.Device && a.id.Item == id.Item && now.Sub(a.last) <= 30*time.Second {
			if match != nil {
				return nil
			}
			match = a
		}
	}
	return match
}
func (rt *router) open(m mediaContext, now time.Time) *attempt {
	if len(rt.active) >= maxActive {
		return nil
	}
	a := &attempt{id: m.identity, last: now, summary: summary{Node: m.Node, Device: m.Device, Band: m.Band, Threshold: 85, Slot: slot(now), At: now.Unix()}}
	rt.active = append(rt.active, a)
	return a
}
func (rt *router) report(id identity, e observation, t time.Time) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	a := rt.find(id, t)
	if a == nil {
		if e.kind != "start" || id.Session == "" && (id.Device == "" || id.Item == "") {
			return
		}
		a = rt.open(mediaContext{identity: id}, t)
		if a == nil {
			return
		}
	}
	if a.id.Session == "" {
		a.id.Session = id.Session
	}
	if a.id.Item == "" {
		a.id.Item = id.Item
	}
	if a.Device == "" && id.Device != "" {
		a.Device = id.Device
		a.id.Device = id.Device
		if a.Source != "" {
			a.key = rt.stateKey(a)
		}
	}
	a.last = t
	if e.kind == "stop" {
		if e.failed {
			a.q.failed = true
		}
		rt.finish(a, t)
		return
	}
	if e.kind == "start" && a.q.started.IsZero() && t.Sub(a.q.first) > 30*time.Second {
		a.q.first = t
	}
	a.q.update(e, t)
}

type policyState struct {
	ProbeAfter, LastBad, LastGood  int64
	Failures, Backoff, Total, Days int
	Risk                           bool
	Decayed, Weight                float64
}

func (rt *router) load(k string) policyState {
	var st policyState
	var data string
	if rt.db.QueryRow("SELECT state FROM route_state WHERE k=?", k).Scan(&data) == nil {
		json.Unmarshal([]byte(data), &st)
	}
	return st
}
func (rt *router) stateKey(a *attempt) string {
	return rt.hash(fmt.Sprint(a.Node), a.Source, a.Device, a.Band, fmt.Sprint(a.Slot))
}
func (rt *router) pick(m mediaContext, source, mode string, threshold int, t time.Time) (*attempt, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if m.Session == "" && (m.Device == "" || m.Item == "") {
		return nil, false
	}
	a := rt.find(m.identity, t)
	// A new play session supersedes the old attempt even when Stop was lost.
	if a == nil && m.Device != "" && m.Item != "" && m.Session != "" {
		for _, prev := range rt.active {
			if prev.Node == m.Node && prev.Device == m.Device && prev.id.Item == m.Item && prev.id.Session != "" && prev.id.Session != m.Session && (prev.q.stalled || prev.q.failed) {
				rt.finish(prev, prev.last)
				break
			}
		}
	}
	if a != nil && a.Route != "" {
		if m.Session != "" && a.id.Session == m.Session || t.Before(a.locked) || !a.q.started.IsZero() && t.Sub(a.last) < 30*time.Second && !a.q.stalled {
			if m.Session != "" {
				a.last = t
			}
			return a, a.Route == "vps"
		}
		rt.finish(a, t)
		a = nil
	}
	if a == nil {
		a = rt.open(m, t)
		if a == nil {
			return nil, false
		}
	}
	if a.id.Session == "" {
		a.id.Session = m.Session
	}
	if a.id.Item == "" {
		a.id.Item = m.Item
	}
	if a.Device == "" {
		a.Device = m.Device
		a.id.Device = m.Device
	}
	a.Band = m.Band
	if a.Band == "" {
		a.Band = "unknown"
	}
	a.Source = source

	a.Threshold = threshold
	a.last = t
	a.locked = t.Add(18 * time.Second)
	if a.q.first.IsZero() && a.q.started.IsZero() {
		a.q.first = t
	}
	a.key = rt.stateKey(a)
	st := rt.load(a.key)
	if st.LastBad > 0 && t.Unix()-st.LastBad > 7*86400 {
		st.Risk = false
		st.ProbeAfter = 0
	}
	a.Total, a.Days, a.ProbeAfter, a.Risk = st.Total, st.Days, st.ProbeAfter, st.Risk
	a.Recommendation, a.Reason = "direct", "default"
	if a.Device != "" {
		key := a.override()
		switch {
		case t.Before(rt.retry[key]):
			a.Recommendation, a.Reason = "vps", "retry"
			if mode == "smart" {
				delete(rt.retry, key)
			}
		case st.ProbeAfter > 0 && t.Unix() >= st.ProbeAfter && t.Unix()-st.LastGood > 120 && !rt.probing(a.key):
			a.probe = true
			a.Reason = "probe"
		case st.ProbeAfter > 0 || st.Risk:
			a.Recommendation, a.Reason = "vps", "blocked"
			if st.Risk {
				a.Reason = "peak"
			}
		}
	}
	a.Route = a.Recommendation
	if mode == "suggest" {
		a.Route = "direct"
	}
	return a, a.Route == "vps"
}
func (rt *router) probing(k string) bool {
	for _, a := range rt.active {
		if a.key == k && a.probe {
			return true
		}
	}
	return false
}
func (rt *router) finish(a *attempt, t time.Time) {
	for i, v := range rt.active {
		if v == a {
			rt.active[i] = rt.active[len(rt.active)-1]
			rt.active[len(rt.active)-1] = nil
			rt.active = rt.active[:len(rt.active)-1]
			break
		}
	}
	if a.Route == "" || a.Device == "" || a.q.started.IsZero() && !a.q.failed {
		return
	}
	v := a.current()
	bad := v.Status == "failed" || v.Status == "degraded"
	if v.Status == "unknown" && a.q.positive && t.Sub(a.q.started) < 3*time.Minute {
		v.Status = "short_play_ignored"
	}
	if a.Route == "direct" && a.id.Item != "" && (bad || a.q.stalled || (v.Status == "observe" && v.Ratio < .90)) {
		if len(rt.retry) < 256 {
			rt.retry[a.override()] = t.Add(3 * time.Minute)
		}
	}
	rt.writeError.Store(rt.save(a, v, t, bad) != nil)
}
func (rt *router) expire(t time.Time) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for i := len(rt.active) - 1; i >= 0; i-- {
		a := rt.active[i]
		if t.Sub(a.last) >= 2*time.Minute {
			rt.finish(a, a.last)
		}
	}
	for k, v := range rt.retry {
		if !t.Before(v) {
			delete(rt.retry, k)
		}
	}
	for k, v := range rt.metadata {
		if !t.Before(v.until) {
			delete(rt.metadata, k)
		}
	}
}
func (rt *router) drop(node int64, d string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.clearMemory(node, d)
}
func (rt *router) clearMemory(node int64, d string) {
	for i := len(rt.active) - 1; i >= 0; i-- {
		a := rt.active[i]
		if a.Node == node && (d == "" || a.Device == d) {
			rt.active = append(rt.active[:i], rt.active[i+1:]...)
		}
	}
	for k := range rt.metadata {
		if k.Node == node && (d == "" || k.Device == d) {
			delete(rt.metadata, k)
		}
	}
	for k := range rt.retry {
		if k.node == node && (d == "" || k.device == d) {
			delete(rt.retry, k)
		}
	}
}

func (s *policyState) update(a *attempt, v summary, bad bool, t time.Time) {
	now := t.Unix()
	if a.Route == "vps" {
		if v.Status == "healthy" {
			s.LastGood = now
		}
		return
	}
	if bad {
		if now-s.LastBad > 7200 {
			s.Backoff = 0
		}
		if now-s.LastBad > 600 {
			s.Failures = 0
		}
		s.LastBad = now
		s.Failures++
		if a.probe || s.Failures >= 2 || s.Risk {
			if a.probe {
				s.Backoff = min(2, s.Backoff+1)
			}
			s.ProbeAfter = now + []int64{900, 2700, 7200}[s.Backoff]
		}
	} else if v.Status == "healthy" {
		s.Failures = 0
		s.Backoff = 0
		s.ProbeAfter = 0
		s.Risk = false
	}
}
func (rt *router) save(a *attempt, v summary, t time.Time, bad bool) error {
	st := rt.load(a.key)
	tx, err := rt.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var data []byte
	res, err := tx.Exec("INSERT INTO playback_attempts(node,device,at,summary) SELECT id,?,?,? FROM nodes WHERE id=?", a.Device, t.Unix(), "", a.Node)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if a.Route == "direct" && (bad || v.Status == "healthy" || v.Status == "observe") {
		day := localDay(time.Unix(a.At, 0))
		_, err = tx.Exec(`INSERT INTO route_days VALUES(?,?,?,?,1,?) ON CONFLICT(k,day) DO UPDATE SET total=total+1,failed=failed+excluded.failed`, a.key, day, a.Node, a.Device, bad)
		if err != nil {
			return err
		}
		rows, err := tx.Query("SELECT day,total,failed FROM route_days WHERE k=? AND day>=?", a.key, day-29)
		if err != nil {
			return err
		}
		st.Total, st.Days, st.Weight, st.Decayed = 0, 0, 0, 0
		badDays := 0
		for rows.Next() {
			var d int64
			var n, f int
			if err := rows.Scan(&d, &n, &f); err != nil {
				rows.Close()
				return err
			}
			weight := math.Exp2(float64(d-day) / 7)
			st.Weight += float64(n) * weight
			st.Decayed += float64(f) * weight
			st.Total += n
			st.Days++
			if f > 0 {
				badDays++
			}
		}
		if err = rows.Err(); err != nil {
			return err
		}
		st.Risk = st.Total >= 5 && st.Days >= 2 && badDays >= 2 && st.Decayed > .15*st.Weight
	}
	st.update(a, v, bad, t)
	if st.Risk && st.ProbeAfter == 0 {
		st.ProbeAfter = t.Add(15 * time.Minute).Unix()
	}
	v.ProbeAfter, v.Total, v.Days, v.Risk = st.ProbeAfter, st.Total, st.Days, st.Risk
	if st.ProbeAfter > t.Unix() {
		v.Recommendation = "vps"
	}
	data, _ = json.Marshal(v)
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE playback_attempts SET summary=? WHERE id=?", string(data), id); err != nil {
		return err
	}
	state, _ := json.Marshal(st)
	_, err = tx.Exec("INSERT OR REPLACE INTO route_state VALUES(?,?,?,?,?)", a.key, a.Node, a.Device, t.Unix(), string(state))
	if err != nil {
		return err
	}
	for _, q := range []string{
		"DELETE FROM playback_attempts WHERE id<=(SELECT max(id)-50000 FROM playback_attempts)",
		"DELETE FROM route_days WHERE rowid<=(SELECT max(rowid)-100000 FROM route_days)",
		"DELETE FROM route_state WHERE rowid<=(SELECT max(rowid)-50000 FROM route_state)",
	} {
		if _, err = tx.Exec(q); err != nil {
			return err
		}
	}
	return tx.Commit()
}
