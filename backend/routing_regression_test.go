package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRetryAndFailedRelay(t *testing.T) {
	for _, kind := range []string{"start", "progress"} {
		t.Run(kind, func(t *testing.T) {
			_, rt := routingTest(t)
			at := time.Date(2026, 12, 28, 8, 15, 0, 0, viewZone)
			m := mediaContext{identity{Node: 1, Device: "client", Item: "episode", Session: "one"}, "low"}
			rt.pick(m, "cdn", smart, 85, at)
			rt.report(m.identity, observation{kind: kind, failed: true}, at)
			m.Session = "two"
			rt.report(m.identity, observation{kind: "start"}, at.Add(time.Second))
			a, relay := rt.pick(m, "cdn", smart, 85, at.Add(2*time.Second))
			if !relay || a.Reason != "retry" || len(rt.active) != 1 {
				t.Fatal("lost retry", a)
			}
			rt.report(m.identity, observation{kind: "stop", failed: true}, at.Add(3*time.Second))
			m.Session = "three"
			a, relay = rt.pick(m, "cdn", smart, 85, at.Add(4*time.Second))
			if relay || a.Recommendation != "both_failed" {
				t.Fatal(a)
			}
		})
	}
}
func TestRangeRenewalAndSparseSamples(t *testing.T) {
	_, rt := routingTest(t)
	m := mediaContext{identity{Node: 1, Device: "device", Item: "item"}, "high"}
	at := time.Now()
	a, _ := rt.pick(m, "cdn", smart, 85, at)
	for _, n := range []int{15, 20, 33} {
		if b, _ := rt.pick(m, "cdn", smart, 85, at.Add(time.Duration(n)*time.Second)); a != b {
			t.Fatal("split Range")
		}
	}
	for i := 0; i <= 2; i++ {
		kind := "progress"
		if i == 0 {
			kind = "start"
		}
		rt.report(m.identity, observation{kind: kind, rate: 1, valid: true, position: float64(i)}, at.Add(time.Duration(34+i*10)*time.Second))
	}
	rt.finish(a, at.Add(time.Minute))
	if len(rt.retry) != 0 || rt.load(a.key).Total != 0 {
		t.Fatal("learned from short view")
	}
}
func TestRoutingIsolation(t *testing.T) {
	s, rt := routingTest(t)
	body := fmt.Sprintf(`{"name":"quiet","targetUrl":"https://example.org","ingress":"port","publicPort":%s,"strategy":"smart","thresholds":{"Low":75,"Medium":85,"High":92}}`, freePort(t))
	request(t, s.nodes, "POST", "/api/nodes", body, 200)
	node, err := scanNode(s.db.QueryRow(nodeQuery + " WHERE id=2"))
	mustOK(t, err)
	if node.Thresholds != (thresholds{75, 85, 92}) {
		t.Fatal(node)
	}
	_, err = s.db.Exec(`INSERT INTO playback_attempts(node,device,at,summary) VALUES(2,'quiet',1,'{"Node":2}');
 WITH RECURSIVE c(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM c WHERE x<41) INSERT INTO playback_attempts(node,device,at,summary) SELECT 1,'busy',1,'{"Node":1}' FROM c;`)
	mustOK(t, err)
	query := func() string { return request(t, rt.api, "GET", "/api/routing?node=2", "", 200) }
	if !strings.Contains(query(), `"Node":2`) {
		t.Fatal("quiet missing")
	}
	mustOK(t, rt.reset(2, ""))
	if strings.Contains(query(), `"Node":2`) || !strings.Contains(request(t, rt.api, "GET", "/api/routing", "", 200), `"Node":1`) {
		t.Fatal("reset across nodes")
	}
	var st policyState
	_, err = s.db.Exec("INSERT INTO route_days VALUES('k',2,1,'busy',3,1),('k',3,1,'busy',3,1)")
	mustOK(t, err)
	mustOK(t, st.refresh(s.db, "k", 31))
	if !st.Risk {
		t.Fatal(st)
	}
	mustOK(t, st.refresh(s.db, "k", 32))
	if st.Risk || st.Total != 3 {
		t.Fatal("expired risk", st)
	}
}
func TestRejectedReportIgnored(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }, nil)
	var err error
	s.smart, err = newRouter(s.db)
	mustOK(t, err)
	_, err = s.db.Exec("UPDATE node_entries SET policy='smart'")
	mustOK(t, err)
	request(t, s.fixtureMedia, "POST", "https://nabcdef1.example.test/Sessions/Playing", `{"DeviceId":"D","ItemId":"I","PlaySessionId":"S","Failed":true}`, 401)
	if len(s.smart.active) != 0 {
		t.Fatal("learned from rejected report")
	}
}
