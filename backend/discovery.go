package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func discoveryPath(rest string) (bool, bool) {
	p := strings.ToLower(strings.Trim(rest, "/"))
	p = strings.TrimPrefix(p, "emby/")
	return p == "system/info/public" || p == "system/info", p == "system/info/public"
}

// Always advertise the configured endpoint. An arbitrary incoming Host must
// never determine where an Emby client will subsequently send credentials.
func (s *Server) advertisedAddress(r *http.Request, entry string) string {
	base := s.publicBase()
	if host := verifiedNodeHost(r); host != "" {
		return "https://" + host
	}
	if entry == "" && !s.domain() {
		addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		u, err := url.Parse(base)
		if ok && err == nil {
			if _, port, e := net.SplitHostPort(addr.String()); e == nil {
				u.Host = net.JoinHostPort(u.Hostname(), port)
				base = u.String()
			}
		}
	}
	return strings.TrimRight(base, "/") + entry
}

func rewriteDiscovery(resp *http.Response, base string) error {
	if resp.StatusCode != 200 || resp.Body == nil {
		return nil
	}
	if enc := resp.Header.Get("Content-Encoding"); enc != "" && enc != "identity" {
		return errors.New("unexpected discovery encoding")
	}
	const max = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	resp.Body.Close()
	if err != nil {
		return err
	}
	if len(raw) > max {
		return errors.New("oversized discovery response")
	}
	var data map[string]json.RawMessage
	if json.Unmarshal(raw, &data) == nil && data != nil {
		single, _ := json.Marshal(base)
		multiple, _ := json.Marshal([]string{base})
		for k := range data {
			switch strings.ToLower(k) {
			case "localaddress", "wanaddress", "remoteaddress":
				data[k] = single
			case "localaddresses", "remoteaddresses", "wanaddresses":
				data[k] = multiple
			}
		}
		raw, err = json.Marshal(data)
		if err != nil {
			return err
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	resp.ContentLength = int64(len(raw))
	resp.Header.Set("Content-Length", strconv.Itoa(len(raw)))
	for _, h := range []string{"ETag", "Last-Modified", "Content-MD5", "Content-Encoding", "Digest"} {
		resp.Header.Del(h)
	}
	resp.Header.Set("Cache-Control", "no-store")
	return nil
}
func (s *Server) probeOrigin(resp *http.Response, origin string) {
	if origin == "" {
		return
	}
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return
	}
	if origin == s.displayPanel() || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()) {
		resp.Header.Set("Access-Control-Allow-Origin", origin)
		resp.Header.Del("Access-Control-Allow-Credentials")
		resp.Header.Add("Vary", "Origin")
	}
}
