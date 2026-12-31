package main

import (
	"sync"
	"time"
)

type trend struct {
	Verified, Helped, Uncertain, Isolated          int
	Node                                           int64
	Route                                          string
	Bucket, Plays, Scored, Bad, Replays, Completed int
	Average                                        float64
}
type trendCache struct {
	sync.Mutex
	until time.Time
	rows  []trend
}

func (c *trendCache) invalidate() {
	c.Lock()
	c.until = time.Time{}
	c.Unlock()
}

// One grouped scan serves all filters and pages for thirty seconds.
// Bucket 0 is the most recent six hours. Exclude tentative scores from means.
func (rt *router) trendRows(node int64, now time.Time) ([]trend, error) {
	c := &rt.trends
	c.Lock()
	defer c.Unlock()
	if !now.Before(c.until) {
		rows, err := rt.db.Query(`WITH events AS (
 SELECT node, (? - at)/21600 AS bucket,
 ? - at AS age, summary->>'Isolated' AS isolated, summary->>'Effect'->>'Grade' AS grade,
 summary->>'Phase' AS phase, summary->>'Route' AS route,summary->>'Score' AS score,
 coalesce(summary->>'Provisional',0)=0 AND coalesce(summary->>'LogOnly',0)=0 AS eligible,
 summary->>'Status' AS status, summary->>'QuickReplay' AS replay,summary->>'Completed' AS completed
 FROM playback_attempts WHERE at>? AND at<=? AND json_valid(summary) AND node IN (SELECT n.id`+smartNodeSource+`))
 SELECT node,route,bucket,count(*),count(*) FILTER(WHERE eligible AND score>=0),
 coalesce(round(avg(score) FILTER(WHERE eligible AND score>=0),1),0),
 count(*) FILTER(WHERE status IN ('failed','degraded','suspected_stall','loading_stall')),
 count(*) FILTER(WHERE replay), count(*) FILTER(WHERE completed),
 count(*) FILTER(WHERE (grade='reopened' OR age>60 AND grade IN ('strong','effective','slight','flat','worse','below_target','failed')) AND coalesce(isolated,0)=0),
 count(*) FILTER(WHERE age>60 AND grade IN ('strong','effective') AND coalesce(isolated,0)=0),
 count(*) FILTER(WHERE (grade='insufficient' OR age<=60 AND grade!='reopened') AND coalesce(isolated,0)=0),
 count(*) FILTER(WHERE isolated AND route='vps')
 FROM events WHERE route IN ('direct','vps') AND coalesce(phase,'')!='request' GROUP BY node,route,bucket ORDER BY node,route,bucket`, now.Unix(), now.Unix(), now.Unix()-86400, now.Unix())
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		all := []trend{}
		for rows.Next() {
			var v trend
			if err = rows.Scan(&v.Node, &v.Route, &v.Bucket, &v.Plays, &v.Scored, &v.Average, &v.Bad, &v.Replays, &v.Completed, &v.Verified, &v.Helped, &v.Uncertain, &v.Isolated); err != nil {
				return nil, err
			}
			all = append(all, v)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
		c.rows = all
		c.until = now.Add(30 * time.Second)
	}
	filtered := []trend{}
	for _, v := range c.rows {
		if node == 0 || v.Node == node {
			filtered = append(filtered, v)
		}
	}
	return filtered, nil
}
