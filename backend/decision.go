package main

import (
	"math"
	"time"
)

// Capture facts at selection time. Playback summaries may later contain
// updated risk and cooldown values, so keep this snapshot immutable.
type decisionFacts struct {
	Basis                                                     string       `json:",omitempty"`
	Feedback                                                  int          `json:",omitempty"`
	Shared                                                    *sourceFacts `json:",omitempty"`
	Health                                                    *lineHealth
	Reserved                                                  float64
	NetworkMode                                               string
	Period                                                    *periodStats
	Retry, Replay, Isolated, Both, Probe, Blocked, Risk, Cold bool
	Completed, Threshold, Verified, Helped                    int
	Direct, Relay                                             routeStats
	Upload, Capacity, Target                                  float64
	Override                                                  string
}
type routeDecision struct {
	Reference     *coldHint `json:",omitempty"`
	Facts         decisionFacts
	Route, Reason string
	Steps         []string
}

// Shared plays have integer scores. Recover their sums before comparing
// the two rational means. Manual simulations may use arbitrary averages.
func (f decisionFacts) leadsBy(points int) bool {
	if f.Shared == nil || f.Shared.RouteScope == "" {
		return f.Relay.Average >= f.Direct.Average+float64(points)
	}
	d, r := f.Direct.Count, f.Relay.Count
	return int(math.Round(f.Relay.Average*float64(r)))*d-int(math.Round(f.Direct.Average*float64(d)))*r >= points*d*r
}

// Both live streams and the sandbox pass through this side-effect-free policy.
func chooseRoute(f decisionFacts) routeDecision {
	d := routeDecision{Facts: f, Route: "direct"}
	sparse := f.Shared != nil && f.Shared.RouteScope != "" && !comparableRoutes(f.Direct, f.Relay, f.Shared.DirectDevices, f.Shared.RelayDevices)
	poorRelay := !sparse && f.Relay.poor()
	switch {
	case f.Override == "direct" || f.Override == "vps":
		d.Route, d.Reason = f.Override, "manual"
	case f.NetworkMode == "direct" || f.NetworkMode == "vps":
		d.Route, d.Reason = f.NetworkMode, "network"
	case f.Isolated:
		d.Reason = "source_issue"
	case f.Both:
		d.Reason = "both_failed"
	case f.Retry:
		d.Route, d.Reason = "vps", "retry"
	case f.Replay:
		d.Route, d.Reason = "vps", "replay"
	case f.Health != nil && f.Health.Alert && !poorRelay:
		if f.Health.Probe && (!f.Blocked || f.Probe) {
			d.Reason = "health_probe"
		} else {
			d.Route, d.Reason = "vps", "regional"
		}
	case f.Probe:
		d.Reason = "probe"
	case poorRelay:
		d.Reason = "relay_poor"
	case f.Blocked || f.Risk:
		d.Route, d.Reason = "vps", "blocked"
		if f.Risk {
			d.Reason = "peak"
		}
	case f.Shared != nil && f.Shared.SourceIssue:
		d.Reason = "source_issue"
	case f.Completed >= 3 && f.Threshold != initialThreshold && f.Direct.Average >= float64(f.Threshold):
		d.Reason = "completed"
	case sparse:
		d.Steps = append(d.Steps, "few")
		d.Reason = "default"
	case f.Direct.Count >= 3 && f.Relay.Count >= 3 && f.Direct.Average < float64(f.Threshold) && f.leadsBy(10) && f.Relay.Average >= float64(f.Threshold):
		d.Route, d.Reason = "vps", "better"
	case f.Verified >= 6 && f.Helped*4 >= f.Verified*3 && f.Direct.Count >= 3 && f.Relay.Count >= 3 && f.Direct.Average < float64(f.Threshold) && f.Relay.Average >= float64(f.Threshold) && f.leadsBy(5):
		d.Route, d.Reason = "vps", "proven"
	case f.Cold:
		d.Route, d.Reason = "vps", "cold"
	default:
		switch {
		case f.Direct.Count < 3 || f.Relay.Count < 3:
			d.Steps = append(d.Steps, "few")
		case f.Direct.Average >= float64(f.Threshold):
			d.Steps = append(d.Steps, "qualified")
		case f.Relay.Average < float64(f.Threshold):
			d.Steps = append(d.Steps, "below")
		default:
			d.Steps = append(d.Steps, "close")
		}
		d.Reason = "default"
	}
	d.Steps = append(d.Steps, d.Reason)
	lowBenefit := f.Verified >= 3 && f.Helped == 0 || f.Verified >= 6 && f.Helped*4 <= f.Verified
	if lowBenefit && (d.Reason == "better" || d.Reason == "cold") {
		d.Route, d.Reason = "direct", "no_gain"
		d.Steps = append(d.Steps, d.Reason)
	}
	automatic := d.Route == "vps" && d.Reason != "manual" && d.Reason != "network" && !f.Replay && !f.Retry
	if automatic && uplinkBusy(f.Upload+f.Reserved, f.Target, f.Capacity) {
		d.Route, d.Reason = "direct", "busy"
		d.Steps = append(d.Steps, d.Reason)
	}
	return d
}

