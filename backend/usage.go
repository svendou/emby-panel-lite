package main

import (
	"database/sql"
	"net/http"
	"sync"
	"time"
)

const (
	usageIdleSeconds   = 120
	usageWindowSeconds = 24 * 60 * 60
	usageSaveSeconds   = 60
	usageRequest       = "request"
	usagePlaying       = "playing"
	usagePaused        = "paused"
	usageStopped       = "stopped"
	usageFailed        = "failed"
	usageIdle          = "idle"
)

// Identifiers are used in memory only. The durable row contains no device,
// session, account, item, IP, URL or raw header from the request.
type usageRow struct {
	ID, Node, At, Last         int64
	Name, Client, Route, State string
	Mode                       strategy
}
type usageSession struct {
	pausedUntil int64
	reported    time.Time
	id          identity
	row         usageRow
	saved       int64
}
type usageTracker struct {
	mu       sync.Mutex
	sessions []usageSession
}

func (u *usageTracker) match(id identity, mode strategy, now int64) *usageSession {
	var candidate *usageSession
	matches := 0
	for i := range u.sessions {
		s := &u.sessions[i]
		if s.id.epoch != id.epoch || s.id.Node != id.Node || s.row.Mode != mode || now-s.row.At >= usageWindowSeconds {
			continue
		}
		if now-s.row.Last > usageIdleSeconds && (now >= s.pausedUntil || id.Session == "" || id.Session != s.id.Session || id.Item != s.id.Item || id.Device != s.id.Device) {
			continue
		}
		if id.Device != "" && s.id.Device != "" && id.Device != s.id.Device || id.Item != "" && s.id.Item != "" && id.Item != s.id.Item {
			continue
		}
		if id.Session != "" && s.id.Session != "" {
			if id.Session == s.id.Session {
				return s
			}
			continue
		}
		if id.Device != "" && id.Item != "" && id.Device == s.id.Device && id.Item == s.id.Item {
			candidate = s
			matches++
		}
	}
	if matches == 1 {
		return candidate
	}
	return nil
}

func (u *usageTracker) session(id identity, mode strategy, kind string, now int64) *usageSession {
	s := u.match(id, mode, now)
	if s == nil {
		if kind == "stop" {
			return nil
		}
		entry := usageSession{id: id, row: usageRow{Node: id.Node, At: now, Mode: mode, State: usageRequest}}
		if len(u.sessions) < maxActive {
			u.sessions = append(u.sessions, entry)
			s = &u.sessions[len(u.sessions)-1]
		} else {
			s = &u.sessions[0]
			for i := range u.sessions {
				if u.sessions[i].row.Last < s.row.Last {
					s = &u.sessions[i]
				}
			}
			*s = entry
		}
	}
	if s.row.Last > now {
		return nil
	}
	if s.id.Device == "" {
		s.id.Device = id.Device
	}
	if s.id.Session == "" {
		s.id.Session = id.Session
	}
	if s.id.Item == "" {
		s.id.Item = id.Item
	}

	return s
}
func (s *usageSession) update(e observation, route string, now int64) bool {
	previous := s.row
	row := &s.row
	row.Last = max(now, row.Last)
	if e.client != "" && row.Client == "" {
		row.Client = e.client
	}
	if route != "" {
		row.Route = route
	}
	switch e.kind {
	case "start", "progress":
		row.State = usagePlaying
	case "stop":
		if previous.State != usageFailed {
			row.State = usageStopped
		}
	case "stream":
		if !e.failed && previous.State == usageFailed {
			row.State = usageRequest
		}
	}
	if e.paused && e.kind != "stop" {
		row.State = usagePaused
	}
	if e.failed {
		row.State = usageFailed
	}
	if e.kind != "stop" && row.ID != 0 && row.State == previous.State && row.Route == previous.Route && row.Client == previous.Client && now-s.saved < usageSaveSeconds {
		return false
	}

	return true
}
func (rt *router) recordUsage(id identity, mode strategy, e observation, route string, at time.Time) {
	// Unlinked requests cannot be assigned safely to a viewer. An accepted
	// playback report or stream with a session or device+item starts the row.
	if id.Session == "" && (id.Device == "" || id.Item == "") {
		return
	}
	u := &rt.usage
	u.mu.Lock()
	defer u.mu.Unlock()
	if current, ok := rt.epochs.Load(id.Node); !ok || current != id.epoch {
		return
	}
	now := at.Unix()
	s := u.session(id, mode, e.kind, now)
	if s == nil {
		return
	}
	if e.kind != "stream" {
		if (e.kind == "progress" || e.kind == "start") && at.Before(s.reported) {
			return
		}
		s.reported = at
		if e.paused && mode == smart && e.kind != "stop" {
			s.pausedUntil = at.Add(pauseLifetime).Unix()
		} else {
			s.pausedUntil = 0
		}
	}
	previous := s.row
	if !s.update(e, route, now) {
		return
	}
	row := &s.row
	if row.ID == 0 {
		res, err := rt.db.Exec("INSERT INTO playback_usage(node,at,last,mode,route,client,state) SELECT id,?,?,?,?,?,? FROM nodes WHERE id=? AND enabled=1", row.At, row.Last, row.Mode, row.Route, row.Client, row.State, id.Node)
		if err != nil {
			rt.health.usageError.Store(true)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return
		}
		row.ID, err = res.LastInsertId()
		if err != nil {
			rt.health.usageError.Store(true)
			return
		}
	} else {
		_, err := rt.db.Exec("UPDATE playback_usage SET last=?,route=?,client=?,state=? WHERE id=?", row.Last, row.Route, row.Client, row.State, row.ID)
		if err != nil {
			rt.health.usageError.Store(true)
			s.row = previous
			return
		}
	}
	rt.health.usageError.Store(false)
	s.saved = now
	if e.kind == "stop" {
		s.id = identity{}
	}
}

