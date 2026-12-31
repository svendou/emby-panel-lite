package main

import (
	"testing"
	"time"
)

func TestSeekPercentile(t *testing.T) {
	var q quality
	for _, s := range []float64{4, 5, 5, 16} {
		q.recordSeek(s)
	}
	if q.seek != 5 {
		t.Fatal(q.seek)
	}
	for i := 0; i < 32; i++ {
		q.recordSeek(7)
	}
	if q.seek != 7 || q.seekCount != 36 {
		t.Fatal(q.seek)
	}
}
func TestRelayEvidence(t *testing.T) {
	now := time.Now()
	a := &attempt{summary: summary{Route: "vps", TargetMbps: 20}, rules: rulesFor("low")}
	flow := a.meter.begin(now.Add(-11*time.Second), "bytes=0-")
	for i := 0; i < 10; i++ {
		a.meter.add(now.Add(time.Duration(-i)*time.Second), 125000)
	}
	if v := a.display(now, false); !v.SlowRelay || v.RelaySignal != "" {
		t.Fatal(v)
	}
	a.q.severeSeconds = 10
	if v := a.display(now, false); v.RelaySignal != "slow" || !v.Provisional || v.Phase != "stall" {
		t.Fatal(v)
	}
	a.q.paused = true
	if v := a.display(now, false); v.RelaySignal != "" {
		t.Fatal(v)
	}
	a.q.paused = false
	a.meter.end(flow)
	if v := a.display(now, false); v.SlowRelay || v.RelaySignal != "" {
		t.Fatal(v)
	}
	a.FirstByteMS = 16001
	if v := a.display(now, false); v.RelaySignal != "startup" {
		t.Fatal(v)
	}
	a.q.seconds = 40
	if v := a.display(now, false); v.RelaySignal != "" {
		t.Fatal(v)
	}
	a.meter.begin(now, "")
	a.meter.add(now, 1024*1024)
	if _, _, low := a.meter.signals(now.Add(12*time.Second), 20); low {
		t.Fatal("idle prefetch marked slow")
	}
}
func TestRangeDiscontinuities(t *testing.T) {
	now := time.Now()
	var d delivery
	for _, h := range []string{"bytes=0-4095", "bytes=4096-8191", "bytes=8192-", "bytes=16384-", "bytes=0-1", "bytes=0-9000,9001-"} {
		d.end(d.begin(now, h))
	}
	if n, _, _ := d.signals(now, 0); n != 0 {
		t.Fatal(n)
	}
	for i := 0; i < 4; i++ {
		d.end(d.begin(now, "bytes=32768-"))
	}
	if n, frequent, _ := d.signals(now, 0); n != 3 || !frequent {
		t.Fatal(n, frequent)
	}
	if _, frequent, _ := d.signals(now.Add(31*time.Second), 0); frequent {
		t.Fatal("expired")
	}
	d.interrupt(now)
	d.begin(now, "bytes=0-")
	if n, frequent, _ := d.signals(now, 0); n != 3 || frequent {
		t.Fatal("seek")
	}
}

func TestRelayWarningKeepsFormalScore(t *testing.T) {
	s, rt := routingTest(t)
	now := time.Now()
	a, _ := rt.pick(mediaContext{identity{Node: 1, Device: "d", Item: "item", Session: "s", target: 20}, "low"}, "src", now)
	a.Route = "vps"
	a.previous = replayEvidence{paired: true, score: 75}
	a.PreviousScore = &a.previous.score
	for i := 0; i <= 24; i++ {
		kind := "progress"
		if i == 0 {
			kind = "start"
		}
		a.q.update(observation{kind: kind, valid: true, rate: 1, position: float64(min(i, 23) * 10)}, now.Add(time.Duration(i)*10*time.Second))
	}
	end := now.Add(240 * time.Second)
	a.meter.begin(end.Add(-11*time.Second), "bytes=0-")
	for i := 0; i < 10; i++ {
		a.meter.add(end.Add(-time.Duration(i)*time.Second), 125000)
	}
	a.stopped = true
	v := a.display(end, true)
	if v.Status != "suspected_stall" || v.Confidence != "high" || v.Provisional || v.Score != a.current().Score || v.Severe {
		t.Fatal(v)
	}
	rt.finish(a, end)
	var score int
	var grade string
	mustOK(t, s.db.QueryRow("SELECT score,grade FROM route_results").Scan(&score, &grade))
	st := rt.load(a.key)
	if score != v.Score || grade == "insufficient" || grade == "" || st.stats("vps", end).Count != 1 || st.BothUntil <= end.Unix() {
		t.Fatal(score, grade, st)
	}
}

func TestOverlappingRangeReplacement(t *testing.T) {
	for _, scenario := range []string{"idle", "live", "forward", "seek", "pause"} {
		t.Run(scenario, func(t *testing.T) {
			now := time.Now()
			a := &attempt{summary: summary{Route: "vps"}, rules: rulesFor("low")}
			d := &a.meter
			prev := d.begin(now, "bytes=65536-")
			for i := 1; i <= 3; i++ {
				at := now.Add(time.Duration(i) * 3 * time.Second)
				if scenario == "live" {
					d.writeFlow(prev, at.Add(-time.Second), 1024)
				}
				if scenario == "seek" {
					d.interrupt(at)
				}
				h := "bytes=65536-"
				if scenario == "forward" {
					h = "bytes=131072-"
				}
				next := d.begin(at, h)
				d.end(prev)
				prev = next
			}
			n, frequent, _ := d.signals(now.Add(10*time.Second), 0)
			if (scenario == "idle" || scenario == "pause") != frequent || frequent && n != 3 {
				t.Fatal(n, frequent)
			}
			if v := a.display(now.Add(10*time.Second), false); v.RelaySignal != "" {
				t.Fatal("healthy progress flagged")
			}
			a.q = quality{samples: 24, seconds: 240, expected: 240, advance: 225, positive: true, earlyStall: true, severeSeconds: 15, paused: scenario == "pause"}
			a.q.window[0] = interval{35, 50}
			v := a.display(now.Add(10*time.Second), true)
			if scenario == "idle" {
				if v.Status != "degraded" || v.Score > 50 || v.Provisional || v.RelaySignal != "reconnect" {
					t.Fatal(v)
				}
				a.stopped = true
				a.previous = replayEvidence{paired: true, score: 60}
				a.PreviousScore = &a.previous.score
				if a.evaluate(v).Grade != "failed" {
					t.Fatal("missing failure")
				}
			} else if v.RelaySignal != "" {
				t.Fatal(v)
			}
			d.end(prev)
			if len(d.tracker.flows) != 0 || d.tracker.active != 0 {
				t.Fatal("leaked flow")
			}
		})
	}
}
