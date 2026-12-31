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
	case "ultra":
		return bandRules{initialThreshold, 8, 80, .97}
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
	pace                                                      playbackPace
	seeks                                                     [32]float64
	seekCount                                                 int
	paused                                                    bool
	reported                                                  time.Time
	grace                                                     time.Duration
	watched                                                   []watchedSpan
	duration, covered, stallSeconds                           float64
	stalls                                                    int
	first, base, started, seekAt                              time.Time
	position, rate, startup, seek, advance, expected, seconds float64
	// Require consecutive, valid, very slow intervals for an early stall.
	severeSeconds                             float64
	earlyStall                                bool
	window                                    [5]interval
	samples, slow, recovered                  int
	stalled, hadDegradation, positive, failed bool
	interrupted                               bool
}

func (q *quality) update(e observation, t time.Time) {
	q.reported = t
	q.paused = e.paused
	if e.kind == "start" {
		if q.started.IsZero() {
			q.started = t
			if q.first.IsZero() {
				q.first = t
			}
		} else {
			// A delayed start after progress recovery begins a fresh interval.
			q.base = time.Time{}
			q.seekAt = time.Time{}
			q.pace.reset()
		}
	}
	if e.paused || e.seek {
		q.interrupted = true
	}
	if e.paused || !e.valid || e.skip && !e.seek {
		q.pace.reset()
		q.severeSeconds = 0
		q.base = time.Time{}
		q.seekAt = time.Time{}
		q.slow = 0
		q.first = time.Time{}
		q.recovered = 0
		return
	}
	dt, delta, _, gap := e.movement(t, q.base, q.position, q.rate)
	if !gap && dt < 3 && !e.seek && delta >= -2 {
		return
	}
	if gap {
		q.pace.reset()
		if !q.base.IsZero() {
			q.first, q.seekAt = time.Time{}, time.Time{}
			q.recovered = 0
		}
	}
	q.position, q.rate, q.base = e.position, e.rate, t
	if e.seek || !gap && delta < -2 {
		q.markSeek(t)
		return
	}
	if gap || delta < 0 {
		q.pace.reset()
		q.severeSeconds = 0
		q.slow = 0
		return
	}
	steps, n := q.pace.intervals(paceInterval{dt, delta, e.position, e.rate, t})
	if n == 0 {
		q.interrupted = true
		return
	}
	for _, step := range steps[:n] {
		q.sample(step)
	}
}

func (q *quality) markSeek(t time.Time) {
	q.pace.reset()
	q.severeSeconds = 0
	q.earlyStall = false
	q.interrupted = true
	q.seekAt = t
	q.first = time.Time{}
	q.slow = 0
}

func (q *quality) sample(step paceInterval) {
	dt, delta, t := step.elapsed, step.advance, step.at
	expected := dt * step.rate
	if delta > expected+math.Max(3, expected*.35) {
		q.markSeek(t)
		return
	}
	if dt > 10 && delta >= expected*.9 {
		q.first, q.seekAt = time.Time{}, time.Time{}
	}
	// A valid pair of advancing progress reports can recover a missing start.
	// A lone position, paused report or stationary clock cannot establish a stall.
	if q.started.IsZero() {
		if delta <= 0 {
			return
		}
		q.started = t.Add(-time.Duration(dt * float64(time.Second)))
		q.first = time.Time{}
	}
	if !q.seekAt.IsZero() {
		if delta > 0 {
			q.recordSeek(t.Sub(q.seekAt).Seconds())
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
	q.credit(step.end-delta, step.end)
	q.advance += delta
	q.expected += expected
	q.samples++
	q.seconds += dt
	if delta < expected*.7 {
		if q.slow == 0 {
			q.stalls++
		}
		q.stallSeconds += dt * (1 - delta/expected)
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
	Stalls                                    int
	StallSeconds, Duration, Position, Covered float64
	Severe                                    bool
	Provisional                               bool `json:",omitempty"`
	Status, Confidence                        string
	Score, Samples                            int
	Ratio, Startup, Seek, Seconds             float64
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
	out := estimate{Stalls: q.stalls, StallSeconds: q.stallSeconds, Severe: q.earlyStall || q.stalled, Duration: q.duration, Position: q.position, Covered: q.covered, Status: "unknown", Confidence: "low", Score: -1, Ratio: q.smooth(), Samples: q.samples, Startup: q.startup, Seek: q.seek, Seconds: q.seconds}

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
	if out.Score < rules.threshold || rules.threshold >= initialThreshold && (q.seek > 10 || q.startup > 10 || out.Ratio < rules.minRatio) {
		out.Status = "observe"
	}
	if q.stalled || out.Ratio < .7 || q.startup > 30 {
		out.Status = "degraded"
	}
	return out
}

// A missing startup or seek measurement contributes neither points nor weight.
func (out estimate) playbackScore() int {
	availability := 100.0
	if out.Ratio == 0 {
		availability = 25
	}
	stalls := max(0, 100-400*out.StallSeconds/max(1, out.Seconds)-float64(out.Stalls)*5)
	total := .1*availability + .35*grade(out.Ratio, .98, 100, .95, 90, .9, 75, .8, 50, .6, 25)
	weight := .45
	if out.Seconds > 0 {
		total += .25 * stalls
		weight += .25
	}
	if out.Startup > 0 {
		total += .2 * grade(-out.Startup, -3, 100, -5, 90, -10, 70, -15, 40, -30, 20)
		weight += .2
	}
	if out.Seek > 0 {
		total += .1 * grade(-out.Seek, -3, 100, -5, 90, -10, 70, -20, 40, -math.MaxFloat64, 10)
		weight += .1
	}
	score := int(math.Round(total / weight))
	if out.Severe {
		return min(50, score)
	}
	return score
}

// Older summaries contain aggregate timings but no consecutive interval
// history. Recalculate display scores only, without changing routing state.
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