func uplinkBusy(upload, target, capacity float64) bool {
	return capacity > 0 && upload+target >= capacity*.85
}

func (a *attempt) describe(st *policyState, t time.Time) {
	st.confirmEffects(t)
	a.Verified, a.Helped = st.switchHistory(t)
	a.Isolated = st.flagged(a.id.Item, a.id.Variant, t)
	a.Threshold, a.FeedbackCount, a.Tolerance = st.personalThreshold(a.Slot, t)
	a.CompletedCount = a.Tolerance.Finished
	a.DirectStats = st.stats("direct", t)
	a.RelayStats = st.stats("vps", t)
	a.ThresholdAdjusted = a.Threshold != initialThreshold
	a.rules.threshold = a.Threshold
	a.Total, a.Days, a.ProbeAfter, a.Risk = st.Total, st.Days, st.ProbeAfter, st.Risk
}
func (rt *router) facts(a *attempt, st *policyState, t time.Time, probing bool) decisionFacts {
	// Expire old timers only after both local and shared risk are known.
	if !a.Risk && a.ProbeAfter > 0 && t.Unix()-a.ProbeAfter > 7200 {
		a.ProbeAfter = 0
	}
	basis := "default"
	if a.ThresholdAdjusted || a.Tolerance.Floor > 0 {
		basis = "local"
	}
	if a.shared != nil && a.shared.ThresholdScope != "" {
		basis = "shared"
	}
	f := decisionFacts{
		Basis: basis, Feedback: a.FeedbackCount, Shared: a.shared, Health: rt.lines.read(a.scope(), t), Period: st.period, Reserved: rt.reserved(t),
		Replay: a.QuickReplay, Isolated: a.Isolated, Both: st.BothUntil > t.Unix(),
		Probe:   a.ProbeAfter > 0 && t.Unix() >= a.ProbeAfter && t.Unix()-st.LastGood > 120 && !probing,
		Blocked: a.ProbeAfter > 0, Risk: a.Risk, Completed: a.CompletedCount, Threshold: a.Threshold,
		Verified: a.Verified, Helped: a.Helped, Direct: a.DirectStats, Relay: a.RelayStats,
		Upload: rt.upload.mbps(t), Target: a.TargetMbps, Capacity: rt.capacity,
	}
	return f
}

func (st *policyState) prepare(slot int, t time.Time) {
	if st.Recovered[slot/2] {
		st.Risk = false
	}
	if st.Risk && st.ProbeAfter == 0 {
		st.ProbeAfter = t.Unix()
		if st.period != nil && st.period.Span > 2 {
			st.ProbeAfter += 900
		}
	}
	st.confirmWatches(t)
}

// Called under rt.mu. Both device simulations and live selection use the
// same cold-start eligibility and refresh the load after reading SQLite.
func (rt *router) chooseForGroup(a *attempt, st *policyState, f decisionFacts, t time.Time) routeDecision {
	decision := chooseRoute(f)
	if decision.Reason != "default" || st.LastDirect != 0 || a.Verified != 0 {
		return decision
	}
	var hint *coldHint
	rt.outside(func() { hint, f.Cold = rt.coldStart(a, t) })
	f.Upload, f.Reserved = rt.upload.mbps(t), rt.reserved(t)
	decision = chooseRoute(f)
	decision.Reference = hint
	return decision
}
