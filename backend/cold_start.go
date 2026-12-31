package main

import (
	"encoding/json"
	"time"
)

// Title is a keyed digest used for local diversity checks, never sent to the UI.
type storedPlay struct {
	summary
	Title              string
	DirectID, DirectAt int64 `json:",omitempty"`
}

// Skip the decision tree and diagnostics when building comparison cohorts.
type coldSample struct {
	Adjustment                                                             *replayAdjustment
	At                                                                     int64
	Node                                                                   int64
	Device, Title, Source, Confidence, Route, Network, Band, Phase, Status string
	Isolated, LogOnly, Provisional, Completed                              bool
	Score, Slot                                                            int
	Seconds                                                                float64
	Effect                                                                 *switchResult
}
type coldHint struct {
	Scope                 string
	Direct, Relay         int
	DirectMean, RelayMean float64
}
type cohort struct {
	coldHint
	directSum, relaySum int
	devices, titles     map[string]bool
}

func (g *cohort) add(v coldSample) {
	if g.devices == nil {
		g.devices = map[string]bool{}
		g.titles = map[string]bool{}
	}
	g.devices[v.Device] = true
	g.titles[v.Title] = true
	if v.Route == "direct" {
		g.Direct++
		g.directSum += v.Score
	} else {
		g.Relay++
		g.relaySum += v.Score
	}
}

// Progressively demand more independent evidence as locality decreases.
// Never import a different device's personal pass threshold.
func (rt *router) coldStart(a *attempt, t time.Time) (*coldHint, bool) {
	if rt.hasCancellation(a.Node) || a.Device == "" || a.Source == "" || a.Network == "" || a.Band == "unknown" || a.DirectStats.Count+a.RelayStats.Count > 0 || a.CompletedCount > 0 || a.FeedbackCount > 0 {
		return nil, false
	}
	rows, err := rt.db.Query("SELECT summary FROM playback_attempts WHERE node=? AND at>? AND at<=? ORDER BY id DESC LIMIT 192", a.Node, t.Unix()-86400, t.Unix()-180)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	const (
		deviceGroup = iota
		networkGroup
		slotGroup
		nodeGroup
		sourceGroupIndex
	)
	rules := [...]struct {
		scope                        string
		plays, devices, titles, lead int
	}{
		deviceGroup:      {"device", 3, 1, 3, 20},
		networkGroup:     {"network", 4, 2, 4, 25},
		slotGroup:        {"slot", 5, 3, 5, 30},
		nodeGroup:        {"node", 6, 4, 6, 35},
		sourceGroupIndex: {"source", 7, 5, 7, 40},
	}
	var groups [len(rules)]cohort
	seen := map[[3]string]bool{}
	for rows.Next() {
		var raw []byte
		if rows.Scan(&raw) != nil {
			return nil, false
		}
		var v coldSample
		if json.Unmarshal(raw, &v) != nil || v.Node != a.Node || v.Device == "" || v.Title == "" || v.Source != a.Source || v.Isolated || v.LogOnly || v.Provisional || v.Score < 0 || v.Confidence != "high" || v.Route != "direct" && v.Route != "vps" || v.Network == "" || v.Band == "unknown" || v.Band == "" || v.Effect != nil && v.Effect.Grade == "reopened" {
			continue
		}
		if v.Phase != "stopped" && v.Phase != "switched" && v.Status != "failed" {
			continue
		}
		if v.Status != "failed" && !v.Completed && v.Seconds < 180 {
			continue
		}
		if v.Route == "direct" && v.Adjustment.active(t) && v.Band == a.Band {
			v.Score = v.Adjustment.Effective
		}
		k := [3]string{v.Device, v.Title, v.Route}
		if !seen[k] {
			groups[sourceGroupIndex].add(v)
			seen[k] = true
		}
		if v.Network == a.Network && v.Device == a.Device {
			groups[deviceGroup].add(v)
		}
		if v.Band != a.Band {
			continue
		}
		if v.Network == a.Network {
			groups[networkGroup].add(v)
		}
		if v.At > 0 {
			v.Slot = slot(time.Unix(v.At, 0))
		}
		if v.Slot == a.Slot {
			groups[slotGroup].add(v)
		}
		groups[nodeGroup].add(v)
	}
	if rows.Err() != nil {
		return nil, false
	}
	for i, rule := range rules {
		g := &groups[i]
		if g.Direct < rule.plays || g.Relay < rule.plays || len(g.devices) < rule.devices || len(g.titles) < rule.titles {
			continue
		}
		g.Scope = rule.scope
		g.DirectMean = float64(g.directSum) / float64(g.Direct)
		g.RelayMean = float64(g.relaySum) / float64(g.Relay)
		// Compare exact rational means. Rounding is strictly for display.
		lead := g.relaySum*g.Direct - g.directSum*g.Relay
		return &g.coldHint, g.directSum < 70*g.Direct && g.relaySum >= initialThreshold*g.Relay && lead >= rule.lead*g.Direct*g.Relay
	}
	return nil, false
}
