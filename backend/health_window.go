package main

import (
	"slices"
	"time"
)

// A bounded, process-local window. All mutations use router.mu. The matching
// keys are already anonymized. Snapshots only expose counts, never identities.
type healthKey struct {
	node                  int64
	network, source, band string
}

func (a *attempt) scope() healthKey { return healthKey{a.Node, a.Network, a.Source, a.Band} }

type healthSample struct {
	scope               healthKey
	device, item, route string
	at                  int64
	bad                 bool
}
type lineHealth struct {
	Direct, Failed, Devices, Titles, Relay, Healthy int
	Alert, Probe                                    bool
}
type healthWindow struct {
	samples []healthSample
	probes  map[healthKey]int64
}

func (h *healthWindow) observe(a *attempt, v summary, t time.Time) {
	if a.Device == "" || a.id.Item == "" || a.Network == "" || a.Source == "" || a.Band == "" || a.Band == "unknown" || v.LogOnly || v.Provisional {
		return
	}
	k := a.scope()
	if v.Isolated {
		h.samples = slices.DeleteFunc(h.samples, func(s healthSample) bool { return s.scope == k && s.item == a.id.Item && s.device == a.Device })
		return
	}
	if v.Status != "failed" && (v.Confidence != "high" || v.Status != "healthy" && !v.bad()) {
		return
	}
	h.samples = append(h.samples, healthSample{k, a.Device, a.id.Item, a.Route, t.Unix(), v.bad()})
	if len(h.samples) > 2048 {
		h.samples = h.samples[1:]
	}
}
func (h *healthWindow) clear(node int64, device string) {
	h.samples = slices.DeleteFunc(h.samples, func(s healthSample) bool { return s.scope.node == node && (device == "" || s.device == device) })
	for k := range h.probes {
		if k.node == node {
			delete(h.probes, k)
		}
	}
}
func (h *healthWindow) reserveProbe(k healthKey, t time.Time) {
	if h.probes == nil {
		h.probes = make(map[healthKey]int64)
	}
	for key, until := range h.probes {
		if until <= t.Unix() {
			delete(h.probes, key)
		}
	}
	h.probes[k] = t.Add(2 * time.Minute).Unix()
}

// Only count the latest observation per device and route, so one client
// looping on a title cannot cause a network-wide switch.
func (h *healthWindow) read(k healthKey, t time.Time) *lineHealth {
	if k.network == "" || k.source == "" || k.band == "" || k.band == "unknown" {
		return nil
	}
	seen := map[[2]string]bool{}
	titles := map[string]bool{}
	var v lineHealth
	var weight, failed, relayWeight, healthyWeight int
	newestBad := int64(1801)
	for i := len(h.samples) - 1; i >= 0; i-- {
		s := h.samples[i]
		age := t.Unix() - s.at
		if s.scope != k || age < 0 || age >= 1800 {
			continue
		}
		id := [2]string{s.device, s.route}
		if seen[id] {
			continue
		}
		seen[id] = true
		w := 1
		if age < 300 {
			w = 2
		}
		if s.route == "vps" {
			v.Relay++
			relayWeight += w
			if !s.bad {
				v.Healthy++
				healthyWeight += w
			}
			continue
		}
		weight += w
		v.Direct++
		if s.bad {
			v.Failed++
			failed += w
			newestBad = min(newestBad, age)
			titles[s.item] = true
		}
	}
	if v.Direct+v.Relay == 0 {
		return nil
	}
	v.Devices = v.Failed
	v.Titles = len(titles)
	v.Alert = v.Failed >= 3 && v.Titles >= 2 && failed*5 >= weight*3 && v.Healthy >= 2 && healthyWeight*4 >= relayWeight*3 && newestBad < 900
	v.Probe = v.Alert && newestBad >= 300 && h.probes[k] <= t.Unix()
	return &v
}
