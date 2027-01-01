package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

const scheduled strategy = "schedule"
const minutesPerDay = 24 * 60
const minutesPerWeek = 7 * minutesPerDay

// Days use ISO weekdays (Monday=1). Overnight intervals belong to the
// starting day. All comparisons use wall-clock minutes in the panel zone.
type relayPeriod struct {
	Days  []int  `json:"days"`
	Start string `json:"start"`
	End   string `json:"end"`
}
type relaySchedule []relayPeriod

func clockMinute(s string) (int, bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	h, _ := strconv.Atoi(s[:2])
	m, _ := strconv.Atoi(s[3:])
	return h*60 + m, h < 24 && m < 60
}

func (r relayPeriod) bounds() (int, int, error) {
	start, sok := clockMinute(r.Start)
	end, eok := clockMinute(r.End)
	if !sok || !eok || start == end {
		return 0, 0, errors.New("请填写不同的开始和结束时间（HH:mm）")
	}
	if end < start {
		end += minutesPerDay
	}
	return start, end, nil
}

func (plan relaySchedule) validate() error {
	var occupied [minutesPerWeek]uint16
	for i, r := range plan {
		start, end, err := r.bounds()
		if err != nil {
			return fmt.Errorf("时段 %d 的时间无效，请填写不同的开始和结束时间", i+1)
		}
		if len(r.Days) == 0 || len(r.Days) > 7 {
			return fmt.Errorf("时段 %d 请选择生效星期", i+1)
		}
		for _, day := range r.Days {
			if day < 1 || day > 7 {
				return errors.New("星期应为 1 至 7")
			}
			for m := start; m < end; m++ {
				index := ((day-1)*minutesPerDay + m) % minutesPerWeek
				if prev := occupied[index]; prev != 0 {
					return fmt.Errorf("时段 %d 和时段 %d 重叠，请检查星期和跨天时间", prev, i+1)
				}
				occupied[index] = uint16(i + 1)
			}
		}
	}
	return nil
}

func (plan relaySchedule) relayAt(t time.Time) bool {
	local := t.In(viewZone)
	today := (int(local.Weekday()) + 6) % 7
	now := today*minutesPerDay + local.Hour()*60 + local.Minute()
	for _, r := range plan {
		start, end, err := r.bounds()
		if err != nil {
			continue
		}
		for _, day := range r.Days {
			offset := (now - (day-1)*minutesPerDay + minutesPerWeek) % minutesPerWeek
			if offset >= start && offset < end {
				return true
			}
		}
	}
	return false
}

func decodeSchedule(raw string) (relaySchedule, error) {
	plan := relaySchedule{}
	if raw == "" || raw == "[]" {
		return plan, nil
	}
	err := json.Unmarshal([]byte(raw), &plan)
	return plan, err
}

// A time-only edit must not resubmit credentials, ports or stale domain settings.
func (s *Server) saveStrategy(w http.ResponseWriter, r *http.Request, id int64) {
	var in struct {
		Strategy strategy
		Schedule *relaySchedule
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&in) != nil || !in.Strategy.valid() || in.Schedule == nil {
		http.Error(w, "请提交完整的播放方式和时段", 400)
		return
	}
	raw, err := in.Schedule.encode()
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	previous, err := scanNode(s.db.QueryRow(nodeQuery+" WHERE id=?", id))
	if err != nil {
		http.Error(w, "节点不存在，请刷新", 404)
		return
	}
	changed := previous.Strategy != in.Strategy
	var release func(bool)
	if changed {
		release = s.smart.guardChange(id)
		defer release(false)
	}
	tx, err := s.db.Begin()
	if err != nil {
		http.Error(w, "无法写入数据库", 500)
		return
	}
	defer tx.Rollback()
	if err = writeStrategy(tx, id, in.Strategy, string(raw)); err != nil {
		http.Error(w, "无法保存时段", 500)
		return
	}
	n, err := scanNode(tx.QueryRow(nodeQuery+" WHERE id=?", id))
	if err != nil {
		http.Error(w, "节点不存在，请刷新", 404)
		return
	}
	if tx.Commit() != nil {
		http.Error(w, "保存失败", 500)
		return
	}
	if changed {
		release(true)
	}
	jsonOut(w, map[string]any{"node": s.nodeShape(n)})
}

func (plan relaySchedule) encode() ([]byte, error) {
	if err := plan.validate(); err != nil {
		return nil, err
	}
	return json.Marshal(plan)
}

func writeStrategy(tx *sql.Tx, id int64, mode strategy, raw string) error {
	policy := strategy("")
	if mode == scheduled {
		policy = scheduled
	}
	_, err := tx.Exec("UPDATE node_entries SET full_proxy=?,policy=?,schedule=? WHERE node_id=?", mode == forceRelay, policy, raw, id)
	return err
}
