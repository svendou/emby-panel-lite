package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const globalpingEndpoint = "https://api.globalping.io/v1/measurements"
const cfPublicProbePath = "/.well-known/emby-panel-cf-probe"

var globalpingCarriers = map[int]string{4134: "telecom", 4837: "unicom", 9808: "mobile"}

type globalpingProbeResult struct {
	Probe struct {
		Country string
		ASN     int
	}
	Result struct {
		Status          string
		StatusCode      int
		ResolvedAddress string
		Headers         map[string]json.RawMessage
		RawBody         string
		Timings         struct {
			TCP       float64
			TLS       float64
			FirstByte float64
		}
	}
}

func probeGlobalping(ctx context.Context, host, preferred string) (string, map[string]cfISPResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 39*time.Second)
	defer cancel()
	ip, err := resolveCFProbeIP(ctx, preferred)
	if err != nil {
		return "", nil, err
	}
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return runGlobalpingCF(ctx, client, globalpingEndpoint, host, ip)
}

func runGlobalpingCF(ctx context.Context, client *http.Client, endpoint, host, ip string) (string, map[string]cfISPResult, error) {
	locations := []map[string]any{
		{"country": "CN", "asn": 4134},
		{"country": "CN", "asn": 4837},
		{"country": "CN", "asn": 9808},
	}
	body, _ := json.Marshal(map[string]any{
		"type": "http", "target": ip, "locations": locations, "limit": len(locations),
		"measurementOptions": map[string]any{
			"protocol": "HTTPS",
			"request":  map[string]string{"host": host, "method": "GET", "path": cfPublicProbePath},
		},
	})
	var created struct{ ID string }
	if err := requestGlobalping(ctx, client, http.MethodPost, endpoint, body, &created); err != nil {
		return ip, nil, err
	}
	if created.ID == "" {
		return ip, nil, errors.New("Globalping 未返回任务编号")
	}

	poll := time.NewTicker(1300 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return ip, nil, errors.New("Globalping 检测超时")
		case <-poll.C:
		}
		var task struct {
			Status  string
			Results []globalpingProbeResult
		}
		if err := requestGlobalping(ctx, client, http.MethodGet, endpoint+"/"+url.PathEscape(created.ID), nil, &task); err != nil {
			return ip, nil, err
		}
		switch task.Status {
		case "in-progress":
			continue
		case "finished":
			if len(task.Results) == 0 {
				return ip, nil, errors.New("Globalping 三网探针暂无应答")
			}
			return ip, summarizeGlobalpingCF(task.Results, host, ip), nil
		default:
			return ip, nil, errors.New("Globalping 未完成本轮检测")
		}
	}
}

func requestGlobalping[T any](ctx context.Context, client *http.Client, method, endpoint string, body []byte, dest *T) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("无法建立 Globalping 请求")
	}
	req.Header.Set("User-Agent", "EmbyPanelLite/"+version+" (https://github.com/svendou/emby-panel-lite)")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("无法连接 Globalping")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 429:
		return errors.New("Globalping 免费探测额度已用尽，稍后再试")
	case 422:
		return errors.New("当前无符合条件的大陆探针")
	case http.StatusOK, http.StatusAccepted:
	default:
		return errors.New("Globalping 拒绝了检测请求")
	}
	if json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(dest) != nil {
		return errors.New("无法读取 Globalping 检测结果")
	}
	return nil
}

func summarizeGlobalpingCF(results []globalpingProbeResult, host, ip string) map[string]cfISPResult {
	expectedBody := string(cfProbeBody(host))
	out := make(map[string]cfISPResult)
	for _, row := range results {
		carrier := globalpingCarriers[row.Probe.ASN]
		if row.Probe.Country != "CN" || carrier == "" {
			continue
		}
		m := out[carrier]
		m.Attempts++
		if row.Result.Status == "finished" || row.Result.Status == "failed" {
			m.Samples++
		}
		var cfRay string
		for key, value := range row.Result.Headers {
			if strings.EqualFold(key, "cf-ray") {
				_ = json.Unmarshal(value, &cfRay)
				break
			}
		}
		r := row.Result
		if r.Status == "finished" && r.StatusCode == http.StatusOK && r.ResolvedAddress == ip && cfRay != "" && r.RawBody == expectedBody {
			m.Successes++
			m.ConnectMS += int(r.Timings.TCP + .5)
			if r.Timings.FirstByte > 0 {
				m.FirstByteSamples++
				m.FirstByteMS += int(r.Timings.TCP + r.Timings.TLS + r.Timings.FirstByte + .5)
			}
		}
		out[carrier] = m
	}
	for carrier, m := range out {
		if m.Successes > 0 {
			m.ConnectMS /= m.Successes
		}
		if m.FirstByteSamples > 0 {
			m.FirstByteMS /= m.FirstByteSamples
		}
		out[carrier] = m
	}
	return out
}
