package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func pausedPlayer(t *testing.T, client string, relay bool) (*Server, *router, mediaContext, time.Time) {
	t.Helper()
	s, rt := routingTest(t)
	epoch, err := rt.capturePolicy(1, func() (bool, error) { return true, nil })
	mustOK(t, err)
	id := rt.identify(1, map[string]string{"deviceid": "private-device", "itemid": "private-item", "playsessionid": "private-session", "mediasourceid": "private-version"}, epoch)
	id.network = rt.networkKey("192.0.2.3")
	id.duration, id.target, id.fps = 240, 9, 24
	if relay {
		_, err = s.db.Exec("INSERT INTO route_devices(node,device,alias,mode) VALUES(1,?,'','vps')", id.Device)
		mustOK(t, err)
	}
	m := mediaContext{id, "low"}
	start := time.Now().UTC().Truncate(time.Second).Add(-12 * time.Minute)
	a, via := rt.pick(m, "cdn", start)
	if via != relay {
		t.Fatal(a.summary)
	}
	if relay {
		a.meter.add(start, 8192)
	}
	rt.recordUsage(id, smart, observation{kind: "stream", client: client}, a.Route, start)
	for i := 0; i <= 6; i++ {
		kind := "progress"
		if i == 0 {
			kind = "start"
		}
		e := paceReport(kind, client, "1", float64(20*i))
		at := start.Add(time.Duration(i) * 10 * time.Second)
		rt.report(id, e, at)
		rt.recordUsage(id, smart, e, "", at)
	}
	pause := start.Add(61 * time.Second)
	e := paceReport("progress", client, "1", 120)
	e.paused = true
	rt.report(id, e, pause)
	rt.recordUsage(id, smart, e, "", pause)
	if !a.q.paused || a.q.covered != 120 || a.q.seconds != 60 {
		t.Fatal(a.current())
	}
	return s, rt, m, pause
}

func restartPlayer(t *testing.T, rt *router, at time.Time) *router {
	t.Helper()
	mustOK(t, rt.checkpoint(context.Background(), at))
	var state string
	mustOK(t, rt.db.QueryRow("SELECT coalesce(group_concat(state),'') FROM route_checkpoint").Scan(&state))
	if strings.Contains(state, "private-") || strings.Contains(state, rt.hash("private-session")) || strings.Contains(state, "192.0.2.3") {
		t.Fatal("sensitive playback data in checkpoint")
	}
	next, err := newRouter(rt.db)
	mustOK(t, err)
	mustOK(t, next.restoreCheckpoint(at.Add(time.Second)))
	return next
}

func TestPauseResumeAfterRestart(t *testing.T) {
	for _, client := range []string{"SenPlayer", "网易爆米花"} {
		for _, route := range []string{"direct", "vps"} {
			t.Run(client+"/"+route, func(t *testing.T) {
				s, rt, m, pause := pausedPlayer(t, client, route == "vps")
				before := rt.active[0].current()
				next := restartPlayer(t, rt, pause.Add(9*time.Second))
				if len(next.active) != 0 || len(next.pauses) != 1 || len(next.replays) != 0 {
					t.Fatal("restart manufactured playback")
				}
				next = restartPlayer(t, next, pause.Add(12*time.Second))
				epoch, err := next.capturePolicy(1, func() (bool, error) { return true, nil })
				mustOK(t, err)
				m.epoch = epoch
				// A cached direct link sends only reports. A relay may reopen the media first.
				resume := pause.Add(23 * time.Second)
				if route == "vps" {
					resume = pause.Add(5 * time.Minute)
					a, via := next.pick(mediaContext{identity: m.identity}, "cdn", resume)
					if !via || a.meter.written() != 8192 || !a.q.paused || a.q.covered != 120 {
						t.Fatal(a.summary)
					}
					a.meter.add(resume, 1024)
				}
				for i := 0; i <= 6; i++ {
					at := resume.Add(time.Duration(i) * 10 * time.Second)
					e := paceReport("progress", client, "1", float64(120+i*20))
					next.report(m.identity, e, at)
					next.recordUsage(m.identity, smart, e, "", at)
					if len(next.active) != 1 || len(next.pauses) != 0 {
						t.Fatal("not consumed once")
					}
					a := next.active[0]
					if a.Route != route || a.q.paused || a.Band != "low" || a.TargetMbps != 9 || a.FrameRate != 24 || a.Decision == nil || a.QuickReplay || a.At != pause.Unix()-61 || a.q.stalls != 0 || i == 0 && a.q.seconds != 60 {
						t.Fatal(a.current())
					}
				}
				stop := resume.Add(61 * time.Second)
				e := paceReport("stop", client, "1", 240)
				next.report(m.identity, e, stop)
				next.recordUsage(m.identity, smart, e, "", stop)
				var raw string
				var count int
				mustOK(t, s.db.QueryRow("SELECT count(*),summary FROM playback_attempts").Scan(&count, &raw))
				var v summary
				mustOK(t, json.Unmarshal([]byte(raw), &v))
				if count != 1 || !v.Completed || v.Route != route || v.LogOnly || v.Provisional || v.Score != before.Score || v.Startup != before.Startup || v.Seconds != 120 || v.Covered != 240 || v.PlaybackRate != 2 || !v.RateInferred || v.Samples != 12 || v.Stalls != 0 {
					t.Fatal(count, v)
				}
				var state, line string
				var at int64
				mustOK(t, s.db.QueryRow("SELECT count(*),at,route,state FROM playback_usage").Scan(&count, &at, &line, &state))
				if count != 1 || state != "stopped" || line != route || at != v.At {
					t.Fatal(count, state, line, at)
				}
				mustOK(t, s.db.QueryRow("SELECT count(*) FROM route_results").Scan(&count))
				if count != 1 {
					t.Fatal("learning missing or duplicated", count)
				}
			})
		}
	}
}

