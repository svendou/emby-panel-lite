package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (s *Server) withSessionAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.allowedPanel(r) {
			http.Error(w, "来源 IP 不在管理白名单，请通过 SSH 隧道恢复", 403)
			return
		}
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Method != http.MethodGet && r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			http.Error(w, "请从面板操作", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/health" || r.URL.Path == "/api/login" || r.URL.Path == "/api/auth/me" || !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		if !s.authenticated(r) {
			jsonErr(w, http.StatusUnauthorized, errors.New("authentication required"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func ensurePanelAccount(db *sql.DB) (string, string, bool, error) {
	user := os.Getenv("PANEL_USER")
	pass := os.Getenv("PANEL_PASSWORD")
	var storedUser, salt, digest string
	err := db.QueryRow(`SELECT
         COALESCE((SELECT value FROM settings WHERE key='panel_username'),''),
         COALESCE((SELECT value FROM settings WHERE key='panel_password_salt'),''),
         COALESCE((SELECT value FROM settings WHERE key='panel_password_hash'),'')`).Scan(&storedUser, &salt, &digest)
	if err != nil {
		return "", "", false, err
	}
	if storedUser != "" && salt != "" && digest != "" {
		return storedUser, "", false, nil
	}
	if user == "" {
		user = "admin"
	}
	if pass == "" {
		return "", "", false, errors.New("首次直接运行需指定 PANEL_PASSWORD")
	}
	err = writePanelAccount(db, user, pass)
	return user, pass, err == nil, err
}

func recoverAccount(db *sql.DB, user string) (string, error) {
	if user == "" || user != terminalText(user) {
		return "", errors.New("请输入有效的管理账号")
	}
	pass, err := randomToken(18)
	if err != nil {
		return "", err
	}
	if err = writePanelAccount(db, user, pass); err != nil {
		return "", err
	}
	return pass, nil
}

func writePanelAccount(db *sql.DB, user, password string) error {
	salt, digest, err := passwordHash(password)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO settings(key,value) VALUES
        ('panel_username',?),('panel_password_salt',?),('panel_password_hash',?)
        ON CONFLICT(key) DO UPDATE SET value=excluded.value`, user, salt, digest)
	return err
}

func randomToken(bytes int) (string, error) {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func passwordHash(password string) (string, string, error) {
	salt, err := randomToken(24)
	if err != nil {
		return "", "", err
	}
	return salt, digestPassword(salt, password), nil
}

func digestPassword(salt, password string) string {
	digest := []byte(salt + password)
	for i := 0; i < 120000; i++ {
		h := sha256.Sum256(digest)
		digest = h[:]
	}
	return base64.RawStdEncoding.EncodeToString(digest)
}

func (s *Server) authenticated(r *http.Request) bool {
	cookie, err := r.Cookie("relay_session")
	if err != nil || cookie.Value == "" {
		return false
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	expires, ok := s.sessions[cookie.Value]
	if !ok || time.Now().After(expires) {
		delete(s.sessions, cookie.Value)
		return false
	}
	s.sessions[cookie.Value] = time.Now().Add(24 * time.Hour)
	return true
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var input struct{ Username, Password, Code string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input); err != nil {
		jsonErr(w, http.StatusBadRequest, err)
		return
	}
	var user, salt, digest string
	ip := s.clientIP(r)
	if !s.guard.attempt(ip) {
		http.Error(w, "登录失败次数过多，请在 10 分钟后重试", 429)
		return
	}
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key='panel_username'`).Scan(&user); err != nil {
		jsonErr(w, http.StatusUnauthorized, errors.New("invalid username or password"))
		return
	}
	_ = s.db.QueryRow(`SELECT value FROM settings WHERE key='panel_password_salt'`).Scan(&salt)
	_ = s.db.QueryRow(`SELECT value FROM settings WHERE key='panel_password_hash'`).Scan(&digest)
	if input.Username != user || digestPassword(salt, input.Password) != digest {
		jsonErr(w, http.StatusUnauthorized, errors.New("invalid username or password"))
		return
	}
	if ok, needed := s.checkCode(input.Code); !ok {
		if needed {
			http.Error(w, "请输入验证器动态码", 428)
		} else {
			http.Error(w, "动态码无效或已使用，请等待下一组", 403)
		}
		return
	}
	s.guard.success(ip)
	token, err := randomToken(32)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err)
		return
	}
	s.authMu.Lock()
	// A concurrent password change must also revoke a login still verifying the old password.
	if s.setting("panel_password_hash", "") != digest {
		s.authMu.Unlock()
		http.Error(w, "账号已更新，请重新登录", 401)
		return
	}
	now := time.Now()
	var oldest string
	for key, until := range s.sessions {
		if !until.After(now) {
			delete(s.sessions, key)
			continue
		}
		if oldest == "" || until.Before(s.sessions[oldest]) {
			oldest = key
		}
	}
	if len(s.sessions) >= 128 {
		delete(s.sessions, oldest)
	}
	s.sessions[token] = now.Add(24 * time.Hour)
	s.authMu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "relay_session", Value: token, Path: "/api/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 86400, Secure: s.viaHTTPS(r, true)})
	// Only flag a successful interactive login. Session restoration never opens the reminder.
	jsonOut(w, map[string]any{"ok": true, "username": user, "promptPasswordChange": input.Password == "12345"})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie("relay_session"); err == nil {
		s.authMu.Lock()
		delete(s.sessions, cookie.Value)
		s.authMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "relay_session", Value: "", Path: "/", HttpOnly: true, MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: "relay_session", Value: "", Path: "/api/", HttpOnly: true, MaxAge: -1})
	jsonOut(w, map[string]bool{"ok": true})
}

