package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Score always retains the measured value. Only reads after the second
// replay window may substitute Effective for route comparison.
type replayAdjustment struct {
	Original, Effective, Seconds int
	ConfirmAfter                 int64
	Confirmed                    bool `json:",omitempty"`
}

func (c *replayAdjustment) active(t time.Time) bool {
	return c != nil && c.ConfirmAfter > 0 && t.Unix() > c.ConfirmAfter
}

func (r routeSample) effectiveAt(t time.Time) routeSample {
	if r.Route == "direct" && r.Adjustment.active(t) {
		r.Score, r.Good, r.Bad = r.Adjustment.Effective, false, true
	}
	return r
}

func replayCap(delay time.Duration) int {
	switch {
	case delay <= 15*time.Second:
		return 40
	case delay <= 30*time.Second:
		return 45
	default:
		return 50
	}
}

func (v summary) fixedRoute() bool { return v.Reason == "manual" || v.Reason == "network" }

func (a *attempt) replayCandidate(delay time.Duration) *replayAdjustment {
	p := a.previous
	if !a.QuickReplay || !p.paired || p.fixed || p.provisional || p.row == 0 || delay < 0 || delay > replayWindow ||
		a.Network == "" || a.Source == "" || a.Band == "" || a.Band == "unknown" || a.variantConflict || a.id.Variant == "" || p.variant != a.id.Variant {
		return nil
	}
	cap := replayCap(delay)
	if p.score <= cap {
		return nil
	}
	return &replayAdjustment{Original: p.score, Effective: cap, Seconds: int((delay + time.Second - 1) / time.Second)}
}

// A second session may last longer than the lifetime of the original row.
// In that case we cannot safely link the two plays.
func (st *policyState) confirmReplay(tx *sql.Tx, a *attempt, play *storedPlay, t time.Time) error {
	v := &play.summary
	if v.Adjustment == nil {
		return nil
	}
	c := *v.Adjustment
	v.Adjustment = nil
	if !a.previous.paired || !a.stopped || v.Isolated || v.Effect == nil || v.Effect.Grade == "insufficient" ||
		v.Status != "healthy" {
		return nil
	}
	id, at := a.previous.row, a.previous.until.Add(-retryWindow).Unix()
	for i := range st.Recent {
		r := &st.Recent[i]
		if r.ID != id || r.At != at || r.Item != a.id.Item || r.Route != "direct" || r.Score != c.Original || r.Adjustment != nil {
			continue
		}
		original, err := readPairedPlay(tx, id, at, a.replayKey(), "direct")
		if err != nil || original == nil {
			return err
		}
		if original.Completed || original.Isolated || original.Provisional || original.LogOnly || original.Score != c.Original ||
			original.fixedRoute() || original.Network != a.Network || original.Source != a.Source || original.Band != a.Band || original.Adjustment != nil {
			return nil
		}
		c.ConfirmAfter = t.Add(replayWindow).Unix()
		raw, err := json.Marshal(c)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE playback_attempts SET summary=json_set(summary,'$.Adjustment',json(?)) WHERE id=?", string(raw), id); err != nil {
			return err
		}
		r.Adjustment = &c
		v.Adjustment = &c
		play.DirectID, play.DirectAt = id, at
		v.Effect.Gain = v.Score - c.Effective
		v.Effect.Grade = gradeSwitch(v.Effect.Gain)
		break
	}
	return nil
}

func readPairedPlay(tx *sql.Tx, id, at int64, k replayKey, route string) (*storedPlay, error) {
	var raw []byte
	err := tx.QueryRow("SELECT summary FROM playback_attempts WHERE id=? AND at=? AND node=? AND device=?", id, at, k.node, k.device).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v storedPlay
	if err = json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if v.Title != k.item || v.Route != route || v.Node != k.node || v.Device != k.device {
		return nil, nil
	}
	return &v, nil
}

func undoAdjustment(tx *sql.Tx, play *storedPlay, k replayKey) error {
	if play.Adjustment == nil {
		return nil
	}
	original, err := readPairedPlay(tx, play.DirectID, play.DirectAt, k, "direct")
	if err != nil || original == nil || original.Adjustment == nil || *original.Adjustment != *play.Adjustment {
		return err
	}
	_, err = tx.Exec("UPDATE playback_attempts SET summary=json_remove(summary,'$.Adjustment') WHERE id=?", play.DirectID)
	return err
}

// A rollback must not turn a known second replay into positive evidence.
// Keep the cancellation visible to readers while SQLite is unavailable.
// Only failed writes enter this queue. Retry under the original node stripe.
type replayUndo struct {
	replayKey
	row int64
}

func (st *policyState) cancelReplay(k replayKey, stop lastStop) {
	for i := range st.Effects {
		e := &st.Effects[i]
		if e.ID == stop.row && e.At == stop.at.Unix() {
			e.Grade, e.Feedback = "reopened", 0
		}
	}
	for i := range st.Recent {
		r := &st.Recent[i]
		if r.Route == "direct" && r.Item == k.item && r.Adjustment != nil && r.Adjustment.ConfirmAfter == stop.at.Add(replayWindow).Unix() {
			r.Adjustment = nil
		}
	}
}

func (rt *router) applyCancellations(key string, st *policyState) {
	rt.cancellations.Range(func(k, v any) bool {
		stop := v.(lastStop)
		if stop.key == key {
			st.cancelReplay(k.(replayUndo).replayKey, stop)
		}
		return true
	})
}

func (rt *router) retryCancellations(node int64) bool {
	ok := true
	rt.cancellations.Range(func(k, v any) bool {
		undo := k.(replayUndo)
		if node != 0 && undo.node != node {
			return true
		}
		lock := rt.order(undo.node)
		lock.Lock()
		if _, pending := rt.cancellations.Load(k); pending {
			if err := rt.reopenRelay(v.(lastStop), undo.replayKey); err != nil {
				ok = false
				rt.writeError.Store(true)
			} else {
				rt.cancellations.Delete(k)
			}
		}
		lock.Unlock()
		return true
	})
	return ok
}

func (rt *router) hasCancellation(node int64) bool {
	pending := false
	rt.cancellations.Range(func(k, _ any) bool {
		pending = node == 0 || k.(replayUndo).node == node
		return !pending
	})
	return pending
}
