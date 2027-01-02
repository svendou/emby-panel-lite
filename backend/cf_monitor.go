package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const cfConfigKey = "panel_cf_monitor"
const cfMaxSources = 16

type cfSource struct {
	Name    string `json:"name"`
	Host    string `json:"host"`
	Note    string `json:"note"`
	Enabled bool   `json:"enabled"`
}

type cfConfig struct {
	Sources       []cfSource `json:"sources"`
	Interval      int        `json:"interval"`
	ScheduledNode int64      `json:"scheduledNode"`
}

type cfISPResult struct {
	Attempts         int `json:"attempts"`
	Samples          int `json:"samples"`
	Successes        int `json:"successes"`
	ConnectMS        int `json:"connectMs"`
	FirstByteMS      int `json:"firstByteMs"`
	FirstByteSamples int `json:"firstByteSamples"`
}

type cfResult struct {
	IP       string                 `json:"ip,omitempty"`
	Host     string                 `json:"host"`
	Networks map[string]cfISPResult `json:"networks"`
	Error    string                 `json:"error,omitempty"`
}

type cfReport struct {
	Provider    string     `json:"provider"`
	VerifiedCF  bool       `json:"verifiedCf"`
	At          time.Time  `json:"at"`
	Domain      string     `json:"domain"`
	Results     []cfResult `json:"results"`
	Recommended string     `json:"recommended,omitempty"`
	Status      string     `json:"status,omitempty"`
}

func defaultCFConfig() cfConfig {
	return cfConfig{Sources: []cfSource{
		{"微测网", "emby.cloudflare.182682.xyz", "公开维护的三网候选。", true},
		{"sin.fan", "saas.sin.fan", "社区维护。", true},
		{"090227", "cf.090227.xyz", "社区维护，提供多个线路候选。", true},
		{"秋名山", "cf.877774.xyz", "提供三网自适应解析。", true},
		{"韩小韩", "emby.cf.cname.vvhan.com", "公共候选，按实测结果参与排名。", true},
		{"Marisa", "speed.marisalnc.com", "公共优选 CNAME。", true},
		{"FreeYX", "freeyx.cloudflare88.eu.org", "公共候选，按实测结果参与排名。", true},
		{"VPS789", "bestcf.top", "公共候选，按实测结果参与排名。", true},
	}}
}

func (s *Server) cfConfig() cfConfig {
	var cfg cfConfig
	if json.Unmarshal([]byte(s.setting(cfConfigKey, "")), &cfg) != nil {
		return defaultCFConfig()
	}
	if cfg.Sources == nil {
		cfg.Sources = []cfSource{}
	}
	for i, src := range cfg.Sources {
		if src.Host == "emby.cloudflare.182682.xyz" && src.Note == "三网优选，默认来源。" {
			cfg.Sources[i].Note = "公开维护的三网候选。"
		}
		if src.Note == "备用来源，可按需启用。" {
			for _, builtIn := range defaultCFConfig().Sources {
				if builtIn.Host == src.Host && builtIn.Name == src.Name {
					cfg.Sources[i] = builtIn
					break
				}
			}
		}
	}
	if cfProbeProvider() == "Globalping" && cfg.Interval == 5 {
		cfg.Interval = 15
	}
	return cfg
}

func (s *Server) cfReport(id int64) cfReport {
	var raw string
	var report cfReport
	if s.db.QueryRow("SELECT report FROM cf_reports WHERE node_id=?", id).Scan(&raw) == nil {
		_ = json.Unmarshal([]byte(raw), &report)
	}
	return report
}