func (s *Server) authMe(w http.ResponseWriter, r *http.Request) {
	if !s.authenticated(r) {
		jsonErr(w, http.StatusUnauthorized, errors.New("not authenticated"))
		return
	}
	jsonOut(w, map[string]any{"authenticated": true, "username": s.setting("panel_username", "admin")})
}

func (s *Server) account(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		jsonOut(w, map[string]any{"username": s.setting("panel_username", "admin"), "passwordSet": s.setting("panel_password_hash", "") != ""})
		return
	}
	if r.Method != http.MethodPut {
		jsonErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var input struct{ Username, Password string }
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || strings.TrimSpace(input.Username) == "" || len(input.Password) < 8 {
		jsonErr(w, http.StatusBadRequest, errors.New("用户名不能为空，密码至少 8 位"))
		return
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	// Multiple tabs may submit the reminder together. Recheck under the same lock as session invalidation.
	cookie, e := r.Cookie("relay_session")
	if e != nil || !s.sessions[cookie.Value].After(time.Now()) {
		http.Error(w, "登录已过期，请重新登录", 401)
		return
	}
	if err := writePanelAccount(s.db, strings.TrimSpace(input.Username), input.Password); err != nil {
		jsonErr(w, http.StatusInternalServerError, err)
		return
	}
	s.sessions = map[string]time.Time{}
	jsonOut(w, map[string]any{"username": strings.TrimSpace(input.Username), "passwordSet": true})
}

func printAccountStatus() {
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "../data"
	}
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "emby-panel.db"))
	if err != nil {
		fmt.Println("账号状态不可用")
		return
	}
	defer db.Close()
	var username string
	var passwordHash string
	_ = db.QueryRow(`SELECT value FROM settings WHERE key='panel_username'`).Scan(&username)
	_ = db.QueryRow(`SELECT value FROM settings WHERE key='panel_password_hash'`).Scan(&passwordHash)
	if username == "" {
		username = "未初始化"
	}
	state := "未设置"
	if passwordHash != "" {
		state = "已设置（密码不可显示）"
	}
	fmt.Printf("账号: %s\n密码: %s\n", username, state)
}
