package main

import (
	"database/sql"
	"encoding/json"
	"time"
)

type dayReader interface {
	Query(string, ...any) (*sql.Rows, error)
}

func (s *policyState) update(a *attempt, v summary, bad bool, t time.Time) {
	now := t.Unix()
	if a.Route == "vps" {
		if bad || v.Status == "suspected_stall" || v.Status == loadingStatus && (a.stopped || a.superseded) {
			s.BothUntil = now + 180
		}
		if v.Status == "healthy" {
			s.BothUntil = 0
			s.LastGood = now
		}
		return
	}
	if bad {
		if !a.probe && now-s.LastBad > 7200 {
			s.Backoff = 0
		}
		if now-s.LastBad > 600 {
			s.Failures = 0
		}
		s.Recovered[a.Slot/2] = false
		s.LastBad = now
		s.Failures++
		if a.probe || s.Failures >= 2 || s.Risk {
			if a.probe {
				s.Backoff = min(2, s.Backoff+1)
			}
			s.ProbeAfter = now + []int64{900, 2700, 7200}[s.Backoff]
		}
	} else if a.probe && v.Status != "healthy" {
		// Inconclusive probes neither count as failures nor consume the next play.
		s.ProbeAfter = now + 900
	} else if v.Status == "healthy" {
		s.Recovered[a.Slot/2] = true
		s.BothUntil = 0
		s.Failures = 0
		s.Backoff = 0
		s.ProbeAfter = 0
		s.Risk = false
	}
}

const insertAttempt = "INSERT INTO playback_attempts(node,device,at,summary) SELECT n.id,?,?,?" + smartNodeSource + " AND n.id=?"

// Persist a display-only record without writing to the learning tables.
func (rt *router) saveObservation(v summary, t time.Time) error {
	v.Adjustment = nil
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = rt.db.Exec(insertAttempt, v.Device, t.Unix(), string(raw), v.Node)
	return err
}

func (rt *router) save(a *attempt, v summary, t time.Time, bad bool) error {
	st := rt.load(a.key)
	tx, err := rt.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var data []byte
	res, err := tx.Exec(insertAttempt, a.Device, t.Unix(), "", a.Node)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if err = a.markSwitch(tx); err != nil {
		return err
	}
	var before *beforeFailure
	st.Group = playbackGroup{a.Client, a.Network, a.Source, a.Band, a.TargetMbps}
	st.confirmEffects(t)
	v.Effect = a.evaluate(v)
	if err = st.isolate(tx, a, &v, t); err != nil {
		return err
	}
	play := storedPlay{summary: v, Title: a.id.Item}
	if err = st.confirmReplay(tx, a, &play, t); err != nil {
		return err
	}
	v = play.summary
	if a.Route == "direct" && !v.Isolated {
		st.LastDirect = id
		if bad {
			before = &beforeFailure{Failures: st.Failures, Backoff: st.Backoff, Probe: st.ProbeAfter, LastBad: st.LastBad, Recovered: st.Recovered[a.Slot/2]}
		}
	}
	day := localDay(time.Unix(a.At, 0))
	if !v.Isolated && a.Route == "direct" && (bad || v.Status == "healthy" || v.Status == "observe" || v.Status == loadingStatus) {
		key := a.historyKey()
		if v.Status == loadingStatus {
			key += "/loading"
		}
		_, err = tx.Exec(`INSERT INTO route_days VALUES(?,?,?,?,1,?) ON CONFLICT(k,day) DO UPDATE SET total=total+1,failed=failed+excluded.failed`, key, day, a.Node, a.Device, bad)
		if err != nil {
			return err
		}
	}
	if a.Route == "direct" && bad && !v.Isolated {
		st.Recovered[a.Slot/2] = false
	}
	if err = st.learnPeriod(tx, a, day); err != nil {
		return err
	}
	if !v.Isolated {
		st.update(a, v, bad, t)
		st.learn(a, v, t, id)
		st.rememberEffect(a, v, id, t)
	}
	// A relay chosen solely from shared time-of-day risk still needs a
	// local recovery probe. Never schedule it for manual or network overrides.
	sharedPeak := a.Reason == "peak" && a.Decision != nil && a.Decision.Facts.Period != nil && a.Decision.Facts.Period.Shared
	if (st.Risk || sharedPeak) && st.ProbeAfter == 0 {
		st.ProbeAfter = t.Add(15 * time.Minute).Unix()
	}
	v.ProbeAfter = st.ProbeAfter
	if v.Decision == nil || v.Decision.Facts.Period == nil || !v.Decision.Facts.Period.Shared {
		v.Total, v.Days, v.Risk = st.Total, st.Days, st.Risk
	}
	if v.Isolated {
		v.Recommendation = "source_issue"
	} else if st.BothUntil > t.Unix() {
		v.Recommendation = "both_failed"
	} else if st.ProbeAfter > t.Unix() {
		v.Recommendation = "vps"
	}
	play.summary = v
	data, err = json.Marshal(play)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE playback_attempts SET summary=? WHERE id=?", string(data), id); err != nil {
		return err
	}
	if err = recordResult(tx, id, t, v, a.meter.written()); err != nil {
		return err
	}
	state, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO route_state VALUES(?,?,?,?,?)", a.key, a.Node, a.Device, t.Unix(), string(state))
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.lines.observe(a, v, t)
	a.row = id
	if a.Route == "direct" && !v.Isolated {
		a.evidence = retryEvidence{row: id, paired: true, before: before, until: t.Add(retryWindow), slot: a.Slot, score: v.Score, fixed: a.fixedRoute(), provisional: v.Provisional || v.Confidence != "high" && !bad, variant: a.id.Variant, bad: bad, history: a.historyKey(), day: day}
	}
	return nil
}
