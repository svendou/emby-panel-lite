package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

type playbackGroup struct {
	Client, Network, Source, Band string
	Target                        float64
}
type profileGroup struct {
	Shared       *sourceFacts `json:",omitempty"`
	NetworkAlias string
	playbackGroup
	Key                                    string
	Last                                   int64
	Threshold, Completed, Verified, Helped int
	Direct, Relay                          routeStats
	Tolerance                              tolerance
}
type deviceProfile struct {
	Node                int64
	Device, Alias, Mode string
	Last                int64
	Groups              []profileGroup
}

func (rt *router) deviceMode(node int64, device string) string {
	var mode string
	_ = rt.db.QueryRow("SELECT mode FROM route_devices WHERE node=? AND device=?", node, device).Scan(&mode)
	return mode
}
func readRouteAction(w http.ResponseWriter, r *http.Request, action string, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	return r.Header.Get("X-Panel-Action") == action && d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func (rt *router) deviceAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPut {
		var v struct {
			Node                int64
			Device, Alias, Mode string
		}
		if !readRouteAction(w, r, "device-policy", &v) || v.Node <= 0 || v.Device == "" || utf8.RuneCountInString(v.Alias) > 32 || !validMode(v.Mode) {
			http.Error(w, "设备设置无效", 400)
			return
		}
		order := rt.order(v.Node)
		order.Lock()
		defer order.Unlock()
		res, err := rt.db.Exec(`INSERT OR REPLACE INTO route_devices(node,device,alias,mode)
 SELECT ?,?,?,? WHERE EXISTS(SELECT 1 FROM route_state WHERE node=? AND device=?) AND ? IN (SELECT n.id`+smartNodeSource+")", v.Node, v.Device, strings.TrimSpace(v.Alias), v.Mode, v.Node, v.Device, v.Node)
		if err != nil {
			http.Error(w, "无法保存设备设置", 500)
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			http.Error(w, "设备或节点不可用", 409)
			return
		}
		jsonOut(w, map[string]bool{"ok": true})
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	node, ok := historyParam(r, "node")
	page, valid := historyParam(r, "page")
	if !ok || !valid || page > 2500 {
		http.Error(w, "无效的节点或分页参数", 400)
		return
	}
	now := time.Now()
	rows, err := rt.db.Query(`SELECT s.node,s.device,max(s.updated),coalesce(d.alias,''),coalesce(d.mode,'auto')
 FROM route_state s LEFT JOIN route_devices d ON s.node=d.node AND s.device=d.device
 WHERE s.device<>'' AND (?=0 OR s.node=?) AND s.node IN (SELECT n.id`+smartNodeSource+`)
 GROUP BY s.node,s.device ORDER BY max(s.updated) DESC,s.node,s.device LIMIT 21 OFFSET ?`, node, node, page*20)
	if err != nil {
		http.Error(w, "读取设备失败", 500)
		return
	}
	defer rows.Close()
	items := []deviceProfile{}
	for rows.Next() {
		var v deviceProfile
		if rows.Scan(&v.Node, &v.Device, &v.Last, &v.Alias, &v.Mode) != nil {
			http.Error(w, "设备数据异常", 500)
			return
		}
		items = append(items, v)
	}
	if rows.Err() != nil {
		http.Error(w, "设备读取中断", 500)
		return
	}
	more := len(items) > 20
	if more {
		items = items[:20]
	}
	studies := make(studyCache)
	for i := range items {
		if err = rt.profileGroupsCached(&items[i], now, studies); err != nil {
			http.Error(w, "读取学习记录失败", 500)
			return
		}
	}
	jsonOut(w, map[string]any{"items": items, "more": more})
}

func (rt *router) profileGroups(p *deviceProfile, now time.Time) error {
	return rt.profileGroupsCached(p, now, make(studyCache))
}
func (rt *router) profileGroupsCached(p *deviceProfile, now time.Time, studies studyCache) error {
	rows, err := rt.db.Query("SELECT s.k,s.updated,s.state,coalesce(n.alias,'') FROM route_state s LEFT JOIN route_networks n ON n.node=s.node AND n.network=CASE WHEN json_valid(s.state) THEN json_extract(s.state,'$.Group.Network') END WHERE s.node=? AND s.device=? ORDER BY s.updated DESC,s.k LIMIT 32", p.Node, p.Device)
	if err != nil {
		return err
	}
	defer rows.Close()
	p.Groups = []profileGroup{}
	var states []policyState
	for rows.Next() {
		var g profileGroup
		var raw string
		if err = rows.Scan(&g.Key, &g.Last, &raw, &g.NetworkAlias); err != nil {
			return err
		}
		var st policyState
		if json.Unmarshal([]byte(raw), &st) != nil {
			continue
		}
		st.useZone()
		rt.applyCancellations(g.Key, &st)
		g.playbackGroup = st.Group
		p.Groups = append(p.Groups, g)
		states = append(states, st)
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	cache := make(habitCache)
	for i, st := range states {
		g := &p.Groups[i]
		a := attempt{key: g.Key, summary: summary{Node: p.Node, Device: p.Device, Source: g.Source, Network: g.Network, Band: g.Band, Slot: slot(now)}}
		st.confirmWatches(now)
		if err := rt.borrowHabits(&a, &st, now, cache); err != nil {
			return err
		}
		a.describe(&st, now)
		study, err := rt.loadStudy(&a, now, studies)
		if err != nil {
			return err
		}
		study.apply(&a, &st, now)
		g.Shared = a.shared
		g.Threshold, g.Completed, g.Tolerance = a.Threshold, a.CompletedCount, a.Tolerance
		g.Direct, g.Relay, g.Verified, g.Helped = a.DirectStats, a.RelayStats, a.Verified, a.Helped
	}
	// Pre-0.17 states have no labels. Recover only matching anonymized context.
	needsContext := false
	for _, g := range p.Groups {
		if g.Band == "" {
			needsContext = true
			break
		}
	}
	if !needsContext {
		return nil
	}
	old, err := rt.db.Query("SELECT summary FROM playback_attempts WHERE node=? AND device=? ORDER BY id DESC LIMIT 40", p.Node, p.Device)
	if err != nil {
		return err
	}
	defer old.Close()
	for old.Next() {
		var raw string
		if err = old.Scan(&raw); err != nil {
			return err
		}
		var a attempt
		if json.Unmarshal([]byte(raw), &a.summary) != nil {
			continue
		}
		for i := range p.Groups {
			g := &p.Groups[i]
			if g.Band == "" && g.Key == rt.stateKey(&a) {
				g.playbackGroup = playbackGroup{a.Client, a.Network, a.Source, a.Band, a.TargetMbps}
			}
		}
	}
	return old.Err()
}
