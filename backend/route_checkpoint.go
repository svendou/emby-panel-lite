package main

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// Stored only on a clean shutdown. Keys already contain keyed digests.
// No active request, URL, credential, IP, session or media body is serialized.
type savedLine struct {
	Network, Source, Band, Device, Item, Route string
	Time                                       int64
	Failed                                     bool
}
type savedEvidence struct {
	Until                           time.Time
	Slot, Score                     int
	Row, Day                        int64
	History, Variant                string
	Bad, Provisional, Paired, Fixed bool
	Undo                            *beforeFailure
}
type savedRetry struct {
	Device, Item, Source, Band, Network string
	Evidence                            savedEvidence
}
type savedStop struct {
	Device, Item, Source, Band, Route, Key string
	At                                     time.Time
	Row                                    int64
	Score                                  int
	Completed                              bool
	Evidence                               savedEvidence
}
type savedProbe struct {
	Network, Source, Band string
	Until                 int64
}
type routeCheckpoint struct {
	Zone          string
	Lines         []savedLine
	Retries       []savedRetry
	Stops         []savedStop
	Cancellations []savedStop
	Probes        []savedProbe
}

func freezeEvidence(e retryEvidence) savedEvidence {
	return savedEvidence{e.until, e.slot, e.score, e.row, e.day, e.history, e.variant, e.bad, e.provisional, e.paired, e.fixed, e.before}
}
func (e savedEvidence) thaw(t time.Time) retryEvidence {
	if !e.Until.After(t) || e.Until.Sub(t) > retryWindow || e.Slot < 0 || e.Slot > 23 {
		return retryEvidence{}
	}
	return retryEvidence{until: e.Until, slot: e.Slot, score: e.Score, row: e.Row, day: e.Day, history: e.History, variant: e.Variant, bad: e.Bad, provisional: e.Provisional, paired: e.Paired, fixed: e.Fixed, before: e.Undo}
}

// The drain deadline may already have expired. Never wait indefinitely
// for a busy node or the shared routing lock during shutdown.
func lockForCheckpoint(ctx context.Context, mu *sync.Mutex) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if mu.TryLock() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (rt *router) checkpoint(ctx context.Context, t time.Time) error {
	// Drain in-flight decisions and settlement transactions before taking
	// a coherent snapshot. Only the shutdown path takes all stripes.
	for i := range rt.stripes {
		if err := lockForCheckpoint(ctx, &rt.stripes[i]); err != nil {
			return err
		}
		defer rt.stripes[i].Unlock()
	}
	if err := lockForCheckpoint(ctx, &rt.mu); err != nil {
		return err
	}
	rt.closing = true
	groups := map[int64]*routeCheckpoint{}
	group := func(id int64) *routeCheckpoint {
		if groups[id] == nil {
			groups[id] = &routeCheckpoint{Zone: zoneKey()}
		}
		return groups[id]
	}
	for _, v := range rt.lines.samples {
		if age := t.Unix() - v.at; age < 0 || age >= 1800 {
			continue
		}
		k := v.scope
		g := group(k.node)
		g.Lines = append(g.Lines, savedLine{k.network, k.source, k.band, v.device, v.item, v.route, v.at, v.bad})
	}
	for k, until := range rt.lines.probes {
		if until <= t.Unix() {
			continue
		}
		g := group(k.node)
		g.Probes = append(g.Probes, savedProbe{k.network, k.source, k.band, until})
	}
	for k, v := range rt.retry {
		if !v.until.After(t) {
			continue
		}
		g := group(k.node)
		g.Retries = append(g.Retries, savedRetry{k.device, k.item, k.source, k.band, k.network, freezeEvidence(v)})
	}
	rt.cancellations.Range(func(k, v any) bool {
		u, stop := k.(replayUndo), v.(lastStop)
		g := group(u.node)
		g.Cancellations = append(g.Cancellations, savedStop{Device: u.device, Item: u.item, Source: stop.source, Band: stop.band, Key: stop.key, At: stop.at, Row: stop.row})
		return true
	})
	for k, v := range rt.replays {
		if age := t.Sub(v.at); age < 0 || age > replayWindow {
			continue
		}
		g := group(k.node)
		g.Stops = append(g.Stops, savedStop{k.device, k.item, v.source, v.band, v.route, v.key, v.at, v.row, v.score, v.completed, freezeEvidence(v.evidence)})
	}
	rt.mu.Unlock()
	tx, err := rt.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM route_checkpoint"); err != nil {
		return err
	}
	for node, g := range groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := json.Marshal(g)
		if err != nil {
			return err
		}
		// A disabled node retains its learning history and outstanding undos.
		if _, err = tx.ExecContext(ctx, "INSERT INTO route_checkpoint SELECT id,?,? FROM nodes WHERE id=? AND (? OR id IN (SELECT n.id"+smartNodeSource+"))", t.Unix(), string(raw), node, len(g.Cancellations) > 0); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Called once, before opening listeners. Consume the snapshot transactionally
