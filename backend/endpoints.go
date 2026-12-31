package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"
)

// Close only the accepting socket. Existing playback requests can drain normally.
type endpoint struct {
	addr    string
	handler http.Handler
	panel   bool
	ln      net.Listener
}

func (e *endpoint) bind(s *Server, local bool) error {
	addr := e.addr
	if local || !e.panel {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			return err
		}
		addr = net.JoinHostPort("127.0.0.1", port)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	e.ln = ln
	srv := &http.Server{Addr: addr, Handler: s.enforceProtocol(e.handler, addr, e.panel), ReadHeaderTimeout: 12 * time.Second, IdleTimeout: 2 * time.Minute}
	log.Printf("listening on %s", addr)
	go func() {
		if err := s.life.serve(srv, s.certs.listener(ln)); err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("listener %s: %v", addr, err)
		}
	}()
	return nil
}
func (s *Server) bindPair(local bool) error {
	var done []*endpoint
	for _, e := range []*endpoint{s.access.media, s.access.panel} {
		if e == nil {
			continue
		}
		wasBound := e.ln != nil
		if wasBound {
			e.ln.Close()
		}
		if err := e.bind(s, local); err != nil {
			if wasBound {
				err = errors.Join(err, e.bind(s, !local))
			}
			for _, b := range done {
				b.ln.Close()
				err = errors.Join(err, b.bind(s, !local))
			}
			return fmt.Errorf("端口切换失败：%w", err)
		}
		done = append(done, e)
	}
	return nil
}
