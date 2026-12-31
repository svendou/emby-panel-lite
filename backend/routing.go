package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Session locks and overrides are process-local. Never retain client headers,
// signed media URLs or individual progress reports after parsing.
type strategy string

const (
	forceRelay  strategy = "vps"
	forceDirect strategy = "direct"
	smart       strategy = "smart"
	maxActive            = 128
)

func (s strategy) valid() bool {
	return s == forceRelay || s == forceDirect || s == smart
}
func (s strategy) learningMode() strategy {
	if s == smart {
		return s
	}
	return ""
}

// A request keeps its node's epoch until its final upstream callback.
// retired is accessed under router.mu, alongside the learning state.
type routeEpoch struct{ retired bool }

type identity struct {
	network                        string
	duration, target, fps          float64
	epoch                          *routeEpoch
	Node                           int64
	Device, Item, Session, Variant string
}

func (id identity) stale() bool { return id.epoch != nil && id.epoch.retired }

type mediaContext struct {
	identity
	Band string
}
type summary struct {
	PlaybackRate                                    float64           `json:",omitempty"`
	RateInferred                                    bool              `json:",omitempty"`
	Adjustment                                      *replayAdjustment `json:",omitempty"`
	FrameRate                                       float64           `json:",omitempty"`
	RangeRestarts                                   int               `json:",omitempty"`
	SlowRelay                                       bool              `json:",omitempty"`
	RelaySignal                                     string            `json:",omitempty"`
	SeekSamples                                     int               `json:",omitempty"`
	Decision                                        *routeDecision    `json:",omitempty"`
	Effect                                          *switchResult     `json:",omitempty"`
	Cold                                            *coldHint         `json:",omitempty"`
	Isolated                                        bool              `json:",omitempty"`
	Verified, Helped                                int
	Tolerance                                       tolerance
	Phase                                           string
	ReportEvery, Silence, TargetMbps, DeliveredMbps float64
	Completed                                       bool
	CompletedCount, ReplaySeconds                   int
	PreviousScore                                   *int
	DirectStats, RelayStats                         routeStats
	Network                                         string
	RecordedAt                                      int64  `json:",omitempty"`
	Client                                          string `json:",omitempty"`
	LogOnly                                         bool   `json:",omitempty"`
	QuickReplay                                     bool   `json:",omitempty"`
	estimate
	Node                                                int64
	Device, Source, Band, Route, Reason, Recommendation string
	Slot, Threshold, FeedbackCount                      int
	AutomaticThreshold, ThresholdAdjusted               bool
	At, ProbeAfter                                      int64
	Risk                                                bool
	Total, Days                                         int
	Upstream, FirstByteMS                               int
}
type attempt struct {
	shared                      *sourceFacts
	relayRequests               int
	planning, retired           bool
	reserveUntil, observedUntil time.Time
	variantConflict             bool
	summary
	id  identity
	key string

	meter                      delivery
	cadence                    reportCadence
	rules                      bandRules
	q                          quality
	last, locked               time.Time
	probe, stopped, superseded bool
	previous                   retryEvidence
	evidence                   retryEvidence
	row                        int64
}

// Find the prior stop first, then distinguish a new source or bitrate.
type replayKey struct {
	node         int64
	device, item string
}

func (a *attempt) replayKey() replayKey { return replayKey{a.Node, a.Device, a.id.Item} }

type overrideKey struct {
	node                                int64
	device, item, source, band, network string
}
type router struct {
	cancellations sync.Map // replayUndo -> lastStop
	closing       bool
	stripes       [32]sync.Mutex
	lines         healthWindow
	// Protect the policy lookup and epoch capture against a concurrent drop.
	policyMu sync.RWMutex
	epochs   sync.Map // node ID -> *routeEpoch, removed on reconfiguration

	db         *sql.DB
	secret     string
	mu         sync.Mutex
	active     []*attempt
	retry      map[overrideKey]retryEvidence
	replays    map[replayKey]lastStop
	cadences   map[cadenceKey]reportCadence
	upload     delivery
	concurrent atomic.Int64
	capacity   float64
	metadata   map[identity]hint
	usage      usageTracker
	trends     trendCache
	health     storageHealth
	writeError atomic.Bool
}
type hint struct {
	band                  string
	until                 time.Time
	duration, target, fps float64
}

