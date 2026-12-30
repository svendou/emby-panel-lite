package main

import (
	"net/http"
	"sync"
	"time"
)

// Identifiers are used in memory only. The durable row contains no device,
// session, account, item, IP, URL or raw header from the request.
type usageRow struct {
	ID, Node, At, Last         int64
	Name, Client, Route, State string
	Mode                       strategy
}
type usageSession struct {
	id    identity
	row   usageRow
	saved int64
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
		if s.id.epoch != id.epoch || s.id.Node != id.Node || s.row.Mode != mode || now-s.row.Last > 120 || now-s.row.At >= 86400 {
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
	s := u.match(id, mode, now)
	if s == nil {
		if e.kind == "stop" {
			return
		}
		entry := usageSession{id: id, row: usageRow{Node: id.Node, At: now, Mode: mode, State: "request"}}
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
		return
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
		row.State = "playing"
	case "stop":
		row.State = "stopped"
	}
	if e.paused && e.kind != "stop" {
		row.State = "paused"
	}
	if e.failed {
		row.State = "failed"
	}
	if row.ID != 0 && row.State == previous.State && row.Route == previous.Route && row.Client == previous.Client && now-s.saved < 60 {
		return
	}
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
	if e.kind == "stop" || e.failed {
		s.id = identity{}
	}
}

func (rt *router) usageAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" {
		http.Error(w, "method not allowed", 405)
		return
	}
	node, ok := historyParam(r, "node")
	before, valid := historyParam(r, "before")
	if !ok || !valid {
		http.Error(w, "无效的节点或分页参数", 400)
		return
	}
	query := "SELECT u.id,u.node,n.name,u.at,u.last,u.mode,u.route,u.client,u.state FROM playback_usage u JOIN nodes n ON n.id=u.node WHERE u." + recentHistory
	var args []any
	if node > 0 {
		query += " AND u.node=?"
		args = append(args, node)
	}
	if before > 0 {
		query += " AND u.id<?"
		args = append(args, before)
	}
	rows, err := rt.db.Query(query+" ORDER BY u.id DESC LIMIT ?", append(args, historyPageSize+1)...)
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
		if now-v.Last > 120 && (v.State == "playing" || v.State == "paused") {
			v.State = "idle"
		}
		items = append(items, v)
	}
	if rows.Err() != nil {
		http.Error(w, "读取使用记录失败", 500)
		return
	}
	jsonOut(w, map[string]any{"items": items, "nextBefore": next, "failure": rt.health.usageError.Load()})
}
