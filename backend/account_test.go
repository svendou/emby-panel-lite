package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLoginReminderAndRecovery(t *testing.T) {
	s := testPanel(t)
	t.Setenv("PANEL_USER", "admin")
	t.Setenv("PANEL_PASSWORD", "12345")
	_, _, created, err := ensurePanelAccount(s.db)
	mustOK(t, err)
	if !created {
		t.Fatal("no account")
	}
	login := func(user, pass string, expected int, remind bool) *http.Cookie {
		t.Helper()
		data, _ := json.Marshal(map[string]string{"username": user, "password": pass})
		r := httptest.NewRequest("POST", "/api/login", strings.NewReader(string(data)))
		w := httptest.NewRecorder()
		s.login(w, r)
		if w.Code != expected {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if expected != 200 {
			return nil
		}
		var result struct{ PromptPasswordChange bool }
		mustOK(t, json.Unmarshal(w.Body.Bytes(), &result))
		if result.PromptPasswordChange != remind {
			t.Fatal("wrong reminder")
		}
		return w.Result().Cookies()[0]
	}
	call := func(handler http.HandlerFunc, method, path, body string, c *http.Cookie, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.AddCookie(c)
		w := httptest.NewRecorder()
		s.withSessionAuth(handler).ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(w.Code, w.Body)
		}
		return w.Body.String()
	}
	first := login("admin", "12345", 200, true)
	call(s.nodes, "GET", "/api/nodes", "", first, 200)
	if strings.Contains(call(s.authMe, "GET", "/api/auth/me", "", first, 200), "promptPasswordChange") {
		t.Fatal("reminded on refresh")
	}
	again := login("admin", "12345", 200, true)
	change := `{"username":"moyun","password":"another-test-pass"}`
	call(s.account, "PUT", "/api/account", change, again, 200)
	call(s.account, "PUT", "/api/account", change, first, 401)
	user, _, created, err := ensurePanelAccount(s.db)
	mustOK(t, err)
	if created || user != "moyun" {
		t.Fatal("upgrade reset existing user")
	}
	login("admin", "12345", 401, false)
	login("moyun", "another-test-pass", 200, false)
	_, err = s.db.Exec("UPDATE panel_security SET allowlist='192.0.2.1',secret=x'01' WHERE id=1")
	mustOK(t, err)
	pass, err := recoverAccount(s.db, "admin")
	mustOK(t, err)
	var unchanged bool
	mustOK(t, s.db.QueryRow("SELECT allowlist='192.0.2.1' AND secret=x'01' FROM panel_security WHERE id=1").Scan(&unchanged))
	if !unchanged || len(pass) < 20 || s.setting("panel_password_hash", "") == pass {
		t.Fatal("invalid reset")
	}
	_, err = s.db.Exec("UPDATE panel_security SET allowlist='',secret=NULL WHERE id=1")
	mustOK(t, err)
	login("admin", "12345", 401, false)
	login("moyun", "another-test-pass", 401, false)
	login("admin", pass, 200, false)
}
