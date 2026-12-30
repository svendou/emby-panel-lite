package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type routeMedia struct {
	rt *router
	mediaContext
	policy          string
	threshold       int
	chosen          *attempt
	decided, direct bool
}

func (rt *router) identify(node int64, f map[string]string) identity {
	return identity{node, rt.hash(f["deviceid"]), rt.hash(strings.ToLower(f["itemid"])), rt.hash(f["playsessionid"]), rt.hash(f["mediasourceid"])}
}
func (rt *router) attach(node int64, mode string, threshold int, rest string, p *playback, r *http.Request) {
	route := strings.TrimPrefix(strings.ToLower(strings.Trim(rest, "/")), "emby/")
	kind := map[string]string{"sessions/playing": "start", "sessions/playing/progress": "progress", "sessions/playing/stopped": "stop"}[route]
	if !p.active() && (kind == "" || r.Method != "POST") {
		return
	}
	fields := map[string]string{}
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			reportField(fields, k, v[0])
		}
	}
	_, fields["deviceid"] = observationClient(r, fields["deviceid"])
	if kind != "" {
		finish := func(b []byte) {
			parseReport(fields, b)
			e := observation{kind: kind}
			e.readProgress(fields)
			rt.report(rt.identify(node, fields), e, time.Now())
		}
		if r.Body == nil || r.Body == http.NoBody {
			finish(nil)
		} else if r.ContentLength <= maxReportSize && r.Header.Get("Content-Encoding") == "" {
			r.Body = &reportReader{ReadCloser: r.Body, remaining: r.ContentLength, finish: finish}
		}
		return
	}
	if strings.Contains(route, "/subtitles/") {
		return
	}
	if p.ticket == "" {
		prefix, tail, _ := strings.Cut(route, "/")
		if prefix == "items" || prefix == "videos" || prefix == "audio" {
			fields["itemid"], _, _ = strings.Cut(tail, "/")
		}
	}
	p.routing = &routeMedia{rt: rt, mediaContext: mediaContext{identity: rt.identify(node, fields)}, policy: mode, threshold: threshold}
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
func bandFor(src map[string]any) string {
	number := func(k string) float64 { n, _ := src[k].(json.Number); v, _ := n.Float64(); return v }
	rate := number("Bitrate")
	if rate <= 0 && number("RunTimeTicks") > 0 {
		rate = number("Size") * 8e7 / number("RunTimeTicks")
	}
	switch {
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
	for i, v := range sources {
		if i >= 32 || len(m.rt.metadata) >= 512 {
			break
		}
		src, _ := v.(map[string]any)
		id := m.identity
		name, _ := src["Id"].(string)
		id.Variant = m.rt.hash(name)
		m.rt.metadata[id] = hint{bandFor(src), time.Now().Add(10 * time.Minute)}
	}
}
func (m *routeMedia) resolve() {
	rt := m.rt
	rt.mu.Lock()
	defer rt.mu.Unlock()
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
		if m.Band != "" && m.Band != h.band {
			m.Band = "unknown"
			return
		}
		m.Band = h.band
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
func (m *routeMedia) redirect(u *url.URL) bool {
	if m.decided {
		return m.direct
	}
	m.resolve()
	var vps bool
	m.chosen, vps = m.rt.pick(m.mediaContext, m.rt.source(u), m.policy, m.threshold, time.Now())
	m.decided = true
	m.direct = !vps
	return m.direct
}
func (m *routeMedia) response(code int, elapsed time.Duration) {
	if m == nil || m.chosen == nil || m.direct {
		return
	}
	m.rt.mu.Lock()
	defer m.rt.mu.Unlock()
	m.chosen.Upstream = code
	m.chosen.FirstByteMS = int(elapsed.Milliseconds())
	if code == 403 || code == 429 || code >= 500 {
		m.chosen.q.failed = true
	}
}
