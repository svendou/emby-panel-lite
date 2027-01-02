package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

type ceProbe struct {
	NodeID      int
	HttpCode    int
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

func probe17CE(ctx context.Context, host, preferred string) (map[string]cfISPResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 34*time.Second)
	defer cancel()
	account := strings.TrimSpace(os.Getenv("CF_17CE_USERNAME"))
	token := os.Getenv("CF_17CE_TOKEN")
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	// The 17CE API requires its documented legacy signature over a TLS connection.
	digest := fmt.Sprintf("%x", md5.Sum([]byte(token)))
	signed := base64.StdEncoding.EncodeToString([]byte(digest[4:23] + account + stamp))
	auth := url.Values{"user": {account}, "ut": {stamp}, "code": {fmt.Sprintf("%x", md5.Sum([]byte(signed)))}}
	conf, err := websocket.NewConfig("wss://wsapi.17ce.com:8001/socket", "https://wsapi.17ce.com:8001/socket/?"+auth.Encode())
	if err != nil {
		return nil, errors.New("无法初始化 17CE 连接")
	}
	conf.Dialer = &net.Dialer{Timeout: 5 * time.Second}
	conn, err := conf.DialContext(ctx)
	if err != nil {
		return nil, errors.New("无法连接 17CE")
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	conn.MaxPayloadBytes = 512 << 10
	var login ceEvent
	if websocket.JSON.Receive(conn, &login) != nil || login.RT != 1 {
		return nil, errors.New("17CE 鉴权失败，请检查账号和额度")
	}
	request := ceTestRequest(host, preferred)
	if websocket.JSON.Send(conn, request) != nil {
		return nil, errors.New("17CE 未接受检测请求")
	}
	return readCEReport(func(event *ceEvent) error { return websocket.JSON.Receive(conn, event) })
}

func ceTestRequest(host, preferred string) map[string]any {
	return map[string]any{
		"txnid": 1, "nodetype": []int{1, 2}, "num": 1, "Url": "https://" + host + "/emby/System/Info/Public",
		"Host": host, "SrcIP": preferred, "TestType": "HTTP", "TimeOut": 8, "Request": "GET",
		"NoCache": true, "type": 1, "isps": []int{1, 2, 7}, "areas": []int{1},
		"pro_ids": "221,49,312,335,446,79", "FollowLocation": 0, "GetMD5": false, "GetResponseHeader": false,
	}
}

func readCEReport(next func(*ceEvent) error) (map[string]cfISPResult, error) {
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
			return summarizeCEProbes(assigned, probes), nil
		}
	}
}

func summarizeCEProbes(assigned map[string]string, probes map[string]ceProbe) map[string]cfISPResult {
	out := make(map[string]cfISPResult)
	for id, network := range assigned {
		m := out[network]
		m.Attempts++
		p := probes[id]
		if p.HttpCode == 200 {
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

func (s *Server) applyCFRecommendation(ctx context.Context, n Node, selected string) string {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	base := "https://api.cloudflare.com/client/v4/zones/" + os.Getenv("CF_DNS_ZONE_ID") + "/dns_records"
	status, err := updateCFCNAME(ctx, client, base, os.Getenv("CF_DNS_API_TOKEN"), n.CFDomain, n.CFPreferredDomain, selected)
	if err != nil {
		return status
	}
	if _, err := s.db.Exec("UPDATE node_entries SET cf_preferred_domain=? WHERE node_id=?", selected, n.ID); err != nil {
		return "DNS 已更新，面板记录待同步"
	}
	return status
}

func updateCFCNAME(ctx context.Context, client *http.Client, base, token, host, previous, target string) (string, error) {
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
	if content != previous {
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