func TestPauseResumeRejectsUnrelatedPlayback(t *testing.T) {
	for _, kind := range []string{"node", "device", "item", "session", "absent", "variant", "network", "source", "band", "metadata", "expiry", "reset", "disabled", "target", "zone"} {
		t.Run(kind, func(t *testing.T) {
			s, rt, m, at := pausedPlayer(t, "SenPlayer", false)
			mustOK(t, rt.checkpoint(context.Background(), at))
			now := at.Add(time.Minute)
			source := "cdn"
			var err error
			switch kind {
			case "device":
				m.Device = "other"
			case "node":
				m.Node = 2
			case "item":
				m.Item = "other"
			case "session":
				m.Session = "other"
			case "absent":
				m.Session = ""
			case "variant":
				m.Variant = "other"
			case "network":
				m.network = "other"
			case "source":
				source = "other"
			case "band":
				m.Band = "high"
			case "expiry":
				now = at.Add(pauseLifetime)
			case "disabled":
				_, err = s.db.Exec("UPDATE nodes SET enabled=0")
			case "target":
				_, err = s.db.Exec("UPDATE nodes SET target_url='https://other.example.test'")
			case "zone":
				_, err = s.db.Exec("UPDATE route_checkpoint SET state=json_set(state,'$.Zone','other')")
			}
			mustOK(t, err)
			next, err := newRouter(s.db)
			mustOK(t, err)
			mustOK(t, next.restoreCheckpoint(at.Add(time.Second)))
			if kind == "metadata" {
				next.metadata[m.identity] = hint{band: "high", until: now.Add(time.Minute)}
			}
			if kind == "reset" {
				mustOK(t, next.reset(1, m.Device))
			}
			if kind == "band" || kind == "source" {
				a, _ := next.pick(m, source, now)
				if a.q.covered != 0 || a.At != now.Unix() {
					t.Fatal(a.summary)
				}
			} else {
				next.report(m.identity, paceReport("progress", "SenPlayer", "1", 120), now)
				if len(next.active) != 1 || next.active[0].Route != "" || next.active[0].q.covered != 0 {
					t.Fatal("unrelated session restored")
				}
			}
			again, err := newRouter(s.db)
			mustOK(t, err)
			mustOK(t, again.restoreCheckpoint(now))
			if len(again.pauses) != 0 {
				t.Fatal("checkpoint consumed twice")
			}
		})
	}
}