func newRouter(db *sql.DB) (*router, error) {
	rt := &router{db: db, retry: make(map[overrideKey]retryEvidence), replays: make(map[replayKey]lastStop), cadences: make(map[cadenceKey]reportCadence), capacity: uplinkCapacity(), metadata: make(map[identity]hint)}
	_, err := db.Exec("INSERT OR IGNORE INTO settings VALUES('panel_route_key',?)", rand.Text())
	if err == nil {
		err = db.QueryRow("SELECT value FROM settings WHERE key='panel_route_key'").Scan(&rt.secret)
	}
	return rt, err
}
func (rt *router) hash(parts ...string) string {
	if len(parts) == 1 && parts[0] == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(rt.secret))
	for _, p := range parts {
		fmt.Fprintf(mac, "%d:", len(p))
		mac.Write([]byte(p))
	}
	return hex.EncodeToString(mac.Sum(nil)[:12])
}
func (rt *router) source(u *url.URL) string {
	host := sourceHost(u.Hostname())
	return rt.hash(host, mediaPort(u))
}
func slot(t time.Time) int { return t.In(viewZone).Hour() / 2 * 2 }

func (a *attempt) override() overrideKey {
	return overrideKey{a.Node, a.Device, a.id.Item, a.Source, a.Band, a.Network}
}
func (a *attempt) current() summary {
	v := a.summary
	if a.Route == "" {
		v.estimate = a.q.assess(rulesFor("unknown"))
		if v.Score < 0 {
			v.Status = "pending"
		} else if !a.q.failed {
			v.Confidence = "low"
			v.Provisional = true
			if v.Status != "suspected_stall" {
				v.Status = "unrouted"
			}
		}
		return v
	}
	v.estimate = a.q.assess(a.rules)
	if a.Route == "vps" && v.bad() {
		v.Recommendation = "both_failed"
	}
	if a.wantsRetry(v) {
		v.Recommendation = "vps"
	}
	return v
}
func (v summary) silent() bool { return v.Silence > max(15, 2*v.ReportEvery+5) }
func (a *attempt) display(now time.Time, finished bool) summary {
	v := a.current()
	if v.Score < 0 && v.Samples == 0 {
		if !a.q.started.IsZero() && !a.q.interrupted && now.Sub(a.q.started) >= max(loadingGrace, a.q.grace) {
			v.loadingStall()
		} else if finished {
			v.Status = "insufficient"
		}
	}
	v.PlaybackRate, v.RateInferred = a.q.pace.reading(a.q.rate)
	v.ReportEvery = a.cadence.period(a.Client).Seconds()
	if !a.q.reported.IsZero() {
		v.Silence = max(0, now.Sub(a.q.reported).Seconds())
	}
	v.DeliveredMbps = a.meter.mbps(now)
	v.Completed = a.completed(v)
	v.SeekSamples = min(a.q.seekCount, len(a.q.seeks))
	a.relayEvidence(&v, now)
	if v.Adjustment != nil && (!a.previous.paired || a.q.failed || a.q.hadDegradation || v.Stalls > 0 || v.Severe || v.SlowRelay || a.meter.hadReconnects() || v.RelaySignal != "") {
		v.Adjustment = nil
	}
	switch {
	case a.q.failed:
		v.Phase = "failed"
	case a.stopped:
		v.Phase = "stopped"
	case a.requestOnly() && v.RelaySignal == "" && v.Samples == 0 && !a.q.stalled && !a.q.earlyStall:
		v.Phase = "request"
	case finished && a.superseded:
		v.Phase = "replaced"
	case finished && a.q.paused:
		v.Phase = "paused"
	case finished && !a.q.positive && v.Status == "insufficient":
		v.Phase = "incomplete"
	case finished:
		v.Phase = "silent"
	case a.q.paused:
		v.Phase = "paused"
	case v.RelaySignal != "" || v.Status == loadingStatus || a.q.stalled || a.q.earlyStall:
		v.Phase = "stall"
	case v.silent():
		v.Phase = "silent"
	case !a.q.positive && a.q.pace.pending.rate > 0:
		v.Phase = "sampling"
	case !a.q.positive:
		v.Phase = "loading"
	default:
		v.Phase = "playing"
	}
	return v
}
func (rt *router) find(id identity, source string, now time.Time) *attempt {
	var match *attempt
	for _, a := range rt.active {
		if a.Node != id.Node || id.Device != "" && a.Device != "" && id.Device != a.Device || id.Item != "" && a.id.Item != "" && id.Item != a.id.Item {
			continue
		}
		if id.Session != "" && a.id.Session != "" {
			if id.Session == a.id.Session {
				return a
			}
			continue
		}
		if a.lockExpired(now) || source != "" && a.Source != "" && source != a.Source {
			continue
		}
		if id.Device != "" && id.Item != "" && a.Device == id.Device && a.id.Item == id.Item {
			if match != nil {
				return nil
			}
			match = a
		}
	}
	return match
}
func (rt *router) open(m mediaContext, now time.Time) *attempt {
	a := &attempt{id: m.identity, last: now, summary: summary{Node: m.Node, Device: m.Device, Band: m.Band, Threshold: initialThreshold, AutomaticThreshold: true, Slot: slot(now), At: now.Unix()}}
	if len(rt.active) >= maxActive {
		if !rt.replaceIdle(a, now) {
			return nil
		}
		return a
	}
	rt.active = append(rt.active, a)
	return a
}

