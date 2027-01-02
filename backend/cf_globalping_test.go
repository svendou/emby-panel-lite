package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestGlobalpingVerifiedCF(t *testing.T) {
	const host = "player.example.org"
	const ip = "104.16.123.96"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/measurements":
			var request struct {
				Target    string
				Locations []struct {
					Country string
					ASN     int
				}
				Options struct{ Request struct{ Host, Path string } } `json:"measurementOptions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			if request.Target != ip || request.Options.Request.Host != host || request.Options.Request.Path != cfPublicProbePath || len(request.Locations) != 3 {
				t.Error("unexpected Globalping task", request)
			}
			for _, location := range request.Locations {
				if location.Country != "CN" || globalpingCarriers[location.ASN] == "" {
					t.Error("unexpected location", location)
				}
			}
			if r.Header.Get("Authorization") != "" {
				t.Error("anonymous provider received credentials")
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "probe-id"})
		case r.Method == http.MethodGet && r.URL.Path == "/measurements/probe-id":
			var probes []globalpingProbeResult
			for _, asn := range []int{4134, 4837, 9808, 45090} {
				var probe globalpingProbeResult
				probe.Probe.Country = "CN"
				probe.Probe.ASN = asn
				probe.Result.Status = "finished"
				probe.Result.StatusCode = 200
				probe.Result.ResolvedAddress = ip
				probe.Result.Headers = map[string]json.RawMessage{"CF-Ray": json.RawMessage(`"fixture-CAN"`)}
				probe.Result.RawBody = string(cfProbeBody(host))
				probe.Result.Timings.TCP = 40
				probe.Result.Timings.TLS = 50
				probe.Result.Timings.FirstByte = 20
				if asn == 4837 {
					probe.Result.ResolvedAddress = "104.16.123.97"
				}
				if asn == 9808 {
					probe.Result.RawBody = "incorrect body"
				}
				probes = append(probes, probe)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "finished", "results": probes})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	gotIP, stats, err := runGlobalpingCF(context.Background(), server.Client(), server.URL+"/measurements", host, ip)
	mustOK(t, err)
	if gotIP != ip || len(stats) != 3 || stats["telecom"].Successes != 1 || stats["telecom"].FirstByteMS != 110 || stats["unicom"].Successes != 0 || stats["mobile"].Successes != 0 {
		t.Fatal(gotIP, stats)
	}
	if !cloudflareIPv4(netip.MustParseAddr(ip)) || cloudflareIPv4(netip.MustParseAddr("192.0.2.8")) {
		t.Fatal("invalid Cloudflare prefix filtering")
	}
}

func TestCFDefaultProviderAndSources(t *testing.T) {
	t.Setenv("CF_17CE_USERNAME", "")
	t.Setenv("CF_17CE_TOKEN", "")
	if cfProbeProvider() != "Globalping" {
		t.Fatal("default should not require credentials")
	}
	cfg := defaultCFConfig()
	if len(cfg.Sources) != 8 {
		t.Fatal("unexpected built-in source count")
	}
	for _, source := range cfg.Sources {
		if !source.Enabled {
			t.Fatal("built-in source disabled", source.Host)
		}
	}
}

func TestCFPublicProviderUpgradesLegacySources(t *testing.T) {
	t.Setenv("CF_17CE_USERNAME", "")
	t.Setenv("CF_17CE_TOKEN", "")
	s := testPanel(t)
	const legacy = `{"interval":5,"scheduledNode":1,"sources":[{"name":"FreeYX","host":"freeyx.cloudflare88.eu.org","note":"备用来源，可按需启用。","enabled":false},{"name":"自己维护","host":"candidate.example.org","note":"备用来源，可按需启用。","enabled":false}]}`
	_, err := s.db.Exec("INSERT INTO settings(key,value) VALUES(?,?)", cfConfigKey, legacy)
	mustOK(t, err)
	cfg := s.cfConfig()
	if cfg.Interval != 15 || !cfg.Sources[0].Enabled || cfg.Sources[1].Enabled {
		t.Fatal(cfg)
	}
}
