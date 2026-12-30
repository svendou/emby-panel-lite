package main

import (
	"math"
	"time"
)

const (
	retryWindow  = 3 * time.Minute
	minFeedback  = 5
	maxFeedback  = 12
	minThreshold = 75
	maxThreshold = 92
)

// Only the short-lived override associates a retry with an item. Persist
// anonymous per-slot observations in the existing, bounded route_state row.
type retryEvidence struct {
	until       time.Time
	slot, score int
	at          int64
}
type viewFeedback struct {
	At    int64 `json:"t"`
	Delta int   `json:"d"`
}

func (a *attempt) wantsRetry(v summary) bool {
	if a.Route != "direct" || a.Reason == "both_failed" {
		return false
	}
	if v.bad() {
		return true
	}
	if v.Status != "observe" {
		return false
	}
	// A slow seek alone is not enough. The inferred threshold only influences
	// borderline cases, never explicit failures or severe loss of progress.
	return v.Ratio < .80 || v.Score < a.Threshold && (v.Ratio < a.rules.minRatio || v.Startup > 10)
}

// A single watch or a single failed request cannot change the threshold.
// Decay toward 85 when the evidence gets old, even if no new data arrives.
func (st *policyState) threshold(slot int, now time.Time) (int, int) {
	var lower, higher int
	var sum float64
	for _, f := range st.Preferences[slot] {
		age := now.Sub(time.Unix(0, f.At))
		if age < 0 || age >= 30*24*time.Hour || f.Delta < 0 && age < retryWindow {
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

func (st *policyState) learn(a *attempt, v summary, now time.Time) {
	if a.Device == "" || a.id.Item == "" {
		return
	}
	switch a.Route {
	case "direct":
		// A long, completed direct watch is evidence of tolerance. Short views,
		// lost Stop events and low-confidence samples cannot relax the baseline.
		if !a.stopped || v.bad() || v.Confidence != "high" || v.Seconds < 600 || v.Ratio < .80 || v.Score < minThreshold || v.Score >= initialThreshold {
			return
		}
		st.addFeedback(a.Slot, viewFeedback{now.UnixNano(), v.Score - initialThreshold})
	case "vps":
		prev := a.previous
		if a.Reason != "retry" || prev.at == 0 {
			return
		}
		if prev.score < 70 || prev.score >= maxThreshold || v.Status != "healthy" || v.Seconds < 180 || v.Score < prev.score+5 {
			return
		}
		st.addFeedback(prev.slot, viewFeedback{prev.at, min(maxThreshold-initialThreshold, v.Score-prev.score)})
	}
}
func (st *policyState) addFeedback(slot int, sample viewFeedback) {
	if st.Preferences == nil {
		st.Preferences = make(map[int][]viewFeedback)
	}
	samples := append(st.Preferences[slot], sample)
	if len(samples) > maxFeedback {
		samples = samples[len(samples)-maxFeedback:]
	}
	st.Preferences[slot] = samples
}

// A quick reopen invalidates the previous completion as a tolerance signal,
// even if the player never sends a Start or Stop on the fallback.
func (st *policyState) withdraw(prev retryEvidence) bool {
	samples := st.Preferences[prev.slot]
	for i, f := range samples {
		if f.At == prev.at && f.Delta < 0 {
			st.Preferences[prev.slot] = append(samples[:i], samples[i+1:]...)
			return true
		}
	}
	return false
}
