package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxPlaylist  = 2 << 20
	maxRewritten = 12 << 20
	maxEntries   = 20000
)

type peekBody struct {
	io.Reader
	io.Closer
}

func (p *playback) modify(resp *http.Response) error {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.StatusCode != 304 {
		return errMedia
	}
	if resp.StatusCode == 101 {
		return errMedia
	}
	for _, h := range []string{"Location", "Content-Location", "Link", "Refresh", "Alt-Svc", "X-Accel-Redirect"} {
		resp.Header.Del(h)
	}
	if !p.same(resp.Request.URL) {
		for _, k := range []string{"Set-Cookie", "Set-Cookie2", "WWW-Authenticate", "Clear-Site-Data", "Service-Worker-Allowed", "Access-Control-Allow-Credentials", "Access-Control-Allow-Origin"} {
			resp.Header.Del(k)
		}
		resp.Header.Set("X-Content-Type-Options", "nosniff")
		resp.Header.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	}
	if !p.success || resp.Request.Method == "HEAD" {
		return nil
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	manifest := playlistPath(resp.Request.URL) || strings.Contains(ct, "mpegurl")
	if !p.info && !manifest {
		// Some signed endpoints use generic content types and no file extension.
		if resp.StatusCode == 206 || strings.HasPrefix(ct, "video/") || strings.HasPrefix(ct, "audio/") {
			return nil
		}
		if resp.Header.Get("Content-Encoding") != "" && resp.Header.Get("Content-Encoding") != "identity" {
			return errMedia
		}
		br := bufio.NewReaderSize(resp.Body, 512)
		prefix, _ := br.Peek(7)
		resp.Body = peekBody{br, resp.Body}
		if !bytes.HasPrefix(prefix, []byte("#EXTM3U")) && !bytes.HasPrefix(prefix, []byte("\xef\xbb\xbf#EXT")) {
			return nil
		}
	}
	if resp.StatusCode != 200 {
		return errMedia
	}
	var reader io.Reader = resp.Body
	switch strings.ToLower(resp.Header.Get("Content-Encoding")) {
	case "", "identity":
	case "gzip":
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return errMedia
		}
		defer gz.Close()
		reader = gz
	default:
		return errMedia
	}
	body, err := io.ReadAll(io.LimitReader(reader, maxPlaylist+1))
	if err != nil || len(body) > maxPlaylist {
		return errMedia
	}
	if p.info {
		body, err = p.playbackInfo(resp.Request.URL, body)
		resp.Header.Set("Content-Type", "application/json")
	} else {
		body, err = p.playlist(resp.Request.URL, body)
		resp.Header.Set("Content-Type", "application/vnd.apple.mpegurl")
	}
	if err != nil {
		return err
	}
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	for _, h := range []string{"ETag", "Content-Encoding", "Last-Modified", "Content-MD5", "Digest", "Content-Range", "Accept-Ranges"} {
		resp.Header.Del(h)
	}
	resp.Header.Set("Cache-Control", "private, no-store")
	return nil
}

// Rewrite only playback fields. Do not alter identifiers, file-system paths,
// unrelated metadata or large integer tick counts.
func (p *playback) playbackInfo(source *url.URL, body []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var data map[string]any
	if dec.Decode(&data) != nil || data == nil || dec.Decode(new(any)) != io.EOF {
		return nil, errMedia
	}
	if p.routing != nil {
		p.routing.remember(data)
	}
	budget := maxRewritten - len(body)
	var visit func(any, int) error
	visit = func(item any, depth int) error {
		if depth > 64 {
			return errMedia
		}
		switch x := item.(type) {
		case []any:
			for _, v := range x {
				if err := visit(v, depth+1); err != nil {
					return err
				}
			}
		case map[string]any:
			if p.routing != nil {
				if id, ok := x["Id"].(string); ok && depth == 2 {
					original := p.routing.mediaContext
					defer func() { p.routing.mediaContext = original }()
					p.routing.Variant = p.routing.rt.hash(id)
					p.routing.Band = bandFor(x)
				}
			}
			for k, v := range x {
				raw, ok := v.(string)
				if !ok {
					if err := visit(v, depth+1); err != nil {
						return err
					}
					continue
				}
				if raw == "" {
					continue
				}
				switch strings.ToLower(k) {
				case "path":
					lower := strings.ToLower(raw)
					if !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(raw, "//") {
						continue
					}
				case "directstreamurl", "transcodingurl", "deliveryurl", "directplayurl", "streamurl", "subtitleurl", "mediaurl", "playbackurl":
				default:
					continue
				}
				// Emby constructs relative stream routes from the server base.
				base := source
				route := strings.ToLower(raw)
				if strings.HasPrefix(route, "videos/") || strings.HasPrefix(route, "audio/") || strings.HasPrefix(route, "emby/") {
					root := *p.origin
					root.Path = strings.TrimRight(root.Path, "/") + "/"
					root.RawPath = ""
					base = &root
				}
				primary := !strings.EqualFold(k, "subtitleurl") && !strings.EqualFold(k, "deliveryurl") && !strings.Contains(route, "/subtitles/")
				link, err := p.link(base, raw, primary)
				if err != nil {
					return err
				}
				budget -= len(link)
				if budget < 0 {
					return errMedia
				}
				x[k] = link
			}
		}
		return nil
	}
	if err := visit(data, 0); err != nil {
		return nil, err
	}
	return json.Marshal(data)
}

// Covers URI on MEDIA, KEY, MAP, PART, PRELOAD-HINT, I-FRAME-STREAM-INF,
// RENDITION-REPORT and SERVER-URI on CONTENT-STEERING.
var hlsURI = regexp.MustCompile(`(?i)([:,][ \t]*(?:SERVER-)?URI[ \t]*=[ \t]*)("[^"]*"|[^,\r\n]*)`)

func (p *playback) playlist(source *url.URL, body []byte) ([]byte, error) {
	text := strings.TrimPrefix(string(body), "\ufeff")
	if !strings.HasPrefix(text, "#EXTM3U") {
		return nil, errMedia
	}
	var out strings.Builder
	var rewriteErr error
	count := 0
	rewrite := func(raw string, primary bool) string {
		count++
		if count > maxEntries || rewriteErr != nil {
			rewriteErr = errMedia
			return ""
		}
		if strings.HasPrefix(raw, "data:") {
			return raw
		}
		var link string
		link, rewriteErr = p.link(source, raw, primary)
		return link
	}
	for len(text) > 0 {
		line, tail, more := strings.Cut(text, "\n")
		text = tail
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "#EXT"):
			if len(line) > 65536 {
				return nil, errMedia
			}
			line = hlsURI.ReplaceAllStringFunc(line, func(attr string) string {
				key, raw, _ := strings.Cut(attr, "=")
				raw = strings.TrimSpace(raw)
				if strings.HasPrefix(raw, "\"") {
					if len(raw) < 2 || !strings.HasSuffix(raw, "\"") {
						rewriteErr = errMedia
						return ""
					}
					raw = raw[1 : len(raw)-1]
				}
				return key + "=\"" + rewrite(raw, strings.HasPrefix(trimmed, "#EXT-X-PART:")) + "\""
			})
		case trimmed != "" && !strings.HasPrefix(trimmed, "#"):
			line = rewrite(trimmed, true)
		}
		if rewriteErr != nil || out.Len()+len(line) > maxRewritten {
			return nil, errMedia
		}
		out.WriteString(line)
		if more {
			out.WriteByte('\n')
		}
	}
	return []byte(out.String()), nil
}
