package main

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"time"
)

// A node owns exactly one Emby upstream. The target change trigger removes
// its old states. Never pool by media host alone, even for identical CDNs.
const sharedQuery = `SELECT k,device,state FROM route_state WHERE node=? AND ` + habitSource + `=? AND ` + habitBand + `=? AND updated>=? AND device<>'' ORDER BY updated DESC,k LIMIT ?`

const maxSourceGroups = 128
const maxDeviceContributions = 6
const maxSharedEffects = maxSourceGroups * maxDeviceContributions

func comparableRoutes(direct, relay routeStats, dd, rd int) bool {
	return direct.Count >= 3 && relay.Count >= 3 && dd >= 2 && rd >= 2
}

type sourceFacts struct {
	SourceIssue                                  bool `json:",omitempty"`
	ThresholdScope, RouteScope                   string
	Devices, Titles, DirectDevices, RelayDevices int
	Base                                         int
}

type sourceGroup struct {
	key, device string
	state       policyState
}
type sourcePool []sourceGroup

func (rt *router) readSource(a *attempt, now time.Time) (sourcePool, error) {
	if a.Node <= 0 || a.Source == "" || a.Band == "" || a.Band == "unknown" {
		return nil, nil
	}
	rows, err := rt.db.Query(sharedQuery, a.Node, a.Source, a.Band, now.Add(-30*24*time.Hour).Unix(), maxSourceGroups)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pool sourcePool
	for rows.Next() {
		var g sourceGroup
		var raw []byte
		if err := rows.Scan(&g.key, &g.device, &raw); err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &g.state) != nil {
			continue
		}
		g.state.useZone()
		rt.applyCancellations(g.key, &g.state)
		g.state.confirmWatches(now)
		g.state.confirmEffects(now)
		pool = append(pool, g)
	}
	return pool, rows.Err()
}

type sourceWatch struct {
	device string
	h      habit
}
type sourcePlay struct {
	device string
	r      routeSample
}
type sourceStudy struct {
	sole             string
	badNetworks      [12]map[string]bool
	badDevices       [12]map[string]bool
	info             sourceFacts
	tolerance        tolerance
	direct, relay    routeStats
	verified, helped int
	feedback         int
	periods          *dayParts
	flags            map[[2]string]map[string]bool
}

// A score and a watch can have different sample densities. Resolve their
// windows independently. Old records without a start time only support the day.
func sourceWindow(start int64, hour int) int {
	if start <= 0 {
		return 2
	}
	d := int(math.Abs(float64(slot(time.Unix(start, 0)) - hour)))
	switch d {
	case 0:
		return 0
	case 2, 22:
		return 1
	}
	return 2
}

var scopeNames = [3]string{"slot", "adjacent", "day"}

func (pool sourcePool) study(hour int, t time.Time) *sourceStudy {
	s := &sourceStudy{flags: map[[2]string]map[string]bool{}}
	var plays []sourcePlay
	var watches []sourceWatch
	var prefs []viewFeedback
	votes := map[string]int{}
	effects := map[string]int{}
	for _, g := range pool {
		for _, h := range g.state.Habits {
			if h.confirmed(t) {
				watches = append(watches, sourceWatch{g.device, h})
			}
		}
		for _, r := range g.state.Recent {
			if age := t.Unix() - r.At; age >= int64(learningDelay/time.Second) && age <= 86400 && r.Item != "" && r.Score >= 0 && r.Score <= 100 && (r.Route == "direct" || r.Route == "vps") {
				plays = append(plays, sourcePlay{g.device, r.effectiveAt(t)})
			}
		}
		for _, f := range g.state.Flags {
			if f.Until <= t.Unix() || f.Item == "" || f.Variant == "" {
				continue
			}
			key := [2]string{f.Item, f.Variant}
			if s.flags[key] == nil {
				s.flags[key] = map[string]bool{}
			}
			s.flags[key][g.device] = true
		}
		for _, e := range slices.Backward(g.state.Effects) {
			age := t.Unix() - e.At
			if age <= 60 || age > 7*86400 || effects[g.device] >= maxDeviceContributions || e.Grade == "insufficient" {
				continue
			}
			effects[g.device]++
			s.verified++
			if e.Grade == "strong" || e.Grade == "effective" {
				s.helped++
			}
		}
		for _, v := range slices.Backward(g.state.Preferences[hour]) {
			if votes[g.device] >= 3 {
				break
			}
			if age := t.Sub(v.At); age >= 0 && age <= 30*24*time.Hour {
				prefs = append(prefs, v)
				votes[g.device]++
			}
		}
	}
	s.learnThreshold(watches, prefs, len(votes), hour, t)
	s.compareRoutes(plays, hour)
	return s
}

