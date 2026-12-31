package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestReplayAfterExit(t *testing.T) {
	for _, tc := range []struct {
		change string
		gap    time.Duration
		want   bool
	}{
		{"high-score", 51 * time.Second, true}, {"no-samples", 9 * time.Second, true},
		{"boundary", 60 * time.Second, true}, {"expired", 60*time.Second + 1, false},
		{"new-source", 25 * time.Second, false}, {"new-band", 15 * time.Second, false},
		{"other-node", time.Second, false}, {"other-device", time.Second, false},
		{"next-episode", time.Second, false}, {"reset", time.Second, false},
		{"missing-stop", time.Second, false}, {"pause", time.Second, false},
	} {
		t.Run(tc.change, func(t *testing.T) {
			_, rt := routingTest(t)
			now := time.Now()
			m := mediaContext{identity{Node: 1, Device: "device", Item: "episode", Session: "one"}, "medium"}
			a, _ := rt.pick(m, "cdn", now)
			rt.report(m.identity, observation{kind: "start", rate: 1, valid: true}, now)
			stop := now.Add(6 * time.Second)
			if tc.change != "no-samples" {
				for n := 10; n <= 100; n += 10 {
					stop = now.Add(time.Duration(n) * time.Second)
					rt.report(m.identity, observation{kind: "progress", valid: true, rate: 1, position: float64(n)}, stop)
				}
				if v := a.current(); v.Score < 90 {
					t.Fatal(v)
				}
			}
			switch tc.change {
			case "pause":
				rt.report(m.identity, observation{kind: "progress", paused: true}, stop)
			case "missing-stop":
			default:
				rt.report(m.identity, observation{kind: "stop"}, stop)
			}
			src := "cdn"
			m.Session = "two"
			switch tc.change {
			case "other-node":
				m.Node = 2
			case "other-device":
				m.Device = "another"
			case "next-episode":
				m.Item = "another"
			case "new-source":
				src = "elsewhere"
			case "new-band":
				m.Band = "high"
			case "reset":
				mustOK(t, rt.reset(1, "device"))
			}
			again := stop.Add(tc.gap)
			rt.expire(again)
			b, vps := rt.pick(m, src, again)
			if vps != tc.want || b.QuickReplay != tc.want || tc.want && b.Reason != "replay" {
				t.Fatal(b)
			}
			c, vps := rt.pick(m, src, again.Add(time.Second))
			if c != b || vps != tc.want {
				t.Fatal("range changed route")
			}
		})
	}
}

func TestLoadingStallWeight(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Now()
	m := mediaContext{identity{Node: 1, Device: "d", Item: "movie", Session: "first"}, "medium"}
	a, _ := rt.pick(m, "cdn", now)
	rt.report(m.identity, observation{kind: "start"}, now)
	if a.display(now, false).Score >= 0 || a.display(now.Add(loadingGrace), false).Status != loadingStatus {
		t.Fatal("invalid live state")
	}
	rt.report(m.identity, observation{kind: "stop"}, now.Add(loadingGrace))
	st := rt.load(a.key)
	if st.Total != 1 || st.Weight != 0.25 || st.Decayed != 0.25 || st.Failures != 0 || st.Risk {
		t.Fatal(st)
	}
	var rows struct{ Recent []summary }
	raw := request(t, rt.api, "GET", "/api/routing", "", 200)
	mustOK(t, json.Unmarshal([]byte(raw), &rows))
	if len(rows.Recent) != 1 || rows.Recent[0].Score != 20 || rows.Recent[0].Status != loadingStatus || !rows.Recent[0].Provisional {
		t.Fatal(raw)
	}
	legacy := estimate{Status: "unknown", Score: -1}
	legacy.restoreReference()
	if legacy.Status != loadingStatus || legacy.Score != 20 {
		t.Fatal(legacy)
	}
	for _, e := range []observation{{kind: "progress", paused: true}, {kind: "progress", seek: true}} {
		a := attempt{summary: summary{Route: "direct"}}
		a.q.update(observation{kind: "start"}, now)
		a.q.update(e, now.Add(time.Second))
		if a.display(now, true).Status != "insufficient" {
			t.Fatal("interruption scored as stall")
		}
	}
}

func TestReplayViaMediaProxy(t *testing.T) {
	s := mediaPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(204)
			return
		}
		http.Redirect(w, r, "https://cdn.example.org/movie", 302)
	}, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(206) })
	enableSmartRouting(t, s)
	base := "https://nabcdef1.example.test/"
	url := base + "Videos/42/stream?X-Emby-Device-Id=d&X-Emby-Client=SenPlayer&PlaySessionId="
	getMedia(t, s, url+"first", "bytes=0-4095", 302)
	for _, suffix := range []string{"", "/Stopped"} {
		request(t, s.fixtureMedia, "POST", base+"Sessions/Playing"+suffix, `{"PlaySessionId":"first","DeviceId":"d","ItemId":"42"}`, 204)
	}
	getMedia(t, s, url+"second", "bytes=0-4095", 206)
	raw := request(t, s.smart.api, "GET", "/api/routing", "", 200)
	for _, want := range []string{`"QuickReplay":true`, `"Route":"vps"`, `"Client":"SenPlayer"`, `"Status":"insufficient"`} {
		if !strings.Contains(raw, want) {
			t.Fatal(raw)
		}
	}
}

func TestReplaySparseStop(t *testing.T) {
	_, rt := routingTest(t)
	now := time.Now()
	m := mediaContext{identity{Node: 1, Device: "d", Item: "episode", Session: "one"}, "low"}
	rt.pick(m, "cdn", now)
	rt.report(m.identity, observation{kind: "start"}, now)
	m.Session = ""
	rt.report(m.identity, observation{kind: "stop"}, now.Add(30*time.Second))
	if len(rt.active) != 0 {
		t.Fatal("stop ignored after media lock")
	}
	m.Session = "two"
	a, vps := rt.pick(m, "cdn", now.Add(75*time.Second))
	if !vps || !a.QuickReplay {
		t.Fatal(a)
	}
	m.Session = "three"
	rt.pick(m, "cdn", now.Add(77*time.Second))
	m.Session = ""
	rt.report(m.identity, observation{kind: "stop"}, now.Add(78*time.Second))
	if len(rt.active) != 2 || len(rt.replays) != 0 {
		t.Fatal("ambiguous stop linked")
	}
}
