package main

import (
	"encoding/json"
	"golang.org/x/net/publicsuffix"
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

// Borrow confirmed habits only, never another network's failures, overrides
// or pending watches. Keep the original state untouched for subsequent saves.
func (rt *router) inheritHabits(a *attempt, st *policyState, t time.Time) error {
	if a.Device == "" || a.Source == "" || a.Band == "" || a.Band == "unknown" || st.tolerance(t).Floor > 0 {
		return nil
	}
	rows, err := rt.db.Query("SELECT json_extract(state,'$.Habits') FROM route_state WHERE node=? AND device=? AND "+habitSource+"=? AND "+habitBand+"=? AND updated>=? AND k<>? ORDER BY updated DESC,k LIMIT 32", a.Node, a.Device, a.Source, a.Band, t.Add(-30*24*time.Hour).Unix(), a.key)
	if err != nil {
		return err
	}
	defer rows.Close()
	local := map[string]bool{}
	for _, h := range st.Habits {
		if t.Sub(h.At) <= 30*24*time.Hour {
			local[h.Item] = true
		}
	}
	byTitle := map[string]habit{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var other []habit
		if json.Unmarshal(raw, &other) != nil {
			continue
		}
		for _, h := range other {
			age := t.Sub(h.At)
			if h.Item == "" || local[h.Item] || age < retryWindow || age > 30*24*time.Hour || h.Score < 60 || h.Score > 100 {
				continue
			}
			old, ok := byTitle[h.Item]
			if !ok || h.At.After(old.At) {
				byTitle[h.Item] = h
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(byTitle) == 0 {
		return nil
	}
	merged := policyState{Habits: slices.Clone(st.Habits)}
	for _, h := range byTitle {
		merged.Habits = append(merged.Habits, h)
	}
	slices.SortFunc(merged.Habits, func(x, y habit) int {
		if c := y.At.Compare(x.At); c != 0 {
			return c
		}
		return strings.Compare(x.Item, y.Item)
	})
	merged.Habits = merged.Habits[:min(maxFeedback, len(merged.Habits))]
	h := merged.tolerance(t)
	if h.Floor > 0 {
		h.Inherited = true
		st.borrowed = &h
	}
	return nil
}
