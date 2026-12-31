package main

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Keep the original two-hour buckets for storage. Only pool adjacent hours
// at read time, so a well sampled period becomes independent again.
type periodStats struct {
	Shared, Diverse  bool `json:",omitempty"`
	Hour, Span, Days int
	Count            float64
	Rate             float64
	Risk, Recovered  bool
}
type evidenceDay struct {
	samples, fail float64
	total         int
}
type periodData map[int64]evidenceDay
type dayParts [12]periodData

func parsePeriod(key, prefix string, total, failed float64) (int, evidenceDay, bool) {
	raw := strings.TrimPrefix(key, prefix+"/")
	hour, err := strconv.Atoi(strings.TrimSuffix(raw, "/loading"))
	if err != nil || hour < 0 || hour > 23 || hour%2 != 0 || total <= 0 {
		return 0, evidenceDay{}, false
	}
	v := evidenceDay{total: int(total), samples: total, fail: failed}
	if strings.HasSuffix(raw, "/loading") {
		v.samples *= loadingWeight
		v.fail = v.samples
	}
	return hour, v, true
}
func readPeriods(db dayReader, key string, day int64) (dayParts, error) {
	key = periodKey(key)
	var out dayParts
	rows, err := db.Query(`SELECT k,day,total,failed FROM route_days WHERE k>=? AND k<? AND day BETWEEN ? AND ?`, key+"/", key+"0", day-29, day)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var d int64
		var total, failed float64
		if err := rows.Scan(&k, &d, &total, &failed); err != nil {
			return out, err
		}
		hour, v, ok := parsePeriod(k, key, total, failed)
		if !ok {
			continue
		}
		i := hour / 2
		if out[i] == nil {
			out[i] = periodData{}
		}
		s := out[i][d]
		out[i][d] = evidenceDay{s.samples + v.samples, s.fail + v.fail, s.total + v.total}
	}
	return out, rows.Err()
}
func (parts dayParts) evaluate(hour int, day int64, recovered bool) periodStats {
	i := hour / 2
	p := periodStats{Hour: hour, Span: 2, Recovered: recovered}
	data := periodData{}
	var samples, fail, weighted, bad float64
	merge := func(source periodData, weight float64) {
		for d, s := range source {
			v := data[d]
			data[d] = evidenceDay{samples: v.samples + s.samples*weight, fail: v.fail + s.fail*weight}
			samples += s.samples * weight
			fail += s.fail * weight
			decay := math.Exp2(float64(d-day)/7) * weight
			weighted += s.samples * decay
			bad += s.fail * decay
		}
	}
	merge(parts[i], 1)
	p.Count = samples
	// Never infer a peak from neighboring periods alone. Avoid smoothing a
	// reliably healthy slot into a bad one. Neighbors contribute half weight.
	if samples >= 2 && samples < 5 && fail > 0 && bad > .15*weighted {
		for _, j := range []int{(i + 11) % 12, (i + 1) % 12} {
			if len(parts[j]) > 0 {
				merge(parts[j], .5)
				p.Span += 2
			}
		}
	}
	badDays := 0
	for _, s := range data {
		if s.fail > 0 {
			badDays++
		}
	}
	p.Days = len(data)
	if weighted > 0 {
		p.Rate = math.Round(bad/weighted*1000) / 10
	}
	p.Risk = !recovered && samples >= 5 && badDays >= 2 && bad > .15*weighted
	return p
}
func (st *policyState) learnPeriod(db dayReader, a *attempt, day int64) error {
	parts, err := readPeriods(db, a.key, day)
	if err != nil {
		return err
	}
	// Reuse the same snapshot for the unsmoothed counters and neighboring risk.
	current := parts[a.Slot/2]
	st.Total, st.Days, st.Weight, st.Decayed = 0, len(current), 0, 0
	for d, s := range current {
		weight := math.Exp2(float64(d-day) / 7)
		st.Total += s.total
		st.Weight += s.samples * weight
		st.Decayed += s.fail * weight
	}
	p := parts.evaluate(a.Slot, day, st.Recovered[a.Slot/2])
	st.period = &p
	st.Risk = p.Risk
	return nil
}
func (rt *router) periodAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" {
		http.Error(w, "method not allowed", 405)
		return
	}
	node, ok := historyParam(r, "node")
	key := r.URL.Query().Get("key")
	if !ok || node < 1 || key == "" || len(key) > 128 {
		http.Error(w, "请选择设备分组", 400)
		return
	}
	var raw string
	if err := rt.db.QueryRow("SELECT state FROM route_state WHERE node=? AND k=? AND node IN (SELECT n.id"+smartNodeSource+")", node, key).Scan(&raw); err != nil {
		http.Error(w, "学习分组已失效", 409)
		return
	}
	var st policyState
	now := time.Now()
	day := localDay(now)
	parts, err := readPeriods(rt.db, key, day)
	if err != nil || json.Unmarshal([]byte(raw), &st) != nil {
		http.Error(w, "读取时段数据失败", 500)
		return
	}
	st.useZone()
	a := attempt{summary: summary{Node: node, Source: st.Group.Source, Band: st.Group.Band}}
	pool, err := rt.readSource(&a, now)
	if err != nil {
		http.Error(w, "读取片源分组失败", 500)
		return
	}
	var shared sourceStudy
	if len(pool) > 1 && pool.soleDevice() == "" {
		if err = shared.loadPeriods(rt.db, pool, node, day); err != nil {
			http.Error(w, "读取片源时段失败", 500)
			return
		}
	}
	var list [12]periodStats
	for i := range list {
		list[i] = parts.evaluate(i*2, day, st.Recovered[i])
		if shared.periods != nil {
			p := shared.period(i*2, day, st.Recovered[i])
			if p.preferredOver(list[i].Risk) {
				list[i] = p
			}
		}
	}
	jsonOut(w, list)
}
