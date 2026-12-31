package main

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// The most recent 32 completed seeks are enough to resist a lone outlier.
func (q *quality) recordSeek(seconds float64) {
	q.seeks[q.seekCount%len(q.seeks)] = seconds
	q.seekCount++
	sample := q.seeks
	values := sample[:min(q.seekCount, len(sample))]
	slices.Sort(values)
	q.seek = values[(len(values)*3+3)/4-1]
}

// Request offsets are transient. Store only counts and the resulting
// diagnosis in the playback summary, never URLs or Range headers.
type relayTracker struct {
	active                          int
	started, ignoreUntil, lastRange time.Time
	prevStart, prevEnd              int64
	restarts                        [3]time.Time
	hits                            int
}

func relaySpan(header string) (int64, int64, bool) {
	unit, span, ok := strings.Cut(strings.TrimSpace(header), "=")
	if !ok || !strings.EqualFold(unit, "bytes") || strings.Contains(span, ",") || tinyRange(header) {
		return 0, 0, false
	}
	first, last, ok := strings.Cut(span, "-")
	start, err := strconv.ParseUint(first, 10, 63)
	if !ok || err != nil {
		return 0, 0, false
	}
	if last == "" {
		return int64(start), -1, true
	}
	end, err := strconv.ParseUint(last, 10, 63)
	return int64(start), int64(end), err == nil && end >= start
}
func (d *delivery) begin(t time.Time, header string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := &d.tracker
	if r.active == 0 {
		r.started = t
	}
	r.active++
	start, end, ok := relaySpan(header)
	if !ok || r.active > 1 || t.Before(r.ignoreUntil) {
		r.lastRange = time.Time{}
		return
	}
	if dt := t.Sub(r.lastRange); !r.lastRange.IsZero() && dt >= 0 && dt <= 30*time.Second {
		// Open ranges have no known endpoint. A forward offset can simply be
		// a sequential continuation, so only count backward or repeated starts.
		if start <= r.prevStart || r.prevEnd >= 0 && start != r.prevEnd+1 {
			r.restarts[r.hits%len(r.restarts)] = t
			r.hits++
		}
	}
	r.prevStart, r.prevEnd, r.lastRange = start, end, t
}
func (d *delivery) end() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.tracker.active > 0 {
		d.tracker.active--
	}
}
func (d *delivery) interrupt(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := &d.tracker
	r.ignoreUntil = t.Add(10 * time.Second)
	r.lastRange = time.Time{}
	r.restarts = [3]time.Time{}
}
func (d *delivery) signals(t time.Time, target float64) (int, bool, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := &d.tracker
	n := 0
	for _, at := range r.restarts {
		if !at.IsZero() && !t.Before(at) && t.Sub(at) <= 30*time.Second {
			n++
		}
	}
	if r.active == 0 || target <= 0 || t.Before(r.ignoreUntil) || t.Sub(r.started) < 10*time.Second {
		return r.hits, n >= 3, false
	}
	var bytes int64
	var seconds int
	for _, b := range d.buckets {
		if age := t.Unix() - b.at; age >= 0 && age < 10 && b.bytes > 0 {
			seconds++
			bytes += b.bytes
		}
	}
	// Burst prefetch and an idle buffer are not evidence of a slow transfer.
	return r.hits, n >= 3, seconds >= 5 && float64(bytes)*8/1e7 < target*.5
}
func (a *attempt) relayEvidence(v *summary, t time.Time) {
	if a.Route != "vps" {
		return
	}
	var repeated bool
	v.RangeRestarts, repeated, v.SlowRelay = a.meter.signals(t, a.TargetMbps)
	if a.q.paused || !a.q.seekAt.IsZero() || v.bad() || v.Completed {
		return
	}
	// A network symptom must coincide with sustained lack of playback
	// progress. Do not lower high scores on healthy or silent clients.
	if a.q.severeSeconds < 10 || v.silent() {
		return
	}
	switch {
	case v.SlowRelay:
		v.RelaySignal = "slow"
	case repeated:
		v.RelaySignal = "reconnect"
	case v.FirstByteMS > 15000 && a.q.seconds <= 30:
		v.RelaySignal = "startup"
	default:
		return
	}
	v.Status = "suspected_stall"
	// A warning describes the current transfer, not the maturity of the sample.
	if v.Provisional || v.Score < 0 {
		v.Provisional = true
		v.Confidence = "low"
	}
	v.Recommendation = "both_failed"
}