func TestPauseResumeOverlapAndReplay(t *testing.T) {
	_, rt, m, at := pausedPlayer(t, "SenPlayer", false)
	next := restartPlayer(t, rt, at)
	t0 := at.Add(5 * time.Minute)
	for i := 0; i <= 5; i++ {
		next.report(m.identity, paceReport("progress", "SenPlayer", "1", float64(80+20*i)), t0.Add(time.Duration(i)*10*time.Second))
	}
	a := next.active[0]
	if a.q.covered != 180 || a.q.seconds != 110 || a.QuickReplay || a.q.stalls != 0 {
		t.Fatal(a.current())
	}
	end := t0.Add(time.Minute)
	next.report(m.identity, paceReport("stop", "SenPlayer", "1", 180), end)
	m.Session = "replay"
	b, via := next.pick(m, "cdn", end.Add(time.Minute))
	if !via || !b.QuickReplay || b.Reason != "replay" || b.ReplaySeconds != 60 || !b.previous.paired {
		t.Fatal(b.summary)
	}
}

func TestPauseResumeCachedHTTP(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			if r.URL.Query().Get("reject") == "1" {
				w.WriteHeader(403)
				return
			}
			w.WriteHeader(204)
			return
		}
		http.Redirect(w, r, "https://cdn.example.test/stream?key=secret-key", 302)
	}, nil)
	var err error
	s.smart, err = newRouter(s.db)
	mustOK(t, err)
	_, err = s.db.Exec("UPDATE node_entries SET full_proxy=0,policy='smart' WHERE node_id=1")
	mustOK(t, err)
	const base = "https://nabcdef1.example.test/"
	const playing = base + "Sessions/Playing"
	const fields = `{"DeviceId":"private-phone","ItemId":"42","PlaySessionId":"private-session","PositionTicks":100000000,"IsPaused":`
	getMedia(t, s, base+"Videos/42/stream?PlaySessionId=private-session&DeviceId=private-phone&X-Emby-Client=SenPlayer", "bytes=0-4095", 302)
	request(t, s.fixtureMedia, "POST", playing, fields+"false}", 204)
	request(t, s.fixtureMedia, "POST", playing+"/Progress", fields+"true}", 204)
	original := s.smart.active[0]
	mustOK(t, s.smart.checkpoint(context.Background(), time.Now()))
	s.smart, err = newRouter(s.db)
	mustOK(t, err)
	mustOK(t, s.smart.restoreCheckpoint(time.Now()))
	request(t, s.fixtureMedia, "POST", playing+"/Progress?reject=1", fields+"false}", 403)
	if len(s.smart.pauses) != 1 || len(s.smart.active) != 0 {
		t.Fatal("rejected report consumed a pause")
	}
	request(t, s.fixtureMedia, "POST", playing+"/Progress", fields+"false}", 204)
	if len(s.smart.active) != 1 {
		t.Fatal("play not resumed")
	}
	a := s.smart.active[0]
	if a.Route != "direct" || a.q.paused || !a.q.started.Equal(original.q.started) || a.key != original.key || a.Client != "SenPlayer" {
		t.Fatal(a.summary)
	}
	var count int
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM playback_usage WHERE state='playing' AND route='direct'").Scan(&count))
	if count != 1 {
		t.Fatal("missing original usage row")
	}
	request(t, s.fixtureMedia, "POST", playing+"/Stopped", fields+"false}", 204)
	mustOK(t, s.db.QueryRow("SELECT count(*) FROM playback_usage").Scan(&count))
	if count != 1 || len(s.smart.active) != 0 {
		t.Fatal("duplicate usage or ghost session")
	}
}

func TestPauseResumePlaceholder(t *testing.T) {
	for _, kind := range []string{"progress", "stream"} {
		t.Run(kind, func(t *testing.T) {
			s, rt, m, at := pausedPlayer(t, "SenPlayer", false)
			next := restartPlayer(t, rt, at)
			epoch, err := next.capturePolicy(1, func() (bool, error) { return true, nil })
			mustOK(t, err)
			m.epoch = epoch
			originalStart := next.pauses[0].Play.At
			partial := m.identity
			partial.Session = ""
			first := paceReport(kind, "SenPlayer", "1", 120)
			at = at.Add(30 * time.Second)
			next.report(partial, first, at)
			line := ""
			if kind == "stream" {
				line = "vps"
			}
			next.recordUsage(partial, smart, first, line, at)
			if len(next.active) != 1 || next.active[0].Route != "" {
				t.Fatal("incomplete report inherited route")
			}
			at = at.Add(10 * time.Second)
			progress := paceReport("progress", "SenPlayer", "1", 140)
			next.report(m.identity, progress, at)
			next.recordUsage(m.identity, smart, progress, "", at)
			if len(next.active) != 1 || len(next.pauses) != 0 || next.active[0].Route != "direct" || next.active[0].q.covered != 120 {
				t.Fatal("placeholder masked resume")
			}
			stop := paceReport("stop", "SenPlayer", "1", 140)
			next.report(m.identity, stop, at.Add(time.Second))
			next.recordUsage(m.identity, smart, stop, "", at.Add(time.Second))
			var n int
			var route, state string
			var started int64
			mustOK(t, s.db.QueryRow("SELECT count(*),route,state,at FROM playback_usage").Scan(&n, &route, &state, &started))
			if n != 1 || route != "direct" || state != "stopped" || started != originalStart {
				t.Fatal(n, route)
			}
		})
	}
}