func (s *sourceStudy) learnThreshold(watches []sourceWatch, prefs []viewFeedback, voters, hour int, t time.Time) {
	// A completed title has priority over a later partial rewatch.
	slices.SortStableFunc(watches, func(a, b sourceWatch) int {
		if a.h.Complete != b.h.Complete {
			if a.h.Complete {
				return -1
			}
			return 1
		}
		return b.h.At.Compare(a.h.At)
	})
	for span, name := range scopeNames {
		var combined policyState
		titles := map[string]bool{}
		counts := map[string]int{}
		for _, v := range watches {
			if sourceWindow(v.h.Started, hour) > span || titles[v.h.Item] || counts[v.device] >= maxDeviceContributions {
				continue
			}
			combined.Habits = append(combined.Habits, v.h)
			titles[v.h.Item] = true
			counts[v.device]++
		}
		h := combined.tolerance(t)
		if h.Floor == 0 {
			continue
		}
		s.tolerance = h
		s.info.ThresholdScope = name
		s.info.Devices = len(counts)
		s.info.Titles = len(titles)
		break
	}
	base, n := (&policyState{Preferences: map[int][]viewFeedback{hour: prefs}}).threshold(hour, t)
	s.feedback = n
	if s.tolerance.Floor > 0 && s.tolerance.Floor <= base {
		base = s.tolerance.Floor
	} else if base != initialThreshold {
		s.info.ThresholdScope = "feedback"
		s.info.Devices = voters
		s.info.Titles = 0
	}
	s.info.Base = base
}
func (s *sourceStudy) compareRoutes(plays []sourcePlay, hour int) {
	slices.SortStableFunc(plays, func(a, b sourcePlay) int { return cmp.Compare(b.r.At, a.r.At) })
	for span, name := range scopeNames {
		seen := map[[3]string]bool{}
		direct, relay := routeStats{}, routeStats{}
		dc, rc := map[string]int{}, map[string]int{}
		for _, p := range plays {
			if sourceWindow(p.r.Started, hour) > span {
				continue
			}
			k := [3]string{p.device, p.r.Item, p.r.Route}
			if seen[k] {
				continue
			}
			seen[k] = true
			stat, count := &direct, dc
			if p.r.Route == "vps" {
				stat, count = &relay, rc
			}
			if count[p.device] >= maxDeviceContributions {
				continue
			}
			count[p.device]++
			stat.Count++
			if p.r.Bad {
				stat.Bad++
			}
			stat.Average += float64(p.r.Score)
		}
		if span < 2 && !comparableRoutes(direct, relay, len(dc), len(rc)) {
			continue
		}
		if direct.Count+relay.Count == 0 {
			break
		}
		for _, v := range []*routeStats{&direct, &relay} {
			if v.Count > 0 {
				v.Average = v.Average / float64(v.Count)
			}
		}
		s.direct, s.relay = direct, relay
		s.info.DirectDevices, s.info.RelayDevices = len(dc), len(rc)
		s.info.RouteScope = name
		break
	}
}

func (pool sourcePool) soleDevice() string {
	if len(pool) == 0 {
		return ""
	}
	for _, g := range pool[1:] {
		if g.device != pool[0].device {
			return ""
		}
	}
	return pool[0].device
}

// Use only committed records and derive the pool on read. Deleting a device
// or replacing a node immediately removes its contribution without a second ledger.
type studyKey struct {
	node         int64
	source, band string
	hour         int
}
type studyCache map[studyKey]*sourceStudy

func (rt *router) loadStudy(a *attempt, now time.Time, cache studyCache) (*sourceStudy, error) {
	k := studyKey{a.Node, a.Source, a.Band, a.Slot}
	s, ok := cache[k]
	if !ok {
		pool, err := rt.readSource(a, now)
		if err != nil {
			return nil, err
		}
		if len(pool) > 0 {
			s = pool.study(a.Slot, now)
			s.sole = pool.soleDevice()
			if cache == nil && s.sole == "" {
				if err := s.loadPeriods(rt.db, pool, a.Node, localDay(now)); err != nil {
					return nil, err
				}
			}
		}
		if cache != nil {
			cache[k] = s
		}
	}
	if s != nil && s.sole != "" && s.sole == a.Device {
		return nil, nil
	}
	return s, nil
}

func (s *sourceStudy) apply(a *attempt, st *policyState, t time.Time) {
	if s == nil {
		return
	}
	info := s.info
	if info.ThresholdScope != "" {
		a.Tolerance = s.tolerance
		a.Tolerance.Inherited = true
		a.CompletedCount = s.tolerance.Finished
		a.FeedbackCount = s.feedback
		a.Threshold = st.protectThreshold(info.Base, t)
		a.ThresholdAdjusted = a.Threshold != initialThreshold
		a.rules.threshold = a.Threshold
	} else {
		info.Base = a.Threshold
	}
	// A sparse shared fallback must not mask a usable local pair or a
	// known local relay outage.
	if !comparableRoutes(s.direct, s.relay, info.DirectDevices, info.RelayDevices) && (a.RelayStats.poor() || a.DirectStats.Count >= 3 && a.RelayStats.Count >= 3) {
		info.RouteScope = ""
	}
	if info.RouteScope != "" {
		a.DirectStats, a.RelayStats = s.direct, s.relay
	}
	if s.verified > 0 {
		a.Verified, a.Helped = s.verified, s.helped
	}
	if len(s.flags[[2]string{a.id.Item, a.id.Variant}]) >= 2 {
		info.SourceIssue = true
	}
	if s.periods != nil {
		p := s.period(a.Slot, localDay(t), st.Recovered[a.Slot/2])
		if p.preferredOver(st.Risk) {
			st.period = &p
			a.Risk = p.Risk
			a.Total, a.Days = int(math.Round(p.Count)), p.Days
		}
	}
	a.shared = &info
}
