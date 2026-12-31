package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	mediaPrefix  = "_media/"
	maxMediaURL  = 4096
	maxRedirects = 8
	ticketLife   = 12 * time.Hour
)

var errMedia = errors.New("unavailable media target")

// No caller-supplied URL parameter. Only links supplied by the node or a
// validated playlist get a temporary, opaque capability for this node.
type mediaRelay struct {
	once     sync.Once
	seal     cipher.AEAD
	external http.RoundTripper
}

func (m *mediaRelay) init() {
	m.once.Do(func() {
		key := make([]byte, 32)
		rand.Read(key)
		block, err := aes.NewCipher(key)
		if err != nil {
			panic(err)
		}
		m.seal, err = cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			panic(err)
		}
		if m.external == nil {
			m.external = &http.Transport{
				DialContext: dialMedia, ForceAttemptHTTP2: true,
				TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
				IdleConnTimeout: 60 * time.Second, MaxIdleConns: 32, MaxIdleConnsPerHost: 8,
				MaxResponseHeaderBytes: 128 << 10, DisableCompression: true,
			}
		}
	})
}

var specialNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func publicMediaIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && ip.As16()[0]&0xe0 != 0x20) {
		return false
	}
	for _, network := range specialNetworks {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

// Resolve once per connection and dial that exact IP. The Transport still
// checks TLS against the original hostname. Never use HTTP_PROXY here.
func dialMedia(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errMedia
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, errMedia
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return nil, errMedia
	}
	for _, ip := range ips {
		if !publicMediaIP(ip) {
			return nil, errMedia
		}
		for _, addr := range local {
			if n, ok := addr.(*net.IPNet); ok && n.IP.Equal(net.IP(ip.AsSlice())) {
				return nil, errMedia
			}
		}
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	for _, ip := range ips {
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errMedia
}

type playback struct {
	mode                  strategy
	reportNetwork         string
	epoch                 *routeEpoch
	acceptedReport        chan func()
	recordStream          func(string, bool)
	path                  string
	probeOnly             bool
	routing               *routeMedia
	relay                 *mediaRelay
	origin                *url.URL
	base, ticket          string
	binding               []byte
	target                *url.URL
	stream, info, success bool
}

// Inspect the original header before playlist normalization removes it.
// Only a known, finite total below 1 KiB is a small probe.
func tinyRange(header string) bool {
	unit, spec, ok := strings.Cut(strings.TrimSpace(header), "=")
	if !ok || !strings.EqualFold(unit, "bytes") {
		return false
	}
	var total uint64
	for part := range strings.SplitSeq(spec, ",") {
		first, last, ok := strings.Cut(strings.TrimSpace(part), "-")
		if !ok || last == "" {
			return false
		}
		end, err := strconv.ParseUint(last, 10, 63)
		if err != nil {
			return false
		}
		size := end
		if first != "" {
			start, err := strconv.ParseUint(first, 10, 63)
			if err != nil || end < start {
				return false
			}
			size = end - start + 1
		}
		if size >= 1024-total {
			return false
		}
		total += size
	}
	return total > 0
}

func newPlayback(s *Server, id int64, origin *url.URL, rest string, r *http.Request) *playback {
	p := &playback{probeOnly: r.Method == http.MethodHead || tinyRange(r.Header.Get("Range")), path: rest, relay: &s.media, origin: origin}
	name := strings.ToLower(strings.Trim(rest, "/"))
	name = strings.TrimPrefix(name, "emby/")
	parts := strings.Split(name, "/")
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	if strings.HasPrefix(rest, mediaPrefix) {
		p.ticket = strings.TrimPrefix(rest, mediaPrefix)
		if p.ticket == "" {
			p.ticket = "-"
		}
		p.stream = true
	} else if len(parts) >= 3 {
		switch parts[0] {
		case "videos", "audio":
			p.stream = get && (strings.HasPrefix(parts[2], "stream") || strings.HasPrefix(parts[2], "master") ||
				strings.HasPrefix(parts[2], "main") || strings.HasPrefix(parts[2], "hls") ||
				parts[2] == "subtitles" || (len(parts) > 3 && parts[3] == "subtitles") ||
				strings.HasSuffix(name, ".m3u8") || parts[2] == "original")
		case "items":
			p.info = (get || r.Method == http.MethodPost) && parts[2] == "playbackinfo"
			p.stream = get && (parts[2] == "download" || parts[2] == "file")
		case "livetv":
			p.stream = get && (parts[1] == "livestreamfiles" || parts[1] == "livestreams" || strings.HasSuffix(name, ".m3u8"))
		}
	}
	if p.active() {
		p.base = s.advertisedAddress(r)
		p.binding = []byte(strconv.FormatInt(id, 10) + "\x00" + origin.String())
	}
	return p
}
func (p *playback) active() bool { return p.info || p.stream }

func (p *playback) same(u *url.URL) bool {
	return u.Scheme == p.origin.Scheme && strings.EqualFold(u.Hostname(), p.origin.Hostname()) && mediaPort(u) == mediaPort(p.origin)
}

func mediaPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}
func (p *playback) validate(u *url.URL) error {
	if u == nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || len(u.String()) > maxMediaURL ||
		strings.ContainsAny(u.String(), "\\\r\n") || (u.Scheme != "https" && u.Scheme != "http") {
		return errMedia
	}
	if p.same(u) {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.Contains(host, "%") {
		return errMedia
	}
	if ip, err := netip.ParseAddr(host); err == nil && !publicMediaIP(ip) {
		return errMedia
	}
	if base, err := url.Parse(p.base); err == nil && strings.EqualFold(host, base.Hostname()) {
		return errMedia
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n > 65535 || (n < 1024 && n != 80 && n != 443) {
			return errMedia
		}
	}
	return nil
}
func (p *playback) link(source *url.URL, raw string, primary bool) (string, error) {
	if len(raw) == 0 || len(raw) > maxMediaURL || strings.Contains(raw, "{$") {
		return "", errMedia
	}
	u, err := source.Parse(raw)
	if err != nil || p.validate(u) != nil {
		return "", errMedia
	}
	u.Fragment = ""
	// Preserve the extension for players that use it to select a demuxer.
	ext := strings.ToLower(path.Ext(u.Path))
	if len(ext) > 10 || strings.Trim(ext, ".abcdefghijklmnopqrstuvwxyz0123456789") != "" {
		ext = ""
	}
	p.relay.init()
	data := binary.BigEndian.AppendUint64(nil, uint64(time.Now().Add(ticketLife).Unix()))
	// Keep context in same-origin manifests until the first external hop.
	// Once a manifest was relayed, all its descendants stay on that route.
	if primary && p.routing != nil && !p.routing.decided {
		meta, _ := json.Marshal(p.routing.mediaContext)
		data = append(data, meta...)
		data = append(data, 0)
	}
	data = append(data, u.String()...)
	token := p.relay.seal.Seal(nil, nil, data, p.linkBinding(ext))
	return p.base + "/" + mediaPrefix + base64.RawURLEncoding.EncodeToString(token) + ext, nil
}

func (p *playback) linkBinding(ext string) []byte {
	return append(append([]byte(nil), p.binding...), ext...)
}

func (p *playback) open(r *http.Request) bool {
	if r.Method != "GET" && r.Method != "HEAD" || len(p.ticket) > 6400 || strings.Contains(p.ticket, "/") {
		return false
	}
	token, ext, ok := strings.Cut(p.ticket, ".")
	if ok {
		ext = "." + ext
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return false
	}
	p.relay.init()
	raw, err := p.relay.seal.Open(nil, nil, b, p.linkBinding(ext))
	if err != nil || len(raw) <= 8 || int64(binary.BigEndian.Uint64(raw)) <= time.Now().Unix() {
		return false
	}
	link := string(raw[8:])
	if meta, tail, ok := strings.Cut(link, "\x00"); ok {
		if p.routing != nil {
			if json.Unmarshal([]byte(meta), &p.routing.mediaContext) != nil {
				return false
			}
		}
		link = tail
	} else {
		p.routing = nil
	}
	u, err := url.Parse(link)
	if err != nil || p.validate(u) != nil {
		return false
	}
	// Some Emby clients append the API key only when opening the media URL.
	// Keep it on the configured Emby origin and leave CDN signatures intact.
	if p.same(u) && !u.Query().Has("api_key") {
		if key := r.URL.Query().Get("api_key"); key != "" {
			if u.RawQuery != "" {
				u.RawQuery += "&"
			}
			u.RawQuery += "api_key=" + url.QueryEscape(key)
		}
	}
	p.target = u
	return true
}

func playlistPath(u *url.URL) bool {
	ext := strings.ToLower(path.Ext(u.Path))
	return ext == ".m3u8" || ext == ".m3u"
}
func (p *playback) prepare(req *http.Request) {
	if p.target != nil {
		req.URL = p.target
		req.Host = p.target.Host
	}
	req.Header.Set("Accept-Encoding", "identity")
	p.prepareRedirect(req)
}

func externalRequest(req *http.Request) *http.Request {
	next := req.Clone(req.Context())
	next.Header = make(http.Header)
	for _, key := range []string{"Range", "If-Range", "User-Agent", "Accept"} {
		if v := req.Header.Get(key); v != "" {
			next.Header.Set(key, v)
		}
	}
	next.Header.Set("Accept-Encoding", "identity")
	next.Trailer = nil
	next.Body = nil
	next.ContentLength = 0
	next.TransferEncoding = nil
	return next
}

// Resolve media redirects on the VPS. Never forward the Emby token, session
// cookies, X-Forwarded-* or a caller-specified Host to another origin.
func (p *playback) RoundTrip(req *http.Request) (*http.Response, error) {
	if p.info {
		return http.DefaultTransport.RoundTrip(req)
	}
	if req.Body != nil {
		req.Body.Close()
	}
	req = req.Clone(req.Context())
	req.Body = nil
	req.ContentLength = 0
	req.TransferEncoding = nil
	req.Trailer = nil
	req.Header.Del("Upgrade")
	req.Header.Del("Connection")
	seen := make(map[string]bool)
	for hop := 0; hop <= maxRedirects; hop++ {
		if seen[req.URL.String()] {
			return nil, errMedia
		}
		seen[req.URL.String()] = true
		rt := http.DefaultTransport
		if !p.same(req.URL) {
			if p.routing != nil && p.routing.redirect(req.URL, p.probeOnly) {
				h := make(http.Header)
				h.Set("Location", req.URL.String())
				h.Set("Cache-Control", "no-store, no-cache, must-revalidate")
				return &http.Response{Request: req, StatusCode: 302, Header: h, Body: http.NoBody}, nil
			}
			p.relay.init()
			rt = p.relay.external
			req = externalRequest(req)
		}
		start := time.Now()
		resp, err := rt.RoundTrip(req)
		if err == nil {
			p.routing.response(resp.StatusCode, time.Since(start))
		}
		if err != nil {
			return nil, err
		}
		resp.Request = req
		switch resp.StatusCode {
		case 301, 302, 303, 307, 308:
			resp.Body.Close()
			raw := resp.Header.Get("Location")
			u, err := req.URL.Parse(raw)
			if raw == "" || err != nil || p.validate(u) != nil {
				return nil, errMedia
			}
			u.Fragment = ""
			req = req.Clone(req.Context())
			req.URL, req.Host = u, u.Host
			p.prepareRedirect(req)
		default:
			return resp, nil
		}
	}
	return nil, errMedia
}

func (p *playback) prepareRedirect(req *http.Request) {
	if p.info || playlistPath(req.URL) {
		for _, k := range []string{"If-Modified-Since", "If-None-Match", "Range", "If-Range"} {
			req.Header.Del(k)
		}
	}
}
