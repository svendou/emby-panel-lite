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
	if a == nil || a.Route == "" || a.planning {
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

func (rt *router) expireSessions(t time.Time) {
	rt.mu.Lock()
	var idle []*attempt
	for _, a := range rt.active {
		if t.Sub(a.last) >= a.timeout() {
			idle = append(idle, a)
		}
	}
	rt.mu.Unlock()
	for _, a := range idle {
		order := rt.order(a.Node)
		order.Lock()
		rt.mu.Lock()
		if slices.Contains(rt.active, a) && t.Sub(a.last) >= a.timeout() {
			a.observedUntil = t
			rt.finishLocked(a, a.last)
		}
		rt.mu.Unlock()
		order.Unlock()
	}
}

// Only an idle or paused session without an active relay body is eligible.
// TryLock avoids inverting the normal lock order under cross-node pressure.
func (rt *router) replaceIdle(next *attempt, now time.Time) bool {
	index := -1
	for i, a := range rt.active {
		if a.planning || a.q.failed || !a.q.paused && now.Sub(a.last) < a.timeout() {
			continue
		}
		a.meter.mu.Lock()
		busy := a.meter.tracker.active > 0
		a.meter.mu.Unlock()
		if !busy && (index < 0 || a.last.Before(rt.active[index].last)) {
			index = i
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
