package main

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestPressureEvictsOnlyIdle(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Now()
	for i := 0; i < maxActive; i++ {
		a := rt.open(mediaContext{identity{Node: 1, Device: fmt.Sprint(i), Item: "i"}, "low"}, now.Add(time.Duration(i)*time.Millisecond))
		a.Route = "direct"
	}
	next := mediaContext{identity{Node: 1, Device: "new", Item: "i"}, "low"}
	if a, _ := rt.pick(next, "cdn", now.Add(time.Second)); a != nil {
		t.Fatal("evicted live stream")
	}
	busy, old, newer := rt.active[0], rt.active[1], rt.active[2]
	busy.q.paused = true
	busy.meter.begin(now, "")
	old.q.paused = true
	newer.q.paused = true
	a, _ := rt.pick(next, "cdn", now.Add(2*time.Second))
	if a == nil || len(rt.active) != maxActive || slices.Contains(rt.active, old) || !slices.Contains(rt.active, newer) || !slices.Contains(rt.active, busy) {
		t.Fatal("wrong eviction")
	}
	var n int
	mustOK(t, rt.db.QueryRow("SELECT count(*) FROM playback_attempts WHERE summary->>'LogOnly'=1").Scan(&n))
	if n != 1 || len(rt.replays) != 0 {
		t.Fatal(n)
	}
}

