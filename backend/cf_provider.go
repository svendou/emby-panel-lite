package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

type ceProbe struct {
	NodeID      int
	HttpCode    int
	HttpHead    string
	HttpBodyMd5 string
	SrcIP       string
	ConnectTime float64
	TTFBTime    float64
	TotalTime   float64
}

type ceEvent struct {
	RT   int
	Type string
	Data json.RawMessage
}

type ceAccepted struct {
	Nodes map[string]struct {
		Info struct{ ISP json.RawMessage } `json:"nodeinfo"`
	}
}

const cfProbePath = "/__emby_panel_cf_probe"

func cfProbeBody(host string) []byte {
	body, _ := json.Marshal(map[string]string{"cfProbe": "emby-panel-lite", "host": host})
	return body
}

func cfProbeDigest(host string) string {
	return fmt.Sprintf("%x", md5.Sum(cfProbeBody(host)))
}

// Cloudflare publishes these edge IPv4 networks at https://www.cloudflare.com/ips-v4.
var cloudflarePrefixes = []netip.Prefix{
	netip.MustParsePrefix("173.245.48.0/20"),
	netip.MustParsePrefix("103.21.244.0/22"),
	netip.MustParsePrefix("103.22.200.0/22"),
	netip.MustParsePrefix("103.31.4.0/22"),
	netip.MustParsePrefix("141.101.64.0/18"),
	netip.MustParsePrefix("108.162.192.0/18"),
	netip.MustParsePrefix("190.93.240.0/20"),
	netip.MustParsePrefix("188.114.96.0/20"),
	netip.MustParsePrefix("197.234.240.0/22"),
	netip.MustParsePrefix("198.41.128.0/17"),
	netip.MustParsePrefix("162.158.0.0/15"),
	netip.MustParsePrefix("104.16.0.0/13"),
	netip.MustParsePrefix("104.24.0.0/14"),
	netip.MustParsePrefix("172.64.0.0/13"),
	netip.MustParsePrefix("131.0.72.0/22"),
}

