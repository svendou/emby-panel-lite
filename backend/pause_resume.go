package main

import (
	"slices"
	"time"
)

// A paused session has no running sampling interval. Save only its aggregates
// and disjoint media spans, never the playback URL, session ID or report body.
const pauseLifetime = 30 * time.Minute

type savedInterval struct{ Advance, Expected float64 }
type savedSpan struct{ Start, End float64 }

type savedPause struct {
	Play                                         summary
	Match, Item, Variant                         string
	Last, Started                                time.Time
	UsageID, UsageAt                             int64
	Rate, Advance, Expected                      float64
	Degraded, Stalled, Early, Probe, Reconnected bool
	Window                                       [5]savedInterval
	Watched                                      []savedSpan
	Seeks                                        [32]float64
	SeekCount                                    int
	Cadence                                      [9]time.Duration
	Reports                                      int
	Bytes                                        int64
	Restarts                                     int
	Previous                                     savedEvidence
	PreviousAt                                   time.Time
}

func (p *savedPause) fresh(t time.Time) bool {
	return !t.Before(p.Last) && t.Sub(p.Last) < pauseLifetime
}

func (rt *router) pauseMatch(id identity) string {
	if id.Device == "" || id.Item == "" || id.Session == "" {
		return ""
	}
	return rt.hash("paused", id.Device, id.Item, id.Session)
}

func (rt *router) freezePause(a *attempt, t time.Time) *savedPause {
	q := &a.q
	if !q.paused || q.started.IsZero() || q.failed || a.retired || a.id.stale() || a.variantConflict ||
		a.Route == "" || a.Source == "" || a.Device == "" || a.stopped || a.planning || t.Before(q.reported) || t.Sub(q.reported) >= pauseLifetime {
		return nil
	}
	match := rt.pauseMatch(a.id)
	if match == "" || !a.meter.mu.TryLock() {
		return nil
	}
	defer a.meter.mu.Unlock()
	p := &savedPause{Play: a.summary, Match: match, Item: a.id.Item, Variant: a.id.Variant, Last: q.reported, Started: q.started,
		Rate: q.rate, Advance: q.advance, Expected: q.expected, Degraded: q.hadDegradation, Stalled: q.stalled, Early: q.earlyStall, Probe: a.probe,
		Seeks: q.seeks, SeekCount: q.seekCount, Cadence: a.cadence.recent, Reports: a.cadence.n,
		Bytes: a.meter.total, Restarts: a.meter.tracker.hits, Reconnected: a.meter.tracker.frequent,
		Previous: freezeEvidence(a.previous), PreviousAt: a.previous.at}
	p.Play.estimate = q.assess(a.rules)
	for i, v := range q.window {
		p.Window[i] = savedInterval{v.advance, v.expected}
	}
	for _, span := range q.watched {
		p.Watched = append(p.Watched, savedSpan{span.start, span.end})
	}
	return p
}

// All stripes and rt.mu are held. A busy usage writer must not delay shutdown.
func (rt *router) snapshotPauses(t time.Time, group func(int64) *routeCheckpoint) {
	n := 0
	for _, a := range rt.active {
		p := rt.freezePause(a, t)
		if p == nil {
			continue
		}
		rt.usage.linkPause(a, p)
		g := group(a.Node)
		g.Pauses = append(g.Pauses, p)
		n++
	}
	// A second restart before the player returns must not extend the deadline.
	for _, p := range rt.pauses {
		if n >= maxActive {
			break
		}
		if p.fresh(t) {
			g := group(p.Play.Node)
			g.Pauses = append(g.Pauses, p)
			n++
		}
	}
}

func (p *savedPause) valid(node int64, t time.Time) bool {
	if p == nil {
		return false
	}
	v := p.Play
	return p.fresh(t) && v.Node == node && v.Device != "" && p.Item != "" && p.Match != "" && v.Source != "" &&
		(v.Route == "direct" || v.Route == "vps") && v.Slot >= 0 && v.Slot < 24 && v.Threshold >= 60 && v.Threshold <= 100 &&
		!p.Started.IsZero() && !p.Started.After(p.Last) && v.At <= p.Last.Unix() && !v.LogOnly &&
		v.Samples >= 0 && p.SeekCount >= 0 && p.Reports >= 0 && p.Restarts >= 0 && p.Bytes >= 0 && len(p.Watched) <= maxWatchedSpans &&
		(v.Samples == 0 || p.Expected > 0) && (!p.Previous.Paired || !p.PreviousAt.IsZero())
}

