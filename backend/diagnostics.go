package main

import (
	"encoding/json"
	"hash/maphash"
	"math"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	observationWindow    = 5 * time.Minute
	observationRetention = 30 * time.Minute
	maxSessions          = 32
)

// Playback observations are deliberately ephemeral. A generation check prevents
// late reads from an old request populating a cleared or restarted observation.
type playbackDiagnostics struct {
	mu         sync.Mutex
	active     atomic.Uint64
	generation uint64
	timer      *time.Timer
	until      time.Time
	clearAt    time.Time
	nextID     int
	rows       []*observedSession
}

type playbackStats struct {
	Speed     float64           `json:"speed,omitempty"`
	Inferred  bool              `json:"inferred,omitempty"`
	ID        int               `json:"id"`
	Node      int64             `json:"node"`
	Full      bool              `json:"fullProxy"`
	Client    string            `json:"client"`
	Source    string            `json:"source"`
	Linked    bool              `json:"linked"`
	Last      time.Time         `json:"last"`
	Starts    int               `json:"starts"`
	Stops     int               `json:"stops"`
	Paused    bool              `json:"paused"`
	Requests  int               `json:"requests"`
	Ranges    int               `json:"ranges"`
	Repeats   int               `json:"repeats"`
	Redirects int               `json:"redirects"`
	Progress  int               `json:"progress"`
	Interval  float64           `json:"interval"`
	Samples   int               `json:"samples"`
	Ratio     float64           `json:"ratio"`
	Stalls    int               `json:"stalls"`
	LastStall time.Time         `json:"lastStall,omitzero"`
	History   []float64         `json:"history"`
	Events    []diagnosticEvent `json:"events"`
}

type diagnosticEvent struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Percent *int      `json:"percent,omitempty"`
}

func (s *observedSession) addEvent(at time.Time, kind string, percent *int) {
	if len(s.Events) == 24 {
		s.Events = s.Events[1:]
	}
	s.Events = append(s.Events, diagnosticEvent{at, kind, percent})
}

type observedSession struct {
	pace playbackPace
	playbackStats
	session, device, item, source      uint64
	recent                             [12]rangeSample
	cursor                             int
	prevReport, baseline               time.Time
	position, rate, expected, advanced float64
	slow                               int
}
type rangeSample struct {
	key uint64
	at  time.Time
}

var observationSeed = maphash.MakeSeed()

func fingerprint(v string) uint64 {
	if v == "" {
		return 0
	}
	return maphash.String(observationSeed, v)
}

func (d *playbackDiagnostics) clearLocked() {
	d.active.Store(0)
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.rows = nil
	d.until = time.Time{}
	d.clearAt = time.Time{}
}
func (d *playbackDiagnostics) stopLocked() {
	d.active.Store(0)
	d.timer.Stop()
	d.until = time.Time{}
	d.clearAt = time.Now().Add(observationRetention)
	generation := d.generation
	d.timer = time.AfterFunc(observationRetention, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if generation == d.generation {
			d.clearLocked()
		}
	})
}
func (d *playbackDiagnostics) startLocked() {
	d.clearLocked()
	d.generation++
	generation := d.generation
	d.until = time.Now().Add(observationWindow)
	d.timer = time.AfterFunc(observationWindow, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.active.Load() == generation {
			d.stopLocked()
		}
	})
	d.active.Store(generation)
}

func (d *playbackDiagnostics) api(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct{ Action string }
	switch r.Method {
	case "GET":
	case "POST":
		if r.Header.Get("X-Panel-Action") != "diagnostics" {
			http.Error(w, "请从面板操作", 403)
			return
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&input) != nil || !slices.Contains([]string{"start", "stop", "clear"}, input.Action) {
			http.Error(w, "无效的诊断操作", 400)
			return
		}
	default:
		http.Error(w, "method not allowed", 405)
		return
	}
	d.mu.Lock()
	switch input.Action {
	case "start":
		if d.active.Load() == 0 {
			d.startLocked()
		}
	case "stop":
		if d.active.Load() != 0 {
			d.stopLocked()
		}
	case "clear":
		d.clearLocked()
	}
	rows := make([]playbackStats, len(d.rows))
	for i, row := range d.rows {
		rows[i] = row.playbackStats
		rows[i].History = slices.Clone(row.History)
		rows[i].Events = slices.Clone(row.Events)
	}
	data := map[string]any{"active": d.active.Load() != 0, "until": d.until, "clearAt": d.clearAt, "items": rows}
	d.mu.Unlock()
	jsonOut(w, data)
}

func (d *playbackDiagnostics) forget(id int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rows = slices.DeleteFunc(d.rows, func(s *observedSession) bool { return s.Node == id })
}

type observation struct {
	generation                        uint64
	node                              int64
	full                              bool
	kind, client                      string
	session, device, item, source     uint64
	hasRange                          bool
	span                              uint64
	failed, paused, skip, seek, valid bool
	position, rate, duration          float64
}