// Release idle locks before matching a new playback. Measure the retry
// window from the previous report, even if the player exited silently.
func (rt *router) closeIdle(id identity, now time.Time) {
	if id.Device == "" || id.Item == "" {
		return
	}
	var idle []*attempt
	for _, a := range rt.active {
		if a.Route != "" && a.Node == id.Node && a.Device == id.Device && a.id.Item == id.Item && (a.id.Session == "" || id.Session == "") && a.lockExpired(now) {
			idle = append(idle, a)
		}
	}
	for _, a := range idle {
		if a.lockExpired(now) {
			a.observedUntil = now
			rt.finishLocked(a, a.last)
		}
	}
}
func (rt *router) touch(a *attempt, id identity, t time.Time) {
	if id.Variant != "" && !a.variantConflict {
		if a.id.Variant != "" && a.id.Variant != id.Variant {
			a.variantConflict = true
			a.id.Variant = ""
			a.previous.paired = false
		} else {
			a.id.Variant = id.Variant
		}
	}
	if a.id.Session == "" {
		a.id.Session = id.Session
	}
	if a.id.Item == "" {
		a.id.Item = id.Item
	}
	if a.Device == "" && id.Device != "" {
		a.Device = id.Device
		a.id.Device = id.Device
		if a.Source != "" {
			a.key = rt.stateKey(a)
		}
	}
	a.last = t
	a.locked = t.Add(max(18*time.Second, a.q.grace))
}

// The route lock can expire between sparse progress reports. A report
// without a session may still belong to one unambiguous, non-idle play.
func (rt *router) findReport(id identity, t time.Time) *attempt {
	if id.Device == "" || id.Item == "" {
		return rt.find(id, "", t)
	}
	var candidate *attempt
	ambiguous := false
	for _, a := range rt.active {
		if a.Node != id.Node || a.Device != "" && a.Device != id.Device || a.id.Item != "" && a.id.Item != id.Item {
			continue
		}
		if id.Session != "" && a.id.Session != "" {
			if a.id.Session == id.Session {
				return a
			}
			continue
		}
		if a.Device == id.Device && a.id.Item == id.Item && !a.expired(t) {
			if candidate != nil {
				ambiguous = true
			}
			candidate = a
		}
	}
	if ambiguous {
		return nil
	}
	return candidate
}

