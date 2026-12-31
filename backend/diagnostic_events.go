package main

import (
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxReportSize = 32 << 10

// Copy only a bounded prefix as the reverse proxy reads the report. Never
// pre-read a client body or modify its bytes, length, headers or close path.
type reportReader struct {
	io.ReadCloser
	remaining int64
	body      []byte
	finish    func([]byte)
}

func (r *reportReader) Read(b []byte) (int, error) {
	n, err := r.ReadCloser.Read(b)
	if r.finish != nil {
		r.remaining -= int64(n)
		if len(r.body)+n > maxReportSize || err != nil && err != io.EOF {
			r.finish(nil)
			r.finish = nil
		} else {
			r.body = append(r.body, b[:n]...)
			if err == io.EOF || r.remaining == 0 {
				r.finish(r.body)
				r.finish = nil
			}
		}
		if r.finish == nil {
			r.body = nil
		}
	}
	return n, err
}

var clientAttr = regexp.MustCompile(`(?i)(?:^|[ ,])(?:client|deviceid)\s*=\s*(?:"([^"]*)"|([^, ]+))`)

func observationClient(r *http.Request, device, queryClient string) (string, string) {
	name := r.Header.Get("X-Emby-Client")
	if device == "" {
		device = r.Header.Get("X-Emby-Device-Id")
	}
	for _, key := range []string{"X-Emby-Authorization", "X-MediaBrowser-Authorization", "Authorization"} {
		for _, match := range clientAttr.FindAllStringSubmatch(r.Header.Get(key), 4) {
			field, _, _ := strings.Cut(match[0], "=")
			value := match[1] + match[2]
			if strings.EqualFold(strings.Trim(field, ", "), "deviceid") {
				if device == "" {
					device = value
				}
			} else if name == "" {
				name = value
			}
		}
	}
	if name == "" {
		name = queryClient
	}
	// Never persist or return arbitrary header text.
	lower := strings.ToLower(name + " " + r.UserAgent())
	for _, pair := range [][2]string{{"filmly", "网易爆米花"}, {"爆米花", "网易爆米花"}, {"senplayer", "SenPlayer"}, {"infuse", "Infuse"}, {"emby", "Emby"}, {"jellyfin", "Jellyfin"}, {"vidhub", "VidHub"}, {"vlc", "VLC"}, {"kodi", "Kodi"}} {
		if strings.Contains(lower, pair[0]) {
			return pair[1], device
		}
	}
	return "", device
}

func byteSpan(raw, resource string) (bool, uint64) {
	unit, span, ok := strings.Cut(strings.TrimSpace(raw), "=")
	if !ok || !strings.EqualFold(unit, "bytes") {
		return false, 0
	}
	a, b, ok := strings.Cut(span, "-")
	start, err := strconv.ParseUint(a, 10, 63)
	if !ok || err != nil {
		return true, 0
	}
	if b != "" {
		end, err := strconv.ParseUint(b, 10, 63)
		if err != nil || end < start || end-start < 1023 {
			return true, 0
		}
	}
	return true, fingerprint(resource + "\x00" + span)
}

func mediaPath(rest string) string {
	return strings.TrimPrefix(strings.ToLower(strings.Trim(rest, "/")), "emby/")
}
func requestFields(r *http.Request, p *playback) (string, map[string]string) {
	// Copy only recognized fields. Credentials and source URLs are never keys.
	fields := map[string]string{}
	var queryClient string
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			if strings.EqualFold(k, "X-Emby-Device-Id") && fields["deviceid"] == "" {
				fields["deviceid"] = v[0]
			}
			if strings.EqualFold(k, "X-Emby-Client") {
				queryClient = v[0]
			}
			reportField(fields, k, v[0])
		}
	}
	if p.target != nil {
		for k, v := range p.target.Query() {
			if len(v) > 0 {
				reportField(fields, k, v[0])
			}
		}
	}

	client, device := observationClient(r, fields["deviceid"], queryClient)
	fields["deviceid"] = device
	prefix, tail, _ := strings.Cut(mediaPath(p.path), "/")
	if prefix == "videos" || prefix == "items" || prefix == "audio" {
		fields["itemid"], _, _ = strings.Cut(tail, "/")
	}
	return client, fields
}
func (d *playbackDiagnostics) observe(node int64, full bool, rest string, p *playback, r *http.Request, rt *router) *observedSession {
	generation := d.active.Load()
	if generation == 0 && rt == nil {
		return nil
	}
	route := mediaPath(rest)
	kind := ""
	switch route {
	case "sessions/playing":
		kind = "start"
	case "sessions/playing/progress":
		kind = "progress"
	case "sessions/playing/stopped":
		kind = "stop"
	default:
		if !p.stream || r.Method != "GET" || strings.Contains(route, "/subtitles/") {
			return nil
		}
		kind = "stream"
	}
	if kind != "stream" && r.Method != "POST" {
		return nil
	}
	e := observation{generation: generation, node: node, full: full, kind: kind}
	client, fields := requestFields(r, p)
	e.client = client
	if kind == "stream" {
		if rt != nil && !p.probeOnly {
			id := rt.identify(node, fields, p.epoch)
			p.recordStream = func(route string, failed bool) {
				event := e
				event.failed = failed
				now := time.Now()
				if p.mode == smart && p.routing != nil {
					// A resolved redirect may supply identity fields absent from the initial URL.
					id = p.routing.identity
					if p.routing.chosen != nil || !playlistPath(r.URL) {
						rt.report(id, event, now)
					}

				}
				rt.recordUsage(id, p.mode, event, route, now)
			}
		}
		if generation == 0 {
			return nil
		}
		resource := rest
		if p.target != nil {
			resource = p.target.Host + p.target.EscapedPath()
		}
		e.hasRange, e.span = byteSpan(r.Header.Get("Range"), resource)
		e.identify(fields)
		return d.record(e, time.Now())
	}
	if rt != nil {
		p.acceptedReport = make(chan func(), 1)
	}
	finish := func(raw []byte) {
		parseReport(fields, raw)
		e.identify(fields)
		e.readProgress(fields)
		now := time.Now()
		if rt != nil {
			// Do not teach the router from a report rejected by the upstream.
			id := rt.identify(node, fields, p.epoch)
			id.network = p.reportNetwork
			p.acceptedReport <- func() {
				if p.mode == smart {
					rt.report(id, e, now)
				}
				rt.recordUsage(id, p.mode, e, "", now)
			}
		}
		d.record(e, now)
	}
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength > maxReportSize || r.Header.Get("Content-Encoding") != "" && r.Header.Get("Content-Encoding") != "identity" {
		finish(nil)
	} else {
		r.Body = &reportReader{ReadCloser: r.Body, remaining: r.ContentLength, finish: finish}
	}
	return nil
}