func (s *Server) cfAPI(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		id, _ := strconv.ParseInt(r.URL.Query().Get("node"), 10, 64)
		var target string
		_ = s.db.QueryRow("SELECT cf_preferred_domain FROM node_entries WHERE node_id=?", id).Scan(&target)
		jsonOut(w, map[string]any{
			"config": s.cfConfig(), "report": s.cfReport(id), "running": s.cfRunning.Load(),
			"probeReady": true, "provider": cfProbeProvider(), "dnsReady": cfDNSReady(), "target": target,
		})
	case http.MethodPut:
		var cfg cfConfig
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&cfg) != nil {
			jsonErr(w, 400, errors.New("CF 设置格式无效"))
			return
		}
		if err := cfg.validate(); err != nil {
			jsonErr(w, 400, err)
			return
		}
		if cfProbeProvider() == "Globalping" && cfg.Interval == 5 {
			jsonErr(w, 400, errors.New("公开三网定时检测至少间隔 15 分钟"))
			return
		}
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		previous := s.cfConfig()
		if cfg.Interval != 0 && (cfg.Interval != previous.Interval || cfg.ScheduledNode != previous.ScheduledNode) {
			var enabled bool
			err := s.db.QueryRow("SELECT enabled=1 AND cf_domain<>'' FROM nodes JOIN node_entries ON node_id=id WHERE id=?", cfg.ScheduledNode).Scan(&enabled)
			if err != nil || !enabled {
				jsonErr(w, 400, errors.New("请选择已启用 CF 中转的定时检测节点"))
				return
			}
		}
		raw, _ := json.Marshal(cfg)
		if _, err := s.db.Exec("INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", cfConfigKey, string(raw)); err != nil {
			jsonErr(w, 500, errors.New("无法保存 CF 设置"))
			return
		}
		jsonOut(w, cfg)
	case http.MethodPost:
		var input struct{ Node int64 }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&input) != nil || input.Node <= 0 {
			jsonErr(w, 400, errors.New("请选择节点"))
			return
		}
		n, err := scanNode(s.db.QueryRow(nodeQuery+" WHERE id=?", input.Node))
		if err != nil || n.CFDomain == "" || !n.Enabled {
			jsonErr(w, 409, errors.New("请选择已启用 CF 中转的节点"))
			return
		}
		cfg := s.cfConfig()
		if !cfg.hasEnabledSources() {
			jsonErr(w, 409, errors.New("请先启用至少一个检测来源"))
			return
		}
		if !s.cfRunning.CompareAndSwap(false, true) {
			jsonErr(w, 409, errors.New("已有检测任务正在执行"))
			return
		}
		s.life.task(func() {
			defer s.cfRunning.Store(false)
			ctx := s.cfContext
			if ctx == nil {
				ctx = context.Background()
			}
			s.runCFProbe(ctx, n, cfg)
		})
		jsonOut(w, map[string]bool{"running": true})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (cfg *cfConfig) validate() error {
	switch cfg.Interval {
	case 0, 5, 15, 30, 60:
	default:
		return errors.New("请选择有效的检测间隔")
	}
	if cfg.Sources == nil {
		cfg.Sources = []cfSource{}
	}
	if len(cfg.Sources) > cfMaxSources {
		return errors.New("最多维护 16 个优选来源")
	}
	seen := make(map[string]bool)
	for i := range cfg.Sources {
		src := &cfg.Sources[i]
		src.Host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(src.Host), "."))
		src.Name = strings.TrimSpace(src.Name)
		src.Note = strings.TrimSpace(src.Note)
		if !validDomain(src.Host) || src.Name == "" || len([]rune(src.Name)) > 60 || len([]rune(src.Note)) > 160 || seen[src.Host] {
			return errors.New("请输入不同的有效 CNAME 域名、名称与简短说明")
		}
		seen[src.Host] = true
	}
	return nil
}

func (cfg cfConfig) hasEnabledSources() bool {
	for _, src := range cfg.Sources {
		if src.Enabled {
			return true
		}
	}
	return false
}

func (s *Server) cfLoop(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		cfg := s.cfConfig()
		if cfg.Interval == 0 || !cfg.hasEnabledSources() || !s.cfRunning.CompareAndSwap(false, true) {
			continue
		}
		s.runScheduledCFProbe(ctx, cfg)
		s.cfRunning.Store(false)
	}
}

func (s *Server) runScheduledCFProbe(ctx context.Context, cfg cfConfig) {
	n, err := scanNode(s.db.QueryRowContext(ctx, nodeQuery+" WHERE id=? AND cf_domain<>'' AND enabled=1", cfg.ScheduledNode))
	if err != nil {
		return
	}
	last := s.cfReport(n.ID)
	if last.Domain != n.CFDomain || time.Since(last.At) >= time.Duration(cfg.Interval)*time.Minute {
		s.runCFProbe(ctx, n, cfg)
	}
}

