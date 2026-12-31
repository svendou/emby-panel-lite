package main

import (
	"database/sql"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

type budgetState struct {
	Quota, Price, Used float64
	Enabled            bool
}

func (b budgetState) valid() bool {
	return b.Quota >= 0 && b.Quota <= 1e9 && b.Price >= 0 && b.Price <= 1e6 && b.Used >= 0 && (!b.Enabled || b.Quota > 0)
}
func loadBudget(db *sql.DB, t time.Time) (budgetState, error) {
	var b budgetState
	var used int64
	err := db.QueryRow("SELECT quota,price,enabled,coalesce((SELECT bytes FROM traffic_month WHERE month=?),0) FROM route_budget WHERE id=1", t.UTC().Format("2006-01")).Scan(&b.Quota, &b.Price, &b.Enabled, &used)
	b.Used = bytesToGB(used)
	return b, err
}
func (rt *router) budgetAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "PUT" {
		var b budgetState
		if !readRouteAction(w, r, "budget", &b) || !b.valid() || b.Used != 0 {
			http.Error(w, "请检查额度和单价", 400)
			return
		}
		if _, err := rt.db.Exec("UPDATE route_budget SET quota=?,price=?,enabled=? WHERE id=1", b.Quota, b.Price, b.Enabled); err != nil {
			http.Error(w, "保存流量设置失败", 500)
			return
		}
	} else if r.Method != "GET" {
		http.Error(w, "method not allowed", 405)
		return
	}
	b, err := loadBudget(rt.db, time.Now())
	if err != nil {
		http.Error(w, "读取月度流量失败", 500)
		return
	}
	jsonOut(w, b)
}

type networkPolicy struct {
	Node                 int64
	Network, Alias, Mode string
}
type networkRow struct {
	networkPolicy
	Devices, Groups int
	Last            int64
}

const networkStates = `WITH groups AS (
 SELECT node,device,updated,CASE WHEN json_valid(state) THEN json_extract(state,'$.Group.Network') END AS net
 FROM route_state WHERE node IN (SELECT n.id` + smartNodeSource + `)) `

func (rt *router) networkAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "PUT" {
		var p networkPolicy
		if !readRouteAction(w, r, "network", &p) || p.Node <= 0 || p.Network == "" || utf8.RuneCountInString(p.Alias) > 32 || !validMode(p.Mode) {
			http.Error(w, "请检查网络设置", 400)
			return
		}
		rt.mu.Lock()
		defer rt.mu.Unlock()
		res, err := rt.db.Exec(networkStates+`INSERT OR REPLACE INTO route_networks(node,network,alias,mode)
  SELECT ?,?,?,? WHERE EXISTS(SELECT 1 FROM groups WHERE node=? AND net=?)`, p.Node, p.Network, strings.TrimSpace(p.Alias), p.Mode, p.Node, p.Network)
		if err != nil {
			http.Error(w, "保存网络设置失败", 500)
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			http.Error(w, "此网络已不可用", 409)
			return
		}
		jsonOut(w, map[string]bool{"ok": true})
		return
	}
	if r.Method != "GET" {
		http.Error(w, "method not allowed", 405)
		return
	}
	node, ok := historyParam(r, "node")
	page, valid := historyParam(r, "page")
	if !ok || !valid || page > 2500 {
		http.Error(w, "无效的节点或页码", 400)
		return
	}
	rows, err := rt.db.Query(networkStates+`SELECT g.node,g.net,coalesce(p.alias,''),coalesce(p.mode,'auto'),count(distinct g.device),count(*),max(g.updated)
 FROM groups g LEFT JOIN route_networks p ON p.node=g.node AND p.network=g.net
 WHERE g.net<>'' AND (?=0 OR g.node=?) GROUP BY g.node,g.net ORDER BY max(g.updated) DESC,g.node,g.net LIMIT 21 OFFSET ?`, node, node, page*20)
	if err != nil {
		http.Error(w, "读取网络环境失败", 500)
		return
	}
	defer rows.Close()
	items := []networkRow{}
	for rows.Next() {
		var n networkRow
		if rows.Scan(&n.Node, &n.Network, &n.Alias, &n.Mode, &n.Devices, &n.Groups, &n.Last) != nil {
			http.Error(w, "网络记录异常", 500)
			return
		}
		items = append(items, n)
	}
	if rows.Err() != nil {
		http.Error(w, "网络记录读取中断", 500)
		return
	}
	more := len(items) > 20
	if more {
		items = items[:20]
	}
	jsonOut(w, map[string]any{"items": items, "more": more})
}
func validMode(mode string) bool { return mode == "direct" || mode == "vps" || mode == "auto" }
func (rt *router) controls(f *decisionFacts, node int64, network string, t time.Time) {
	b, err := loadBudget(rt.db, t)
	if err == nil {
		f.Budget = b
	}
	if network != "" {
		_ = rt.db.QueryRow("SELECT mode FROM route_networks WHERE node=? AND network=?", node, network).Scan(&f.NetworkMode)
	}
}