func (rt *router) report(id identity, e observation, t time.Time) {
	if e.kind == "progress" && rt.fastProgress(id, e, t) {
		return
	}
	order := rt.order(id.Node)
	order.Lock()
	defer order.Unlock()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closing || id.stale() {
		return
	}
	if e.kind == "start" {
		rt.closeIdle(id, t)
	}
	var a *attempt
	if e.kind == "stop" || e.kind == "progress" {
		a = rt.findReport(id, t)
	} else {
		a = rt.find(id, "", t)
	}
	if a == nil {
		if e.kind == "stop" || id.Session == "" && (id.Device == "" || id.Item == "") {
			return
		}
		a = rt.open(mediaContext{identity: id}, t)
		if a == nil {
			return
		}
	}
	rt.reportTo(a, id, e, t)
}
func (rt *router) reportTo(a *attempt, id identity, e observation, t time.Time) {
	// Media may identify the app even when its player reports do not.
	if e.client != "" && a.Client == "" {
		a.Client = e.client
	}
	if e.duration > 0 && a.q.duration == 0 {
		a.q.duration = e.duration
	}
	if e.kind == "stream" {
		if e.failed && a.Route != "" {
			a.q.failed = true
		}
		// Receiving bytes is not a playback report or a routing decision.
		if a.Route == "" && a.q.started.IsZero() {
			a.last = t
			a.locked = t.Add(max(18*time.Second, a.q.grace))
		}
		return
	}
	rt.touch(a, id, t)
	if e.failed {
		a.q.failed = true
	}
	if e.kind == "stop" {
		a.stopped = true
		if e.valid && !e.seek && e.position >= a.q.position && e.position-a.q.position <= max(3, t.Sub(a.q.base).Seconds()*a.q.pace.speed(a.q.rate)+3) {
			a.q.position = e.position
		}
		if e.paused || e.seek {
			a.q.interrupted = true
		}
		rt.finishLocked(a, t)
		if a.Device != "" && a.id.Item != "" && (a.Route != "vps" || !a.q.failed && !a.q.started.IsZero()) {
			final := a.display(t, true)
			rt.rememberStop(a.replayKey(), lastStop{source: a.Source, band: a.Band, completed: final.Completed, at: t, score: final.Score, route: a.Route, key: a.key, row: a.row, evidence: a.evidence})
		}
		return
	}
	if e.kind == "start" && a.q.started.IsZero() && t.Sub(a.q.first) > 30*time.Second {
		a.q.first = t
	}
	rt.progress(a, e, t)
	if (a.Route == "direct" || a.Adjustment != nil) && !a.q.hadDegradation && a.q.assess(a.rules).bad() {
		a.q.hadDegradation = true
	}
}

type policyState struct {
	Zone                                     string `json:",omitempty"`
	borrowed                                 *tolerance
	period                                   *periodStats
	Group                                    playbackGroup
	Effects                                  []verifiedSwitch
	Flags                                    []flaggedTitle
	LastDirect                               int64
	Habits                                   []habit
	Recent                                   []routeSample
	Pending                                  []pendingWatch         `json:",omitempty"`
	Preferences                              map[int][]viewFeedback `json:",omitempty"`
	ProbeAfter, LastBad, LastGood, BothUntil int64
	Recovered                                [12]bool
	Failures, Backoff, Total, Days           int
	Risk                                     bool
	Decayed, Weight                          float64
}

func (rt *router) load(k string) policyState {
	var st policyState
	var data string
	if rt.db.QueryRow("SELECT state FROM route_state WHERE k=?", k).Scan(&data) == nil {
		json.Unmarshal([]byte(data), &st)
	}
	st.useZone()
	rt.applyCancellations(k, &st)
	return st
}
func (rt *router) stateKey(a *attempt) string {
	return rt.hash(fmt.Sprint(a.Node), a.Source, a.Device, a.Band, a.Network)
}