func cloudflareIPv4(address netip.Addr) bool {
	for _, prefix := range cloudflarePrefixes {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

func resolveCFProbeIP(ctx context.Context, preferred string) (string, error) {
	resolveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupNetIP(resolveCtx, "ip4", preferred+".")
	if err != nil {
		return "", errors.New("优选域名未解析到可用 IPv4")
	}
	var ip string
	for _, address := range addresses {
		if cloudflareIPv4(address) {
			ip = address.String()
			break
		}
	}
	if ip == "" {
		return "", errors.New("优选域名未解析到 Cloudflare IPv4")
	}

	return ip, nil
}

func probe17CE(ctx context.Context, host, preferred string) (string, map[string]cfISPResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 34*time.Second)
	defer cancel()
	ip, err := resolveCFProbeIP(ctx, preferred)
	if err != nil {
		return "", nil, err
	}
	account := strings.TrimSpace(os.Getenv("CF_17CE_USERNAME"))
	token := os.Getenv("CF_17CE_TOKEN")
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	// The 17CE API requires its documented legacy signature over a TLS connection.
	digest := fmt.Sprintf("%x", md5.Sum([]byte(token)))
	signed := base64.StdEncoding.EncodeToString([]byte(digest[4:23] + account + stamp))
	auth := url.Values{"user": {account}, "ut": {stamp}, "code": {fmt.Sprintf("%x", md5.Sum([]byte(signed)))}}
	conf, err := websocket.NewConfig("wss://wsapi.17ce.com:8001/socket", "https://wsapi.17ce.com:8001/socket/?"+auth.Encode())
	if err != nil {
		return ip, nil, errors.New("无法初始化 17CE 连接")
	}
	conf.Dialer = &net.Dialer{Timeout: 5 * time.Second}
	conn, err := conf.DialContext(ctx)
	if err != nil {
		return ip, nil, errors.New("无法连接 17CE")
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	conn.MaxPayloadBytes = 512 << 10
	var login ceEvent
	if websocket.JSON.Receive(conn, &login) != nil || login.RT != 1 {
		return ip, nil, errors.New("17CE 鉴权失败，请检查账号和额度")
	}
	request := ceTestRequest(host, ip)
	if websocket.JSON.Send(conn, request) != nil {
		return ip, nil, errors.New("17CE 未接受检测请求")
	}
	stats, err := readCEReport(func(event *ceEvent) error { return websocket.JSON.Receive(conn, event) }, ip, cfProbeDigest(host))
	return ip, stats, err
}

func ceTestRequest(host, preferred string) map[string]any {
	return map[string]any{
		"txnid": 1, "nodetype": []int{1, 2}, "num": 1, "Url": "https://" + host + cfProbePath,
		"Host": host, "SrcIP": preferred, "TestType": "HTTP", "TimeOut": 8, "Request": "GET",
		"NoCache": true, "type": 1, "isps": []int{1, 2, 7}, "areas": []int{1},
		"pro_ids": "221,49,312,335,446,79", "FollowLocation": 0, "GetMD5": true, "GetResponseHeader": true,
	}
}

func readCEReport(next func(*ceEvent) error, testedIP, digest string) (map[string]cfISPResult, error) {
	assigned := make(map[string]string)
	probes := make(map[string]ceProbe)
	for {
		var event ceEvent
		if next(&event) != nil {
			return nil, errors.New("17CE 没有返回完整检测结果")
		}
		if event.RT != 1 || event.Type == "TaskErr" {
			return nil, errors.New("17CE 检测未完成，请检查额度和探针可用性")
		}
		switch event.Type {
		case "TaskAccept":
			var batches map[string]ceAccepted
			if json.Unmarshal(event.Data, &batches) != nil {
				continue
			}
			for _, batch := range batches {
				for id, node := range batch.Nodes {
					switch strings.Trim(string(node.Info.ISP), "\"") {
					case "1":
						assigned[id] = "telecom"
					case "2":
						assigned[id] = "unicom"
					case "7":
						assigned[id] = "mobile"
					}
				}
			}
		case "NewData":
			var p ceProbe
			if json.Unmarshal(event.Data, &p) == nil && p.NodeID > 0 {
				probes[strconv.Itoa(p.NodeID)] = p
			}
		case "TaskEnd":
			if len(assigned) == 0 {
				return nil, errors.New("17CE 未返回三网探针资料")
			}
			return summarizeCEProbes(assigned, probes, testedIP, digest), nil
		}
	}
}

// A successful HTTP status alone could come from a default or parked page.
func (p ceProbe) hasCFResponse(testedIP, digest string) bool {
	if p.HttpCode != http.StatusOK || p.SrcIP != testedIP || subtle.ConstantTimeCompare([]byte(strings.ToLower(p.HttpBodyMd5)), []byte(digest)) != 1 {
		return false
	}
	header, err := base64.StdEncoding.DecodeString(p.HttpHead)
	if err != nil {
		return false
	}
	var cfRay, jsonResponse bool
	for _, line := range strings.Split(string(header), "\n") {
		name, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(name) {
		case "cf-ray":
			cfRay = value != ""
		case "content-type":
			mediaType, _, _ := strings.Cut(strings.ToLower(value), ";")
			jsonResponse = strings.TrimSpace(mediaType) == "application/json"
		}
	}
	return cfRay && jsonResponse
}

func summarizeCEProbes(assigned map[string]string, probes map[string]ceProbe, testedIP, digest string) map[string]cfISPResult {
	out := make(map[string]cfISPResult)
	for id, network := range assigned {
		m := out[network]
		m.Attempts++
		p, observed := probes[id]
		if observed {
			m.Samples++
		}
		if observed && p.hasCFResponse(testedIP, digest) {
			m.Successes++
			m.ConnectMS += int(p.ConnectTime*1000 + .5)
			if p.TTFBTime > 0 {
				m.FirstByteMS += int(p.TTFBTime*1000 + .5)
				m.FirstByteSamples++
			}
		}
		out[network] = m
	}
	for network, m := range out {
		if m.Successes > 0 {
			m.ConnectMS /= m.Successes
			if m.FirstByteSamples > 0 {
				m.FirstByteMS /= m.FirstByteSamples
			}
			out[network] = m
		}
	}
	return out
}

func cfDNSReady() bool {
	zone := os.Getenv("CF_DNS_ZONE_ID")
	return len(zone) == 32 && strings.Trim(zone, "0123456789abcdefABCDEF") == "" && os.Getenv("CF_DNS_API_TOKEN") != ""
}

type cfDNSRecord struct {
	ID      string
	Name    string
	Type    string
	Content string
	Proxied bool
}

type cfDNSResponse[T any] struct {
	Success bool
	Result  T
}

func (s *Server) cfUpstreamReady(ctx context.Context, upstream string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(upstream, "/")+"/System/Info/Public", nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "EmbyPanelLite/1.0 health-check")
	res, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false
	}
	var info struct {
		ID         string
		ServerName string
	}
	return json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&info) == nil &&
		(info.ID != "" || info.ServerName != "")
}