// Leave base, seek timers and in-flight pace inference empty. The first
// advancing report establishes a new baseline, never a downtime sample.
func (p *savedPause) restore(a *attempt) {
	a.summary = p.Play
	a.summary.estimate = estimate{}
	a.probe = p.Probe
	a.previous = p.Previous.thaw(p.PreviousAt)
	a.rules = rulesFor(a.Band)
	a.rules.threshold = a.Threshold
	a.id.network = a.Network
	if a.id.Variant == "" {
		a.id.Variant = p.Variant
	}
	a.cadence = reportCadence{recent: p.Cadence, n: p.Reports}
	v := p.Play
	q := quality{paused: true, interrupted: true, reported: p.Last, started: p.Started, grace: a.cadence.grace(a.Client),
		samples: v.Samples, seconds: v.Seconds, advance: p.Advance, expected: p.Expected, position: v.Position, rate: p.Rate,
		duration: v.Duration, positive: p.Advance > 0, stalls: v.Stalls, stallSeconds: v.StallSeconds, startup: v.Startup,
		stalled: p.Stalled, earlyStall: p.Early, hadDegradation: p.Degraded, seek: v.Seek, seeks: p.Seeks, seekCount: p.SeekCount}
	for i, w := range p.Window {
		q.window[i] = interval{w.Advance, w.Expected}
	}
	for _, span := range p.Watched {
		q.credit(span.Start, span.End)
	}
	a.q = q
	a.meter.total = p.Bytes
	a.meter.tracker.hits = p.Restarts
	a.meter.tracker.frequent = p.Reconnected
}

// A report can precede the first media request. Recheck information that
// was unavailable on resume before reusing the original route.
func (m mediaContext) conflicts(v *summary, variant, source string) bool {
	return m.Variant != "" && variant != "" && variant != m.Variant ||
		source != "" && v.Source != source ||
		m.Band != "" && m.Band != "unknown" && v.Band != "unknown" && m.Band != v.Band ||
		m.network != "" && v.Network != "" && v.Network != m.network
}

// Only use PlaybackInfo for this exact session and rendition. The player
// may send progress before another media request reaches the gateway.
func (rt *router) pauseMedia(id identity, variant string, t time.Time) mediaContext {
	m := mediaContext{identity: id}
	if id.Variant != "" {
		variant = id.Variant
	}
	if variant == "" || id.Session == "" || id.Item == "" || id.Device == "" {
		return m
	}
	for k, h := range rt.metadata {
		if k.Node == id.Node && k.Session == id.Session && k.Item == id.Item && k.Device == id.Device && k.Variant == variant && t.Before(h.until) {
			if m.Band != "" && m.Band != h.band {
				m.Band = "unknown"
				break
			}
			m.Band = h.band
		}
	}
	return m
}

// Called with the node stripe and router lock held. An exact match takes
// precedence over an unrouted placeholder left by an incomplete report.
func (rt *router) resumePause(a *attempt, m mediaContext, source string, t time.Time) *attempt {
	if a != nil && a.Route != "" {
		if a.resumed && source == "" {
			m = rt.pauseMedia(m.identity, a.id.Variant, t)
		}
		if a.resumed && m.conflicts(&a.summary, a.id.Variant, source) {
			a.superseded = true
			rt.finishLocked(a, a.last)
			rt.outside(func() { rt.usage.detach(a.id, t) })
			return nil
		}
		return a
	}
	if len(rt.pauses) == 0 {
		return a
	}
	match := rt.pauseMatch(m.identity)
	if match == "" {
		return a
	}
	for i, p := range rt.pauses {
		v := &p.Play
		if v.Node != m.Node || v.Device != m.Device || p.Item != m.Item || p.Match != match {
			continue
		}
		rt.pauses = slices.Delete(rt.pauses, i, i+1)
		if source == "" {
			m = rt.pauseMedia(m.identity, p.Variant, t)
		}
		if !p.fresh(t) || m.conflicts(v, p.Variant, source) {
			return a
		}
		var placeholderAt int64
		if a == nil {
			a = rt.open(m, t)
			if a == nil {
				rt.pauses = append(rt.pauses, p)
				return nil
			}
		} else {
			if a.variantConflict || a.q.failed || m.conflicts(v, a.id.Variant, source) || a.id.Variant != "" && p.Variant != "" && a.id.Variant != p.Variant {
				return a
			}
			placeholderAt = a.At
			a.id = m.identity
		}
		p.restore(a)
		a.resumed = true
		a.key = rt.stateKey(a)
		key := cadenceKey{a.Node, a.Device, a.Client}
		if _, ok := rt.cadences[key]; !ok && len(rt.cadences) < maxCadences {
			rt.cadences[key] = a.cadence
		}
		if p.UsageID > 0 && t.Unix()-p.UsageAt < usageWindowSeconds {
			a.planning = true
			rt.outside(func() { rt.usage.resume(rt.db, m.identity, p, t, placeholderAt) })
			a.planning = false
		}
		return a
	}
	return a
}
