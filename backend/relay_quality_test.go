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
	a.meter.begin(now.Add(-11*time.Second), "bytes=0-")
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
	a.meter.end()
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
		d.begin(now, h)
		d.end()
	}
	if n, _, _ := d.signals(now, 0); n != 0 {
		t.Fatal(n)
	}
	for i := 0; i < 4; i++ {
		d.begin(now, "bytes=32768-")
		d.end()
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
