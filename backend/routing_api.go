package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

func (rt *router) reset(node int64, device string) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	tx, err := rt.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"playback_attempts", "route_state", "route_days"} {
		if _, err = tx.Exec("DELETE FROM "+table+" WHERE node=? AND (?='' OR device=?)", node, device, device); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	rt.clearMemory(node, device)
	return nil
}
func (rt *router) api(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case "POST":
		var input struct {
			Node   int64
			Device string
		}
		if r.Header.Get("X-Panel-Action") != "reset-learning" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&input) != nil || input.Node <= 0 {
			http.Error(w, "请选择节点", 400)
			return
		}
		if rt.reset(input.Node, input.Device) != nil {
			http.Error(w, "清理失败", 500)
			return
		}
	case "GET":
	default:
		http.Error(w, "method not allowed", 405)
		return
	}
	node, _ := strconv.ParseInt(r.URL.Query().Get("node"), 10, 64)
	items := []summary{}
	rt.mu.Lock()
	for _, a := range rt.active {
		if a.Route != "" && (node == 0 || a.Node == node) {
			items = append(items, a.current())
		}
	}
	rt.mu.Unlock()
	recent := []summary{}
	query := "SELECT summary FROM playback_attempts"
	var args []any
	if node > 0 {
		query += " WHERE node=?"
		args = append(args, node)
	}
	rows, err := rt.db.Query(query+" ORDER BY id DESC LIMIT 40", args...)
	if err != nil {
		http.Error(w, "无法读取分流记录", 500)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var v summary
		if rows.Scan(&raw) == nil && json.Unmarshal([]byte(raw), &v) == nil {
			recent = append(recent, v)
		}
	}
	size, used, err := databaseSize(rt.db)
	var n int
	if err != nil || rows.Err() != nil || rt.db.QueryRow("SELECT n FROM traffic_size WHERE id=1").Scan(&n) != nil {
		http.Error(w, "无法读取存储状态", 500)
		return
	}
	now := time.Now()
	jsonOut(w, map[string]any{"slot": slot(now), "items": items, "recent": recent, "size": size, "used": used, "events": n, "last": rt.health.Last.Load(), "next": rt.health.Next.Load(), "pressure": used >= 256<<20, "failure": rt.health.Failed.Load() || rt.health.trafficError.Load() || rt.writeError.Load()})
}