func TestPauseResumeLateConflictOrIdle(t *testing.T) {
	for _, kind := range []string{"source", "variant", "network", "band", "idle"} {
		t.Run(kind, func(t *testing.T) {
			s, rt, m, at := pausedPlayer(t, "SenPlayer", false)
			next := restartPlayer(t, rt, at)
			at = at.Add(23 * time.Second)
			next.report(m.identity, paceReport("progress", "SenPlayer", "1", 120), at)
			old := next.active[0]
			if !old.resumed {
				t.Fatal("not resumed")
			}
			switch kind {
			case "idle":
				next.expire(at.Add(3 * time.Minute))
			case "network", "variant":
				if kind == "variant" {
					m.Variant = "changed"
				} else {
					m.network = "changed"
				}
				next.report(m.identity, paceReport("progress", "SenPlayer", "1", 140), at.Add(10*time.Second))
				if next.active[0].Route != "" {
					t.Fatal("retained conflicting route")
				}
			default:
				source := "cdn"
				if kind == "source" {
					source = "new"
				} else {
					m.Band = "high"
				}
				b, _ := next.pick(m, source, at.Add(time.Second))
				if b == old || b.Source != source || b.Band != m.Band || b.q.covered != 0 {
					t.Fatal("retained conflicting media")
				}
			}
			var n int
			mustOK(t, s.db.QueryRow("SELECT (SELECT count(*) FROM route_results)+(SELECT count(*) FROM route_days)+(SELECT count(*) FROM playback_attempts WHERE coalesce(summary->>'LogOnly',0)=0)").Scan(&n))
			if !old.retired || n != 0 || len(next.replays) != 0 {
				t.Fatal("unconfirmed resume trained or armed replay")
			}
		})
	}
}

func TestPauseResumeBoundaries(t *testing.T) {
	s, rt, m, at := pausedPlayer(t, "SenPlayer", false)
	late := paceReport("progress", "SenPlayer", "1", 120)
	rt.report(m.identity, late, at.Add(-time.Millisecond))
	rt.recordUsage(m.identity, smart, late, "", at.Add(-time.Millisecond))
	next := restartPlayer(t, rt, at)
	if len(next.pauses) != 1 || next.pauses[0].UsageID == 0 {
		t.Fatal("late progress erased paused state")
	}
	epoch, err := next.capturePolicy(1, func() (bool, error) { return true, nil })
	mustOK(t, err)
	m.epoch = epoch
	for i := 0; i < maxActive; i++ {
		next.active = append(next.active, &attempt{summary: summary{Node: 2}, last: at, locked: at.Add(time.Minute)})
	}
	next.report(m.identity, late, at.Add(10*time.Second))
	if len(next.pauses) != 1 {
		t.Fatal("capacity consumed valid pause")
	}
	next.active = nil
	a, _ := next.pick(m, "cdn", at.Add(20*time.Second))
	if !a.resumed || !a.q.paused {
		t.Fatal("media request lost paused state")
	}
	stop := paceReport("stop", "SenPlayer", "1", 120)
	when := at.Add(pauseLifetime - time.Second)
	next.report(m.identity, stop, when)
	next.recordUsage(m.identity, smart, stop, "", when)
	var n int
	var state string
	mustOK(t, s.db.QueryRow("SELECT count(*),state FROM playback_usage").Scan(&n, &state))
	if n != 1 || state != "stopped" {
		t.Fatal(n, state)
	}
}
