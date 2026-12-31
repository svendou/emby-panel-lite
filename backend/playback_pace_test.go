package main

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"
)

func paceReport(kind, client, reported string, position float64) observation {
	e := observation{kind: kind, client: client}
	e.readProgress(map[string]string{"positionticks": fmt.Sprint(int64(position * 1e7)), "playbackrate": reported})
	return e
}

func TestPlaybackPaceClients(t *testing.T) {
	for _, client := range []string{"SenPlayer", "网易爆米花"} {
		dt := 10
		if client == "SenPlayer" {
			dt = 20
		}
		for _, rate := range []float64{1.25, 1.5, 1.75, 2, 2.5, 3, 4} {
			for _, reported := range []string{"", "1", fmt.Sprint(rate)} {
				t.Run(fmt.Sprintf("%s/%g/%s", client, rate, reported), func(t *testing.T) {
					a := attempt{summary: summary{Route: "direct", Client: client}, id: identity{Item: "episode"}, rules: rulesFor("low")}
					var diag observedSession
					at := time.Now()
					a.q.duration = rate * float64(10*dt)
					a.q.update(paceReport("start", client, reported, 0), at)
					for i := 1; i <= 10; i++ {
						tm := at.Add(time.Duration(i*dt) * time.Second)
						e := paceReport("progress", client, reported, float64(dt*i)*rate)
						a.q.update(e, tm)
						diag.progress(e, tm)
						if i == 1 && reported != fmt.Sprint(rate) && a.q.samples != 0 {
							t.Fatal("single jump counted")
						}
					}
					a.stopped = true
					v := a.display(at.Add(time.Duration(10*dt)*time.Second), true)
					if v.Covered != v.Duration || !v.Completed || v.PlaybackRate != rate || v.RateInferred != (reported != fmt.Sprint(rate)) || v.Seconds != float64(dt*10) || v.Samples != 10 || v.SeekSamples != 0 || v.Status != "healthy" || v.Ratio != 1 || diag.Samples != 9 || diag.Ratio != 1 {
						t.Fatal(v, diag)
					}
				})
			}
		}
	}
}

func TestPlaybackPaceSwitchAndStall(t *testing.T) {
	var q quality
	now := time.Now()
	for i, pos := range []float64{0, 40, 80, 120, 140, 160, 180, 240, 300, 300, 300} {
		kind := "progress"
		if i == 0 {
			kind = "start"
		}
		q.update(paceReport(kind, "SenPlayer", "1", pos), now.Add(time.Duration(20*i)*time.Second))
		if i == 6 && (q.pace.speed(1) != 1 || q.covered != 180 || q.stalls != 0) {
			t.Fatal(q)
		}
	}
	if !q.stalled || q.pace.speed(1) != 3 || q.stalls != 1 || q.covered != 300 {
		t.Fatal(q)
	}
}

func TestPlaybackPaceDiscontinuities(t *testing.T) {
	for _, tc := range []string{"pause", "seek", "missing", "control", "rate", "gap", "backward", "jump", "single"} {
		t.Run(tc, func(t *testing.T) {
			var q quality
			now := time.Now()
			q.update(paceReport("start", "网易爆米花", "", 0), now)
			q.update(paceReport("progress", "网易爆米花", "", 20), now.Add(10*time.Second))
			e := paceReport("progress", "网易爆米花", "", 40)
			at := now.Add(20 * time.Second)
			switch tc {
			case "pause":
				e.paused = true
			case "seek":
				e.seek = true
			case "missing":
				e.valid = false
			case "control":
				e.skip = true
			case "rate":
				e.rate = 2
			case "gap":
				at = at.Add(100 * time.Second)
			case "backward":
				e.position = 0
			case "jump":
				e.position = 900
			case "single":
				e.position = 30
			}
			q.update(e, at)
			if q.pace.inferred > 1 || q.covered > 10 || q.samples > 1 {
				t.Fatal(q)
			}
		})
	}
}

func TestPlaybackMissingStart(t *testing.T) {
	_, rt := routingTest(t)
	m := replayMedia()
	now := time.Now()
	a, _ := rt.pick(m, "cdn", now)
	for i := 0; i < 5; i++ {
		at := now.Add(time.Duration(i*20) * time.Second)
		rt.report(m.identity, paceReport("progress", "SenPlayer", "", 300+float64(40*i)), at)
		if i == 0 && !a.q.started.IsZero() {
			t.Fatal("single report confirmed start")
		}
	}
	v := a.display(now.Add(80*time.Second), false)
	if v.Phase != "playing" || v.Covered != 160 || v.Seconds != 80 || v.PlaybackRate != 2 {
		t.Fatal(v)
	}
}

