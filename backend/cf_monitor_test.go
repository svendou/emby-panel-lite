package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCFMonitorConfiguration(t *testing.T) {
	s := testPanel(t)
	request(t, s.cfAPI, "PUT", "/api/cf", `{"interval":15,"sources":[]}`, 400)
	request(t, s.cfAPI, "PUT", "/api/cf", `{"interval":0,"sources":null}`, 200)
	if s.cfConfig().Sources == nil {
		t.Fatal("missing source list")
	}
	request(t, s.cfAPI, "PUT", "/api/cf", `{"interval":0,"sources":[{"name":"Preferred","host":"EDGE.Example.Org.","enabled":true}]}`, 200)
	cfg := s.cfConfig()
	if len(cfg.Sources) != 1 || cfg.Sources[0].Host != "edge.example.org" || !cfg.hasEnabledSources() {
		t.Fatal(cfg)
	}
}

func TestCFProbeReportAndRanking(t *testing.T) {
	events := []string{
		`{"rt":1,"type":"TaskAccept","data":{"task":{"nodes":{"1":{"nodeinfo":{"isp":"1"}},"2":{"nodeinfo":{"isp":2}},"3":{"nodeinfo":{"isp":"7"}},"4":{"nodeinfo":{"isp":"7"}}}}}}`,
		`{"rt":1,"type":"NewData","data":{"NodeID":1,"HttpCode":200,"HttpHead":"VALID_CF_HEADERS","SrcIP":"192.0.2.17","HttpBodyMd5":"EXPECTED_DIGEST","ConnectTime":0.123,"TTFBTime":0.222}}`,
		`{"rt":1,"type":"NewData","data":{"NodeID":2,"HttpCode":200,"HttpHead":"VALID_CF_HEADERS","SrcIP":"192.0.2.17","HttpBodyMd5":"EXPECTED_DIGEST","TotalTime":0.9}}`,
		`{"rt":1,"type":"NewData","data":{"NodeID":3,"HttpCode":200,"HttpHead":"VALID_CF_HEADERS","SrcIP":"192.0.2.17","HttpBodyMd5":"EXPECTED_DIGEST","TTFBTime":0.555}}`,
		`{"rt":1,"type":"NewData","data":{"NodeID":4,"HttpCode":200,"HttpHead":"VALID_CF_HEADERS","SrcIP":"192.0.2.18","HttpBodyMd5":"EXPECTED_DIGEST","TTFBTime":0.250}}`,
		`{"rt":1,"type":"TaskEnd","data":{}}`,
	}
	next := func(event *ceEvent) error {
		if len(events) == 0 {
			return io.EOF
		}
		first := events[0]
		events = events[1:]
		header := base64.StdEncoding.EncodeToString([]byte("HTTP/2 200\r\ncontent-type: application/json; charset=utf-8\r\ncf-ray: fixture-CAN\r\n"))
		return json.Unmarshal([]byte(strings.NewReplacer("VALID_CF_HEADERS", header, "EXPECTED_DIGEST", cfProbeDigest("player.example.org")).Replace(first)), event)
	}
	networks, err := readCEReport(next, "192.0.2.17", cfProbeDigest("player.example.org"))
	mustOK(t, err)
	if networks["telecom"].ConnectMS != 123 || networks["unicom"].Successes != 1 || networks["unicom"].FirstByteSamples != 0 || networks["mobile"].Attempts != 2 || networks["mobile"].Successes != 1 {
		t.Fatal(networks)
	}
	if got := bestCFSource([]cfResult{{Host: "a.example.org", Networks: networks}}, ""); got != "a.example.org" {
		t.Fatal(got)
	}
	delete(networks, "mobile")
	if got := bestCFSource([]cfResult{{Host: "a.example.org", Networks: networks}}, ""); got != "" {
		t.Fatal(got)
	}
}

func TestCFDNSSwitchOnlyUpdatesMatchingCNAME(t *testing.T) {
	const host = "player.example.org"
	const origin = "old.example.org"
	const winner = "edge.example.org"
	mutations := 0
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if r.URL.Query().Get("name") != host || r.URL.Query().Get("type") != "CNAME" {
				t.Error(r.URL)
			}
			io.WriteString(w, `{"success":true,"result":[{"id":"abc","name":"player.example.org","type":"CNAME","content":"old.example.org","proxied":false}]}`)
		case http.MethodPatch:
			mutations++
			var body map[string]string
			if r.URL.Path != "/abc" || json.NewDecoder(r.Body).Decode(&body) != nil || body["content"] != winner {
				t.Error("unexpected DNS write", r.URL, body)
			}
			io.WriteString(w, `{"success":true,"result":{"id":"abc","name":"player.example.org","content":"edge.example.org"}}`)
		}
	}))
	defer endpoint.Close()
	_, err := updateCFCNAME(context.Background(), endpoint.Client(), endpoint.URL, "fixture-token", host, []string{"unknown.example.org"}, winner)
	if err == nil || mutations != 0 {
		t.Fatal("changed a record with an unexpected previous value")
	}
	_, err = updateCFCNAME(context.Background(), endpoint.Client(), endpoint.URL, "fixture-token", host, []string{origin}, winner)
	mustOK(t, err)
	if mutations != 1 {
		t.Fatal(mutations)
	}
}
