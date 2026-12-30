package main

import (
	"math"
	"time"
)

type thresholds struct{ Low, Medium, High int }

func (s thresholds) valid() bool {
	for _, v := range []int{s.Low, s.Medium, s.High} {
		if v != 75 && v != 85 && v != 92 {
			return false
		}
	}
	return true
}

type bandRules struct {
	threshold, intervals int
	seconds, minRatio    float64
}

func (s thresholds) rules(band string) bandRules {
	switch band {
	case "high":
		return bandRules{s.High, 6, 60, .95}
	case "medium":
		return bandRules{s.Medium, 4, 40, .92}
	default:
		return bandRules{s.Low, 3, 30, .9}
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
	window                                                    [5]interval
	samples, slow, recovered                                  int
	stalled, positive, failed                                 bool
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
	if e.paused || !e.valid || e.skip && !e.seek {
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
		q.seekAt = t
		q.first = time.Time{}
		q.slow = 0
		return
	}
	if gap || delta < 0 {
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
	if !q.positive || q.samples < rules.intervals || q.seconds < rules.seconds {
		return out
	}
	out.Confidence = "medium"
	if q.samples >= rules.intervals*2 {
		out.Confidence = "high"
	}
	total := 40 + .3*grade(out.Ratio, .98, 100, .95, 90, .9, 75, .8, 50, .6, 25)
	weight := .7
	if q.startup > 0 {
		total += .2 * grade(-q.startup, -3, 100, -5, 90, -10, 70, -15, 40, -30, 20)
		weight += .2
	}
	if q.seek > 0 {
		total += .1 * grade(-q.seek, -3, 100, -5, 90, -10, 70, -20, 40, -math.MaxFloat64, 10)
		weight += .1
	}
	out.Score = int(math.Round(total / weight))
	out.Status = "healthy"
	if out.Score < rules.threshold || q.seek > 10 || q.startup > 10 || out.Ratio < rules.minRatio {
		out.Status = "observe"
	}
	if q.stalled || out.Ratio < .7 || q.startup > 30 {
		out.Status = "degraded"
	}
	return out
}
