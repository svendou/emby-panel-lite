package main

import (
	"context"
	"database/sql"
	"net/http"
	"regexp"
	"slices"
	"time"
)

const measuredScoreSQL = `CASE WHEN NOT coalesce(json_extract(summary,'$.LogOnly'),0) AND NOT coalesce(json_extract(summary,'$.Provisional'),0)
 AND json_extract(summary,'$.Score') BETWEEN 0 AND 100 THEN json_extract(summary,'$.Score') END`
const abnormalPlaybackSQL = `json_extract(summary,'$.Status') IN ('failed','degraded','suspected_stall','loading_stall')`

// Project only the immutable measurements. Later edits to replay evidence or
// episode labels must not double count an attempt or replace its measured score.
const qualityProjection = `INSERT INTO route_quality(node,device,started,source,band,route,score,target,bad,completed,replay)
 SELECT node,device,json_extract(summary,'$.At'),coalesce(json_extract(summary,'$.Source'),''),coalesce(json_extract(summary,'$.Band'),'unknown'),json_extract(summary,'$.Route'),
 ` + measuredScoreSQL + `,
 json_extract(summary,'$.Threshold'),coalesce(` + abnormalPlaybackSQL + `,0),
 coalesce(json_extract(summary,'$.Completed'),0),coalesce(json_extract(summary,'$.QuickReplay'),0)
 FROM playback_attempts WHERE CASE WHEN json_valid(summary) THEN
 json_extract(summary,'$.At') BETWEEN 1 AND at AND json_extract(summary,'$.Route') IN ('direct','vps')
 AND coalesce(json_extract(summary,'$.Phase'),'')!='request' END`

