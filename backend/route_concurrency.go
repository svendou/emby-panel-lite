package main

import (
	"slices"
	"sync"
	"time"
)

// Stripe the ordering of starts, settlements, retries and policy changes
// by node. Lock order: stripe, then the short-lived in-memory router lock.
func (rt *router) order(node int64) *sync.Mutex {
	return &rt.stripes[uint64(node)%uint64(len(rt.stripes))]
}

// Callers retain the node stripe. Never mutate a published attempt in fn.
func (rt *router) outside(fn func()) {
	rt.mu.Unlock()
	defer rt.mu.Lock()
	fn()
}

// Regular progress on an already routed session never waits for SQLite.
// A miss or an uncommitted selection goes through normal node ordering.
func (rt *router) fastProgress(id identity, e observation, t time.Time) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closing || id.stale() {
		return true
	}
	a := rt.findReport(id, t)
	if a == nil || a.Route == "" || a.planning || a.resumed && rt.pauseMedia(id, a.id.Variant, t).conflicts(&a.summary, a.id.Variant, "") {
		return false
	}
	rt.reportTo(a, id, e, t)
	return true
}

func (rt *router) finish(a *attempt, t time.Time) {
	order := rt.order(a.Node)
	order.Lock()
	defer order.Unlock()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.finishLocked(a, t)
}

// A relay can be transferring bytes without receiving player progress.
// Use real writes or a pending request to retain the route, but allow
// abandoned streams to expire after a full inactivity window.
func (a *attempt) liveRelay(now time.Time) bool {
	if a.relayRequests > 0 && now.Sub(a.last) < a.timeout() {
		return true
	}
	return a.meter.recentWrite(now, a.timeout())
}
func (m *delivery) recentWrite(now time.Time, within time.Duration) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for flow := range m.tracker.flows {
		if now.Sub(flow.lastWrite) < within {
			return true
		}
	}
	return false
}

func (a *attempt) expired(now time.Time) bool {
	return !a.planning && now.Sub(a.last) >= a.timeout() && !a.liveRelay(now)
}
func (a *attempt) lockExpired(now time.Time) bool {
	return !a.q.paused && !now.Before(a.locked) && !a.liveRelay(now)
}
func (rt *router) expireSessions(t time.Time) {
	rt.mu.Lock()
	var idle []*attempt
	for _, a := range rt.active {
		if a.expired(t) {
			idle = append(idle, a)
		}
	}
	rt.mu.Unlock()
	for _, a := range idle {
		order := rt.order(a.Node)
		order.Lock()
		rt.mu.Lock()
		if slices.Contains(rt.active, a) && a.expired(t) {
			a.observedUntil = t
			rt.finishLocked(a, a.last)
		}
		rt.mu.Unlock()
		order.Unlock()
	}
}

// Under pressure, prefer expired sessions, then unstarted requests past
// their route lock, then paused sessions. Never evict a live transfer.
func (a *attempt) idleRank(now time.Time) int {
	if a.planning || a.q.failed || a.probe || a.relayRequests > 0 {
		return 0
	}
	switch {
	case now.Sub(a.last) >= a.timeout():
		return 1
	case a.q.started.IsZero() && !a.locked.IsZero() && !now.Before(a.locked) && !now.Before(a.reserveUntil):
		return 2
	case a.q.paused:
		return 3
	}
	return 0
}
func (rt *router) replaceIdle(next *attempt, now time.Time) bool {
	index, best := -1, 4
	for i, a := range rt.active {
		rank := a.idleRank(now)
		if rank == 0 || rank > best || rank == best && !a.last.Before(rt.active[index].last) {
			continue
		}
		a.meter.mu.Lock()
		busy := a.meter.tracker.active > 0
		a.meter.mu.Unlock()
		if !busy {
			index, best = i, rank
		}
	}
	if index < 0 {
		return false
	}
	prev := rt.active[index]
	if other := rt.order(prev.Node); other != rt.order(next.Node) {
		if !other.TryLock() {
			return false
		}
		defer other.Unlock()
	}
	prev.retired = true
	v := prev.display(now, true)
	v.LogOnly = true
	next.planning = true
	rt.active[index] = next
	rt.outside(func() { rt.writeError.Store(rt.saveObservation(v, prev.last) != nil) })
	next.planning = false
	return true
}
