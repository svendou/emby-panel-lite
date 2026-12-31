package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Keep the seven-day facts independent from the 24-hour decision snapshots.
// Device, network and source are the router's keyed digests.
func recordResult(tx *sql.Tx, id int64, t time.Time, v summary, bytes int64) error {
	if v.LogOnly || (v.Route != "direct" && v.Route != "vps") {
		return nil
	}
	var score, gain any
	if v.Score >= 0 && !v.Provisional {
		score = v.Score
	}
	grade := ""
	if v.Route == "direct" {
		bytes = 0
	} else if v.Isolated {
		grade = "isolated"
	} else if e := v.Effect; e != nil {
		grade = e.Grade
		if grade != "insufficient" && grade != "reopened" {
			gain = e.Gain
		}
	}
	_, err := tx.Exec(`INSERT INTO route_results(play,at,node,device,network,source,band,route,reason,score,grade,gain,bytes)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, t.Unix(), v.Node, v.Device, v.Network, v.Source, v.Band, v.Route, v.Reason, score, grade, gain, bytes)
	return err
}

type resultCounts struct {
	Plays, Scored, Score, Verified, Helped, Insufficient, Pending, Reopened, Isolated, Gain, Pairs int
	Bytes                                                                                          int64
}

func (r *resultCounts) add(x resultCounts) {
	r.Plays += x.Plays
	r.Scored += x.Scored
	r.Score += x.Score
	r.Verified += x.Verified
	r.Helped += x.Helped
	r.Insufficient += x.Insufficient
	r.Pending += x.Pending
	r.Reopened += x.Reopened
	r.Isolated += x.Isolated
	r.Gain += x.Gain
	r.Pairs += x.Pairs
	r.Bytes += x.Bytes
}
func (r *resultCounts) fields() []any {
	return []any{&r.Plays, &r.Scored, &r.Score, &r.Verified, &r.Helped, &r.Insufficient, &r.Pending, &r.Reopened, &r.Isolated, &r.Gain, &r.Pairs, &r.Bytes}
}

type resultDay struct {
	Date          string
	Direct, Relay resultCounts
}
type resultGroup struct {
	ID, Node                                                 int64
	Device, Network, Source, Band, DeviceAlias, NetworkAlias string
	resultCounts
}
type routingAnalysis struct {
	Days          [7]resultDay
	Direct, Relay resultCounts
	Reasons       map[string]int
	Groups        []resultGroup
	More          bool
}
type resultFilter struct {
	node, page   int64
	search, band string
}

const resultScope = `WITH events AS (
 SELECT *, CASE
 WHEN grade IN ('','insufficient','isolated','reopened') THEN grade
 WHEN at>=? THEN 'pending' ELSE grade END AS outcome
 FROM route_results WHERE at BETWEEN ? AND ? AND node IN (SELECT n.id` + smartNodeSource + `)`
const resultColumns = `count(*),count(score),coalesce(sum(score),0),
 sum(outcome IN ('effective','strong','slight','flat','worse','failed','below_target','reopened')) AS verified,
 sum(outcome IN ('effective','strong')) AS helped,
 sum(outcome='insufficient') AS insufficient,sum(outcome='pending'),sum(outcome='reopened'),sum(outcome='isolated'),
 coalesce(sum(gain) FILTER(WHERE outcome!='pending'),0),count(gain) FILTER(WHERE outcome!='pending'),sum(bytes)`

func (rt *router) analyze(ctx context.Context, f resultFilter, now time.Time) (routingAnalysis, error) {
	out := routingAnalysis{Reasons: map[string]int{}, Groups: []resultGroup{}}
	first := localDay(now) - 6
	for i := range out.Days {
		out.Days[i].Date = time.Unix((first+int64(i))*86400, 0).UTC().Format("2006-01-02")
	}
	args := []any{now.Unix() - 60, dayStart(first), now.Unix()}
	scope := resultScope
	if f.node != 0 {
		scope += " AND node=?"
		args = append(args, f.node)
	}
	scope += ") "
	tx, err := rt.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	// SQLite has no per-query IANA zone. Bind the actual local boundaries
	// without changing the indexed time range or the group query arguments.
	dailyArgs := append([]any(nil), args...)
	for i := int64(1); i < 7; i++ {
		dailyArgs = append(dailyArgs, dayStart(first+i))
	}
	rows, err := tx.QueryContext(ctx, scope+`SELECT CASE
 WHEN at<? THEN 0 WHEN at<? THEN 1 WHEN at<? THEN 2
 WHEN at<? THEN 3 WHEN at<? THEN 4 WHEN at<? THEN 5 ELSE 6 END AS day,
 route,reason,`+resultColumns+` FROM events GROUP BY day,route,reason`, dailyArgs...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var day int64
		var route, reason string
		var c resultCounts
		if err := rows.Scan(append([]any{&day, &route, &reason}, c.fields()...)...); err != nil {
			return out, err
		}
		d := &out.Days[day]
		if route == "direct" {
			d.Direct.add(c)
			out.Direct.add(c)
		} else {
			d.Relay.add(c)
			out.Relay.add(c)
			out.Reasons[reason] += c.Plays
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	// Limit text filtering and alias lookups to relay groups, not individual plays.
	query := scope + `, grouped AS (
 SELECT max(id) AS id,node,device,network,source,band,` + resultColumns + `
 FROM events WHERE route='vps' GROUP BY node,device,network,source,band)
 SELECT g.*,coalesce(d.alias,''),coalesce(n.alias,'') FROM grouped g
 LEFT JOIN route_devices d ON d.node=g.node AND d.device=g.device
 LEFT JOIN route_networks n ON n.node=g.node AND n.network=g.network
 WHERE 1=1`
	if f.band != "" {
		query += " AND g.band=?"
		args = append(args, f.band)
	}
	if f.search != "" {
		query += ` AND instr(lower(g.device||' '||g.network||' '||g.source||' '||coalesce(d.alias,'')||' '||coalesce(n.alias,'')),lower(?))>0`
		args = append(args, f.search)
	}
	query += ` ORDER BY verified-helped DESC,insufficient DESC,g.id DESC LIMIT 11 OFFSET ?`
	groups, err := tx.QueryContext(ctx, query, append(args, f.page*10)...)
	if err != nil {
		return out, err
	}
	defer groups.Close()
	for groups.Next() {
		if len(out.Groups) == 10 {
			out.More = true
			break
		}
		var g resultGroup
		fields := append([]any{&g.ID, &g.Node, &g.Device, &g.Network, &g.Source, &g.Band}, g.fields()...)
		if err := groups.Scan(append(fields, &g.DeviceAlias, &g.NetworkAlias)...); err != nil {
			return out, err
		}
		out.Groups = append(out.Groups, g)
	}
	return out, groups.Err()
}

type resultSnapshot struct {
	At       int64
	Decision *routeDecision
	Effect   *switchResult
	Isolated bool
}

func (rt *router) snapshots(ctx context.Context, id int64) ([]resultSnapshot, error) {
	rows, err := rt.db.QueryContext(ctx, `SELECT a.at,a.summary FROM route_results g
 JOIN route_results r ON (r.node,r.device,r.network,r.source,r.band)=(g.node,g.device,g.network,g.source,g.band)
 JOIN playback_attempts a ON a.id=r.play AND a.node=r.node AND a.at=r.at AND a.device=r.device
 WHERE g.id=? AND r.route='vps' AND a.at>unixepoch('now','-1 day') AND a.at<=unixepoch()
 AND g.node IN (SELECT n.id`+smartNodeSource+`) ORDER BY r.at DESC,r.id DESC LIMIT 10`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []resultSnapshot{}
	for rows.Next() {
		var raw []byte
		var row resultSnapshot
		if err := rows.Scan(&row.At, &raw); err != nil {
			return nil, err
		}
		var v summary
		if json.Unmarshal(raw, &v) == nil && v.Decision != nil {
			row.Decision, row.Effect, row.Isolated = v.Decision, v.Effect, v.Isolated
			row.Effect = row.Effect.visible(row.At, time.Now())
			list = append(list, row)
		}
	}
	return list, rows.Err()
}
func (rt *router) analysisAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" {
		http.Error(w, "method not allowed", 405)
		return
	}
	node, nOK := historyParam(r, "node")
	page, pOK := historyParam(r, "page")
	group, gOK := historyParam(r, "group")
	q := r.URL.Query()
	f := resultFilter{node, page, strings.TrimSpace(q.Get("search")), q.Get("band")}
	if !nOK || !pOK || !gOK || page > 10000 || len(f.search) > 128 || len(f.band) > 16 {
		http.Error(w, "筛选参数无效", 400)
		return
	}
	scope := node
	if group > 0 {
		scope = 0
	}
	if !rt.retryCancellations(scope) {
		http.Error(w, "重播撤销待写入，请检查存储", 503)
		return
	}
	var data any
	var err error
	if group > 0 {
		data, err = rt.snapshots(r.Context(), group)
	} else {
		data, err = rt.analyze(r.Context(), f, time.Now())
	}
	if err != nil {
		http.Error(w, "读取分流效果失败", 500)
		return
	}
	jsonOut(w, data)
}