func TestPlaybackEpisodeHandoff(t *testing.T) {
	for _, client := range []string{"SenPlayer", "网易爆米花"} {
		for _, mode := range []string{"switch", "complete", "late_stop", "unrelated", "other_device", "prefetch", "same_episode"} {
			t.Run(client+"/"+mode, func(t *testing.T) {
				_, rt := routingTest(t)
				start := time.Now().Add(-time.Hour)
				m := replayMedia()
				m.duration = 600
				if mode == "complete" {
					m.duration = 240
				}
				a, _ := rt.pick(m, "cdn", start)
				rt.report(m.identity, paceReport("start", client, "", 0), start)
				end := start.Add(120 * time.Second)
				for sec := 10; sec <= 120; sec += 10 {
					rt.report(m.identity, paceReport("progress", client, "", float64(sec*2)), start.Add(time.Duration(sec)*time.Second))
				}
				first := m.identity
				if mode != "late_stop" {
					rt.report(first, observation{kind: "stop"}, end)
				}
				if mode != "same_episode" {
					m.Item = "next"
				}
				m.Session = "next"
				if mode == "other_device" {
					m.Device = "TV"
				}
				at := end.Add(3 * time.Second)
				if mode == "unrelated" {
					at = end.Add(90 * time.Second)
				}
				b, vps := rt.pick(m, "cdn", at)
				if b.QuickReplay != (mode == "same_episode") || vps != b.QuickReplay {
					t.Fatal(b.summary)
				}
				if mode == "late_stop" {
					rt.report(first, observation{kind: "stop"}, at.Add(time.Second))
				}
				check := func(want string) {
					t.Helper()
					var body struct{ Recent []summary }
					mustOK(t, json.Unmarshal([]byte(request(t, rt.api, "GET", "/api/routing", "", 200)), &body))
					for _, r := range body.Recent {
						if r.At == a.At {
							if r.Phase != want || r.Score < 90 || r.Covered != 240 || math.Abs(r.Ratio-1) > .001 {
								t.Fatal(want, r)
							}
							return
						}
					}
					t.Fatal("missing playback")
				}
				want := "stopped"
				if mode == "complete" {
					want = "completed"
				}
				check(want)
				if mode == "switch" {
					for i := 0; i < 25; i++ {
						mustOK(t, rt.saveObservation(summary{Node: 1, Device: m.Device, Phase: "request", LogOnly: true}, end.Add(time.Second)))
					}
					check(want)
				}
				if mode == "prefetch" {
					return
				}
				rt.report(m.identity, paceReport("start", client, "1", 0), at)
				for i := 1; i <= 5; i++ {
					rt.report(m.identity, paceReport("progress", client, "1", float64(i*20)), at.Add(time.Duration(i*10)*time.Second))
				}
				if mode == "switch" || mode == "late_stop" {
					want = "switched"
				}
				check(want)
				rt.report(m.identity, observation{kind: "stop"}, at.Add(51*time.Second))
				check(want)
			})
		}
	}
}

func TestPlaybackPaceReset(t *testing.T) {
	for _, tc := range []string{"start", "pause", "rewind"} {
		var q quality
		var d observedSession
		now := time.Now()
		for i := 0; i <= 2; i++ {
			e := paceReport("progress", "SenPlayer", "1", float64(i*20))
			when := now.Add(time.Duration(i*10) * time.Second)
			q.update(e, when)
			d.progress(e, when)
		}
		if q.pace.inferred != 2 || d.pace.inferred != 2 {
			t.Fatal("missing 2x")
		}
		e := paceReport("start", "SenPlayer", "1.5", 40)
		if tc == "pause" {
			e.paused = true
		}
		if tc == "rewind" {
			e = paceReport("progress", "SenPlayer", "1", 0)
			d.progress(e, now.Add(21*time.Second))
			if d.pace.inferred != 0 {
				t.Fatal("diagnostic rewind")
			}
		}
		q.update(e, now.Add(21*time.Second))
		if q.pace.inferred != 0 || q.covered != 40 {
			t.Fatal(tc, q)
		}
	}
}

func TestPlaybackPaceInvalidReport(t *testing.T) {
	for _, raw := range []string{"NaN", "-Inf", "+Inf", "0", "10", "bad"} {
		e := paceReport("progress", "网易爆米花", raw, 1)
		var d playbackDiagnostics
		d.active.Store(1)
		d.until = time.Now().Add(time.Minute)
		e.generation, e.node, e.device, e.item = 1, 1, 1, 1
		s := d.record(e, time.Now())
		if e.valid || s.Speed != 0 {
			t.Fatal(raw, e, s)
		}
		_, err := json.Marshal(s.playbackStats)
		mustOK(t, err)
	}
}

func TestPlaybackCoverageBackfill(t *testing.T) {
	var q quality
	q.duration = 100
	q.credit(0, 20)
	q.credit(80, 100)
	q.credit(5, 15)
	if q.covered != 40 {
		t.Fatal(q.covered)
	}
	q.credit(20, 60)
	q.credit(40, 105)
	if q.covered != 100 || len(q.watched) != 1 {
		t.Fatal(q)
	}
	q = quality{}
	for i := 0; i < 500; i++ {
		q.credit(float64(2*i), float64(2*i+1))
	}
	if len(q.watched) > maxWatchedSpans || q.covered > maxWatchedSpans {
		t.Fatal(q.covered)
	}
}

func TestPlaybackPaceSparseSenPlayer(t *testing.T) {
	var q quality
	var diag observedSession
	start := time.Now()
	q.update(paceReport("start", "SenPlayer", "", 0), start)
	for _, second := range []int{15, 25, 45, 65, 85, 95, 115, 125, 135} {
		pos := second * 2
		if second > 65 {
			pos = 130 + second - 65
		}
		e := paceReport("progress", "SenPlayer", "", float64(pos))
		tm := start.Add(time.Duration(second) * time.Second)
		q.update(e, tm)
		diag.progress(e, tm)
	}
	if q.samples != 9 || q.covered != 200 || q.smooth() != 1 || q.stalls != 0 || diag.Samples != 8 || diag.Ratio != 1 {
		t.Fatal(q, diag)
	}
}