// Transient outages cross clock boundaries. Long-term risk stays per slot.
func (a *attempt) historyKey() string {
	return fmt.Sprintf("%s/%d", periodKey(a.key), a.Slot)
}
func (rt *router) pick(m mediaContext, source string, t time.Time) (*attempt, bool) {
	order := rt.order(m.Node)
	order.Lock()
	defer order.Unlock()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closing || m.stale() {
		return nil, false
	}
	if m.Session == "" && (m.Device == "" || m.Item == "") {
		return nil, false
	}
	if m.Band == "" {
		m.Band = "unknown"
	}
	rt.closeIdle(m.identity, t)
	a := rt.find(m.identity, source, t)
	// A new play session supersedes the old attempt even when Stop was lost.
	if (a == nil || a.Route == "") && m.Device != "" && m.Item != "" && m.Session != "" {
		var previous []*attempt
		group := overrideKey{m.Node, m.Device, m.Item, source, m.Band, m.network}
		for _, prev := range rt.active {
			if prev != a && prev.override() == group && prev.id.Session != "" && prev.id.Session != m.Session && (prev.needsSettlement() || !prev.q.paused && !prev.q.started.IsZero() && t.Sub(prev.q.started) >= max(loadingGrace, prev.q.grace) && prev.display(t, false).Status == loadingStatus) {
				previous = append(previous, prev)
			}
		}
		slices.SortStableFunc(previous, func(x, y *attempt) int { return x.last.Compare(y.last) })
		for _, prev := range previous {
			if prev.q.paused {
				continue
			}
			prev.superseded = true
			prev.observedUntil = t
			rt.finishLocked(prev, prev.last)
		}
	}
	if a != nil && a.Route != "" {
		rt.touch(a, m.identity, t)
		return a, a.Route == "vps"
	}
	if a == nil {
		a = rt.open(m, t)
		if a == nil {
			return nil, false
		}
	}
	rt.touch(a, m.identity, t)
	a.planning = true
	defer func() { a.planning = false }()

	a.Band = m.Band

	a.Source = source
	a.Network = m.network
	a.TargetMbps = m.target
	a.FrameRate = m.fps
	if m.duration > 0 {
		a.q.duration = m.duration
	}

	a.rules = rulesFor(a.Band)
	if a.q.first.IsZero() && a.q.started.IsZero() {
		a.q.first = t
	}
	a.key = rt.stateKey(a)
	var policy decisionFacts
	var study *sourceStudy
	rt.outside(func() {
		rt.networkPolicy(&policy, a.Node, a.Network)
		var err error
		study, err = rt.loadStudy(a, t, nil)
		if err != nil {
			rt.writeError.Store(true)
		}
		if a.Device != "" {
			policy.Override = rt.deviceMode(a.Node, a.Device)
		}
	})
	if a.Device == "" {
		// Anonymous sessions obey the network policy but never train a personal profile.
		var anon policyState
		a.describe(&anon, t)
		study.apply(a, &anon, t)
		f := rt.facts(a, &anon, t, false)
		f.NetworkMode = policy.NetworkMode
		d := chooseRoute(f)
		a.Decision = &d
		a.Reason, a.Route, a.Recommendation = d.Reason, d.Route, d.Route
		a.reserve(t)
		return a, a.Route == "vps"
	}
	var st policyState
	rt.outside(func() {
		st = rt.load(a.key)
		if err := st.learnPeriod(rt.db, a, localDay(t)); err != nil {
			rt.writeError.Store(true)
			st = policyState{}
		}
		st.prepare(a.Slot, t)
		if err := rt.inheritHabits(a, &st, t); err != nil {
			rt.writeError.Store(true)
		}
	})
	stopped, ok := rt.replays[a.replayKey()]
	recent := ok && !t.Before(stopped.at) && t.Sub(stopped.at) <= replayWindow
	changed := stopped.source != "" && stopped.source != a.Source || stopped.band != "" && stopped.band != "unknown" && a.Band != "unknown" && stopped.band != a.Band
	a.QuickReplay = recent && !changed && !stopped.completed
	if a.QuickReplay && stopped.route == "vps" {
		rt.outside(func() {
			k := a.replayKey()
			if err := rt.reopenRelay(stopped, k); err != nil {
				rt.cancellations.Store(replayUndo{k, stopped.row}, stopped)
				rt.writeError.Store(true)
			}
			if stopped.key == a.key {
				st.cancelReplay(k, stopped)
			}
		})
	}
	a.describe(&st, t)
	study.apply(a, &st, t)
	a.Recommendation, a.Reason = "direct", "default"
	if a.Device != "" {
		key := a.override()
		replay := a.replayKey()
		if a.QuickReplay {
			if stopped.route == "direct" && stopped.key == a.key {
				a.previous = stopped.evidence
			}
			a.PreviousScore = &stopped.score
			a.ReplaySeconds = int(t.Sub(stopped.at).Seconds())
		}
		delete(rt.replays, replay)
		retry := rt.retry[key]
		f := rt.facts(a, &st, t, rt.probing(a.key))
		f.NetworkMode, f.Override = policy.NetworkMode, policy.Override
		f.Retry = !(recent && (changed || stopped.completed)) && t.Before(retry.until) && (!a.QuickReplay || stopped.route == "direct" && stopped.key == a.key && retry.row == stopped.row)
		decision := rt.chooseForGroup(a, &st, f, t)
		a.Cold = decision.Reference
		if decision.Reason == "retry" {
			a.previous = retry
			a.PreviousScore = &a.previous.score
			a.ReplaySeconds = int(t.Sub(a.previous.until.Add(-retryWindow)).Seconds())
		}
		if a.id.Variant == "" || a.previous.variant != a.id.Variant || decision.Reason == "manual" || decision.Reason == "network" {
			a.previous.paired = false
		}
		if decision.Route == "vps" && stopped.route == "direct" && stopped.row == a.previous.row {
			a.Adjustment = a.replayCandidate(t.Sub(stopped.at))
			if a.Adjustment != nil {
				a.ReplaySeconds = a.Adjustment.Seconds
			}
		}
		delete(rt.retry, key)
		a.probe = decision.Reason == "probe" || decision.Reason == "health_probe"
		if decision.Reason == "health_probe" {
			rt.lines.reserveProbe(a.scope(), t)
		}
		a.Decision = &decision
		a.Recommendation, a.Reason = decision.Route, decision.Reason
	}
	a.Route = a.Recommendation
	a.reserve(t)
	keepCompletion := slices.ContainsFunc(st.Habits, func(h habit) bool {
		return h.Complete && h.Item == a.id.Item && !t.Before(h.At) && t.Sub(h.At) < retryWindow
	})
	revoked := !keepCompletion && st.revokeReplay(a.id.Item, t)
	if !keepCompletion && (st.withdraw(a.id.Item) || revoked) {
		rt.outside(func() {
			if err := rt.updateRouteState(a.key, st); err != nil {
				rt.writeError.Store(true)
			}
		})
	}
	if a.Isolated {
		a.Recommendation = "source_issue"
	}
	if a.Reason == "both_failed" {
		a.Recommendation = "both_failed"
	}
	return a, a.Route == "vps"
}
func (rt *router) updateRouteState(key string, st policyState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = rt.db.Exec("UPDATE route_state SET state=? WHERE k=?", string(data), key)
	return err
}
func (rt *router) probing(k string) bool {
	for _, a := range rt.active {
		if a.key == k && a.probe {
			return true
		}
	}
	return false
}
func (rt *router) finishLocked(a *attempt, t time.Time) {
	if a.retired || a.id.stale() {
		return
	}
	a.retired = true
	for i, v := range rt.active {
		if v == a {
			rt.active[i] = rt.active[len(rt.active)-1]
			rt.active[len(rt.active)-1] = nil
			rt.active = rt.active[:len(rt.active)-1]
			break
		}
	}
	// A timeout or replacement proves silence until observation, while the
	// retry window must still be anchored at the last actual player report.
	observed := t
	if a.observedUntil.After(t) {
		observed = a.observedUntil
	}
	elapsed := observed.Sub(a.q.started)
	brief := !a.q.failed && !a.q.started.IsZero() && (elapsed < 3*time.Second && a.q.seconds < 3 || a.q.samples == 0 && elapsed < max(loadingGrace, a.q.grace))
	if brief || a.Route == "" || a.Device == "" || a.q.paused && !a.stopped && !a.q.failed || a.q.started.IsZero() && !a.q.failed && !a.probe {
		// Keep incomplete observations visible without training or arming a retry.
		v := a.display(observed, true)
		if brief {
			v.Status = "insufficient"
			v.Score = -1
		}
		v.LogOnly = true
		rt.outside(func() { rt.writeError.Store(rt.saveObservation(v, t) != nil) })
		return
	}
	v := a.display(observed, true)
	bad := v.bad()
	// Do not arm a provisional retry on a timer or an idle Range rollover.
	// A stop or a distinct replacement session confirms the replay boundary.
	canRetry := !v.Provisional || a.stopped || a.superseded
	if !canRetry {
		v.Recommendation = a.Route
	}
	rt.outside(func() { rt.writeError.Store(rt.save(a, v, t, bad) != nil) })
	// Quick replay is independent. Only committed direct observations may arm retries.
	if !a.evidence.paired {
		return
	}
	if canRetry && !v.Isolated && (a.wantsRetry(v) || a.superseded && a.Route == "direct" && v.Status == loadingStatus) && a.id.Item != "" {
		k := a.override()
		if _, exists := rt.retry[k]; exists || len(rt.retry) < 256 {
			rt.retry[k] = a.evidence
		}
	}
}
func (rt *router) expire(t time.Time) {
	rt.retryCancellations(0)
	rt.expireSessions(t)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for k, stopped := range rt.replays {
		if t.Sub(stopped.at) > replayWindow {
			delete(rt.replays, k)
		}
	}
	for k, v := range rt.retry {
		if !t.Before(v.until) {
			delete(rt.retry, k)
		}
	}
	for k, v := range rt.metadata {
		if !t.Before(v.until) {
			delete(rt.metadata, k)
		}
	}
}