// Do not guess from an IP address, user agent or title. An exact play session
// wins. Join events without one only if the device and item agree uniquely.
func (d *playbackDiagnostics) find(e observation, now time.Time) *observedSession {
	linked := e.session != 0 || (e.device != 0 && e.item != 0)
	var candidate *observedSession
	matches := 0
	for _, s := range d.rows {
		if s.Node != e.node || s.Full != e.full || s.Linked != linked {
			continue
		}
		if !linked {
			return s
		}
		if s.Stops > 0 && e.kind != "stop" {
			continue
		}
		if conflicts(e.device, s.device) || conflicts(e.item, s.item) || conflicts(e.source, s.source) {
			continue
		}
		if e.session != 0 && s.session != 0 {
			if e.session == s.session {
				return s
			}
			continue
		}
		if e.device != 0 && e.device == s.device && e.item == s.item && now.Sub(s.Last) < 2*time.Minute {
			candidate = s
			matches++
		}
	}
	if matches == 1 {
		return candidate
	}
	d.nextID++
	s := &observedSession{playbackStats: playbackStats{ID: d.nextID, Node: e.node, Full: e.full, Linked: linked}}
	if len(d.rows) == maxSessions {
		oldest := 0
		for i, row := range d.rows {
			if row.Last.Before(d.rows[oldest].Last) {
				oldest = i
			}
		}
		d.rows = slices.Delete(d.rows, oldest, oldest+1)
	}
	d.rows = append([]*observedSession{s}, d.rows...)
	return s
}

func conflicts(a, b uint64) bool { return a != 0 && b != 0 && a != b }

func (d *playbackDiagnostics) record(e observation, now time.Time) *observedSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e.generation == 0 || d.active.Load() != e.generation || !now.Before(d.until) {
		return nil
	}
	s := d.find(e, now)
	if now.Before(s.Last) {
		now = s.Last
	}
	s.Last = now
	if s.Linked {
		if e.device != 0 {
			s.device = e.device
		}
		if e.item != 0 {
			s.item = e.item
		}
		if e.session != 0 {
			s.session = e.session
		}
		if e.source != 0 {
			s.source = e.source
			s.Source = strconv.FormatUint(e.source, 16)
			if len(s.Source) > 6 {
				s.Source = s.Source[:6]
			}
		}
		if e.client != "" {
			s.Client = e.client
		}
	}
	kind := e.kind
	var percent *int
	switch e.kind {
	case "stream":
		s.Requests++
		if e.hasRange {
			s.Ranges++
			kind = "range"
		}
		if s.Linked && e.span != 0 && !s.Paused {
			for _, prev := range s.recent {
				if prev.key == e.span && now.Sub(prev.at) <= 10*time.Second {
					s.Repeats++
					kind = "repeat"
					break
				}
			}
			s.recent[s.cursor%len(s.recent)] = rangeSample{e.span, now}
			s.cursor++
		}
	case "progress":
		s.Progress++
		samples := s.Samples
		if s.Linked {
			s.progress(e, now)
			s.Speed, s.Inferred = s.pace.reading(e.rate)
		}
		switch {
		case e.paused:
			kind = "pause"
		case e.seek:
			kind = "seek"
		case e.skip:
			kind = "control"
		case !e.valid:
			kind = "missing"
		case s.Samples > samples:
			value := int(math.Round(s.History[len(s.History)-1] * 100))
			percent = &value
		}
	case "start", "stop":
		if e.kind == "start" {
			s.Starts++
		} else {
			s.Stops++
		}
		if s.Linked {
			s.Paused = false
			s.pace.reset()
			if e.kind == "start" {
				s.Speed, s.Inferred = s.pace.reading(e.rate)
				s.Paused = e.paused
			}
			s.baseline = time.Time{}
			s.prevReport = time.Time{}
			s.slow = 0
		}
	}
	s.addEvent(now, kind, percent)
	return s
}

func (d *playbackDiagnostics) redirect(s *observedSession) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active.Load() != 0 && slices.Contains(d.rows, s) {
		s.Redirects++
		s.addEvent(time.Now(), "redirect", nil)
	}
}

func (s *observedSession) progress(e observation, now time.Time) {
	if !s.prevReport.IsZero() {
		s.Interval = now.Sub(s.prevReport).Seconds()
	}
	s.prevReport = now
	s.Paused = e.paused
	if e.paused || e.skip || e.seek || !e.valid {
		s.pace.reset()
		s.baseline = time.Time{}
		s.slow = 0
		s.recent = [12]rangeSample{}
		return
	}
	elapsed, advance, _, gap := e.movement(now, s.baseline, s.position, s.rate)
	if !gap && elapsed < 3 && advance >= -2 {
		return
	}
	s.position, s.rate, s.baseline = e.position, e.rate, now
	if gap || advance < 0 {
		s.pace.reset()
		s.slow = 0
		s.recent = [12]rangeSample{}
		return
	}
	steps, n := s.pace.intervals(paceInterval{elapsed, advance, e.position, e.rate, now})
	for _, step := range steps[:n] {
		expected := step.elapsed * step.rate
		if step.advance > expected+math.Max(2, expected*.2) {
			s.pace.reset()
			s.slow = 0
			s.recent = [12]rangeSample{}
			continue
		}
		s.addSample(step.advance, expected, step.at)
	}
}
func (s *observedSession) addSample(advance, expected float64, now time.Time) {
	ratio := math.Min(1, advance/expected)
	s.Samples++
	s.expected += expected
	s.advanced += ratio * expected
	s.Ratio = s.advanced / s.expected
	if len(s.History) == 12 {
		s.History = s.History[1:]
	}
	s.History = append(s.History, ratio)
	if ratio < .7 {
		s.slow++
		if s.slow == 2 {
			s.Stalls++
			s.LastStall = now
		}
	} else {
		s.slow = 0
	}
}