func reportField(fields map[string]string, key, value string) {
	key = strings.ToLower(key)
	switch key {
	case "playsessionid", "deviceid", "itemid", "mediasourceid", "positionticks", "runtimeticks", "ispaused", "playbackrate", "eventname", "failed", "errorcode":
		if len(value) <= 512 {
			fields[key] = value
		}
	}
}
func (e *observation) identify(fields map[string]string) {
	e.session = fingerprint(fields["playsessionid"])
	e.device = fingerprint(fields["deviceid"])
	e.item = fingerprint(strings.ToLower(fields["itemid"]))
	e.source = fingerprint(fields["mediasourceid"])
}
func (e *observation) readProgress(fields map[string]string) {
	event := strings.ToLower(fields["eventname"])
	e.failed = strings.EqualFold(fields["failed"], "true") || event == "playbackerror" || (fields["errorcode"] != "" && fields["errorcode"] != "0")
	e.paused = strings.EqualFold(fields["ispaused"], "true") || fields["ispaused"] == "1" || event == "pause"
	e.skip = event != "" && event != "timeupdate"
	e.seek = strings.Contains(event, "seek")
	if runtime, err := strconv.ParseInt(fields["runtimeticks"], 10, 64); err == nil && runtime > 0 {
		e.duration = float64(runtime) / 1e7
	}
	ticks, err := strconv.ParseInt(fields["positionticks"], 10, 64)
	if err != nil || ticks < 0 {
		return
	}
	e.position = float64(ticks) / 1e7
	e.rate = 1
	if rate := fields["playbackrate"]; rate != "" {
		parsed, err := strconv.ParseFloat(rate, 64)
		if err != nil || math.IsNaN(parsed) || parsed < .1 || parsed > 8 {
			e.rate = 0
			return
		}
		e.rate = parsed
	}
	e.valid = true
}
