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

// Recheck the verified host or bound listener against the same snapshot
// as the target. Never let an untrusted Host header select the relay.
func (s *Server) proxyEntry(w http.ResponseWriter, r *http.Request, id int64, rest string, port int) {
	host := verifiedNodeHost(r)
	if (host == "") == (port == 0) {
		http.NotFound(w, r)
		return
	}
	var target string
	var enabled int
	var full, cloudflare bool
	epoch, err := s.smart.capturePolicy(id, func() (bool, error) {
		err := s.db.QueryRow(`SELECT target_url,enabled,full_proxy OR (?2<>'' AND cf_domain=?2) OR (policy='dual' AND
		((?2<>'' AND relay_domain=?2) OR (?3>0 AND relay_port=?3))), (?2<>'' AND cf_domain=?2)
		FROM nodes JOIN node_entries ON node_id=id WHERE id=?1 AND
		((?2<>'' AND ?2 IN (node_domain,relay_domain,cf_domain)) OR
		 (?3>0 AND ingress='port' AND ?3 IN (public_port,relay_port)))`, id, host, port).Scan(&target, &enabled, &full, &cloudflare)
		return enabled != 0, err
	})
	if err != nil {
		http.Error(w, "relay not found", 404)
		return
	}
	mode := forceDirect
	if full {
		mode = forceRelay
	}
	if cloudflare {
		mode = cloudflareEntry
	}
	counted := &countingResponseWriter{ResponseWriter: w, head: r.Method == http.MethodHead, meter: responseTraffic{server: s, node: id, mode: mode}}
	defer counted.meter.finish()
	if enabled == 0 {
		http.Error(counted, "relay disabled", 503)
		return
	}
	if r.URL.Path == cfProbePath || r.URL.Path == cfPublicProbePath {
		if !cloudflare || r.Method != http.MethodGet {
			http.NotFound(counted, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store, no-transform")
		w.Header().Set("Content-Type", "application/json")
		_, _ = counted.Write(cfProbeBody(host))
		return
	}
	upstream, err := url.Parse(target)
	if err != nil {
		http.Error(counted, "invalid upstream", 500)
		return
	}

	play := newPlayback(s, id, upstream, rest, r)
	play.epoch = epoch
	play.mode = mode
	if play.ticket != "" && (!full || !play.open(r)) {
		http.Error(counted, "invalid or expired media link", http.StatusForbidden)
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
	proxy.ModifyResponse = func(resp *http.Response) error {
		if play.acceptedReport != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			select {
			case apply := <-play.acceptedReport:
				apply()
			default: // Upstream replied before reading the full report.
			}
		}
		play.success = resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent
		defer func() { counted.meter.media = play.stream && play.success }()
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
	}()
	proxy.ServeHTTP(counted, r)
}
