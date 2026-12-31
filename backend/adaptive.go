package main

import (
	"math"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"
)

func (rt *router) networkKey(raw string) string {
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return ""
	}
	ip = ip.Unmap()
	bits := 56
	if ip.Is4() {
		bits = 24
	}
	return rt.hash("network", netip.PrefixFrom(ip, bits).Masked().String())
}

type cadenceKey struct {
	node           int64
	device, client string
}

const maxCadences = 512

type reportCadence struct {
	recent [9]time.Duration
	n      int
}

func (c reportCadence) period(client string) time.Duration {
	if c.n < 3 {
		if client == "SenPlayer" {
			return 20 * time.Second
		}
		return 5 * time.Second
	}
	d := c.recent[:min(c.n, len(c.recent))]
	slices.Sort(d)
	return d[len(d)/2]
}
func (c reportCadence) grace(client string) time.Duration {
	return max(loadingGrace, 2*c.period(client)+5*time.Second)
}
func (rt *router) progress(a *attempt, e observation, t time.Time) {
	key := cadenceKey{a.Node, a.Device, a.Client}
	c, known := rt.cadences[key]
	q := &a.q
	dt := t.Sub(q.base)
	before := q.samples
	wasPaused := q.paused
	q.update(e, t)
	if a.Route == "vps" && (wasPaused || e.paused || e.seek || !q.seekAt.IsZero()) {
		a.meter.interrupt(t)
	}
	if q.samples > before && dt >= 3*time.Second && dt <= 60*time.Second && !e.skip && !e.seek && !q.stalled {
		c.recent[c.n%len(c.recent)] = dt
		c.n++
		if a.Device != "" && (known || len(rt.cadences) < maxCadences) {
			rt.cadences[key] = c
		}
	}
	a.cadence = c
	q.grace = c.grace(a.Client)
	a.locked = t.Add(max(18*time.Second, q.grace))
}
func (a *attempt) timeout() time.Duration {
	if a.q.paused {
		return pauseLifetime
	}
	return max(2*time.Minute, a.q.grace+30*time.Second)
}

type routeSample struct {
	Adjustment *replayAdjustment `json:",omitempty"`
	Started    int64             `json:",omitempty"`
	ID         int64
	Item       string
	Good       bool
	Route      string
	Score      int
	Bad        bool
	At         int64
}
type routeStats struct {
	Count, Bad int
	Average    float64
}

func (r routeStats) poor() bool { return r.Count >= 3 && (r.Bad*3 >= r.Count*2 || r.Average < 50) }

func (a *attempt) completed(v summary) bool {
	return a.stopped && a.id.Item != "" && v.Duration > 0 && v.Position >= .9*v.Duration && v.Position <= v.Duration*1.05 &&
		v.Covered >= .8*v.Duration && v.Confidence == "high" && !v.bad() && !v.Severe && !v.Provisional && !a.q.failed
}
func (st *policyState) revokeReplay(item string, t time.Time) bool {
	before := len(st.Habits)
	// A verified completion is not a failed attempt, even if the in-memory
	// replay marker has expired, been evicted, or vanished on restart.
	st.Habits = slices.DeleteFunc(st.Habits, func(h habit) bool {
		return !h.Complete && h.Item == item && !t.Before(h.At) && t.Sub(h.At) < learningDelay
	})
	return len(st.Habits) != before
}
func (st *policyState) recordQuality(a *attempt, v summary, t time.Time, row int64) {
	if a.Route == "direct" {
		st.observeHabit(a, v, t)
	}
	if v.Provisional || v.Score < 0 || v.LogOnly {
		return
	}
	st.Recent = append(st.Recent, routeSample{Started: a.At, ID: row, Item: a.id.Item, Good: v.Status == "healthy", Route: a.Route, Score: v.Score, Bad: v.bad(), At: t.Unix()})
	if len(st.Recent) > 40 {
		st.Recent = st.Recent[1:]
	}
}
func (st *policyState) stats(route string, t time.Time) routeStats {
	var r routeStats
	for i := len(st.Recent) - 1; i >= 0 && r.Count < 10; i-- {
		v := st.Recent[i].effectiveAt(t)
		if v.Route != route || v.At > t.Unix() || t.Unix()-v.At > 86400 {
			continue
		}
		r.Count++
		r.Average += float64(v.Score)
		if v.Bad {
			r.Bad++
		}
	}
	if r.Count > 0 {
		r.Average = math.Round(r.Average*10/float64(r.Count)) / 10
	}
	return r
}

// A rolling ten-second window counts only successful media body writes.
type delivery struct {
	tracker relayTracker
	total   int64
	mu      sync.Mutex
	buckets [10]struct{ at, bytes int64 }
}

func (d *delivery) add(t time.Time, n int) { d.writeFlow(nil, t, n) }
func (d *delivery) writeFlow(flow *relayFlow, t time.Time, n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if flow != nil && n > 0 && t.After(flow.lastWrite) {
		flow.lastWrite = t
	}
	sec := t.Unix()
	b := &d.buckets[sec%10]
	if b.at != sec {
		b.at, b.bytes = sec, 0
	}
	b.bytes += int64(n)
	d.total += int64(n)
}
func (d *delivery) written() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.total
}
func (d *delivery) mbps(t time.Time) float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	var bytes int64
	for _, b := range d.buckets {
		if age := t.Unix() - b.at; age >= 0 && age < 10 {
			bytes += b.bytes
		}
	}
	return math.Round(float64(bytes)*8/1e5) / 100
}
func uplinkCapacity() float64 {
	n, err := strconv.ParseFloat(os.Getenv("VPS_UPLINK_MBPS"), 64)
	if err != nil || !(n > 0 && n <= 1e7) {
		return 0
	}
	return n
}