func TestPlaybackContinuesWhileDBBusy(t *testing.T) {
	s, rt := routingTest(t)
	s.db.SetMaxOpenConns(1)
	now := time.Now()
	m := mediaContext{identity{Node: 1, Device: "playing", Item: "i", Session: "one"}, "low"}
	active, _ := rt.pick(m, "cdn", now)
	rt.report(m.identity, observation{kind: "start", valid: true, rate: 1}, now)
	conn, err := s.db.Conn(context.Background())
	mustOK(t, err)
	defer conn.Close()
	blocked := make(chan struct{})
	before := s.db.Stats().WaitCount
	go func() {
		rt.pick(mediaContext{identity{Node: 1, Device: "new", Item: "j", Session: "two"}, "high"}, "other", now)
		close(blocked)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for s.db.Stats().WaitCount == before {
		if time.Now().After(deadline) {
			t.Fatal("database did not block")
		}
		time.Sleep(time.Millisecond)
	}
	done := make(chan struct{})
	go func() {
		rt.report(m.identity, observation{kind: "progress", valid: true, rate: 1, position: 10}, now.Add(10*time.Second))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("progress blocked by unrelated query")
	}
	if active.q.samples != 1 {
		t.Fatal(active.q.samples)
	}
	conn.Close()
	<-blocked
}

func TestConcurrentRangeSelectionOnce(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Now()
	m := mediaContext{identity{Node: 1, Device: "a", Item: "i", Session: "first", network: "home", Variant: "v"}, "low"}
	rt.pick(m, "cdn", now)
	rt.report(m.identity, observation{kind: "stop", failed: true}, now.Add(time.Second))
	m.Session = "second"
	var wg sync.WaitGroup
	attempts := make([]*attempt, 24)
	for i := range attempts {
		wg.Add(1)
		go func() { defer wg.Done(); attempts[i], _ = rt.pick(m, "cdn", now.Add(2*time.Second)) }()
	}
	wg.Wait()
	for _, a := range attempts {
		if a == nil || a != attempts[0] || a.Route != "vps" || a.Reason != "replay" {
			t.Fatal("duplicate decision")
		}
	}
	if len(rt.active) != 1 || len(rt.replays) != 0 {
		t.Fatal("consumed retry")
	}
}
func TestRestartBriefState(t *testing.T) {
	for _, gap := range []int{20, 60, 61, 90, 181, 1801} {
		s, rt := routingTest(t)
		now := time.Now()
		m := mediaContext{identity{Node: 1, Device: "d", Item: "episode", Session: "one", network: "home", Variant: "main"}, "low"}
		rt.pick(m, "cdn", now.Add(-time.Second))
		rt.report(m.identity, observation{kind: "stop", failed: true}, now)
		recordLine(&rt.lines, "d2", "i2", "direct", true, now)
		k := healthKey{1, "home", "cdn", "low"}
		rt.lines.reserveProbe(k, now)
		mustOK(t, rt.checkpoint(context.Background(), now))
		// A pre-upgrade checkpoint may contain an unexpired fault hint.
		_, err := s.db.Exec(`UPDATE route_checkpoint SET state=json_set(state,'$.Retries',json_array(json_object(
 'Device','d','Item','episode','Source','cdn','Band','low','Network','home',
 'Evidence',json_set(json_extract(state,'$.Stops[0].Evidence'),'$.Until',?))))`, now.Add(3*time.Minute).Format(time.RFC3339Nano))
		mustOK(t, err)
		at := now.Add(time.Duration(gap) * time.Second)
		next, err := newRouter(s.db)
		mustOK(t, err)
		mustOK(t, next.restoreCheckpoint(at))
		if (len(next.replays) > 0) != (gap <= 60) || (next.lines.read(k, at) != nil) != (gap < 1800) || (next.lines.probes[k] > 0) != (gap < 120) {
			t.Fatal(gap, "expiry")
		}
		if gap < 180 {
			m.Session = "two"
			a, vps := next.pick(m, "cdn", at)
			if vps != (gap <= 60) || (a.Reason == "replay") != vps || a.previous.paired != vps || (a.previous.before != nil) != vps || a.QuickReplay != vps {
				t.Fatal(gap, a.summary)
			}
		}
		again, err := newRouter(s.db)
		mustOK(t, err)
		mustOK(t, again.restoreCheckpoint(at))
		if len(again.replays)+len(again.lines.samples) != 0 {
			t.Fatal("used checkpoint twice")
		}
	}
}
func TestCheckpointRemovedWithSource(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	recordLine(&rt.lines, "d", "i", "direct", true, now)
	mustOK(t, rt.checkpoint(context.Background(), now))
	_, err := s.db.Exec("UPDATE nodes SET target_url='https://new.test'")
	mustOK(t, err)
	next, err := newRouter(s.db)
	mustOK(t, err)
	mustOK(t, next.restoreCheckpoint(now))
	if len(next.lines.samples) != 0 {
		t.Fatal("different source")
	}
}
func TestLearningPruneWithGaps(t *testing.T) {
	s, rt := routingTest(t)
	_, err := s.db.Exec(`INSERT INTO route_days(rowid,k) VALUES(1,'first'),(900000,'last');
 WITH RECURSIVE gen(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM gen WHERE n<50001)
 INSERT INTO route_state(k) SELECT printf('k%d',n) FROM gen`)
	mustOK(t, err)
	mustOK(t, rt.pruneLearning(context.Background()))
	var count, days int
	mustOK(t, s.db.QueryRow("SELECT count(*),(SELECT count(*) FROM route_days) FROM route_state").Scan(&count, &days))
	if count != 50000 || days != 2 {
		t.Fatal(count, days)
	}
}

func TestSourceChangeOrdersSettlement(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	old, err := rt.capturePolicy(1, func() (bool, error) { return true, nil })
	mustOK(t, err)
	id := identity{Node: 1, Device: "d", Item: "old", Session: "s", epoch: old}
	a, _ := rt.pick(mediaContext{id, "low"}, "cdn", now)
	a.q.failed = true
	release := rt.guardChange(1)
	release(false)
	if old.retired {
		t.Fatal("rollback retired policy")
	}
	release = rt.guardChange(1)
	defer release(false)
	if rt.order(1).TryLock() {
		rt.order(1).Unlock()
		t.Fatal("missing settlement guard")
	}
	done := make(chan struct{})
	go func() { rt.finish(a, now); close(done) }()
	_, err = s.db.Exec("UPDATE nodes SET target_url='https://new.example.test' WHERE id=1")
	mustOK(t, err)
	release(true)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("blocked")
	}
	rt.report(id, observation{kind: "start"}, now)
	var rows int
	mustOK(t, s.db.QueryRow("SELECT (SELECT count(*) FROM playback_attempts)+(SELECT count(*) FROM route_state)+(SELECT count(*) FROM route_results)").Scan(&rows))
	if rows != 0 || !old.retired || len(rt.active) != 0 {
		t.Fatal(rows, old.retired, len(rt.active))
	}
}

