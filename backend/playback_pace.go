package main

import (
	"math"
	"time"
)

// Clients can report 1× even when the media clock runs faster. Keep the
// first suspicious interval out of scoring until the next one agrees.
type paceInterval struct {
	elapsed, advance, end, rate float64
	at                          time.Time
}
type playbackPace struct {
	inferred float64
	pending  paceInterval
	last     paceInterval
}

func (p playbackPace) speed(reported float64) float64 {
	if reported == 1 && p.inferred > 1 {
		return p.inferred
	}
	return reported
}

func clockRate(ratio float64) float64 {
	for _, speed := range [...]float64{1, 1.25, 1.5, 1.75, 2, 2.25, 2.5, 2.75, 3, 3.5, 4} {
		if math.Abs(ratio-speed) <= math.Min(.1, speed*.065) {
			return speed
		}
	}
	return 0
}

// Called only for contiguous, valid reports with unchanged declared speed.
// Never interpret slow playback at a declared 1× as a lower speed.
func (p *playbackPace) intervals(step paceInterval) (out [2]paceInterval, n int) {
	prev := p.pending
	last := p.last
	p.last = step
	p.pending = paceInterval{}
	if step.rate != 1 {
		p.inferred = 0
	} else {
		speed := p.speed(1)
		candidate := clockRate(step.advance / step.elapsed)
		// A late report followed by a short catch-up interval is ordinary jitter.
		if candidate == 1.25 && speed == 1 && last.elapsed > 0 && last.advance < last.elapsed && math.Abs((last.advance+step.advance)/(last.elapsed+step.elapsed)-1) < .035 {
			candidate = 1
		}
		if candidate != 0 && candidate != speed {
			step.rate = candidate
			if prev.rate != candidate {
				p.pending = step
				return out, 0
			}
			p.inferred = candidate
			return [2]paceInterval{prev, step}, 2
		}
		step.rate = speed
	}
	out[0] = step
	return out, 1
}

func (p *playbackPace) reset() { *p = playbackPace{} }

func (p playbackPace) reading(reported float64) (float64, bool) {
	if !(reported >= .1 && reported <= 8) {
		return 0, false
	}
	return p.speed(reported), reported == 1 && p.inferred > 1
}
