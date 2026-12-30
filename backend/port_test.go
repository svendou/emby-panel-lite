package main

import (
	"fmt"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReservePort(t *testing.T) {
	s := testPanel(t)
	t.Setenv("LISTEN_ADDR", ":58442")
	port := freePort(t)
	body := func(p string) string {
		return fmt.Sprintf(`{"name":"First","targetUrl":"https://127.0.0.1:1","ingress":"port","publicPort":%s}`, p)
	}
	create := func(p string, code int) string { return request(t, s.nodes, "POST", "/api/nodes", body(p), code) }
	for _, p := range []string{"58442", "58443", "0", "65536"} {
		create(p, 400)
	}
	create(port, 200)
	if !strings.Contains(create(port, 409), "First") {
		t.Fatal("paused node lost reservation")
	}
	request(t, s.nodeAction, "PUT", "/api/nodes/1", body(port), 200)
	if _, err := s.db.Exec("INSERT INTO nodes(name,target_url,public_port,ingress,enabled) VALUES('Another','https://example.test',?,'port',0)", port); err == nil {
		t.Fatal("DB allowed duplicate")
	}
	other, err := net.Listen("tcp4", "127.0.0.1:0")
	mustOK(t, err)
	_, occupied, _ := net.SplitHostPort(other.Addr().String())
	create(occupied, 409)
	other.Close()
	create(occupied, 200)
	request(t, s.nodeAction, "PUT", "/api/nodes/2", body(port), 409)
	busy, err := net.Listen("tcp4", "127.0.0.1:"+port)
	mustOK(t, err)
	request(t, s.nodeAction, "POST", "/api/nodes/1/toggle", "", 409)
	busy.Close()
}

func TestPortListenerLifecycle(t *testing.T) {
	s := testPanel(t)
	port := freePort(t)
	body := fmt.Sprintf(`{"name":"First","targetUrl":"https://127.0.0.1:1","ingress":"port","publicPort":%s}`, port)
	create := func(code int) { request(t, s.nodes, "POST", "/api/nodes", body, code) }
	create(200)
	request(t, s.nodeAction, "POST", "/api/nodes/1/toggle", "", 200)
	create(409)
	conn, err := net.Dial("tcp4", "127.0.0.1:"+port)
	mustOK(t, err)
	conn.Close()
	request(t, s.nodeAction, "POST", "/api/nodes/1/toggle", "", 200)
	create(409)
	request(t, s.nodeAction, "DELETE", "/api/nodes/1", "", 200)
	create(200)
}

func TestSimultaneousPortReservation(t *testing.T) {
	s := testPanel(t)
	body := fmt.Sprintf(`{"name":"race","targetUrl":"https://example.test","ingress":"port","publicPort":%s}`, freePort(t))
	codes := make(chan int, 6)
	for range cap(codes) {
		go func() {
			w := httptest.NewRecorder()
			s.nodes(w, httptest.NewRequest("POST", "/api/nodes", strings.NewReader(body)))
			codes <- w.Code
		}()
	}
	counts := map[int]int{}
	for range cap(codes) {
		counts[<-codes]++
	}
	if counts[200] != 1 || counts[409] != 5 {
		t.Fatal(counts)
	}
}
