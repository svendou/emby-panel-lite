package main

import (
	"encoding/json"

	"fmt"

	"strings"
	"testing"
	"time"
)

const everyDay = `[{"days":[1,2,3,4,5,6,7],"start":"00:00","end":"12:00"},{"days":[1,2,3,4,5,6,7],"start":"12:00","end":"00:00"}]`

func setRelayAllDay(t *testing.T, s *Server) {
	t.Helper()
	_, err := s.db.Exec("UPDATE node_entries SET policy='schedule',schedule=?", everyDay)
	mustOK(t, err)
}

func TestScheduleClock(t *testing.T) {
	old := viewZone
	defer func() { viewZone = old }()
	var err error
	viewZone, err = routingZone("Asia/Shanghai")
	mustOK(t, err)
	p := relaySchedule{{[]int{7}, "23:00", "01:05"}, {[]int{1}, "01:05", "02:00"}, {[]int{1, 2, 3, 4, 5}, "18:30", "23:00"}}
	mustOK(t, p.validate())
	monday := time.Date(2026, 12, 28, 0, 0, 0, 0, viewZone).UTC()
	for offset, want := range map[int]bool{-61: false, -60: true, 0: true, 64: true, 65: true, 119: true, 120: false, 1109: false, 1110: true, 1379: true, 1380: false, 1440: false, 5*1440 + 1110: false} {
		if p.relayAt(monday.Add(time.Duration(offset)*time.Minute)) != want {
			t.Fatal(offset)
		}
	}
	for _, bad := range []relayPeriod{{nil, "12:00", "14:00"}, {[]int{1}, "00:00", "00:00"}, {[]int{1}, "00:00", "00:30"}, {[]int{0}, "03:00", "03:15"}, {[]int{6, 6}, "15:00", "16:00"}, {[]int{2}, "1:00", "19:05"}, {[]int{1}, "02:00", "24:00"}, {[]int{7}, "10:60", "14:30"}} {
		if append(p, bad).validate() == nil {
			t.Fatal(bad)
		}
	}
}
func TestScheduleNode(t *testing.T) {
	s, rt := routingTest(t)
	mustOK(t, migrate(s.db))
	old, err := scanNode(s.db.QueryRow(nodeQuery + " WHERE id=1"))
	mustOK(t, err)
	if old.Strategy != scheduled || old.FullProxy || len(old.Schedule) != 0 {
		t.Fatal(old)
	}
	body := fmt.Sprintf(`{"name":"second","ingress":"port","publicPort":%s,"targetUrl":"https://example.test","strategy":"schedule","schedule":%s}`, freePort(t), everyDay)
	request(t, s.nodes, "POST", "/api/nodes", body, 200)
	mustOK(t, migrate(s.db))
	request(t, s.nodeAction, "PUT", "/api/nodes/2", strings.Replace(body, "12:00", "12:01", 1), 400)
	var list struct{ Items []Node }
	mustOK(t, json.Unmarshal([]byte(request(t, s.nodes, "GET", "/api/nodes", "", 200)), &list))
	if len(list.Items) != 2 || len(list.Items[1].Schedule) != 0 || !list.Items[0].Schedule.relayAt(time.Now()) {
		t.Fatal(list)
	}
	request(t, rt.storageAPI, "GET", "/api/storage", "", 200)
}
func TestScheduleOnlyEdit(t *testing.T) {
	s, _ := routingTest(t)
	mustOK(t, migrate(s.db))
	post := func(body string, status int) { request(t, s.nodeAction, "POST", "/api/nodes/1/strategy", body, status) }
	epoch, err := s.smart.capturePolicy(1, func() (bool, error) { return true, nil })
	mustOK(t, err)
	post(`{"strategy":"schedule","schedule":`+everyDay+"}", 200)
	if epoch.retired {
		t.Fatal("time-only edit invalidated current playback")
	}
	post(`{"strategy":"smart","schedule":[]}`, 400)
	post(`{"strategy":"schedule","schedule":[{"start":"12:00","end":"14:00","days":[]}]}`, 400)
	n, err := scanNode(s.db.QueryRow(nodeQuery + " WHERE id=1"))
	mustOK(t, err)
	if n.Strategy != scheduled || len(n.Schedule) != 2 || n.TargetURL != "https://example.test" || n.FullProxy {
		t.Fatal(n)
	}
	post(`{"strategy":"vps","schedule":[]}`, 200)
	n, err = scanNode(s.db.QueryRow(nodeQuery + " WHERE id=1"))
	mustOK(t, err)
	if !epoch.retired || !n.FullProxy || n.Strategy != forceRelay {
		t.Fatal(n)
	}
}