func (rt *router) usageAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" {
		http.Error(w, "method not allowed", 405)
		return
	}
	node, before, valid := playbackPage(w, r)
	if !valid {
		return
	}
	query := "SELECT h.id,h.node,n.name,h.at,h.last,h.mode,h.route,h.client,h.state FROM playback_usage h JOIN nodes n ON n.id=h.node WHERE h." + recentHistory
	rows, err := rt.historyRows(query, node, before)
	if err != nil {
		http.Error(w, "读取使用记录失败", 500)
		return
	}
	defer rows.Close()
	items := []usageRow{}
	var next int64
	now := time.Now().Unix()
	for rows.Next() {
		if len(items) == historyPageSize {
			next = items[len(items)-1].ID
			break
		}
		var v usageRow
		if err = rows.Scan(&v.ID, &v.Node, &v.Name, &v.At, &v.Last, &v.Mode, &v.Route, &v.Client, &v.State); err != nil {
			http.Error(w, "读取使用记录失败", 500)
			return
		}
		if now-v.Last > usageIdleSeconds && (v.State == usagePlaying || v.State == usagePaused) {
			v.State = usageIdle
		}
		items = append(items, v)
	}
	if rows.Err() != nil {
		http.Error(w, "读取使用记录失败", 500)
		return
	}
	jsonOut(w, map[string]any{"serverTime": now, "items": items, "nextBefore": next, "failure": rt.health.usageError.Load()})
}

// Called during a bounded shutdown. A busy usage writer must not block
// saving routing evidence.
func (u *usageTracker) linkPause(a *attempt, p *savedPause) {
	if !u.mu.TryLock() {
		return
	}
	defer u.mu.Unlock()
	for i := range u.sessions {
		s := &u.sessions[i]
		if s.row.Node == a.Node && s.row.Mode == smart && s.row.State == usagePaused && s.id.epoch == a.id.epoch &&
			s.id.Device == a.Device && s.id.Item == p.Item && s.id.Session == a.id.Session &&
			s.row.At >= p.Play.At-1 && s.row.At <= p.Last.Unix() && s.row.At >= p.UsageAt {
			p.UsageID, p.UsageAt = s.row.ID, s.row.At
		}
	}
}

func (u *usageTracker) detach(id identity, t time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if s := u.match(id, smart, t.Unix()); s != nil {
		s.id = identity{}
	}
}

func (u *usageTracker) resume(db *sql.DB, id identity, p *savedPause, t time.Time, placeholderAt int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	var exists bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM playback_usage WHERE id=? AND node=? AND at=? AND mode='smart' AND state='paused')", p.UsageID, id.Node, p.UsageAt).Scan(&exists); err != nil || !exists {
		return
	}
	s := u.session(id, smart, "progress", t.Unix())
	if s == nil {
		return
	}
	if s.row.ID != 0 {
		// A successful same-origin stream is logged as VPS before any
		// smart decision. Merge only the corresponding unrouted placeholder.
		if placeholderAt == 0 || s.row.At != placeholderAt || s.row.At < p.Last.Unix() || s.id.Item != id.Item || s.id.Device != id.Device || s.id.Session != id.Session {
			return
		}
		res, err := db.Exec(`DELETE FROM playback_usage WHERE id=? AND node=? AND at=? AND mode='smart'
 AND ((route='' AND state IN ('request','playing','paused')) OR (route='vps' AND state='request'))`, s.row.ID, id.Node, s.row.At)
		if err != nil {
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return
		}
	}
	s.row = usageRow{ID: p.UsageID, Node: id.Node, Mode: smart, At: p.UsageAt, Last: t.Unix(), Client: p.Play.Client, State: usagePaused, Route: p.Play.Route}
	s.saved = 0
	s.pausedUntil = p.Last.Add(pauseLifetime).Unix()
}
