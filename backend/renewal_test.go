package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRenewDomain(t *testing.T) {
	dir := t.TempDir()
	c := exampleRoutes()
	g := newGateway()
	g.state = filepath.Join(dir, "owner.json")
	g.conf = filepath.Join(dir, "panel.conf")
	cert := filepath.Join(dir, "testcert")
	g.roots = testChain(t, cert, c)
	conf, err := nginxConfig(c, "58442", "58443", [2]string{cert, cert}, true)
	mustOK(t, err)
	mustOK(t, g.write(c, conf, true))
	issued, reloads := 0, 0
	fail := true
	g.run = func(name string, args ...string) (string, error) {
		switch name {
		case "certbot":
			if args[0] != "renew" || !strings.Contains(strings.Join(args, " "), "--cert-name emby-panel-lite") {
				t.Fatal("wrong certificate scope")
			}
			issued++
			if fail {
				return "", errors.New("simulated certbot failure")
			}
		case "nginx":
			return "# configuration file " + g.conf + ":", nil
		case "systemctl":
			if args[0] == "reload" {
				reloads++
			}
		}
		return "", nil
	}
	if g.renew() == nil || reloads != 0 {
		t.Fatal("reloaded on failure")
	}
	fail = false
	mustOK(t, g.renew())
	if reloads != 0 {
		t.Fatal("unnecessary reload")
	}
	old, err := os.ReadFile(filepath.Join(cert, "privkey.pem"))
	mustOK(t, err)
	g.roots = testChain(t, cert, c)
	key, err := os.ReadFile(filepath.Join(cert, "privkey.pem"))
	mustOK(t, err)
	mustOK(t, writePrivate(filepath.Join(cert, "privkey.pem"), old))
	if g.renew() == nil || reloads != 0 {
		t.Fatal("accepted mismatched private key")
	}
	mustOK(t, writePrivate(filepath.Join(cert, "privkey.pem"), key))
	mustOK(t, g.renew())
	mustOK(t, g.renew())
	if issued != 5 || reloads != 1 {
		t.Fatalf("orders %d, reloads %d", issued, reloads)
	}
}

func TestBootstrap(t *testing.T) {
	for _, ok := range []bool{false, true} {
		s := testPanel(t)
		mustOK(t, s.loadAccess())
		c := exampleRoutes()
		mustOK(t, s.bootstrapCommand([]string{"--init-domain", "managed", c.Panel, c.Media, testIP, "yes"}))
		mustOK(t, s.initLocal())
		if !s.localOnly() {
			t.Fatal("public listeners allowed at startup")
		}
		a := &s.access
		a.dns = func(c routeConfig, ip string) error {
			if ip != testIP {
				t.Error("wrong IP")
			}
			return nil
		}
		a.helper = func(r gatewayRequest) (string, error) {
			if r.Action == "prepare" && !r.Install {
				t.Error("lost install preference")
			}
			return "", nil
		}
		a.probe = func(*trial) (time.Time, error) {
			if !ok {
				return time.Time{}, errors.New("test failure")
			}
			return time.Now().Add(30 * 24 * time.Hour), nil
		}
		s.startBootstrap()
		for i := 0; i < 450; i++ {
			b, _ := os.ReadFile(s.setupFile("result"))
			if strings.Contains(string(b), "失败") || strings.Contains(string(b), "完成") {
				break
			}
			time.Sleep(time.Millisecond * 10)
		}
		a.mu.Lock()
		if a.busy || !s.localOnly() || s.domain() != ok || a.pending.Load() != nil {
			t.Fatal("unexpected state", a.failure)
		}
		a.mu.Unlock()
		restart := &Server{db: s.db, dataDir: s.dataDir}
		mustOK(t, restart.loadAccess())
		mustOK(t, restart.initLocal())
		if !restart.localOnly() || restart.domain() != ok {
			t.Fatal("unsafe restart")
		}
	}
}
