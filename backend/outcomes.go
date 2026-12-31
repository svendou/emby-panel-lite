package main

import (
	"database/sql"
	"encoding/json"
	"slices"
	"time"
)

// Only compare an observed direct -> relay transition for the same rendition.
// The unconditional replay rule can still switch networks and sources.
type switchResult struct {
	Grade string
	Gain  int
}
type verifiedSwitch struct {
	ID, At         int64
	Grade          string
	Slot, Feedback int
}

func gradeSwitch(gain int) string {
	switch {
	case gain >= 20:
		return "strong"
	case gain >= 10:
		return "effective"
	case gain >= 5:
		return "slight"
	case gain <= -5:
		return "worse"
	default:
		return "flat"
	}
}
func (a *attempt) evaluate(v summary) *switchResult {
	if a.Route != "vps" || a.PreviousScore == nil {
		return nil
	}
	p := a.previous
	result := &switchResult{Grade: "insufficient"}
	if !p.paired || p.provisional || v.Provisional || v.LogOnly || v.Score < 0 || p.score < 0 {
		return result
	}
	if v.Status != "failed" && (!a.stopped || v.Confidence != "high" || v.Seconds < 180 && !v.Completed) {
		return result
	}
	result.Gain = v.Score - p.score
	result.Grade = gradeSwitch(result.Gain)
	if v.bad() || v.Severe {
		result.Grade = "failed"
	} else if v.Status != "healthy" && !v.Completed && result.Gain >= 10 {
		result.Grade = "below_target"
	}
	return result
}

func (st *policyState) rememberEffect(a *attempt, v summary, id int64, t time.Time) {
	if v.Effect == nil || v.Effect.Grade == "insufficient" || v.Isolated {
		return
	}
	e := verifiedSwitch{ID: id, At: t.Unix(), Grade: v.Effect.Grade, Slot: a.previous.slot}
	if (e.Grade == "effective" || e.Grade == "strong") && a.improvedRetry(v) {
		e.Feedback = min(maxThreshold-initialThreshold, v.Score-a.previous.score)
	}
	st.Effects = append(st.Effects, e)
	if len(st.Effects) > maxFeedback {
		st.Effects = st.Effects[1:]
	}
}
func (st *policyState) confirmEffects(t time.Time) {
	for i := range st.Effects {
		e := &st.Effects[i]
		if e.Feedback > 0 && t.Unix()-e.At > 60 {
			st.addFeedback(e.Slot, viewFeedback{time.Unix(e.At, 0).UTC(), e.Feedback})
			e.Feedback = 0
		}
	}
}
func (st *policyState) switchHistory(t time.Time) (verified, helped int) {
	for _, e := range st.Effects {
		if age := t.Unix() - e.At; age <= 60 || age > 7*86400 {
			continue
		}
		verified++
		if e.Grade == "strong" || e.Grade == "effective" {
			helped++
		}
	}
	return
}

// A second immediate exit invalidates apparent success before it can train.
// Match both the row and the state to avoid rewriting an unrelated session.
func (rt *router) reopenRelay(stop lastStop, st *policyState, key string) error {
	if stop.route != "vps" || stop.row == 0 {
		return nil
	}
	if key != stop.key {
		other := rt.load(stop.key)
		st = &other
	}
	for i := range st.Effects {
		e := &st.Effects[i]
		if e.ID != stop.row || e.At != stop.at.Unix() {
			continue
		}
		e.Grade = "reopened"
		e.Feedback = 0
		data, err := json.Marshal(st)
		if err != nil {
			return err
		}
		tx, err := rt.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err = tx.Exec("UPDATE playback_attempts SET summary=json_set(summary,'$.Effect.Grade','reopened') WHERE id=? AND at=? AND json_valid(summary)", stop.row, e.At); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE route_results SET grade='reopened',gain=NULL WHERE play=? AND at=?", stop.row, e.At); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE route_state SET state=? WHERE k=?", string(data), stop.key); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		rt.trends.invalidate()
		break
	}
	return nil
}

// Retain a small undo record only for the retry window. Never revert a
// newer observation when a long relay completes after another direct play.
type beforeFailure struct {
	watches           []watch
	habits            []habit
	failures, backoff int
	probe, lastBad    int64
	recovered         bool
}
type flaggedTitle struct {
	Item, Variant string
	Until         int64
}

func (st *policyState) flagged(item, variant string, t time.Time) bool {
	return item != "" && variant != "" && slices.ContainsFunc(st.Flags, func(f flaggedTitle) bool { return f.Item == item && f.Variant == variant && f.Until > t.Unix() })
}
func (st *policyState) isolate(tx *sql.Tx, a *attempt, v *summary, t time.Time) error {
	if st.flagged(a.id.Item, a.id.Variant, t) {
		if v.Status == "healthy" && (v.Completed || v.Seconds >= 180) {
			st.Flags = slices.DeleteFunc(st.Flags, func(f flaggedTitle) bool { return f.Item == a.id.Item && f.Variant == a.id.Variant })
			v.Isolated = false
			v.Recommendation = "direct"
		} else {
			v.Isolated = true
		}
		return nil
	}
	v.Isolated = false
	p := a.previous
	if a.Route != "vps" || !p.paired || !p.bad || p.before == nil || !v.bad() {
		return nil
	}
	// Require two other titles with recent successful direct playback.
	good := map[string]bool{}
	for _, r := range st.Recent {
		if r.Route == "direct" && r.Item != "" && r.Item != a.id.Item && r.Good && t.Unix()-r.At <= 86400 && t.Unix() >= r.At {
			good[r.Item] = true
		}
	}
	if len(good) < 2 {
		return nil
	}
	st.Flags = slices.DeleteFunc(st.Flags, func(f flaggedTitle) bool { return f.Until <= t.Unix() })
	st.Flags = append(st.Flags, flaggedTitle{a.id.Item, a.id.Variant, t.Add(6 * time.Hour).Unix()})
	if len(st.Flags) > maxFeedback {
		st.Flags = st.Flags[1:]
	}
	v.Isolated = true
	v.Recommendation = "source_issue"
	st.Recent = slices.DeleteFunc(st.Recent, func(r routeSample) bool { return r.ID == p.row })
	if st.LastDirect == p.row {
		b := p.before
		st.Watches = b.watches
		st.Habits = b.habits
		st.Failures, st.Backoff, st.ProbeAfter, st.LastBad = b.failures, b.backoff, b.probe, b.lastBad
		st.Recovered[p.slot/2] = b.recovered
	}
	// Remove this single failure from the correct day and original time slot.
	if _, err := tx.Exec("UPDATE route_days SET total=total-1,failed=failed-1 WHERE k=? AND day=? AND total>0 AND failed>0", p.history, p.day); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM route_days WHERE k=? AND day=? AND total=0", p.history, p.day); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE playback_attempts SET summary=json_set(summary,'$.Isolated',json('true')) WHERE id=? AND node=? AND device=? AND at=? AND json_valid(summary)", p.row, a.Node, a.Device, p.until.Add(-retryWindow).Unix())
	return err
}
