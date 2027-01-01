package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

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
	rows, err := s.db.Query(`SELECT id,public_port,relay_port FROM nodes JOIN node_entries ON node_id=id WHERE ingress='port' AND enabled=1`)
	if err != nil {
		return
	}
	desired := map[int]int64{}
	for rows.Next() {
		var id int64
		var port, relay int
		if rows.Scan(&id, &port, &relay) == nil {
			if relay > 0 {
				desired[relay] = id
			}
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
		s.proxyEntry(w, r, id, strings.TrimPrefix(r.URL.Path, "/"), port)
	})
	addr := fmt.Sprintf("0.0.0.0:%d", port)
	srv := &http.Server{Addr: addr, Handler: s.enforceProtocol(handler, addr, false), ReadHeaderTimeout: 12 * time.Second, IdleTimeout: 2 * time.Minute}
	s.portServers[port] = srv
	pl := s.certs.listener(ln)
	go func() {
		if err := s.life.serve(srv, pl); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("port proxy %d stopped: %v", port, err)
		}
		s.portMu.Lock()
		defer s.portMu.Unlock()
		if s.portServers[port] == srv {
			delete(s.portServers, port)
		}
	}()
}
