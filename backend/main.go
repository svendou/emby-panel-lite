package main

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	_ "modernc.org/sqlite"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

//go:embed web/*
var webFS embed.FS

var version = "dev"

type Server struct {
	cfRunning   atomic.Bool
	cfContext   context.Context
	life        serviceLife
	smart       *router
	diagnostics playbackDiagnostics
	media       mediaRelay
	guard       loginGuard
	access      accessManager
	certs       certificateManager
	db          *sql.DB
	client      *http.Client
	portMu      sync.Mutex
	portServers map[int]*portServer
	authMu      sync.Mutex
	checkMu     sync.Mutex
	writeMu     sync.Mutex
	dataDir     string
	sessions    map[string]time.Time
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "version":
			fmt.Println(version)
			return
		case "--gateway-helper", "--gateway-renew", "--gateway-remove", "--gateway-http3":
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
	if len(os.Args) > 1 && os.Args[1] == "--snapshot" {
		if len(os.Args) != 3 {
			log.Fatal("需要指定新快照路径")
		}
		if err := snapshot(dataDir, os.Args[2]); err != nil {
			log.Fatal(err)
		}
		return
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

	s := &Server{db: db, dataDir: dataDir, client: &http.Client{Timeout: 10 * time.Second}, portServers: map[int]*portServer{}, sessions: map[string]time.Time{}}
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
	viewZone, err = routingZone(os.Getenv("VIEW_TIME_ZONE"))
	if err != nil {
		log.Fatal("Invalid VIEW_TIME_ZONE. Use an IANA name such as Asia/Shanghai, or UTC.")
	}
	s.smart, err = newRouter(db)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s.life.task(func() { s.smart.run(ctx) })
	s.cfContext = ctx
	s.life.task(func() { s.cfLoop(ctx) })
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
	panelMux.HandleFunc("/api/storage", s.smart.storageAPI)
	panelMux.HandleFunc("/api/routing/budget", s.smart.budgetAPI)
	panelMux.HandleFunc("/api/usage", s.smart.usageAPI)
	panelMux.HandleFunc("/api/traffic", s.traffic)
	panelMux.HandleFunc("/api/diagnostics", s.diagnostics.api)
	panelMux.HandleFunc("/api/settings", s.settings)
	panelMux.HandleFunc("/api/cf", s.cfAPI)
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
	log.Printf("Emby Panel Lite listening on %s, database %s", addr, filepath.Join(dataDir, "emby-panel.db"))
	s.access.panel = &endpoint{addr: addr, handler: s.withSessionAuth(withCORS(panelMux)), panel: true}
	if err := s.bindPair(s.localOnly()); err != nil {
		log.Fatal(err)
	}
	if err := s.diagnostics.listenLocal(dataDir, &s.life); err != nil {
		log.Printf("本机播放诊断命令不可用: %v", err)
	}
	s.startBootstrap()
	s.life.task(func() { s.certificateLoop(ctx) })
	s.life.task(func() { s.healthLoop(ctx) })
	<-ctx.Done()
	stop()
	if !s.life.drain(6*time.Second, 5*time.Second) {
		log.Print("service drain timed out")
	}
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
