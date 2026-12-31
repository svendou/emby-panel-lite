package main

import (
	"math"
	"slices"
	"time"
)

const (
	replayWindow  = time.Minute
	learningDelay = 3 * time.Minute
	minFeedback   = 5
	maxFeedback   = 12
	minThreshold  = 70
	maxThreshold  = 92
)

// The stop timestamp comes from an accepted playback report, never from
// a Range request, pause, idle timeout or the start of a previous play.
type lastStop struct {
	source, band string
	completed    bool
	row          int64
	key, route   string
	evidence     replayEvidence
	at           time.Time
	score        int
}

func (rt *router) rememberStop(key replayKey, stop lastStop) {
	if _, exists := rt.replays[key]; !exists && len(rt.replays) >= 256 {
		var oldest replayKey
		var first time.Time
		for k, t := range rt.replays {
			if first.IsZero() || t.at.Before(first) {
				oldest, first = k, t.at
			}
		}
		delete(rt.replays, oldest)
	}
	rt.replays[key] = stop
}

type replayEvidence struct {
	paired, bad, fixed bool
	row, day           int64
	variant, history   string
	before             *beforeFailure
	provisional        bool
	at                 time.Time
	slot, score        int
}

type viewFeedback struct {
	At    time.Time `json:"t"`
	Delta int       `json:"d"`
}

// Item is the existing keyed digest, never the original ID. Once confirmed,
// only the timestamp and score adjustment are kept.
type pendingWatch struct {
	viewFeedback
	Slot int
	Item string
}

func (a *attempt) hasDirectIssue(v summary) bool {
	if a.Route != "direct" || a.Reason == "both_failed" || a.Isolated {
		return false
	}
	if v.Status == "suspected_stall" {
		return a.Device != "" && a.id.Item != ""
	}
	if v.bad() {
		return true
	}
	if v.Status != "observe" {
		return false
	}
	return v.Ratio < .80 && a.Threshold >= initialThreshold || v.Score < a.Threshold && (v.Ratio < a.rules.minRatio || v.Startup > 10)
}

func (a *attempt) needsSettlement() bool {
	v := a.current()
	return !a.q.paused && (v.bad() || a.hasDirectIssue(v))
}

func (a *attempt) acceptedWatch(v summary) bool {
	return a.Device != "" && a.Route == "direct" && a.stopped && !a.q.hadDegradation && !v.bad() &&
		v.Confidence == "high" && v.Seconds >= 600 && v.Ratio >= .80 && v.Score >= minThreshold && v.Score < initialThreshold
}

func (a *attempt) improvedReplay(v summary) bool {
	return a.Device != "" && a.Route == "vps" && a.previous.paired &&
		!a.previous.provisional && a.previous.score >= 70 && a.previous.score < maxThreshold && v.Status == "healthy" &&
		v.Seconds >= 180 && v.Score >= a.previous.score+10
}

// A single anomalous request cannot set a preference. Decay toward the
// baseline even if no new data arrives.
func (st *policyState) threshold(slot int, now time.Time) (int, int) {
	var lower, higher int
	var sum float64
	for _, f := range st.Preferences[slot] {
		age := now.Sub(f.At)
		if age < 0 || age > 30*24*time.Hour {
			continue
		}
		if f.Delta < 0 {
			lower++
		} else {
			higher++
		}
		sum += float64(f.Delta) * math.Exp2(-age.Hours()/(7*24))
	}
	n := lower + higher
	if (sum < 0 && lower < minFeedback) || (sum >= 0 && higher < minFeedback) {
		return initialThreshold, n
	}
	delta := int(math.Round(sum / float64(n)))
	return max(minThreshold, min(maxThreshold, initialThreshold+delta)), n
}

func (st *policyState) learn(a *attempt, v summary, now time.Time, row int64) {
	st.confirmWatches(now)
	st.recordQuality(a, v, now, row)
	if a.acceptedWatch(v) {
		// Never evict confirmed observations while a quick retry is possible.
		st.Pending = append(st.Pending, pendingWatch{viewFeedback{now.UTC(), v.Score - initialThreshold}, a.Slot, a.id.Item})
		if len(st.Pending) > maxFeedback {
			st.Pending = st.Pending[1:]
		}

	}
}

func (st *policyState) addFeedback(slot int, sample viewFeedback) {
	if st.Preferences == nil {
		st.Preferences = make(map[int][]viewFeedback)
	}
	samples := append(st.Preferences[slot], sample)
	slices.SortStableFunc(samples, func(a, b viewFeedback) int { return a.At.Compare(b.At) })
	if len(samples) > maxFeedback {
		samples = samples[len(samples)-maxFeedback:]
	}
	st.Preferences[slot] = samples
}

func (st *policyState) confirmWatches(now time.Time) {
	st.Pending = slices.DeleteFunc(st.Pending, func(w pendingWatch) bool {
		if now.Sub(w.At) < learningDelay {
			return false
		}
		st.addFeedback(w.Slot, w.viewFeedback)
		return true
	})
}

func (st *policyState) withdraw(item string) bool {
	if item == "" {
		return false
	}
	before := len(st.Pending)
	st.Pending = slices.DeleteFunc(st.Pending, func(w pendingWatch) bool { return w.Item == item })
	return len(st.Pending) != before
}