func cfProbeProvider() string {
	if strings.TrimSpace(os.Getenv("CF_17CE_USERNAME")) != "" && os.Getenv("CF_17CE_TOKEN") != "" {
		return "17CE"
	}
	return "Globalping"
}

func (s *Server) runCFProbe(ctx context.Context, node Node, cfg cfConfig) {
	provider := cfProbeProvider()
	probe := probeGlobalping
	if provider == "17CE" {
		probe = probe17CE
	}
	report := cfReport{Domain: node.CFDomain, Provider: provider, Results: []cfResult{}, VerifiedCF: true}
	var tasks []cfSource
	for _, src := range cfg.Sources {
		if src.Enabled && src.Host != node.CFDomain {
			tasks = append(tasks, src)
		}
	}
	results := make([]cfResult, len(tasks))
	var tests sync.WaitGroup
	for start := 0; start < len(tasks); start += 4 {
		for i := start; i < min(start+4, len(tasks)); i++ {
			tests.Go(func() {
				src := tasks[i]
				ip, stats, err := probe(ctx, node.CFDomain, src.Host)
				item := cfResult{Host: src.Host, IP: ip, Networks: stats}
				if err != nil {
					item.Error = err.Error()
				}
				results[i] = item
			})
		}
		tests.Wait()
		if ctx.Err() != nil {
			return
		}
	}
	report.Results = results
	report.At = time.Now()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	current, err := scanNode(s.db.QueryRow(nodeQuery+" WHERE id=?", node.ID))
	if err != nil || !current.Enabled || current.CFDomain != node.CFDomain || current.TargetURL != node.TargetURL || ctx.Err() != nil {
		return
	}
	latest := s.cfConfig()
	var eligible []cfResult
	for _, result := range report.Results {
		if cfSourceEnabled(latest, result.Host) {
			eligible = append(eligible, result)
		}
	}
	report.Recommended = bestCFSource(eligible, current.CFPreferredDomain)
	if current.CFSmart {
		switch {
		case report.Recommended == "":
			report.Status = "本轮没有覆盖三网且可用的来源"
		case !cfDNSReady():
			report.Status = "已生成推荐，待配置 DNS API"
		case report.Recommended != current.CFPreferredDomain:
			previous := s.cfReport(node.ID)
			if !previous.VerifiedCF || previous.Provider != report.Provider || previous.Recommended != report.Recommended || previous.Domain != node.CFDomain || time.Since(previous.At) > 2*time.Hour {
				report.Status = "待下一轮确认"
			} else {
				report.Status = s.applyCFRecommendation(ctx, current, report.Recommended, latest)
			}
		default:
			report.Status = "保留当前配置目标"
		}
	}
	raw, _ := json.Marshal(report)
	_, err = s.db.Exec("INSERT INTO cf_reports(node_id,report) VALUES(?,?) ON CONFLICT(node_id) DO UPDATE SET report=excluded.report", node.ID, string(raw))
	if err != nil {
		log.Printf("CF monitor node %d: could not save report", node.ID)
	}
}

func cfSourceEnabled(cfg cfConfig, host string) bool {
	for _, src := range cfg.Sources {
		if src.Host == host && src.Enabled {
			return true
		}
	}
	return false
}

var cfNetworks = [3]string{"telecom", "unicom", "mobile"}

func bestCFSource(results []cfResult, current string) string {
	best, bestScore := "", -1
	currentScore := -1
	for _, result := range results {
		if result.Error != "" {
			continue
		}
		score := 0
		for _, network := range cfNetworks {
			m := result.Networks[network]
			if m.Attempts == 0 || m.Successes == 0 {
				score = -1
				break
			}
			latencyCost := 5000
			if m.FirstByteSamples > 0 {
				latencyCost = min(m.FirstByteMS, 5000)
			}
			score += 100000*m.Successes/m.Attempts - latencyCost
		}
		if result.Host == current {
			currentScore = score
		}
		if score > bestScore {
			best, bestScore = result.Host, score
		}
	}
	if currentScore >= 0 && bestScore-currentScore < 150 {
		return current
	}
	return best
}
