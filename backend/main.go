package main

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed web/*
var webFS embed.FS

type Server struct {
	db     *sql.DB
	client *http.Client
}

type Node struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	TargetURL  string  `json:"targetUrl"`
	PublicURL  string  `json:"publicUrl"`
	PublicPort int     `json:"publicPort"`
	Ingress    string  `json:"ingress"`
	Status     string  `json:"status"`
	Latency    int     `json:"latency"`
	Traffic    float64 `json:"traffic"`
	Mode       string  `json:"mode"`
	Updated    string  `json:"updated"`
	Enabled    bool    `json:"enabled"`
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
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "../data"
	}
	if err := os.MkdirAll(dataDir, 0750); err != nil {
		log.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "emby-panel.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if err := migrate(db); err != nil {
		log.Fatal(err)
	}

	s := &Server{db: db, client: &http.Client{Timeout: 10 * time.Second}}
	go s.healthLoop(context.Background())

	panelMux := http.NewServeMux()
	panelMux.HandleFunc("/api/health", s.health)
	panelMux.HandleFunc("/api/nodes", s.nodes)
	panelMux.HandleFunc("/api/nodes/", s.nodeAction)
	panelMux.HandleFunc("/api/traffic", s.traffic)
	panelMux.HandleFunc("/api/settings", s.settings)
	static, _ := fs.Sub(webFS, "web")
	panelMux.Handle("/", http.FileServer(http.FS(static)))

	proxyAddr := os.Getenv("PROXY_ADDR")
	if proxyAddr != "" {
		proxyMux := http.NewServeMux()
		proxyMux.HandleFunc("/proxy/", s.proxy)
		go func() {
			log.Printf("public relay listening on %s", proxyAddr)
			if err := http.ListenAndServe(proxyAddr, proxyMux); err != nil {
				log.Printf("public relay stopped: %v", err)
			}
		}()
	}

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8788"
	}
	log.Printf("relay desk listening on %s, database %s", addr, filepath.Join(dataDir, "emby-panel.db"))
	log.Fatal(http.ListenAndServe(addr, withCORS(panelMux)))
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
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT OR IGNORE INTO settings(key,value) VALUES
 ('publicHost','216.36.90.135'),('publicPort','443'),('upstream','wfc.vban.xyz');`)
	return err
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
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
	return map[string]string{"root": "全量反代", "path": "路径入口", "port": "独立端口"}[ingress]
}

func (s *Server) setting(key, fallback string) string {
	var value string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&value); err != nil || value == "" {
		return fallback
	}
	return value
}

func (s *Server) publicBase() string {
	if value := strings.TrimRight(os.Getenv("PUBLIC_BASE_URL"), "/"); value != "" {
		return value
	}
	host := s.setting("publicHost", "127.0.0.1")
	port := os.Getenv("PROXY_PORT")
	if port == "" {
		port = s.setting("publicPort", "58443")
	}
	if port == "80" {
		return "http://" + host
	}
	return "http://" + host + ":" + port
}

func (s *Server) nodeShape(n Node) Node {
	n.Mode = modeFor(n.Ingress)
	n.PublicURL = fmt.Sprintf("%s/proxy/%d", s.publicBase(), n.ID)
	return n
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	jsonOut(w, map[string]any{"ok": true, "database": "sqlite", "proxy": os.Getenv("PROXY_ADDR") != "", "time": time.Now().UTC()})
}

func (s *Server) nodes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.listNodes(w)
	case http.MethodPost:
		s.createNode(w, r)
	default:
		jsonErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

func (s *Server) listNodes(w http.ResponseWriter) {
	rows, err := s.db.Query(`SELECT id,name,target_url,public_port,ingress,status,latency,traffic_gb,enabled,updated_at FROM nodes ORDER BY id DESC`)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	items := []Node{}
	for rows.Next() {
		var n Node
		var enabled int
		if err := rows.Scan(&n.ID, &n.Name, &n.TargetURL, &n.PublicPort, &n.Ingress, &n.Status, &n.Latency, &n.Traffic, &enabled, &n.Updated); err != nil {
			jsonErr(w, 500, err)
			return
		}
		n.Enabled = enabled == 1
		items = append(items, s.nodeShape(n))
	}
	jsonOut(w, map[string]any{"items": items})
}

func (s *Server) createNode(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name       string `json:"name"`
		TargetURL  string `json:"targetUrl"`
		PublicPort int    `json:"publicPort"`
		Ingress    string `json:"ingress"`
		Enabled    bool   `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		jsonErr(w, 400, err)
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	input.TargetURL = strings.TrimRight(strings.TrimSpace(input.TargetURL), "/")
	parsed, err := url.Parse(input.TargetURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		jsonErr(w, 400, errors.New("name and valid https targetUrl are required"))
		return
	}
	if input.PublicPort < 1 || input.PublicPort > 65535 {
		input.PublicPort = 443
	}
	if input.Ingress == "" {
		input.Ingress = "root"
	}
	if input.Ingress != "root" && input.Ingress != "path" && input.Ingress != "port" {
		jsonErr(w, 400, errors.New("invalid ingress mode"))
		return
	}
	result, err := s.db.Exec(`INSERT INTO nodes(name,target_url,public_port,ingress,status,enabled) VALUES(?,?,?,?,?,?)`, input.Name, input.TargetURL, input.PublicPort, input.Ingress, "checking", boolInt(input.Enabled))
	if err != nil {
		jsonErr(w, 500, err)
		return
	}
	id, _ := result.LastInsertId()
	node := s.nodeShape(Node{ID: id, Name: input.Name, TargetURL: input.TargetURL, PublicPort: input.PublicPort, Ingress: input.Ingress, Status: "checking", Enabled: input.Enabled, Updated: "刚刚"})
	go s.checkNode(id)
	jsonOut(w, map[string]any{"node": node})
}

func (s *Server) nodeAction(w http.ResponseWriter, r *http.Request) {
	idText := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/nodes/"), "/")
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil {
		jsonErr(w, 400, err)
		return
	}
	switch r.Method {
	case http.MethodPost:
		var enabled int
		var status string
		if err := s.db.QueryRow(`SELECT enabled,status FROM nodes WHERE id=?`, id).Scan(&enabled, &status); err != nil {
			jsonErr(w, 404, errors.New("node not found"))
			return
		}
		nextEnabled := enabled == 0
		nextStatus := "offline"
		if nextEnabled {
			nextStatus = "checking"
		}
		if _, err := s.db.Exec(`UPDATE nodes SET status=?,enabled=?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, nextStatus, boolInt(nextEnabled), id); err != nil {
			jsonErr(w, 500, err)
			return
		}
		if nextEnabled {
			go s.checkNode(id)
		}
		jsonOut(w, map[string]any{"status": nextStatus, "enabled": nextEnabled})
	case http.MethodDelete:
		if _, err := s.db.Exec(`DELETE FROM nodes WHERE id=?`, id); err != nil {
			jsonErr(w, 500, err)
			return
		}
		_, _ = s.db.Exec(`DELETE FROM traffic_events WHERE node_id=?`, id)
		jsonOut(w, map[string]bool{"deleted": true})
	default:
		jsonErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

func (s *Server) traffic(w http.ResponseWriter, r *http.Request) {
	var todayBytes, monthBytes int64
	var todayRequests int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(bytes),0) FROM traffic_events WHERE created_at >= datetime('now','start of day')`).Scan(&todayBytes)
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(bytes),0) FROM traffic_events WHERE created_at >= datetime('now','start of month')`).Scan(&monthBytes)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM traffic_events WHERE created_at >= datetime('now','start of day')`).Scan(&todayRequests)
	jsonOut(w, map[string]any{"today": bytesToGB(todayBytes), "month": bytesToGB(monthBytes), "quota": 1500, "requests": todayRequests})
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
				out[k] = v
			}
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

func (s *Server) checkNode(id int64) {
	var target string
	var enabled int
	if err := s.db.QueryRow(`SELECT target_url,enabled FROM nodes WHERE id=?`, id).Scan(&target, &enabled); err != nil || enabled == 0 {
		return
	}
	probe := strings.TrimRight(target, "/") + "/System/Info/Public"
	start := time.Now()
	req, err := http.NewRequest(http.MethodGet, probe, nil)
	if err != nil {
		s.setNodeHealth(id, "offline", 0)
		return
	}
	req.Header.Set("User-Agent", "RelayDesk/1.0 health-check")
	resp, err := s.client.Do(req)
	if err != nil {
		s.setNodeHealth(id, "offline", 0)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
	status := "online"
	if resp.StatusCode >= 500 {
		status = "offline"
	}
	s.setNodeHealth(id, status, int(time.Since(start).Milliseconds()))
}

func (s *Server) setNodeHealth(id int64, status string, latency int) {
	_, _ = s.db.Exec(`UPDATE nodes SET status=?,latency=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND enabled=1`, status, latency, id)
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

func (s *Server) checkAllNodes() {
	rows, err := s.db.Query(`SELECT id FROM nodes WHERE enabled=1`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			go s.checkNode(id)
		}
	}
}

func (s *Server) proxy(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimPrefix(r.URL.Path, "/proxy/")
	parts := strings.SplitN(raw, "/", 2)
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		http.Error(w, "invalid relay id", 400)
		return
	}
	var target string
	var enabled int
	if err := s.db.QueryRow(`SELECT target_url,enabled FROM nodes WHERE id=?`, id).Scan(&target, &enabled); err != nil {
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

	requestPath := "/"
	if len(parts) == 2 && parts[1] != "" {
		requestPath += parts[1]
	}
	originalQuery := r.URL.RawQuery
	targetPath := path.Join(upstream.Path, requestPath)
	if !strings.HasPrefix(targetPath, "/") {
		targetPath = "/" + targetPath
	}
	upstream.Path = targetPath
	clientHost := r.Host

	proxy := httputil.NewSingleHostReverseProxy(upstream)
	proxy.FlushInterval = -1
	director := proxy.Director
	proxy.Director = func(req *http.Request) {
		director(req)
		req.URL.Path = targetPath
		req.URL.RawPath = ""
		req.URL.RawQuery = originalQuery
		req.Host = upstream.Host
		req.Header.Set("X-Relay-Node", strconv.FormatInt(id, 10))
		req.Header.Set("X-Forwarded-Proto", "http")
	}
	proxy.ModifyResponse = func(resp *http.Response) error {
		if location := resp.Header.Get("Location"); location != "" {
			if parsed, err := url.Parse(location); err == nil && parsed.Host == upstream.Host {
				parsed.Scheme = "http"
				parsed.Host = clientHost
				parsed.Path = "/proxy/" + strconv.FormatInt(id, 10) + "/" + strings.TrimPrefix(parsed.Path, "/")
				resp.Header.Set("Location", parsed.String())
			}
		}
		return nil
	}
	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, proxyErr error) {
		log.Printf("proxy node=%d error=%v", id, proxyErr)
		http.Error(rw, "upstream unavailable", http.StatusBadGateway)
	}

	counted := &countingResponseWriter{ResponseWriter: w}
	proxy.ServeHTTP(counted, r)
	if counted.bytes > 0 {
		s.recordTraffic(id, counted.bytes)
	}
}

func (s *Server) recordTraffic(nodeID, bytes int64) {
	if bytes <= 0 {
		return
	}
	_, _ = s.db.Exec(`INSERT INTO traffic_events(node_id,bytes) VALUES(?,?)`, nodeID, bytes)
	_, _ = s.db.Exec(`UPDATE nodes SET traffic_gb=traffic_gb+?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, bytesToGB(bytes), nodeID)
}