func TestRollbackKeepsOnlyIndependentReplay(t *testing.T) {
	for _, gap := range []int{20, 92} {
		s, rt := routingTest(t)
		now := time.Now()
		m := mediaContext{identity{Node: 1, Device: "d", Item: "i", Session: "a", Variant: "v"}, "low"}
		a, _ := rt.pick(m, "src", now)
		_, err := s.db.Exec("CREATE TRIGGER reject_state BEFORE INSERT ON route_state BEGIN SELECT RAISE(ABORT,'test'); END")
		mustOK(t, err)
		rt.report(m.identity, observation{kind: "stop", failed: true}, now.Add(time.Second))
		var n int
		mustOK(t, s.db.QueryRow("select count(*) from playback_attempts").Scan(&n))
		if !rt.writeError.Load() || n != 0 || a.row != 0 || a.evidence.paired || rt.replays[a.replayKey()].row != 0 {
			t.Fatal("rollback leaked evidence")
		}
		m.Session = "b"
		b, vps := rt.pick(m, "src", now.Add(time.Duration(gap)*time.Second))
		if vps != (gap == 20) || b.previous.paired || b.Reason == "retry" {
			t.Fatal(gap, b.Reason)
		}
	}
}

func TestRelayActivityWithoutReports(t *testing.T) {
	for _, session := range []string{"s", ""} {
		_, rt := routingTest(t)
		now := time.Now()
		m := mediaContext{identity{Node: 1, Device: "d", Item: "i", Session: session, Variant: "v"}, "low"}
		a, _ := rt.pick(m, "src", now)
		a.Route = "vps"
		a.relayRequests = 1
		f := a.meter.begin(now, "bytes=0-")
		for i := 1; i <= 4; i++ {
			at := now.Add(time.Duration(i) * time.Minute)
			a.meter.writeFlow(f, at, 8192)
			rt.expireSessions(at.Add(time.Second))
			if a.retired || len(rt.active) != 1 {
				t.Fatal("active relay lost")
			}
		}
		b, via := rt.pick(m, "src", now.Add(245*time.Second))
		if b != a || !via {
			t.Fatal("range was routed again")
		}
		rt.expireSessions(now.Add(366 * time.Second))
		if !a.retired || len(rt.active) != 0 {
			t.Fatal("hung stream held slot")
		}
		a.meter.end(f)
	}
}

func TestCheckpointDeadline(t *testing.T) {
	for _, block := range []string{"stripe", "router", "database"} {
		t.Run(block, func(t *testing.T) {
			s, rt := routingTest(t)
			switch block {
			case "stripe":
				rt.stripes[12].Lock()
			case "router":
				rt.mu.Lock()
			case "database":
				s.db.SetMaxOpenConns(1)
				conn, err := s.db.Conn(context.Background())
				mustOK(t, err)
				defer conn.Close()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
			defer cancel()
			start := time.Now()
			err := rt.checkpoint(ctx, time.Now())
			if err != context.DeadlineExceeded || time.Since(start) > time.Second {
				t.Fatalf("blocked by %s: %v after %s", block, err, time.Since(start))
			}
			if block == "stripe" {
				rt.stripes[12].Unlock()
			}
			if block == "router" {
				rt.mu.Unlock()
			}
			for i := range rt.stripes {
				if !rt.stripes[i].TryLock() {
					t.Fatalf("stripe %d held", i)
				}
				rt.stripes[i].Unlock()
			}
			if !rt.mu.TryLock() {
				t.Fatal("router lock held")
			}
			rt.mu.Unlock()
		})
	}
}
