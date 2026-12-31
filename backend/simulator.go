package main

import (
	"encoding/json"
	"net/http"
	"time"
)

// An empty key denotes a synthetic scenario. A real key is scoped to one
// enabled smart node. Never invoke pick, open a session or consume a retry.
type scenario struct {
	NetworkMode                                  string
	Snapshot                                     *decisionFacts
	Node                                         int64
	Key                                          string
	Hour                                         int
	Target                                       float64
	Replay, Retry, Risk, Blocked, Both, Isolated bool
	Threshold                                    int
	Direct, Relay                                routeStats
}

func validStats(v routeStats) bool {
	return v.Count >= 0 && v.Count <= 10000 && v.Bad >= 0 && v.Bad <= v.Count && v.Average >= 0 && v.Average <= 100 && (v.Count > 0 || v.Average == 0)
}
func (rt *router) simulateAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	var v scenario
	if !readRouteAction(w, r, "simulate", &v) || v.Node < 1 || v.Hour < 0 || v.Hour > 23 || v.Target < 0 || v.Target > 100000 || (v.Key == "" && (v.Threshold < 60 || v.Threshold > 92 || !validStats(v.Direct) || !validStats(v.Relay))) {
		http.Error(w, "请检查模拟参数", 400)
		return
	}
	var active bool
	if err := rt.db.QueryRow("SELECT EXISTS(SELECT 1"+smartNodeSource+" AND n.id=?)", v.Node).Scan(&active); err != nil || !active {
		http.Error(w, "请选择已启用的智能节点", 409)
		return
	}
	now := time.Now()
	f := decisionFacts{Basis: "manual", Threshold: v.Threshold, Target: v.Target, Direct: v.Direct, Relay: v.Relay, Risk: v.Risk, Blocked: v.Blocked, Both: v.Both, Isolated: v.Isolated, Capacity: rt.capacity, Upload: rt.upload.mbps(now)}
	if v.Key == "" && v.Snapshot == nil {
		rt.mu.Lock()
		f.Reserved = rt.reserved(now)
		rt.mu.Unlock()
		f.NetworkMode = v.NetworkMode
	}
	if v.Snapshot != nil && v.Key == "" {
		s := v.Snapshot
		limit := maxFeedback
		if s.Shared != nil {
			limit = maxSharedEffects
		}
		if s.Verified < 0 || s.Verified > limit || s.Helped < 0 || s.Helped > s.Verified || s.Completed < 0 || s.Capacity < 0 || s.Upload < 0 || s.Reserved < 0 || (s.Override != "" && s.Override != "direct" && s.Override != "vps" && s.Override != "auto") {
			http.Error(w, "选路快照无效", 400)
			return
		}
		f.Verified, f.Helped, f.Completed = s.Verified, s.Helped, s.Completed
		f.Probe, f.Cold, f.Override = s.Probe, s.Cold, s.Override
		f.Capacity, f.Upload, f.Reserved = s.Capacity, s.Upload, s.Reserved
		f.Health = s.Health
		if s.Threshold == v.Threshold {
			f.Shared, f.Basis, f.Feedback = s.Shared, s.Basis, s.Feedback
		} else if s.Shared != nil {
			ref := *s.Shared
			ref.ThresholdScope = ""
			f.Shared = &ref
		}
		if f.Shared != nil && (v.Direct != s.Direct || v.Relay != s.Relay) {
			ref := *f.Shared
			ref.RouteScope = ""
			f.Shared = &ref
		}
		f.NetworkMode, f.Period = s.NetworkMode, s.Period
	}
	if v.Key != "" {
		var raw, device string
		if err := rt.db.QueryRow("SELECT device,state FROM route_state WHERE k=? AND node=?", v.Key, v.Node).Scan(&device, &raw); err != nil {
			http.Error(w, "设备学习记录已失效", 409)
			return
		}
		var st policyState
		if json.Unmarshal([]byte(raw), &st) != nil {
			http.Error(w, "设备学习记录异常", 500)
			return
		}
		st.useZone()
		rt.applyCancellations(v.Key, &st)
		a := attempt{key: v.Key, summary: summary{Node: v.Node, Device: device, Network: st.Group.Network, Source: st.Group.Source, Band: st.Group.Band, Slot: v.Hour / 2 * 2, TargetMbps: v.Target}}
		if err := st.learnPeriod(rt.db, &a, localDay(now)); err != nil {
			http.Error(w, "读取时段风险失败", 500)
			return
		}
		st.prepare(a.Slot, now)
		if err := rt.inheritHabits(&a, &st, now); err != nil {
			http.Error(w, "读取观看习惯失败", 500)
			return
		}
		a.describe(&st, now)
		study, err := rt.loadStudy(&a, now, nil)
		if err != nil {
			http.Error(w, "读取片源学习失败", 500)
			return
		}
		study.apply(&a, &st, now)
		var policy decisionFacts
		rt.networkPolicy(&policy, a.Node, a.Network)
		override := rt.deviceMode(v.Node, device)
		rt.mu.Lock()
		facts := rt.facts(&a, &st, now, rt.probing(v.Key))
		facts.NetworkMode, facts.Override = policy.NetworkMode, override
		facts.Replay, facts.Retry = v.Replay, v.Retry
		decision := rt.chooseForGroup(&a, &st, facts, now)
		rt.mu.Unlock()
		jsonOut(w, decision)
		return
	}
	if f.NetworkMode != "" && !validMode(f.NetworkMode) {
		http.Error(w, "模拟设置无效", 400)
		return
	}
	f.Replay, f.Retry = v.Replay, v.Retry
	jsonOut(w, chooseRoute(f))
}
