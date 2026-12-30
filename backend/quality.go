package main

import (
	"math"
	"time"
)

const initialThreshold = 85
const loadingGrace = 15 * time.Second
const loadingWeight = 0.25
const loadingStatus = "loading_stall"

func (e *estimate) loadingStall() {
	e.Status = loadingStatus
	e.Score = 20
	e.Provisional = true
	e.Confidence = "low"
}

type bandRules struct {
	threshold, intervals int
	seconds, minRatio    float64
}

func rulesFor(band string) bandRules {
	switch band {
	case "high":
		return bandRules{initialThreshold, 6, 60, .95}
	case "medium":
		return bandRules{initialThreshold, 4, 40, .92}
	default:
		return bandRules{initialThreshold, 3, 30, .9}
	}
}

func (e observation) movement(now, base time.Time, position, rate float64) (elapsed, advance, expected float64, gap bool) {
	elapsed = now.Sub(base).Seconds()
	advance = e.position - position
	expected = elapsed * e.rate
	gap = base.IsZero() || elapsed > 90 || rate != e.rate
	return
}

type interval struct{ advance, expected float64 }
type quality struct {
	first, base, started, seekAt                              time.Time
	position, rate, startup, seek, advance, expected, seconds float64
	// Require consecutive, valid, very slow intervals for an early retry.
	severeSeconds                             float64
	earlyStall                                bool
	window                                    [5]interval
	samples, slow, recovered                  int
	stalled, hadDegradation, positive, failed bool
	interrupted                               bool
}

func (q *quality) update(e observation, t time.Time) {
	if e.kind == "start" {
		if !q.started.IsZero() {
			return
		}
		q.started = t
		if q.first.IsZero() {
			q.first = t
		}
	}
	if q.started.IsZero() {
		return
	}
	if e.paused || e.seek {
		q.interrupted = true
	}
	if e.paused || !e.valid || e.skip && !e.seek {
		q.severeSeconds = 0
		q.base = time.Time{}
		q.seekAt = time.Time{}
		q.slow = 0

		q.first = time.Time{}
		q.recovered = 0
		return
	}

	dt, delta, expected, gap := e.movement(t, q.base, q.position, q.rate)
	// A sparse report with matching progress is not a startup/seek delay.
	if dt > 10 && !gap && delta >= expected*.9 {
		q.first, q.seekAt = time.Time{}, time.Time{}
	}
	if gap && !q.base.IsZero() {
		q.first, q.seekAt = time.Time{}, time.Time{}
		q.recovered = 0
	}
	if !gap && dt < 3 && !e.seek {
		return
	}
	q.position, q.rate, q.base = e.position, e.rate, t
	if e.seek || !gap && (delta < -2 || delta > expected+math.Max(3, expected*.35)) {
		q.severeSeconds = 0
		q.earlyStall = false
		q.interrupted = true
		q.seekAt = t
		q.first = time.Time{}
		q.slow = 0
		return
	}
	if gap || delta < 0 {
		q.severeSeconds = 0
		q.slow = 0
		return
	}
	if !q.seekAt.IsZero() {
		if delta > 0 {
			q.seek = math.Max(q.seek, t.Sub(q.seekAt).Seconds())
			q.seekAt = time.Time{}
		}
		return
	}
	if delta > 0 && !q.positive {
		q.positive = true
		if !q.first.IsZero() {
			q.startup = t.Sub(q.first).Seconds()
		}
	}
	if delta <= expected*.25 {
		q.severeSeconds += dt
		if q.severeSeconds >= 15 {
			q.earlyStall = true
		}
	} else {
		q.severeSeconds = 0
		q.earlyStall = false
	}
	q.window[q.samples%len(q.window)] = interval{delta, expected}
	q.advance += delta
	q.expected += expected
	q.samples++
	q.seconds += dt
	if delta < expected*.7 {
		q.slow++
		q.recovered = 0
		if q.slow >= 2 {
			q.stalled = true
			q.hadDegradation = true
		}
	} else {
		q.slow = 0
		if delta >= expected*.9 {
			q.recovered++
			if q.recovered >= 2 {
				q.stalled = false
			}
		} else {
			q.recovered = 0
		}
	}
}
func (q quality) smooth() float64 {
	if q.expected <= 0 {
		return 0
	}
	var a, b float64
	for _, v := range q.window {
		a += v.advance
		b += v.expected
	}
	return .6*math.Min(1, a/b) + .4*math.Min(1, q.advance/q.expected)
}

type estimate struct {
	Provisional                   bool `json:",omitempty"`
	Status, Confidence            string
	Score, Samples                int
	Ratio, Startup, Seek, Seconds float64
}

func (e estimate) bad() bool { return e.Status == "failed" || e.Status == "degraded" }

func grade(value float64, levels ...float64) float64 {
	for i := 0; i < len(levels); i += 2 {
		if value >= levels[i] {
			return levels[i+1]
		}
	}
	return 0
}
func (q quality) assess(rules bandRules) estimate {
	out := estimate{Status: "unknown", Confidence: "low", Score: -1, Ratio: q.smooth(), Samples: q.samples, Startup: q.startup, Seek: q.seek, Seconds: q.seconds}

	if q.failed {
		out.Status = "failed"
		out.Score = 0
		out.Confidence = "high"
		return out
	}
	if q.samples == 0 {
		return out
	}
	out.Score = out.playbackScore()
	if !q.positive || q.samples < rules.intervals || q.seconds < rules.seconds {
		out.Provisional = true
		if q.earlyStall {
			out.Status = "suspected_stall"
		}
		return out
	}
	out.Confidence = "medium"
	if q.samples >= rules.intervals*2 {
		out.Confidence = "high"
	}
	out.Status = "healthy"
	if out.Score < rules.threshold || q.seek > 10 || q.startup > 10 || out.Ratio < rules.minRatio {
		out.Status = "observe"
	}
	if q.stalled || out.Ratio < .7 || q.startup > 30 {
		out.Status = "degraded"
	}
	return out
}

// With zero advance only the start (25% of availability) is confirmed.
func (out estimate) playbackScore() int {
	availability := 40.0
	if out.Ratio == 0 {
		availability = 10
	}
	total := availability + .3*grade(out.Ratio, .98, 100, .95, 90, .9, 75, .8, 50, .6, 25)
	weight := .7
	if out.Startup > 0 {
		total += .2 * grade(-out.Startup, -3, 100, -5, 90, -10, 70, -15, 40, -30, 20)
		weight += .2
	}
	if out.Seek > 0 {
		total += .1 * grade(-out.Seek, -3, 100, -5, 90, -10, 70, -20, 40, -math.MaxFloat64, 10)
		weight += .1
	}
	return int(math.Round(total / weight))
}

// Older summaries contain aggregate timings but no consecutive interval
// history. Recalculate display scores only, without generating a retry.
func (out *estimate) restoreReference() {
	// Prior releases stored completed plays without progress as unknown.
	if out.Status == "unknown" && out.Samples == 0 && out.Score < 0 {
		out.loadingStall()
		return
	}
	if (out.Status == "short_play_ignored" || out.Status == "unknown") && out.Score < 0 && out.Samples > 0 {
		out.Score = out.playbackScore()
		out.Provisional = true
	}
}
