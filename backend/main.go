package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed web/*
var webFS embed.FS

var version = "dev"

type Server struct {
	smart       *router
	diagnostics playbackDiagnostics
	media       mediaRelay
	guard       loginGuard
	access      accessManager
	certs       certificateManager
	db          *sql.DB
	client      *http.Client
	portMu      sync.Mutex
	portServers map[int]*http.Server
	authMu      sync.Mutex
	checkMu     sync.Mutex
	writeMu     sync.Mutex
	dataDir     string
	sessions    map[string]time.Time
}

type Node struct {
	Strategy       string  `json:"strategy"`
	Threshold      int     `json:"threshold"`
	FullProxy      bool    `json:"fullProxy"`
	MediaBytes     int64   `json:"mediaBytes"`
	ShortID        string  `json:"shortId"`
	HasCredentials bool    `json:"hasCredentials"`
	ID             int64   `json:"id"`
	Name           string  `json:"name"`
	TargetURL      string  `json:"targetUrl"`
	PublicURL      string  `json:"publicUrl"`
	PublicPort     int     `json:"publicPort"`
	Ingress        string  `json:"ingress"`
	Status         string  `json:"status"`
	Latency        int     `json:"latency"`
	Traffic        float64 `json:"traffic"`
	Mode           string  `json:"mode"`
	NodeDomain     string  `json:"nodeDomain"`
	Updated        string  `json:"updated"`
	Enabled        bool    `json:"enabled"`
}

type countingResponseWriter struct {
	http.ResponseWriter
	bytes int64
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	return n, err
}

func (w *countingResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *countingResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "version":
			fmt.Println(version)
			return
		case "--gateway-helper", "--gateway-renew", "--gateway-remove":
			if err := gatewayMain(os.Args[1]); err != nil {
				log.Fatal(err)
			}
			return
		case "--account-status":
			printAccountStatus()
			return
		}
	}
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "../data"
	}
	if len(os.Args) > 1 && os.Args[1] == "--access-status" {
		summary := len(os.Args) > 2 && os.Args[2] == "summary"
		out, err := accessSummary(dataDir, summary)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Print(out)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--diagnostics" {
		if err := diagnosticsCommand(dataDir, os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := os.MkdirAll(dataDir, 0750); err != nil {
		log.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "emby-panel.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if len(os.Args) > 1 && os.Args[1] == "--public-host" {
		fmt.Println((&Server{db: db}).setting("publicHost", ""))
		return
	}
	if err := migrate(db); err != nil {
		log.Fatal(err)
	}

	s := &Server{db: db, dataDir: dataDir, client: &http.Client{Timeout: 10 * time.Second}, portServers: map[int]*http.Server{}, sessions: map[string]time.Time{}}
	if err := s.loadAccess(); err != nil {
		log.Fatal(err)
	}
	if err := s.initLocal(); err != nil {
		log.Fatal(err)
	}
	if len(os.Args) > 1 && (os.Args[1] == "--init-domain" || os.Args[1] == "--local-only" || os.Args[1] == "--direct") {
		if err := s.bootstrapCommand(os.Args[1:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "--reset-security" || os.Args[1] == "--reset-account") {
		if os.Geteuid() != 0 {
			log.Fatal("登录恢复需要 root 权限")
		}
		if os.Args[1] == "--reset-account" {
			user := "admin"
			if len(os.Args) > 2 {
				user = strings.TrimSpace(os.Args[2])
			}
			pass, err := recoverAccount(db, user)
			if err != nil {
				log.Fatal(err)
			}
			fmt.Println(pass)
			return
		}
		if _, err := db.Exec("UPDATE panel_security SET secret=NULL,last_step=0,allowlist='' WHERE id=1"); err != nil {
			log.Fatal(err)
		}
		return
	}
	user, _, created, err := ensurePanelAccount(db)
	if err != nil {
		log.Fatal(err)
	}
	if created {
		log.Printf("panel account initialized: %s", user)
	}
	if err := s.loadCertificates(); err != nil {
		log.Fatal(err)
	}

	db.SetMaxOpenConns(8)
	s.smart, err = newRouter(db)
	if err != nil {
		log.Fatal(err)
	}
	go s.smart.run(context.Background())
	panelMux := http.NewServeMux()
	panelMux.HandleFunc("/api/health", s.health)
	panelMux.HandleFunc("/api/login", s.login)
	panelMux.HandleFunc("/api/logout", s.logout)
	panelMux.HandleFunc("/api/auth/me", s.authMe)
	panelMux.HandleFunc("/api/account", s.account)
	panelMux.HandleFunc("/api/nodes", s.nodes)
	panelMux.HandleFunc("/api/nodes/refresh", s.refreshNodes)
	panelMux.HandleFunc("/api/nodes/domain-progress", s.domainProgress)
	panelMux.HandleFunc("/api/nodes/", s.nodeAction)
	panelMux.HandleFunc("/api/routing", s.smart.api)
	panelMux.HandleFunc("/api/traffic", s.traffic)
	panelMux.HandleFunc("/api/diagnostics", s.diagnostics.api)
	panelMux.HandleFunc("/api/settings", s.settings)
	panelMux.HandleFunc("/api/certificate", s.certificateAPI)
	panelMux.HandleFunc("/api/access", s.accessAPI)
	panelMux.HandleFunc("/api/security", s.securityAPI)
	static, _ := fs.Sub(webFS, "web")
	panelMux.Handle("/", http.FileServer(http.FS(static)))

	proxyAddr := os.Getenv("PROXY_ADDR")
	if proxyAddr != "" {
		s.access.media = &endpoint{addr: proxyAddr, handler: http.NotFoundHandler()}
	}
	s.reconcilePortProxies()

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8788"
	}
	log.Printf("relay desk listening on %s, database %s", addr, filepath.Join(dataDir, "emby-panel.db"))
	s.access.panel = &endpoint{addr: addr, handler: s.withSessionAuth(withCORS(panelMux)), panel: true}
	if err := s.bindPair(s.localOnly()); err != nil {
		log.Fatal(err)
	}
	if err := s.diagnostics.listenLocal(dataDir); err != nil {
		log.Printf("本机播放诊断命令不可用: %v", err)
	}
	s.startBootstrap()
	go s.certificateLoop(context.Background())
	s.healthLoop(context.Background())
}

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

func migrate(db *sql.DB) error {
	_, err := db.Exec(`PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS nodes (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 name TEXT NOT NULL,
 target_url TEXT NOT NULL,
 public_url TEXT NOT NULL DEFAULT '',
 public_port INTEGER NOT NULL DEFAULT 443,
 ingress TEXT NOT NULL DEFAULT 'root',
 status TEXT NOT NULL DEFAULT 'checking',
 latency INTEGER NOT NULL DEFAULT 0,
 traffic_gb REAL NOT NULL DEFAULT 0,
 enabled INTEGER NOT NULL DEFAULT 1,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS traffic_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 node_id INTEGER NOT NULL,
 bytes INTEGER NOT NULL DEFAULT 0,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_traffic_events_created ON traffic_events(created_at);
CREATE INDEX IF NOT EXISTS idx_traffic_events_node ON traffic_events(node_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_enabled_port_nodes ON nodes(public_port) WHERE ingress='port' AND enabled=1;
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS panel_security(id INTEGER PRIMARY KEY CHECK(id=1),allowlist TEXT NOT NULL DEFAULT '',secret BLOB,last_step INTEGER NOT NULL DEFAULT 0);
INSERT OR IGNORE INTO panel_security(id) VALUES(1);
INSERT OR IGNORE INTO settings(key,value) VALUES
 ('publicPort','58443'),('panelPort','58442'),('proxyPort','58443'),('upstream','wfc.vban.xyz');`)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT OR IGNORE INTO settings(key,value) VALUES('publicHost',?)`, os.Getenv("PUBLIC_HOST"))
	if err != nil {
		return err
	}
	if err = migrateEntries(db); err != nil {
		return err
	}
	return migrateRouting(db)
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
		pass, err = randomToken(12)
		if err != nil {
			return "", "", false, err
		}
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

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func jsonErr(w http.ResponseWriter, status int, err error) { http.Error(w, err.Error(), status) }
func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
func modeFor(ingress string) string {
	return map[string]string{"root": "独立域名", "port": "独立端口"}[ingress]
}

func (s *Server) setting(key, fallback string) string {
	var value string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&value); err != nil || value == "" {
		return fallback
	}
	return value
}

func (s *Server) publicBase() string {
	if c := s.access.active.Load(); c != nil {
		return "https://" + c.Media
	}
	host := s.setting("publicHost", "")
	if host == "" {
		if base := strings.TrimRight(os.Getenv("PUBLIC_BASE_URL"), "/"); base != "" {
			return base
		}
		host = "127.0.0.1"
	}
	port := s.proxyPort()
	scheme := "http"
	if s.certs.current.Load() != nil || s.certs.shared.Load() {
		scheme = "https"
	}
	if (port == "80" && scheme == "http") || (port == "443" && scheme == "https") {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}

func (s *Server) nodeShape(n Node) Node {
	n.Mode = "待配置入口"
	n.PublicURL = ""
	if n.Ingress == "path" {
		n.Ingress = "root"
	}
	if c := s.access.active.Load(); c != nil && c.allowsNode(n.NodeDomain) {
		n.Mode = "独立域名"
		n.PublicURL = "https://" + n.NodeDomain
	} else if n.Ingress == "port" && !s.localOnly() {
		n.Mode = "独立端口"
		base, err := url.Parse(s.publicBase())
		if err == nil {
			base.Host = net.JoinHostPort(base.Hostname(), strconv.Itoa(n.PublicPort))
			n.PublicURL = strings.TrimRight(base.String(), "/")
		} else {
			n.PublicURL = fmt.Sprintf("%s:%d", s.publicBase(), n.PublicPort)
		}
	}
	return n
}

func (s *Server) proxyPort() string {
	addr := os.Getenv("PROXY_ADDR")
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		return addr[i+1:]
	}
	if port := os.Getenv("PROXY_PORT"); port != "" {
		return port
	}
	return s.setting("publicPort", "58443")
}

func (s *Server) reconcilePortProxies() {
	if s.localOnly() {
		s.portMu.Lock()
		defer s.portMu.Unlock()
		for port, srv := range s.portServers {
			_ = srv.Close()
			delete(s.portServers, port)
		}
		return
	}
	rows, err := s.db.Query(`SELECT id,public_port FROM nodes WHERE ingress='port' AND enabled=1`)
	if err != nil {
		return
	}
	desired := map[int]int64{}
	for rows.Next() {
		var id int64
		var port int
		if rows.Scan(&id, &port) == nil {
			desired[port] = id
		}
	}
	_ = rows.Close()
	s.portMu.Lock()
	defer s.portMu.Unlock()
	for port, srv := range s.portServers {
		if _, ok := desired[port]; !ok {
			_ = srv.Close()
			delete(s.portServers, port)
		}
	}
	for port, id := range desired {
		if _, ok := s.portServers[port]; ok {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
		if err != nil {
			log.Printf("port proxy %d: %v", port, err)
			continue
		}
		s.startPortLocked(ln, port, id)
	}
}
func (s *Server) startPort(ln net.Listener, port int, id int64) {
	s.portMu.Lock()
	defer s.portMu.Unlock()
	s.startPortLocked(ln, port, id)
}
func (s *Server) startPortLocked(ln net.Listener, port int, id int64) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.proxyForNode(w, r, id, strings.TrimPrefix(r.URL.Path, "/"), "")
	})
	addr := fmt.Sprintf("0.0.0.0:%d", port)
	srv := &http.Server{Addr: addr, Handler: s.enforceProtocol(handler, addr, false), ReadHeaderTimeout: 12 * time.Second, IdleTimeout: 2 * time.Minute}
	s.portServers[port] = srv
	pl := s.certs.listener(ln)
	go func() {
		if err := srv.Serve(pl); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("port proxy %d stopped: %v", port, err)
		}
		s.portMu.Lock()
		defer s.portMu.Unlock()
		if s.portServers[port] == srv {
			delete(s.portServers, port)
		}
	}()
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	jsonOut(w, map[string]any{"ok": true, "database": "sqlite", "proxy": os.Getenv("PROXY_ADDR") != "", "version": version, "time": time.Now().UTC()})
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

func (s *Server) nodes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.listNodes(w)
	case http.MethodPost:
		s.saveNode(w, r, 0)
	default:
		jsonErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

func (s *Server) listNodes(w http.ResponseWriter) {
	rows, err := s.db.Query(nodeQuery + " ORDER BY id DESC")
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	items := []Node{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			jsonErr(w, 500, err)
			return
		}
		items = append(items, n)
	}
	if err := rows.Err(); err != nil {
		jsonErr(w, 500, err)
		return
	}
	for i := range items {
		items[i] = s.nodeShape(items[i])
	}
	jsonOut(w, map[string]any{"items": items})
}

func (s *Server) nodeAction(w http.ResponseWriter, r *http.Request) {
	raw := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/nodes/"), "/")
	parts := strings.Split(raw, "/")
	idText := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil {
		jsonErr(w, 400, err)
		return
	}
	if len(parts) > 2 || id <= 0 || (action != "" && r.Method != http.MethodPost) {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodPost && action == "credentials" {
		s.showCredentials(w, r, id)
		return
	}
	if r.Method == http.MethodPut {
		s.saveNode(w, r, id)
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	switch r.Method {
	case http.MethodPost:
		if action != "toggle" {
			jsonErr(w, http.StatusNotFound, errors.New("unknown node action"))
			return
		}
		var enabled, publicPort int
		var status, ingress string
		if err := s.db.QueryRow(`SELECT enabled,status,public_port,ingress FROM nodes WHERE id=?`, id).Scan(&enabled, &status, &publicPort, &ingress); err != nil {
			jsonErr(w, 404, errors.New("node not found"))
			return
		}
		nextEnabled := enabled == 0
		var listener net.Listener
		if nextEnabled && ingress == "port" && !s.localOnly() {
			var code int
			listener, code, err = s.reservePort(id, publicPort)
			if err != nil {
				jsonErr(w, code, err)
				return
			}
		}
		nextStatus := "offline"
		if nextEnabled {
			nextStatus = "checking"
		}
		if _, err := s.db.Exec(`UPDATE nodes SET status=?,enabled=?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, nextStatus, boolInt(nextEnabled), id); err != nil {
			if listener != nil {
				listener.Close()
			}
			jsonErr(w, 500, err)
			return
		}
		if nextEnabled {
			if listener != nil {
				s.startPort(listener, publicPort, id)
			}
			go s.checkNode(id)
		}
		s.reconcilePortProxies()
		jsonOut(w, map[string]any{"status": nextStatus, "enabled": nextEnabled})
	case http.MethodDelete:
		var host string
		if err := s.db.QueryRow("SELECT node_domain FROM node_entries WHERE node_id=?", id).Scan(&host); err != nil {
			http.Error(w, "节点不存在，请刷新", 404)
			return
		}
		undo, err := s.changeDomain(host, "", nil)
		if err != nil {
			jsonErr(w, 409, err)
			return
		}
		if _, err := s.db.Exec(`DELETE FROM nodes WHERE id=?`, id); err != nil {
			undo()
			jsonErr(w, 500, err)
			return
		}

		s.diagnostics.forget(id)
		if s.smart != nil {
			s.smart.drop(id, "")
		}
		s.reconcilePortProxies()
		jsonOut(w, map[string]bool{"deleted": true})
	default:
		jsonErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

func (s *Server) traffic(w http.ResponseWriter, r *http.Request) {
	var todayBytes, monthBytes, todayRequests int64
	rows, err := s.db.Query(`WITH RECURSIVE days(day) AS (
 SELECT min(date('now','start of month'), date('now','-6 days')) UNION ALL SELECT date(day,'+1 day') FROM days WHERE day<date('now')
 ), totals AS (
 SELECT date(created_at) day,sum(bytes) b,count(*) n FROM traffic_events WHERE created_at>=min(date('now','start of month'),date('now','-6 days')) GROUP BY date(created_at)
 UNION ALL SELECT day,bytes,requests FROM traffic_daily WHERE day>=min(date('now','start of month'),date('now','-6 days')))
 SELECT days.day,coalesce(sum(b),0),coalesce(sum(n),0),days.day>=date('now','start of month'),days.day>=date('now','-6 days')
 FROM days LEFT JOIN totals USING(day) GROUP BY days.day ORDER BY days.day`)
	if err != nil {
		jsonErr(w, 500, err)
		return
	}
	defer rows.Close()
	daily := make([]map[string]any, 0, 7)
	for rows.Next() {
		var day string
		var bytes int64
		var month, week bool
		if err := rows.Scan(&day, &bytes, &todayRequests, &month, &week); err != nil {
			jsonErr(w, 500, err)
			return
		}
		if month {
			monthBytes += bytes
		}
		todayBytes = bytes
		if !week {
			continue
		}
		daily = append(daily, map[string]any{"date": day, "gb": bytesToGB(bytes)})
	}
	if err := rows.Err(); err != nil {
		jsonErr(w, 500, err)
		return
	}
	jsonOut(w, map[string]any{"today": bytesToGB(todayBytes), "month": bytesToGB(monthBytes), "quota": 1500, "requests": todayRequests, "daily": daily})
}

func bytesToGB(bytes int64) float64 { return float64(bytes) / (1024 * 1024 * 1024) }

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.db.Query(`SELECT key,value FROM settings`)
		if err != nil {
			jsonErr(w, 500, err)
			return
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err == nil {
				if strings.HasPrefix(k, "panel_") {
					continue
				}
				out[k] = v
			}
		}
		out["proxyPort"] = s.proxyPort()
		out["panelPort"] = panelPort()
		out["publicBase"] = s.publicBase()
		out["panelURL"] = s.displayPanel()
		out["accessMode"] = "direct"
		out["nodeSuffix"] = ""
		if s.access.local.Load() {
			out["localOnly"] = "true"
		}
		if c := s.access.active.Load(); c != nil {
			out["accessMode"] = c.Mode
			out["nodeSuffix"] = c.nodeSuffix()
			out["certificateWarning"] = s.domainWarning()
		} else {
			out["certificateWarning"] = s.certs.warning()
		}
		jsonOut(w, out)
		return
	}
	if r.Method == http.MethodPut {
		var input map[string]string
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			jsonErr(w, 400, err)
			return
		}
		s.certs.mu.Lock()
		defer s.certs.mu.Unlock()
		if host, ok := input["publicHost"]; ok && host != s.setting("publicHost", "") {
			if s.configuring() || s.certs.busy || s.certs.shared.Load() || (!s.certs.manual && s.certs.current.Load() != nil) {
				http.Error(w, "请先停用自动 HTTPS 再更改公网 IP", 409)
				return
			}
			if strings.Trim(host, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-") != "" || host == "" {
				http.Error(w, "请填写 IPv4 地址或域名", 400)
				return
			}
			s.certs.failure = ""
			s.certs.retry = time.Time{}
		}
		tx, err := s.db.Begin()
		if err != nil {
			jsonErr(w, 500, err)
			return
		}
		stmt, err := tx.Prepare(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`)
		if err != nil {
			_ = tx.Rollback()
			jsonErr(w, 500, err)
			return
		}
		defer stmt.Close()
		for k, v := range input {
			if strings.HasPrefix(k, "panel_") {
				continue
			}
			if _, err := stmt.Exec(k, v); err != nil {
				_ = tx.Rollback()
				jsonErr(w, 500, err)
				return
			}
		}
		if err := tx.Commit(); err != nil {
			jsonErr(w, 500, err)
			return
		}
		jsonOut(w, input)
		return
	}
	jsonErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
}

func (s *Server) checkNode(id int64) error {
	var target string
	var enabled int
	err := s.db.QueryRow(`SELECT target_url,enabled FROM nodes WHERE id=?`, id).Scan(&target, &enabled)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && enabled == 0) {
		return nil
	}
	if err != nil {
		return err
	}
	probe := strings.TrimRight(target, "/") + "/System/Info/Public"
	start := time.Now()
	req, err := http.NewRequest(http.MethodGet, probe, nil)
	if err != nil {
		return s.setNodeHealth(id, target, "offline", 0)
	}
	req.Header.Set("User-Agent", "EmbyPanelLite/1.0 health-check")
	resp, err := s.client.Do(req)
	if err != nil {
		return s.setNodeHealth(id, target, "offline", 0)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
	status := "online"
	if resp.StatusCode >= 500 {
		status = "offline"
	}
	return s.setNodeHealth(id, target, status, int(time.Since(start).Milliseconds()))
}

func (s *Server) setNodeHealth(id int64, target, status string, latency int) error {
	_, err := s.db.Exec(`UPDATE nodes SET status=?,latency=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND enabled=1 AND target_url=?`, status, latency, id, target)
	return err
}

func (s *Server) healthLoop(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	s.checkAllNodes()
	for {
		select {
		case <-ticker.C:
			s.checkAllNodes()
		case <-ctx.Done():
			return
		}
	}
}

func (s *Server) refreshNodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonErr(w, http.StatusMethodNotAllowed, errors.New("请使用 POST"))
		return
	}
	if err := s.checkAllNodes(); err != nil {
		jsonErr(w, http.StatusServiceUnavailable, err)
		return
	}
	s.listNodes(w)
}

func (s *Server) checkAllNodes() error {
	if !s.checkMu.TryLock() {
		return errors.New("正在检测节点，请稍后刷新")
	}
	defer s.checkMu.Unlock()
	rows, err := s.db.Query(`SELECT id FROM nodes WHERE enabled=1`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Limit health probes on small hosts. Return only after the last SQLite write.
	slots := make(chan struct{}, 6)
	var wg sync.WaitGroup
	var once sync.Once
	var failure error
	for _, id := range ids {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			if err := s.checkNode(id); err != nil {
				once.Do(func() { failure = err })
			}
		}()
	}
	wg.Wait()
	return failure
}

func (s *Server) proxyForNode(w http.ResponseWriter, r *http.Request, id int64, rest, entry string) {
	var target string
	var enabled int
	var full bool
	var policy string
	var threshold int
	if err := s.db.QueryRow(`SELECT target_url,enabled,coalesce(full_proxy,0),coalesce(policy,''),coalesce(threshold,85) FROM nodes LEFT JOIN node_entries ON node_id=id WHERE id=?`, id).Scan(&target, &enabled, &full, &policy, &threshold); err != nil {
		http.Error(w, "relay not found", 404)
		return
	}
	if enabled == 0 {
		http.Error(w, "relay disabled", 503)
		return
	}
	upstream, err := url.Parse(target)
	if err != nil {
		http.Error(w, "invalid upstream", 500)
		return
	}

	play := newPlayback(s, id, upstream, rest, entry, r)
	if s.smart != nil && policy != "" {
		s.smart.attach(id, policy, threshold, rest, play, r)
		full = true
	}
	if play.ticket != "" && (!full || !play.open(r)) {
		http.Error(w, "invalid or expired media link", http.StatusForbidden)
		return
	}
	observed := s.diagnostics.observe(id, full, rest, play, r)
	requestPath := "/"
	if rest != "" {
		requestPath += rest
	}
	originalQuery := r.URL.RawQuery
	targetPath := path.Join(upstream.Path, requestPath)
	if !strings.HasPrefix(targetPath, "/") {
		targetPath = "/" + targetPath
	}
	dest := *upstream
	dest.Path, dest.RawPath = targetPath, ""
	clientHost := r.Host
	scheme := "http"
	if s.viaHTTPS(r, false) {
		scheme = "https"
	}

	proxy := httputil.NewSingleHostReverseProxy(&dest)
	if full && play.active() {
		proxy.Transport = play
	}
	info, publicInfo := discoveryPath(rest)
	info = info && r.Method == http.MethodGet
	proxy.FlushInterval = -1
	director := proxy.Director
	proxy.Director = func(req *http.Request) {
		director(req)
		req.URL.Path = targetPath
		req.URL.RawPath = ""
		req.URL.RawQuery = originalQuery
		req.Host = upstream.Host
		if full && play.active() {
			play.prepare(req)
		}
		req.Header.Set("X-Relay-Node", strconv.FormatInt(id, 10))
		req.Header.Set("X-Forwarded-Proto", scheme)
		if info {
			req.Header.Set("Accept-Encoding", "identity")
			for _, h := range []string{"If-Modified-Since", "If-None-Match", "Range", "If-Range"} {
				req.Header.Del(h)
			}
		}
		cookies := req.Cookies()
		req.Header.Del("Cookie")
		for _, c := range cookies {
			if c.Name != "relay_session" {
				req.AddCookie(c)
			}
		}
	}
	proxy.ModifyResponse = func(resp *http.Response) error {
		play.success = resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent
		if play.routing != nil && play.routing.direct {
			if observed != nil {
				s.diagnostics.redirect(observed)
			}
			return nil
		}
		if full && play.active() {
			err := play.modify(resp)
			play.success = play.success && err == nil
			return err
		}
		if info {
			if publicInfo {
				s.probeOrigin(resp, r.Header.Get("Origin"))
			}
			if err := rewriteDiscovery(resp, s.advertisedAddress(r, entry)); err != nil {
				return err
			}
		}
		if location := resp.Header.Get("Location"); location != "" {
			if play.stream {
				resp.Header.Set("Cache-Control", "no-store, no-cache, must-revalidate")
			}
			if observed != nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
				if u, err := upstream.Parse(location); err == nil && !play.same(u) && (u.Scheme == "https" || u.Scheme == "http") {
					s.diagnostics.redirect(observed)
				}
			}
			if parsed, err := url.Parse(location); err == nil && parsed.Host == upstream.Host {
				parsed.Scheme = scheme
				parsed.Host = clientHost
				parsed.Path = entry + "/" + strings.TrimPrefix(parsed.Path, "/")
				parsed.RawPath = ""
				resp.Header.Set("Location", parsed.String())
			}
		}
		return nil
	}
	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, proxyErr error) {
		// Transport errors can contain signed URLs or API keys.
		if r.Context().Err() == nil {
			log.Printf("proxy node=%d error=%T", id, proxyErr)
		}
		http.Error(rw, "upstream unavailable", http.StatusBadGateway)
	}

	counted := &countingResponseWriter{ResponseWriter: w}
	defer func() {
		if counted.bytes > 0 {
			s.recordTraffic(id, counted.bytes, play.stream && play.success)
		}
	}()
	proxy.ServeHTTP(counted, r)
}

func (s *Server) recordTraffic(nodeID, bytes int64, media bool) {
	if bytes <= 0 {
		return
	}
	if s.smart != nil {
		h := &s.smart.health
		h.traffic.Lock()
		defer h.traffic.Unlock()
		h.trafficError.Store(s.writeTraffic(nodeID, bytes, media) != nil)
		return
	}
	if err := s.writeTraffic(nodeID, bytes, media); err != nil {
		log.Printf("traffic node=%d: write failed", nodeID)
	}
}
func (s *Server) writeTraffic(nodeID, bytes int64, media bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO traffic_events(node_id,bytes) SELECT id,? FROM nodes WHERE id=?`, bytes, nodeID); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE nodes SET traffic_gb=traffic_gb+?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, bytesToGB(bytes), nodeID); err != nil {
		return err
	}
	if media {
		if _, err = tx.Exec("UPDATE node_entries SET media_bytes=media_bytes+? WHERE node_id=?", bytes, nodeID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
