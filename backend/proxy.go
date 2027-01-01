package main

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

func (s *Server) proxyForNode(w http.ResponseWriter, r *http.Request, id int64, rest string) {
	s.proxyAt(w, r, id, rest, time.Now())
}

func (s *Server) proxyAt(w http.ResponseWriter, r *http.Request, id int64, rest string, arrived time.Time) {
	var target string
	var enabled int
	var full bool
	var policy strategy
	var rawSchedule string

	epoch, err := s.smart.capturePolicy(id, func() (bool, error) {
		err := s.db.QueryRow(`SELECT target_url,enabled,coalesce(full_proxy,0),coalesce(policy,''),coalesce(schedule,'[]') FROM nodes LEFT JOIN node_entries ON node_id=id WHERE id=?`, id).Scan(&target, &enabled, &full, &policy, &rawSchedule)
		return enabled != 0, err
	})
	if err != nil {
		http.Error(w, "relay not found", 404)
		return
	}
	if enabled == 0 {
		http.Error(w, "relay disabled", 503)
		return
	}
	upstream, err := url.Parse(target)
	if err != nil {
		http.Error(w, "invalid upstream", 500)
		return
	}

	play := newPlayback(s, id, upstream, rest, r)
	play.epoch = epoch
	play.mode = forceDirect
	if policy == scheduled {
		plan, err := decodeSchedule(rawSchedule)
		if err != nil {
			http.Error(w, "invalid schedule", 500)
			return
		}
		// Honor existing signed playlist links across the end boundary. open
		// below still checks node binding and expiry.
		full = plan.relayAt(arrived) || play.ticket != ""
		play.mode = scheduled
	} else if full {
		play.mode = forceRelay
	}
	if play.ticket != "" && (!full || !play.open(r)) {
		http.Error(w, "invalid or expired media link", http.StatusForbidden)
		return
	}
	observed := s.diagnostics.observe(id, full, rest, play, r, s.smart)
	requestPath := "/"
	if rest != "" {
		requestPath += rest
	}
	originalQuery := r.URL.RawQuery
	targetPath := path.Join(upstream.Path, requestPath)
	if !strings.HasPrefix(targetPath, "/") {
		targetPath = "/" + targetPath
	}
	dest := *upstream
	dest.Path, dest.RawPath = targetPath, ""
	clientHost := r.Host
	scheme := "http"
	if s.viaHTTPS(r, false) {
		scheme = "https"
	}

	proxy := httputil.NewSingleHostReverseProxy(&dest)
	if full && play.active() {
		proxy.Transport = play
	}
	info, publicInfo := discoveryPath(rest)
	info = info && r.Method == http.MethodGet
	proxy.FlushInterval = -1
	director := proxy.Director
	proxy.Director = func(req *http.Request) {
		director(req)
		req.URL.Path = targetPath
		req.URL.RawPath = ""
		req.URL.RawQuery = originalQuery
		req.Host = upstream.Host
		if full && play.active() {
			play.prepare(req)
		}
		req.Header.Set("X-Relay-Node", strconv.FormatInt(id, 10))
		req.Header.Set("X-Forwarded-Proto", scheme)
		if info {
			req.Header.Set("Accept-Encoding", "identity")
			for _, h := range []string{"If-Modified-Since", "If-None-Match", "Range", "If-Range"} {
				req.Header.Del(h)
			}
		}
		cookies := req.Cookies()
		req.Header.Del("Cookie")
		for _, c := range cookies {
			if c.Name != "relay_session" {
				req.AddCookie(c)
			}
		}
	}
	counted := &countingResponseWriter{ResponseWriter: w}
	proxy.ModifyResponse = func(resp *http.Response) error {
		if play.acceptedReport != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			select {
			case apply := <-play.acceptedReport:
				apply()
			default: // Upstream replied before reading the full report.
			}
		}
		play.success = resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent
		direct := play.routing != nil && play.routing.direct
		if !direct && !full && play.stream && resp.StatusCode >= 300 && resp.StatusCode < 400 {
			u, err := resp.Location()
			direct = err == nil && !play.same(u) && (u.Scheme == "http" || u.Scheme == "https")
		}
		if play.recordStream != nil {
			switch {
			case direct:
				play.recordStream("direct", false)
			case resp.StatusCode >= 400:
				play.recordStream("", true)
			case play.success && !full:
				play.recordStream("vps", false)
			}
		}
		if direct {
			resp.Header.Set("Cache-Control", "no-store, no-cache, must-revalidate")
			if observed != nil {
				s.diagnostics.redirect(observed)
			}
			return nil
		}
		if full && play.active() {
			err := play.modify(resp)
			play.success = play.success && err == nil
			if play.stream && play.success && s.smart != nil && !play.probeOnly {
				counted.relay = s.smart
				s.smart.concurrent.Add(1)
				if play.routing != nil {
					counted.session = play.routing.chosen
					if counted.session != nil {
						header := ""
						if resp.StatusCode == http.StatusPartialContent {
							header = r.Header.Get("Range")
						}
						counted.flow = counted.session.meter.begin(time.Now(), header)
					}
				}
			}
			if play.success && play.recordStream != nil {
				play.recordStream("vps", false)
			}
			return err
		}
		if info {
			if publicInfo {
				s.probeOrigin(resp, r.Header.Get("Origin"))
			}
			if err := rewriteDiscovery(resp, s.advertisedAddress(r)); err != nil {
				return err
			}
		}
		if location := resp.Header.Get("Location"); location != "" {
			if play.stream {
				resp.Header.Set("Cache-Control", "no-store, no-cache, must-revalidate")
			}
			if parsed, err := url.Parse(location); err == nil && parsed.Host == upstream.Host {
				parsed.Scheme = scheme
				parsed.Host = clientHost
				parsed.Path = "/" + strings.TrimPrefix(parsed.Path, "/")
				parsed.RawPath = ""
				resp.Header.Set("Location", parsed.String())
			}
		}
		return nil
	}
	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, proxyErr error) {
		// Transport errors can contain signed URLs or API keys.
		if r.Context().Err() == nil {
			if play.recordStream != nil {
				play.recordStream("", true)
			}
			log.Printf("proxy node=%d error=%T", id, proxyErr)
		}
		http.Error(rw, "upstream unavailable", http.StatusBadGateway)
	}

	defer func() {
		if m := play.routing; m != nil && m.chosen != nil && !m.direct {
			m.rt.mu.Lock()
			m.chosen.relayRequests--
			m.rt.mu.Unlock()
		}
		if counted.relay != nil {
			if counted.session != nil {
				counted.session.meter.end(counted.flow)
			}
			counted.relay.concurrent.Add(-1)
		}
		if counted.bytes > 0 {
			s.recordTraffic(id, counted.bytes, play.stream && play.success)
		}
	}()
	proxy.ServeHTTP(counted, r)
}
