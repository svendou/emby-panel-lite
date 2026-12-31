package main

import (
	"math"
	"slices"
	"time"
)

// A long watch is weaker evidence than a verified completion. Keep one
// sample per title so loops and repeated restarts cannot learn a preference.
type habit struct {
	Started                int64 `json:",omitempty"`
	Item                   string
	At                     time.Time
	Score                  int
	Complete               bool
	Startup, StallsPerHour float64
}

func (h habit) inLearningWindow(t time.Time) bool {
	age := t.Sub(h.At)
	return age >= learningDelay && age <= 30*24*time.Hour
}

func (h habit) confirmed(t time.Time) bool {
	return h.inLearningWindow(t) && h.Item != "" && h.Score >= 60 && h.Score <= 100
}

type tolerance struct {
	Inherited              bool
	Long, Finished, Floor  int
	Startup, StallsPerHour float64
}

func (st *policyState) observeHabit(a *attempt, v summary, t time.Time) {
	if v.bad() || v.Severe || v.Status == "suspected_stall" {
		return
	}
	if !a.stopped || a.id.Item == "" || v.Confidence != "high" || v.Score < 60 || v.Provisional || v.Seconds <= 0 {
		return
	}
	complete := a.completed(v)
	if !complete && (v.Seconds < 1800 || v.Ratio < .8 || a.q.hadDegradation || v.Covered < .8*a.q.expected) {
		return
	}
	// A partial rewatch must not replace a stronger confirmed completion.
	if !complete && slices.ContainsFunc(st.Habits, func(h habit) bool {
		return h.Item == a.id.Item && h.Complete && h.inLearningWindow(t)
	}) {
		return
	}
	st.Habits = slices.DeleteFunc(st.Habits, func(h habit) bool { return h.Item == a.id.Item })
	st.Habits = append(st.Habits, habit{Started: a.At, Item: a.id.Item, At: t.UTC(), Score: v.Score, Complete: complete, Startup: v.Startup, StallsPerHour: float64(v.Stalls) * 3600 / v.Seconds})
	if len(st.Habits) > maxFeedback {
		st.Habits = st.Habits[1:]
	}
}
func medianMetric(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	slices.Sort(values)
	return math.Round(10*values[len(values)/2]) / 10
}
func (st *policyState) tolerance(t time.Time) tolerance {
	var out tolerance
	var scores, finished []int
	var startups, stalls []float64
	var newest time.Time
	for _, h := range st.Habits {
		if !h.inLearningWindow(t) {
			continue
		}
		if h.Complete {
			out.Finished++
			finished = append(finished, h.Score)
			scores = append(scores, h.Score)
		} else {
			out.Long++
		}
		scores = append(scores, h.Score)
		if h.Startup > 0 {
			startups = append(startups, h.Startup)
		}
		stalls = append(stalls, h.StallsPerHour)
		if h.At.After(newest) {
			newest = h.At
		}
	}
	out.Startup = medianMetric(startups)
	out.StallsPerHour = medianMetric(stalls)
	// One evidence pool. Three different completions outrank partial watches.
	target := 0
	switch {
	case len(finished) >= 3:
		slices.Sort(finished)
		target = max(60, min(initialThreshold, finished[len(finished)/2]))
	case len(scores) >= 6 && out.Long >= 2:
		slices.Sort(scores)
		target = min(initialThreshold, max(65, scores[len(scores)/2]+2))
	}
	if target > 0 {
		out.Floor = initialThreshold - int(math.Round(float64(initialThreshold-target)*math.Exp2(-max(0, t.Sub(newest).Hours()-24)/168)))
	}
	return out
}

// Recent faults only suspend part of the learned discount. Never change
// the underlying viewing history or raise a threshold above its baseline.
func (st *policyState) personalThreshold(slot int, t time.Time) (int, int, tolerance) {
	base, count := st.threshold(slot, t)
	h := st.tolerance(t)
	if st.borrowed != nil {
		h = *st.borrowed
	}
	if h.Floor > 0 {
		base = min(base, h.Floor)
	}
	return st.protectThreshold(base, t), count, h
}
func (st *policyState) protectThreshold(base int, t time.Time) int {
	if age := t.Unix() - st.LastBad; st.Failures >= 2 && age >= 0 && age < 7200 && base < initialThreshold {
		base += min(initialThreshold-base, 5*min(5, st.Failures-1))
	}
	return base
}
