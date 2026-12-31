package main

import (
	"database/sql"
	"encoding/json"
)

// A new media URL can be a prefetch. Only an advancing playback clock
// confirms a handoff. Never include the private item digest in API output.
type episodeStart struct {
	key replayKey
	at  int64
}

func (a *attempt) episodeStart() (episodeStart, bool) {
	if a.Device == "" || a.id.Item == "" || a.Route == "" || !a.q.positive || a.q.started.IsZero() || a.q.failed {
		return episodeStart{}, false
	}
	return episodeStart{a.replayKey(), a.q.started.Unix()}, true
}
func (start episodeStart) bounds() (int64, int64) { return start.at - 15, start.at + 5 }

func (start episodeStart) follows(play *storedPlay, stopped int64) bool {
	lower, upper := start.bounds()
	return play.Phase == "stopped" && !play.Completed && !play.LogOnly && play.Samples > 0 && play.Covered > 0 &&
		play.Device == start.key.device && play.Node == start.key.node && play.Title != "" && play.Title != start.key.item &&
		stopped >= lower && stopped <= upper && play.At < start.at
}

// Persist only the display label after the new play settles. The previous
// score, completion, routing decision and replay key all stay unchanged.
func (a *attempt) markSwitch(tx *sql.Tx) error {
	start, ok := a.episodeStart()
	if !ok {
		return nil
	}
	lower, upper := start.bounds()
	rows, err := tx.Query("SELECT id,at,summary FROM playback_attempts WHERE node=? AND device=? AND at BETWEEN ? AND ? AND summary<>'' ORDER BY id DESC", a.Node, a.Device, lower, upper)
	if err != nil {
		return err
	}
	defer rows.Close()
	var id int64
	for rows.Next() {
		var at int64
		var raw []byte
		if err = rows.Scan(&id, &at, &raw); err != nil {
			return err
		}
		var previous storedPlay
		if json.Unmarshal(raw, &previous) != nil || !start.follows(&previous, at) {
			continue
		}
		if err = rows.Close(); err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE playback_attempts SET summary=json_set(summary,'$.Phase','switched') WHERE id=?", id)
		return err
	}
	return rows.Err()
}

func (v *storedPlay) historyPhase(stopped int64, starts []episodeStart) {
	if v.Completed && v.Phase == "stopped" {
		v.Phase = "completed"
		return
	}
	for _, start := range starts {
		if start.follows(v, stopped) {
			v.Phase = "switched"
			return
		}
	}
}

func (a *attempt) requestOnly() bool {
	return a.q.reported.IsZero() && !a.stopped && !a.q.failed && a.q.started.IsZero()
}
