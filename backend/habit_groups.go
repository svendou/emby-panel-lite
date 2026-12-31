package main

import (
	"encoding/json"
	"golang.org/x/net/publicsuffix"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Only normalize recognized edge labels above the registrable domain.
// Customer identifiers, geographic labels and numeric registered names
// remain separate. The normalized name is hashed before persistence.
var numberedEdge = regexp.MustCompile("^(edge|cdn|cache|pop)-?[0-9]+$")

func sourceHost(name string) string {
	host := strings.ToLower(strings.TrimSuffix(name, "."))
	head, rest, ok := strings.Cut(host, ".")
	if !ok {
		return host
	}
	match := numberedEdge.FindStringSubmatch(head)
	if match == nil {
		return host
	}
	root, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil || root == host {
		return host
	}
	return match[1] + "#." + rest
}

const habitSource = "CASE WHEN json_valid(state) THEN json_extract(state,'$.Group.Source') END"
const habitBand = "CASE WHEN json_valid(state) THEN json_extract(state,'$.Group.Band') END"

// Cache raw candidates only within one device profile request. The extra row
// lets each network exclude its own key before applying the 32-group limit.
type habitCandidate struct {
	key   string
	items []habit
}
type habitCache map[[2]string][]habitCandidate

func (rt *router) habitCandidates(a *attempt, t time.Time, cache habitCache) ([]habitCandidate, error) {
	k := [2]string{a.Source, a.Band}
	if rows, ok := cache[k]; ok {
		return rows, nil
	}
	rows, err := rt.db.Query("SELECT k,json_extract(state,'$.Habits') FROM route_state WHERE node=? AND device=? AND "+habitSource+"=? AND "+habitBand+"=? AND updated>=? ORDER BY updated DESC,k LIMIT 33", a.Node, a.Device, a.Source, a.Band, t.Add(-30*24*time.Hour).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []habitCandidate
	for rows.Next() {
		var g habitCandidate
		var raw []byte
		if err := rows.Scan(&g.key, &raw); err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &g.items) != nil {
			g.items = nil
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if cache != nil {
		cache[k] = groups
	}
	return groups, nil
}
func (rt *router) inheritHabits(a *attempt, st *policyState, t time.Time) error {
	return rt.borrowHabits(a, st, t, nil)
}
func (rt *router) borrowHabits(a *attempt, st *policyState, t time.Time, cache habitCache) error {
	st.borrowed = nil
	home := st.tolerance(t)
	if a.Device == "" || a.Source == "" || a.Band == "" || a.Band == "unknown" || home.Finished >= 3 {
		return nil
	}
	groups, err := rt.habitCandidates(a, t, cache)
	if err != nil {
		return err
	}
	// Dedupe by strength first, then locality, then freshness.
	byTitle := map[string]habit{}
	local := map[string]bool{}
	consider := func(h habit, here bool) {
		age := t.Sub(h.At)
		if h.Item == "" || age < retryWindow || age > 30*24*time.Hour || h.Score < 60 || h.Score > 100 {
			return
		}
		if old, ok := byTitle[h.Item]; ok {
			switch {
			case old.Complete != h.Complete:
				if old.Complete {
					return
				}
			case local[h.Item] != here:
				if !here {
					return
				}
			default:
				if !h.At.After(old.At) {
					return
				}
			}
		}
		byTitle[h.Item], local[h.Item] = h, here
	}
	for _, h := range st.Habits {
		consider(h, true)
	}
	used := 0
	for _, g := range groups {
		if g.key == a.key {
			continue
		}
		if used == 32 {
			break
		}
		used++
		for _, h := range g.items {
			consider(h, false)
		}
	}
	merged := policyState{}
	for _, h := range byTitle {
		merged.Habits = append(merged.Habits, h)
	}
	slices.SortFunc(merged.Habits, func(x, y habit) int {
		if x.Complete != y.Complete {
			if x.Complete {
				return -1
			}
			return 1
		}
		if c := y.At.Compare(x.At); c != 0 {
			return c
		}
		return strings.Compare(x.Item, y.Item)
	})
	merged.Habits = merged.Habits[:min(maxFeedback, len(merged.Habits))]
	h := merged.tolerance(t)
	// A local long-watch floor only yields to verified completions.
	if home.Floor > 0 && h.Finished < 3 {
		return nil
	}
	var remote, selectedLocal policyState
	for _, sample := range merged.Habits {
		if !local[sample.Item] {
			remote.Habits = append(remote.Habits, sample)
		} else {
			selectedLocal.Habits = append(selectedLocal.Habits, sample)
		}
	}
	if len(remote.Habits) == 0 {
		return nil
	}
	if h.Floor > 0 {
		if prior := remote.tolerance(t); prior.Finished >= 3 {
			h.Floor = transitionFloor(prior.Floor, selectedLocal.Habits, t)
		}
		h.Inherited = true
		st.borrowed = &h
	}
	return nil
}

// Give partial watches limited influence over a proven completion baseline.
// Each local completion transfers one third of the weight to this network.
// No synthetic samples are persisted and normal fault protection runs after this.
func transitionFloor(base int, habits []habit, t time.Time) int {
	var completed, partial []int
	for _, v := range habits {
		if age := t.Sub(v.At); age < retryWindow || age > 30*24*time.Hour {
			continue
		}
		if v.Complete {
			completed = append(completed, v.Score)
		} else {
			partial = append(partial, v.Score)
		}
	}
	if n := len(partial); n > 0 {
		slices.Sort(partial)
		target := min(initialThreshold, max(65, partial[n/2]+2))
		limit := min(6, n)
		base += max(-limit, min(limit, int(math.Round(float64(target-base)*float64(n)/12))))
	}
	if n := len(completed); n > 0 {
		slices.Sort(completed)
		target := min(initialThreshold, max(60, completed[n/2]))
		base += int(math.Round(float64(target-base) * float64(min(n, 3)) / 3))
	}
	return base
}
