package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type routeMedia struct {
	rt *router
	mediaContext
	chosen          *attempt
	decided, direct bool
}

func (rt *router) identify(node int64, f map[string]string, epoch *routeEpoch) identity {
	return identity{epoch: epoch, Node: node, Device: rt.hash(f["deviceid"]), Item: rt.hash(strings.ToLower(f["itemid"])), Session: rt.hash(f["playsessionid"]), Variant: rt.hash(f["mediasourceid"])}
}
func (rt *router) attach(node int64, rest string, p *playback, r *http.Request) {
	route := mediaPath(rest)
	if !p.active() || strings.Contains(route, "/subtitles/") {
		return
	}
	_, fields := requestFields(r, p)
	p.routing = &routeMedia{rt: rt, mediaContext: mediaContext{identity: rt.identify(node, fields, p.epoch)}}
}
func parseReport(fields map[string]string, b []byte) {
	var values map[string]json.RawMessage
	if json.Unmarshal(b, &values) != nil {
		return
	}
	for k, v := range values {
		if len(v) > 512 || string(v) == "null" {
			continue
		}
		val := string(v)
		if len(v) > 0 && v[0] == '"' && json.Unmarshal(v, &val) != nil {
			continue
		}
		reportField(fields, k, val)
	}
}
func mediaStats(src map[string]any) (float64, float64) {
	number := func(k string) float64 { n, _ := src[k].(json.Number); v, _ := n.Float64(); return v }
	rate := number("Bitrate")
	if rate <= 0 && number("RunTimeTicks") > 0 {
		rate = number("Size") * 8e7 / number("RunTimeTicks")
	}
	if !(rate > 0 && rate < 1e12) {
		rate = 0
	}
	duration := number("RunTimeTicks") / 1e7
	if !(duration > 0 && duration < 1e9) {
		duration = 0
	}
	return rate, duration
}

// Frame rate is diagnostic only. Missing or ambiguous metadata must
// never split the bitrate cohort or change a routing decision.
func videoFPS(src map[string]any) float64 {
	streams, _ := src["MediaStreams"].([]any)
	for _, raw := range streams {
		stream, _ := raw.(map[string]any)
		kind, _ := stream["Type"].(string)
		if !strings.EqualFold(kind, "Video") {
			continue
		}
		for _, field := range []string{"AverageFrameRate", "RealFrameRate"} {
			n, _ := stream[field].(json.Number)
			if fps, err := n.Float64(); err == nil && fps > 0 && fps <= 1000 {
				return math.Round(fps*1000) / 1000
			}
		}
	}
	return 0
}
func bandFor(src map[string]any) string {
	rate, _ := mediaStats(src)
	switch {
	case rate > 80e6:
		return "ultra"
	case rate <= 0:
		return "unknown"
	case rate < 20e6:
		return "low"
	case rate <= 50e6:
		return "medium"
	default:
		return "high"
	}
}
func (m *routeMedia) remember(data map[string]any) {
	if sid, _ := data["PlaySessionId"].(string); sid != "" {
		m.Session = m.rt.hash(sid)
	}
	sources, _ := data["MediaSources"].([]any)
	m.rt.mu.Lock()
	defer m.rt.mu.Unlock()
	if m.stale() {
		return
	}
	for i, v := range sources {
		if i >= 32 || len(m.rt.metadata) >= 512 {
			break
		}
		src, _ := v.(map[string]any)
		id := m.identity
		name, _ := src["Id"].(string)
		id.Variant = m.rt.hash(name)
		rate, duration := mediaStats(src)
		m.rt.metadata[id] = hint{bandFor(src), time.Now().Add(10 * time.Minute), duration, rate / 1e6, videoFPS(src)}
	}
}
func (m *routeMedia) resolve() {
	rt := m.rt
	rt.mu.Lock()
	defer rt.mu.Unlock()
	resolved := false
	for id, h := range rt.metadata {
		if id.Node != m.Node || time.Now().After(h.until) {
			continue
		}
		if m.Item != "" && id.Item != m.Item || m.Device != "" && id.Device != "" && m.Device != id.Device {
			continue
		}
		if m.Session != "" && m.Session != id.Session && id.Session != "" {
			continue
		}
		if m.Session == "" || id.Session == "" {
			if m.Device == "" || m.Device != id.Device || m.Item == "" {
				continue
			}
		}
		if m.Variant != "" && m.Variant != id.Variant {
			continue
		}
		if m.Band != "" && (m.Band != h.band || resolved && (m.duration != h.duration || m.target != h.target)) {
			m.duration, m.target, m.fps = 0, 0, 0
			m.Band = "unknown"
			return
		}
		if !resolved {
			m.fps = h.fps
		} else if m.fps != h.fps {
			m.fps = 0
		}
		resolved = true
		m.Band, m.duration, m.target = h.band, h.duration, h.target
		if m.Device == "" {
			m.Device = id.Device
		}
		if m.Item == "" {
			m.Item = id.Item
		}
	}
}

// Decide only after seeing the actual upstream source, before fetching a byte
// from it. HLS children issued by a relayed manifest stay on the relay.
func (m *routeMedia) redirect(u *url.URL, probeOnly bool) bool {
	if m.decided {
		return m.direct
	}
	m.resolve()
	// HEAD and tiny Range probes only inspect the current lock. Never allocate a session,
	// consume a retry, or turn an unsupported probe into a failed playback.
	if probeOnly {
		m.rt.mu.Lock()
		defer m.rt.mu.Unlock()
		if m.stale() {
			return false
		}
		a := m.rt.find(m.identity, m.rt.source(u), time.Now())
		m.direct = a != nil && a.Route == "direct"
		m.decided = true
		return m.direct
	}
	var vps bool
	m.chosen, vps = m.rt.pick(m.mediaContext, m.rt.source(u), time.Now())
	m.decided = true
	m.direct = !vps
	if vps && m.chosen != nil {
		m.rt.mu.Lock()
		m.chosen.relayRequests++
		m.rt.mu.Unlock()
	}
	return m.direct
}
func (m *routeMedia) response(code int, elapsed time.Duration) {
	if m == nil || m.chosen == nil || m.direct {
		return
	}
	m.rt.mu.Lock()
	defer m.rt.mu.Unlock()
	if m.chosen.retired {
		return
	}
	m.chosen.Upstream = code
	m.chosen.FirstByteMS = int(elapsed.Milliseconds())
	if code == 403 || code == 429 || code >= 500 {
		m.chosen.q.failed = true
	}
}
