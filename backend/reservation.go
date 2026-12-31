package main

import "time"

// pick holds router.mu. A locked session cannot extend its reservation by
// making a second Range request. The active list owns the reservation.
func (a *attempt) reserve(t time.Time) {
	if a.Route == "vps" && a.TargetMbps > 0 {
		a.reserveUntil = t.Add(10 * time.Second)
	}
}
func (rt *router) reserved(t time.Time) float64 {
	if rt.capacity <= 0 {
		return 0
	}
	var mbps float64
	for _, a := range rt.active {
		if t.Before(a.reserveUntil) && !a.q.failed && !a.q.paused {
			mbps += max(0, a.TargetMbps-a.meter.mbps(t))
		}
	}
	return mbps
}