// so another restart cannot replay a retry which has already been used.
func (rt *router) restoreCheckpoint(t time.Time) error {
	tx, err := rt.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT node,state,at>? AND node IN (SELECT n.id"+smartNodeSource+") FROM route_checkpoint WHERE at<=?", t.Unix()-1800, t.Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	groups := map[int64]routeCheckpoint{}
	for rows.Next() {
		var id int64
		var raw []byte
		var fresh bool
		if err := rows.Scan(&id, &raw, &fresh); err != nil {
			return err
		}
		var g routeCheckpoint
		if json.Unmarshal(raw, &g) == nil {
			// Time-limited hints expire independently of a failed write.
			if !fresh {
				g = routeCheckpoint{Cancellations: g.Cancellations}
			}
			if g.Zone != zoneKey() {
				// Preserve retry and replay windows but never train a different time slot.
				for i := range g.Retries {
					g.Retries[i].Evidence.Paired = false
				}
				for i := range g.Stops {
					g.Stops[i].Evidence.Paired = false
				}
			}
			groups[id] = g
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM route_checkpoint"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for node, g := range groups {
		for _, v := range g.Lines {
			if age := t.Unix() - v.Time; age < 0 || age >= 1800 || len(rt.lines.samples) >= 2048 {
				continue
			}
			k := healthKey{node, v.Network, v.Source, v.Band}
			rt.lines.samples = append(rt.lines.samples, healthSample{k, v.Device, v.Item, v.Route, v.Time, v.Failed})
		}
		for _, v := range g.Probes {
			if left := v.Until - t.Unix(); left <= 0 || left > 120 {
				continue
			}
			if rt.lines.probes == nil {
				rt.lines.probes = map[healthKey]int64{}
			}
			rt.lines.probes[healthKey{node, v.Network, v.Source, v.Band}] = v.Until
		}
		for _, v := range g.Retries {
			e := v.Evidence.thaw(t)
			if !e.until.IsZero() && len(rt.retry) < 256 {
				rt.retry[overrideKey{node, v.Device, v.Item, v.Source, v.Band, v.Network}] = e
			}
		}
		for _, v := range g.Cancellations {
			rt.cancellations.Store(replayUndo{replayKey{node, v.Device, v.Item}, v.Row}, lastStop{source: v.Source, band: v.Band, key: v.Key, route: "vps", at: v.At, row: v.Row})
		}
		for _, v := range g.Stops {
			if age := t.Sub(v.At); age < 0 || age > replayWindow {
				continue
			}
			rt.rememberStop(replayKey{node, v.Device, v.Item}, lastStop{source: v.Source, band: v.Band, completed: v.Completed, row: v.Row, key: v.Key, route: v.Route, at: v.At, score: v.Score, evidence: v.Evidence.thaw(t)})
		}
	}
	return nil
}