func migrateQuality(tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='route_quality')").Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err := tx.Exec(`CREATE TABLE route_quality(
 id INTEGER PRIMARY KEY AUTOINCREMENT,node INTEGER,device TEXT,started INTEGER,
 source TEXT,band TEXT,route TEXT,score INTEGER,target INTEGER,bad INTEGER,completed INTEGER,replay INTEGER);
 CREATE INDEX quality_time ON route_quality(started);
 CREATE INDEX quality_node ON route_quality(node,started);
 CREATE TRIGGER limit_quality AFTER INSERT ON route_quality BEGIN
 DELETE FROM route_quality WHERE id<=new.id-100000; END;
 CREATE TRIGGER delete_quality AFTER DELETE ON nodes BEGIN DELETE FROM route_quality WHERE node=old.id; END;
 CREATE TRIGGER reset_quality AFTER UPDATE OF target_url ON nodes WHEN old.target_url<>new.target_url
 BEGIN DELETE FROM route_quality WHERE node=old.id; END;
 CREATE TRIGGER quality_observation AFTER INSERT ON playback_attempts WHEN new.summary!=''
 BEGIN ` + qualityProjection + ` AND id=new.id; END;
 CREATE TRIGGER quality_result AFTER UPDATE OF summary ON playback_attempts WHEN old.summary='' AND new.summary!=''
 BEGIN ` + qualityProjection + ` AND id=new.id; END;
 ` + qualityProjection + ` AND at>unixepoch('now','-1 day') ORDER BY id`)
	return err
}

type qualityCount struct {
	devices                                                                map[string]bool
	Plays, Scored, Score, Targets, Target, Passed, Bad, Completed, Replays int
}
type qualityEvent struct {
	source, band, route, device           string
	started                               int64
	score, target, bad, completed, replay int
}

func (c *qualityCount) add(e qualityEvent) {
	c.Plays++
	c.Bad += e.bad
	c.Completed += e.completed
	c.Replays += e.replay
	if e.score < 0 {
		return
	}
	c.Scored++
	c.Score += e.score
	if e.target > 0 && e.target <= 100 {
		c.Targets++
		c.Target += e.target
		if e.score >= e.target {
			c.Passed++
		}
	}
}

type qualityLine struct {
	Total   qualityCount
	Periods [len(qualityWindows)]map[string]*qualityCount
	Current map[string]*qualityCount
}
type qualityWindow struct {
	Name       string
	Start, End int
}

var qualityWindows = [...]qualityWindow{{"凌晨", 0, 6}, {"早高峰", 6, 10}, {"日间", 10, 18}, {"晚高峰", 18, 22}, {"深夜", 22, 24}}

type qualityReport struct {
	Bands   []string
	Windows []qualityWindow
	Sources []string
	Lines   map[string]*qualityLine
	Slot    int
	Advice  map[string]string
}

func qualityPeriod(h int) int {
	for i, w := range qualityWindows {
		if h < w.End {
			return i
		}
	}
	return len(qualityWindows) - 1
}

var qualitySource = regexp.MustCompile("^[0-9a-f]{24}$")
var qualityBands = []string{"low", "medium", "high", "ultra"}

func addQuality(m map[string]*qualityCount, e qualityEvent) *qualityCount {
	if m[e.band] == nil {
		m[e.band] = &qualityCount{}
	}
	m[e.band].add(e)
	return m[e.band]
}

// An aggregate suggestion, never a prediction of a particular device's route.
func qualityAdvice(d, v *qualityCount) string {
	if d == nil || d.Scored < 3 {
		return "few_direct"
	}
	if d.Targets != d.Scored {
		return "no_target"
	}
	if d.Score >= d.Target {
		return "qualified"
	}
	if v == nil || v.Scored < 3 {
		return "few_relay"
	}
	if v.Targets != v.Scored {
		return "no_target"
	}
	sameDevice := len(d.devices) == 1 && len(v.devices) == 1
	for device := range d.devices {
		sameDevice = sameDevice && v.devices[device]
	}
	if !sameDevice && !comparableRoutes(routeStats{Count: d.Scored}, routeStats{Count: v.Scored}, len(d.devices), len(v.devices)) {
		return "devices"
	}
	if v.Score < v.Target {
		return "below"
	}
	if int64(v.Score)*int64(d.Scored) < int64(d.Score+10*d.Scored)*int64(v.Scored) {
		return "close"
	}
	return "better"
}

func (rt *router) qualityReport(ctx context.Context, node int64, period, source string, now time.Time) (qualityReport, error) {
	out := qualityReport{Bands: qualityBands, Windows: qualityWindows[:], Slot: slot(now), Sources: []string{}, Lines: map[string]*qualityLine{}, Advice: map[string]string{}}

	for _, route := range []string{"direct", "vps"} {
		l := &qualityLine{Current: map[string]*qualityCount{}}
		for i := range l.Periods {
			l.Periods[i] = map[string]*qualityCount{}
		}
		out.Lines[route] = l

	}
	start := dayStart(localDay(now) - 6)
	switch period {
	case "24h":
		start = now.Unix() - 86400 + 1
	case "30d":
		start = dayStart(localDay(now) - 29)
	}
	query := `SELECT started,source,band,route,coalesce(device,''),coalesce(score,-1),coalesce(target,0),bad,completed,replay
 FROM route_quality WHERE started BETWEEN ? AND ? AND node IN (SELECT n.id` + smartNodeSource + ")"
	args := []any{start, now.Unix()}
	if node != 0 {
		query += " AND node=?"
		args = append(args, node)
	}
	rows, err := rt.db.QueryContext(ctx, query, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	sources := map[string]bool{}
	unknown := false
	for rows.Next() {
		var e qualityEvent
		if err = rows.Scan(&e.started, &e.source, &e.band, &e.route, &e.device, &e.score, &e.target, &e.bad, &e.completed, &e.replay); err != nil {
			return out, err
		}
		if node != 0 && qualitySource.MatchString(e.source) {
			sources[e.source] = true
		} else {
			unknown = true
		}
		if source != "" && source != e.source {
			continue
		}
		l := out.Lines[e.route]
		if l == nil {
			continue
		}
		l.Total.add(e)
		if !slices.Contains(qualityBands, e.band) {
			continue
		}
		hour := slot(time.Unix(e.started, 0))
		addQuality(l.Periods[qualityPeriod(hour)], e)
		if hour == out.Slot {
			c := addQuality(l.Current, e)
			// Only the first two distinct devices are needed to establish coverage.
			if e.score >= 0 && e.device != "" && len(c.devices) < 2 {
				if c.devices == nil {
					c.devices = map[string]bool{}
				}
				c.devices[e.device] = true
			}
		}
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	for s := range sources {
		out.Sources = append(out.Sources, s)
	}
	slices.Sort(out.Sources)
	for _, band := range qualityBands {
		switch {
		case node == 0:
			out.Advice[band] = "node"
		case source == "" && len(sources) == 0 && unknown:
			out.Advice[band] = "unknown_source"
		case source == "" && (len(sources) > 1 || unknown):
			out.Advice[band] = "source"
		default:
			out.Advice[band] = qualityAdvice(out.Lines["direct"].Current[band], out.Lines["vps"].Current[band])
		}
	}
	return out, nil
}

func (rt *router) qualityAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" {
		http.Error(w, "method not allowed", 405)
		return
	}
	node, ok := historyParam(r, "node")
	q := r.URL.Query()
	period, source := q.Get("period"), q.Get("source")
	if !ok || len(q["period"]) > 1 || len(q["source"]) > 1 || !slices.Contains([]string{"", "24h", "7d", "30d"}, period) || source != "" && (node == 0 || !qualitySource.MatchString(source)) {
		http.Error(w, "筛选参数无效", 400)
		return
	}
	data, err := rt.qualityReport(r.Context(), node, period, source, time.Now())
	if err != nil {
		http.Error(w, "读取时段质量失败", 500)
		return
	}
	jsonOut(w, data)
}
