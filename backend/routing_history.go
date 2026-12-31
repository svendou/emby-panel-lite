package main

import (
	"database/sql"
	"encoding/json"
	"math"
	"time"
)

type dayReader interface {
	Query(string, ...any) (*sql.Rows, error)
}

func (st *policyState) refresh(db dayReader, key string, day int64) error {
	// Keep tentative observations in a separate counter so older databases
	// and normal failure counts retain their integer semantics.
	rows, err := db.Query(`SELECT day,SUM(total),SUM(failed),SUM(CASE WHEN k=? THEN total ELSE 0 END)
 FROM route_days WHERE k IN (?,?) AND day BETWEEN ? AND ? GROUP BY day`, key+"/loading", key, key+"/loading", day-29, day)
	if err != nil {
		return err
	}
	st.Total, st.Days, st.Weight, st.Decayed = 0, 0, 0, 0
	badDays := 0
	var effective float64
	for rows.Next() {
		var d int64
		var n, f, loading int
		if err := rows.Scan(&d, &n, &f, &loading); err != nil {
			rows.Close()
			return err
		}
		weight := math.Exp2(float64(d-day) / 7)
		tentative := float64(loading) * loadingWeight
		samples := float64(n-loading) + tentative
		effective += samples
		st.Weight += samples * weight
		st.Decayed += (float64(f) + tentative) * weight
		st.Total += n
		st.Days++
		if f > 0 || loading > 0 {
			badDays++
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	st.Risk = effective >= 5 && st.Days >= 2 && badDays >= 2 && st.Decayed > .15*st.Weight
	return nil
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
	a.row = id
	st.Group = playbackGroup{a.Client, a.Network, a.Source, a.Band, a.TargetMbps}
	st.confirmEffects(t)
	v.Effect = a.evaluate(v)
	if err = st.isolate(tx, a, &v, t); err != nil {
		return err
	}
	if a.Route == "direct" && !v.Isolated {
		st.LastDirect = id
		if bad {
			a.evidence.before = &beforeFailure{watches: st.Watches, habits: st.Habits, failures: st.Failures, backoff: st.Backoff, probe: st.ProbeAfter, lastBad: st.LastBad, recovered: st.Recovered[a.Slot/2]}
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
		st.learn(a, v, t)
		st.rememberEffect(a, v, id, t)
	}
	if st.Risk && st.ProbeAfter == 0 {
		st.ProbeAfter = t.Add(15 * time.Minute).Unix()
	}
	v.ProbeAfter, v.Total, v.Days, v.Risk = st.ProbeAfter, st.Total, st.Days, st.Risk
	if v.Isolated {
		v.Recommendation = "source_issue"
	} else if st.BothUntil > t.Unix() {
		v.Recommendation = "both_failed"
	} else if st.ProbeAfter > t.Unix() {
		v.Recommendation = "vps"
	}
	data, err = json.Marshal(storedPlay{summary: v, Title: a.id.Item})
	if err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE playback_attempts SET summary=? WHERE id=?", string(data), id); err != nil {
		return err
	}
	state, _ := json.Marshal(st)
	_, err = tx.Exec("INSERT OR REPLACE INTO route_state VALUES(?,?,?,?,?)", a.key, a.Node, a.Device, t.Unix(), string(state))
	if err != nil {
		return err
	}
	for _, q := range []string{
		"DELETE FROM route_days WHERE rowid<=(SELECT max(rowid)-100000 FROM route_days)",
		"DELETE FROM route_state WHERE rowid<=(SELECT max(rowid)-50000 FROM route_state)",
	} {
		if _, err = tx.Exec(q); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	rt.lines.observe(a, v, t)
	if a.Route == "direct" && !v.Isolated {
		a.evidence.row = id
		a.evidence.paired = true
	}
	return nil
}
