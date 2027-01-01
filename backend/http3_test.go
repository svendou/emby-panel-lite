package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewayQUIC(t *testing.T) {
	dir := t.TempDir()
	g := &gateway{state: filepath.Join(dir, "owner.json"), conf: filepath.Join(dir, "site.conf")}
	var b strings.Builder
	for _, host := range []string{"panel.test", "one.test", "two.test"} {
		writeTLSHost(&b, host, dir, "58443")
	}
	before := managedLabel + b.String()
	want := withQUIC(before)
	if strings.Count(want, "reuseport") != 1 || strings.Count(want, "listen 443 ssl;") != 3 || strings.Count(want, quicListen) != 3 || strings.Count(want, "add_header Alt-Svc") != 3 || withQUIC(want) != want {
		t.Fatal(want)
	}
	mustOK(t, g.write(routeConfig{}, before, false))
	fail := true
	g.run = func(name string, args ...string) (string, error) {
		if args[0] == "-V" {
			return "nginx: --with-http_ssl_module", nil
		}
		if args[0] == "-T" {
			return "# configuration file " + g.conf + ":\n", nil
		}
		if args[0] == "-t" && fail {
			fail = false
			return "", errors.New("test reject")
		}
		return "", nil
	}
	_, err := g.enableHTTP3()
	mustOK(t, err)
	owner, body, err := g.owned()
	mustOK(t, err)
	if string(body) != before {
		t.Fatal("modified unsupported host")
	}
	for _, expected := range []string{before, want} {
		_, err = g.publishHTTP3(owner, body)
		mustOK(t, err)
		owner, body, err = g.owned()
		mustOK(t, err)
		if string(body) != expected {
			t.Fatal("failed rollback/upgrade")
		}
	}
	_, err = g.enableHTTP3()
	mustOK(t, err)
	_, restored, err := g.owned()
	mustOK(t, err)
	if string(restored) != before {
		t.Fatal("missing module left QUIC directives behind")
	}
	if !otherQUIC.MatchString(" listen 443 quic reuseport;") || otherQUIC.MatchString("listen 443 ssl;") {
		t.Fatal("conflict detection")
	}

}