func (s *Server) applyCFRecommendation(ctx context.Context, n Node, selected string, cfg cfConfig) string {
	if !s.cfUpstreamReady(ctx, n.TargetURL) {
		return "上游 Emby 检查未通过，保留当前 DNS"
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	base := "https://api.cloudflare.com/client/v4/zones/" + os.Getenv("CF_DNS_ZONE_ID") + "/dns_records"
	previous := []string{n.CFPreferredDomain}
	if n.CFPreferredDomain == "" {
		previous = nil
		for _, source := range cfg.Sources {
			if source.Enabled {
				previous = append(previous, source.Host)
			}
		}
	}
	status, err := updateCFCNAME(ctx, client, base, os.Getenv("CF_DNS_API_TOKEN"), n.CFDomain, previous, selected)
	if err != nil {
		return status
	}
	if _, err := s.db.Exec("UPDATE node_entries SET cf_preferred_domain=? WHERE node_id=?", selected, n.ID); err != nil {
		return "DNS 已更新，面板记录待同步"
	}
	return status
}

func updateCFCNAME(ctx context.Context, client *http.Client, base, token, host string, previous []string, target string) (string, error) {
	var list cfDNSResponse[[]cfDNSRecord]
	query := url.Values{"name": {host}, "type": {"CNAME"}}
	if err := cfDNSRequest(ctx, client, http.MethodGet, base+"?"+query.Encode(), token, nil, &list); err != nil || !list.Success {
		return "无法读取 Cloudflare DNS 记录", errors.New("Cloudflare DNS lookup failed")
	}
	if len(list.Result) != 1 || list.Result[0].Name != host || list.Result[0].Type != "CNAME" || list.Result[0].Proxied || list.Result[0].ID == "" {
		return "CF 播放域名需要已有的 DNS-only CNAME", errors.New("unexpected DNS record")
	}
	record := list.Result[0]
	content := strings.TrimSuffix(strings.ToLower(record.Content), ".")
	if content == target {
		return "CNAME 已是推荐目标", nil
	}
	if !slices.Contains(previous, content) {
		return "当前 DNS 与面板记录不同，请先同步配置目标", errors.New("DNS record changed")
	}
	body, _ := json.Marshal(map[string]string{"content": target})
	var updated cfDNSResponse[cfDNSRecord]
	if err := cfDNSRequest(ctx, client, http.MethodPatch, base+"/"+url.PathEscape(record.ID), token, body, &updated); err != nil || !updated.Success {
		return "Cloudflare DNS 更新失败", errors.New("Cloudflare DNS update failed")
	}
	return "DNS 已切换到推荐来源", nil
}

func cfDNSRequest[T any](ctx context.Context, client *http.Client, method, endpoint, token string, body []byte, result *cfDNSResponse[T]) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("Cloudflare DNS API request failed")
	}
	return json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(result)
}
