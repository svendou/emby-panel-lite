package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

const historyPageSize = 20
const recentHistory = "at > unixepoch('now','-1 day')"

func historyParam(r *http.Request, key string) (int64, bool) {
	ids, ok := r.URL.Query()[key]
	if !ok {
		return 0, true
	}
	if len(ids) != 1 {
		return 0, false
	}
	v, err := strconv.ParseInt(ids[0], 10, 64)
	return v, err == nil && v >= 0
}

const smartNodeSource = " FROM nodes n JOIN node_entries e ON e.node_id=n.id WHERE n.enabled=1 AND e.policy='smart'"

var errInactiveNode = errors.New("该节点未启用智能分流，请刷新后重试")

type routingNode struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (rt *router) smartNodes() ([]routingNode, error) {
	rows, err := rt.db.Query("SELECT n.id,n.name" + smartNodeSource + " ORDER BY n.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nodes := []routingNode{}
	for rows.Next() {
		var n routingNode
		if err := rows.Scan(&n.ID, &n.Name); err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

func (rt *router) reset(node int64, device string) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	tx, err := rt.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var eligible bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1"+smartNodeSource+" AND n.id=?)", node).Scan(&eligible); err != nil {
		return err
	}
	if !eligible {
		return errInactiveNode
	}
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
	node, validNode := historyParam(r, "node")
	before, validPage := historyParam(r, "before")
	if !validPage || !validNode {
		http.Error(w, "无效的节点或分页参数", 400)
		return
	}
	switch r.Method {
	case "POST":
		var input struct {
			Node   int64
			Device string
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		decoder.DisallowUnknownFields()
		if r.Header.Get("X-Panel-Action") != "reset-learning" || decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || input.Node <= 0 || (node != 0 && node != input.Node) {
			http.Error(w, "请选择节点", 400)
			return
		}
		if err := rt.reset(input.Node, input.Device); errors.Is(err, errInactiveNode) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		} else if err != nil {
			http.Error(w, "清理失败", 500)
			return
		}
	case "GET":
	default:
		http.Error(w, "method not allowed", 405)
		return
	}
	nodes, err := rt.smartNodes()
	if err != nil {
		http.Error(w, "无法读取智能节点", 500)
		return
	}
	selected := make(map[int64]bool, len(nodes))
	for _, n := range nodes {
		if node == 0 || node == n.ID {
			selected[n.ID] = true
		}
	}
	items := []summary{}
	rt.mu.Lock()
	for _, a := range rt.active {
		if selected[a.Node] {
			if a.Route == "" {
				pending := a.summary
				pending.estimate = estimate{Status: "pending", Score: -1}
				items = append(items, pending)
			} else {
				items = append(items, a.current())
			}
		}
	}
	rt.mu.Unlock()
	recent := []summary{}
	query := "SELECT id,node,summary FROM playback_attempts WHERE " + recentHistory + " AND node IN (SELECT n.id" + smartNodeSource + ")"
	var args []any
	if node > 0 {
		query += " AND node=?"
		args = append(args, node)
	}
	if before > 0 {
		query += " AND id<?"
		args = append(args, before)
	}
	rows, err := rt.db.Query(query+" ORDER BY id DESC LIMIT ?", append(args, historyPageSize+1)...)
	if err != nil {
		http.Error(w, "无法读取分流记录", 500)
		return
	}
	defer rows.Close()
	var last, next int64
	for rows.Next() {
		if len(recent) == historyPageSize {
			next = last
			break
		}
		var raw string
		var v summary
		var id int64
		if rows.Scan(&last, &id, &raw) == nil && selected[id] && json.Unmarshal([]byte(raw), &v) == nil && v.Node == id {
			v.restoreReference()
			recent = append(recent, v)
		}
	}
	if err := rows.Close(); err != nil {
		http.Error(w, "读取历史失败", 500)
		return
	}
	size, used, err := databaseSize(rt.db)
	var n int
	if err != nil || rows.Err() != nil || rt.db.QueryRow("SELECT n FROM traffic_size WHERE id=1").Scan(&n) != nil {
		http.Error(w, "无法读取存储状态", 500)
		return
	}
	now := time.Now()
	jsonOut(w, map[string]any{"nextBefore": next, "smartNodes": nodes, "slot": slot(now), "items": items, "recent": recent, "size": size, "used": used, "events": n, "last": rt.health.Last.Load(), "next": rt.health.Next.Load(), "pressure": used >= 256<<20, "failure": rt.health.Failed.Load() || rt.health.trafficError.Load() || rt.health.usageError.Load() || rt.writeError.Load()})
}
