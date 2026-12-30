package main

import (
	"bufio"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Route new connections without rebinding ports or interrupting a playing stream.
// Reading the first byte off the accept loop prevents a slow peer blocking others.
type protocolListener struct {
	net.Listener
	ready chan net.Conn
	done  chan struct{}
	stop  sync.Once
	err   error
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func (l *protocolListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ready:
		return c, nil
	case <-l.done:
		return nil, l.err
	}
}
func (l *protocolListener) finish(err error) {
	l.stop.Do(func() { l.err = err; close(l.done); l.Listener.Close() })
}
func (l *protocolListener) Close() error { l.finish(net.ErrClosed); return nil }

func (m *certificateManager) listener(ln net.Listener) *protocolListener {
	l := &protocolListener{Listener: ln, ready: make(chan net.Conn), done: make(chan struct{})}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			pair := m.current.Load()
			if pair == nil {
				return nil, errors.New("HTTPS disabled")
			}
			return pair, nil
		}}
	slots := make(chan struct{}, 128)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				if e, ok := err.(net.Error); ok && e.Temporary() {
					time.Sleep(100 * time.Millisecond)
					continue
				}
				l.finish(err)
				return
			}
			if m.current.Load() == nil {
				select {
				case l.ready <- c:
				case <-l.done:
					c.Close()
					return
				}
				continue
			}
			select {
			case slots <- struct{}{}:
			default:
				c.Close()
				continue
			}
			go func(c net.Conn) {
				defer func() { <-slots }()
				c.SetReadDeadline(time.Now().Add(8 * time.Second))
				reader := bufio.NewReaderSize(c, 512)
				first, err := reader.Peek(1)
				if err != nil {
					c.Close()
					return
				}
				c.SetReadDeadline(time.Time{})
				var conn net.Conn = &bufferedConn{Conn: c, reader: reader}
				if first[0] == 0x16 {
					conn = tls.Server(conn, cfg)
				}
				select {
				case l.ready <- conn:
				case <-l.done:
					conn.Close()
				}
			}(c)
		}
	}()
	return l
}

func isTunnel(r *http.Request) bool {
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	return net.ParseIP(peer).IsLoopback() && (host == "localhost" || net.ParseIP(host).IsLoopback())
}

func (s *Server) enforceProtocol(next http.Handler, addr string, panel bool) http.Handler {
	_, port, _ := net.SplitHostPort(addr)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.domainRequest(w, r, panel, next) {
			return
		}
		m := &s.certs
		cert := m.current.Load()
		if m.shared.Load() && cert == nil && !(panel && isTunnel(r)) {
			http.Error(w, "HTTPS 证书不可用，请通过 SSH 隧道检查 Certbot", 503)
			return
		}
		if cert != nil && r.TLS == nil && !(panel && !m.manual && isTunnel(r)) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Connection", "close")
			if !m.manual && r.Method == http.MethodGet && !(panel && strings.HasPrefix(r.URL.Path, "/api/")) {
				host := s.setting("publicHost", "")
				if !publicIPv4(host) || cert.Leaf.VerifyHostname(host) != nil {
					http.Error(w, "请检查公网地址与 HTTPS 证书", 503)
					return
				}
				http.Redirect(w, r, "https://"+net.JoinHostPort(host, port)+r.URL.RequestURI(), http.StatusTemporaryRedirect)
				return
			}
			http.Error(w, "请通过 HTTPS 重新连接", http.StatusUpgradeRequired)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) serve(srv *http.Server, panel bool) error {
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return err
	}
	srv.Handler = s.enforceProtocol(srv.Handler, srv.Addr, panel)
	srv.ReadHeaderTimeout = 12 * time.Second
	srv.IdleTimeout = 2 * time.Minute
	log.Printf("listening on %s, TLS=%t", srv.Addr, s.certs.current.Load() != nil)
	return srv.Serve(s.certs.listener(ln))
}