// Capture a token under the same lock as the configuration lookup. Never hold
// this lock while waiting for the upstream to send headers or a media body.
func (rt *router) capturePolicy(node int64, read func() (bool, error)) (*routeEpoch, error) {
	if rt != nil {
		rt.policyMu.RLock()
		defer rt.policyMu.RUnlock()
	}
	enabled, err := read()
	if err != nil || !enabled || rt == nil {
		return nil, err
	}
	current, _ := rt.epochs.LoadOrStore(node, &routeEpoch{})
	return current.(*routeEpoch), nil
}

// Hold the policy token and node stripe BEFORE opening the write transaction.
// Commit, retire the old token and invalidate memory before new captures resume.
func (rt *router) guardChange(node int64) func(bool) {
	if rt == nil || node == 0 {
		return func(bool) {}
	}
	rt.policyMu.Lock()
	order := rt.order(node)
	order.Lock()
	return func(committed bool) {
		if order == nil {
			return
		}
		if committed {
			rt.dropLocked(node)
		}
		order.Unlock()
		rt.policyMu.Unlock()
		order = nil
	}
}
func (rt *router) dropLocked(node int64) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if epoch, ok := rt.epochs.LoadAndDelete(node); ok {
		epoch.(*routeEpoch).retired = true
	}
	rt.clearMemory(node, "")
}
func (rt *router) clearMemory(node int64, d string) {
	for i := len(rt.active) - 1; i >= 0; i-- {
		a := rt.active[i]
		if a.Node == node && (d == "" || a.Device == d) {
			rt.active = append(rt.active[:i], rt.active[i+1:]...)
		}
	}
	rt.lines.clear(node, d)
	rt.trends.invalidate()
	for k := range rt.cadences {
		if k.node == node && (d == "" || k.device == d) {
			delete(rt.cadences, k)
		}
	}
	for k := range rt.metadata {
		if k.Node == node && (d == "" || k.Device == d) {
			delete(rt.metadata, k)
		}
	}
	for k := range rt.replays {
		if k.node == node && (d == "" || k.device == d) {
			delete(rt.replays, k)
		}
	}
	for k := range rt.retry {
		if k.node == node && (d == "" || k.device == d) {
			delete(rt.retry, k)
		}
	}
}
