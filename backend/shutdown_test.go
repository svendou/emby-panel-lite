package main

import (
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestDrainPlayback(t *testing.T) {
	for _, forced := range []bool{false, true} {
		var l serviceLife
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		mustOK(t, err)
		started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			defer close(done)
			if forced {
				<-r.Context().Done()
			} else {
				<-release
				w.WriteHeader(204)
			}
		})}
		go l.serve(srv, ln)
		client := &http.Client{Timeout: 3 * time.Second}
		code := make(chan int, 1)
		go func() {
			resp, err := client.Get("http://" + ln.Addr().String())
			if err != nil {
				code <- 0
				return
			}
			defer resp.Body.Close()
			io.Copy(io.Discard, resp.Body)
			code <- resp.StatusCode
		}()
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("not ready")
		}
		worker := make(chan struct{})
		l.task(func() { <-release; close(worker) })
		result := make(chan bool, 1)
		grace := time.Second
		if forced {
			grace = 80 * time.Millisecond
		}
		go func() { result <- l.drain(grace, time.Second) }()
		select {
		case <-result:
			t.Fatal("returned before worker")
		case <-time.After(20 * time.Millisecond):
		}
		close(release)
		if !<-result {
			t.Fatal("drain timeout")
		}
		select {
		case <-done:
		default:
			t.Fatal("lost request")
		}
		select {
		case <-worker:
		default:
			t.Fatal("worker not joined")
		}
		if got := <-code; !forced && got != 204 || forced && got != 0 {
			t.Fatal(got)
		}
	}
}
func TestNoStartPressureOrder(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Now()
	for i := 0; i < maxActive; i++ {
		rt.active = append(rt.active, &attempt{last: now, locked: now.Add(time.Second), summary: summary{Node: 1}})
	}
	paused, candidate, live, waiting, probe := rt.active[0], rt.active[1], rt.active[2], rt.active[3], rt.active[4]
	paused.q.paused = true
	paused.q.started = now.Add(-time.Minute)
	for _, a := range []*attempt{candidate, live, waiting, probe} {
		a.locked = now.Add(-time.Second)
	}
	live.meter.begin(now, "bytes=0-")
	waiting.relayRequests = 1
	probe.probe = true
	expired := rt.active[5]
	expired.last = now.Add(-3 * time.Minute)
	for _, want := range []*attempt{expired, candidate, paused} {
		next := &attempt{summary: summary{Node: 1}, last: now}
		rt.mu.Lock()
		ok := rt.replaceIdle(next, now)
		rt.mu.Unlock()
		if !ok || !want.retired || live.retired || waiting.retired || probe.retired {
			t.Fatal("unsafe eviction")
		}
	}
	if len(rt.retry) > 0 || len(rt.replays) > 0 {
		t.Fatal("eviction triggered retry")
	}
}
