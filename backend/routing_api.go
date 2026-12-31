package main

import (
	"database/sql"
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

func playbackPage(w http.ResponseWriter, r *http.Request) (node, before int64, ok bool) {
	node, validNode := historyParam(r, "node")
	before, validPage := historyParam(r, "before")
	if !validNode || !validPage {
		http.Error(w, "无效的节点或分页参数", 400)
		return 0, 0, false
	}
	return node, before, true
}

// Both history tables use the same columns and a descending keyset cursor.
func (rt *router) historyRows(query string, node, before int64) (*sql.Rows, error) {
	var args []any
	if node > 0 {
		query += " AND h.node=?"
		args = append(args, node)
	}
	if before > 0 {
		query += " AND h.id<?"
		args = append(args, before)
	}
	return rt.db.Query(query+" ORDER BY h.id DESC LIMIT ?", append(args, historyPageSize+1)...)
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
	order := rt.order(node)
	order.Lock()
	defer order.Unlock()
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
	if _, err = tx.Exec("DELETE FROM route_checkpoint WHERE node=?", node); err != nil {
		return err
	}
	if device == "" {
		if _, err = tx.Exec("DELETE FROM route_networks WHERE node=?", node); err != nil {
			return err
		}
	}
	for _, table := range []string{"playback_attempts", "route_quality", "route_results", "route_state", "route_days", "route_devices"} {
		if _, err = tx.Exec("DELETE FROM "+table+" WHERE node=? AND (?='' OR device=?)", node, device, device); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	rt.mu.Lock()
	rt.cancellations.Range(func(k, _ any) bool {
		u := k.(replayUndo)
		if u.node == node && (device == "" || u.device == device) {
			rt.cancellations.Delete(k)
		}
		return true
	})
	rt.clearMemory(node, device)
	rt.mu.Unlock()
	return nil
}
func (rt *router) api(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	node, before, ok := playbackPage(w, r)
	if !ok {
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
	if !rt.retryCancellations(node) {
		http.Error(w, "重播撤销待写入，请检查存储", 503)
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
	var starts []episodeStart
	items := []summary{}
	paused := []summary{}
	rt.mu.Lock()
	for _, a := range rt.active {
		if selected[a.Node] {
			if start, ok := a.episodeStart(); ok {
				starts = append(starts, start)
			}
			v := a.display(time.Now(), false)
			if v.Phase == "paused" {
				paused = append(paused, v)
			} else {
				items = append(items, v)
			}
		}
	}
	rt.mu.Unlock()
	recent := []summary{}
	query := "SELECT h.id,h.node,h.at,h.summary FROM playback_attempts h WHERE h." + recentHistory + " AND h.node IN (SELECT n.id" + smartNodeSource + ") AND CASE WHEN json_valid(h.summary) THEN coalesce(h.summary->>'Phase','')!='request' ELSE 0 END"
	rows, err := rt.historyRows(query, node, before)
	if err != nil {
		http.Error(w, "无法读取分流记录", 500)
		return
	}
	defer rows.Close()
	asOf := time.Now()
	var last, next int64
	for rows.Next() {
		if len(recent) == historyPageSize {
			next = last
			break
		}
		var raw string
		var play storedPlay
		var id, at int64
		if rows.Scan(&last, &id, &at, &raw) == nil && selected[id] && json.Unmarshal([]byte(raw), &play) == nil && play.Node == id {
			play.historyPhase(at, starts)
			v := play.summary
			v.RecordedAt = at
			if v.Adjustment != nil {
				v.Adjustment.Confirmed = v.Adjustment.active(asOf)
			}
			v.Effect = v.Effect.visible(at, asOf)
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
	trends, err := rt.trendRows(node, now)
	if err != nil {
		http.Error(w, "无法读取分流趋势", 500)
		return
	}
	visible := trends[:0]
	for _, row := range trends {
		if selected[row.Node] {
			visible = append(visible, row)
		}
	}
	jsonOut(w, map[string]any{"paused": paused, "trends": visible, "load": map[string]any{"mbps": rt.upload.mbps(now), "streams": rt.concurrent.Load(), "capacity": rt.capacity}, "serverTime": now.Unix(), "nextBefore": next, "smartNodes": nodes, "slot": slot(now), "items": items, "recent": recent, "size": size, "used": used, "events": n, "last": rt.health.Last.Load(), "next": rt.health.Next.Load(), "pressure": used >= 256<<20, "failure": rt.health.Failed.Load() || rt.health.trafficError.Load() || rt.health.usageError.Load() || rt.writeError.Load()})
}
