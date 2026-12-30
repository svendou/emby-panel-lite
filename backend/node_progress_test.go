package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNodeProgress(t *testing.T) {
	stream := `{"Stage":"dns"}
{"Stage":"certbot"}
{"Error":"failed"}`
	var stages []string
	_, err := readGatewayReply(strings.NewReader(stream), func(stage string) { stages = append(stages, stage) })
	if err == nil || err.Error() != "failed" || strings.Join(stages, ",") != "dns,certbot" {
		t.Fatal(err, stages)
	}
	msg, err := readGatewayReply(strings.NewReader(`{"Message":"ok"}`), nil)
	if err != nil || msg != "ok" {
		t.Fatal(msg, err)
	}
	s := testPanel(t)
	mustOK(t, s.loadAccess())
	c := exampleRoutes()
	s.access.active.Store(&c)
	read := func(key string) string {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/nodes/domain-progress", nil)
		r.Header.Set("X-Node-Task", key)
		s.domainProgress(w, r)
		var data map[string]string
		mustOK(t, json.Unmarshal(w.Body.Bytes(), &data))
		return data["stage"]
	}
	s.access.helper = func(req gatewayRequest) (string, error) {
		req.progress("dns")
		if read("a") != "dns" || read("b") != "" {
			t.Fatal("wrong progress")
		}
		return "", nil
	}
	s.access.probe = func(tr *trial) (time.Time, error) {
		if tr.Panel != "" || tr.Media != "new.example.test" || !strings.Contains(read("a"), "HTTPS") {
			t.Fatal("wrong HTTPS check")
		}
		return time.Now(), nil
	}
	r := httptest.NewRequest("POST", "/api/nodes", strings.NewReader(`{"name":"test","targetUrl":"https://example.test","useNodeDomain":true,"domainLabel":"new"}`))
	r.Header.Set("X-Node-Task", "a")
	w := httptest.NewRecorder()
	s.nodes(w, r)
	if w.Code != 200 || read("a") != "" {
		t.Fatal(w.Code, w.Body)
	}
}
