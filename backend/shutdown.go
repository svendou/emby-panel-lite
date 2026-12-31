package main

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

// Every permanent listener (including listeners retired by a rebind) shares
// the same deadline. Never hold the registry lock while draining handlers.
type serviceLife struct {
	mu      sync.Mutex
	closing bool
	servers map[*http.Server]struct{}
	work    sync.WaitGroup
}

func (l *serviceLife) task(fn func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closing {
		l.work.Go(fn)
	}
}
func (l *serviceLife) serve(srv *http.Server, ln net.Listener) error {
	l.mu.Lock()
	if l.closing {
		l.mu.Unlock()
		ln.Close()
		return http.ErrServerClosed
	}
	if l.servers == nil {
		l.servers = make(map[*http.Server]struct{})
	}
	l.servers[srv] = struct{}{}
	handler := srv.Handler
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		if l.closing {
			l.mu.Unlock()
			http.Error(w, "service stopping", http.StatusServiceUnavailable)
			return
		}
		l.work.Add(1)
		l.mu.Unlock()
		defer l.work.Done()
		handler.ServeHTTP(w, r)
	})
	l.mu.Unlock()
	err := srv.Serve(ln)
	// A rebind closes the old socket while keeping existing transfers alive.
	// Keep the server reachable until those transfers have really drained.
	l.mu.Lock()
	stopping := l.closing
	l.mu.Unlock()
	if !stopping {
		_ = srv.Shutdown(context.Background())
	}
	l.mu.Lock()
	delete(l.servers, srv)
	l.mu.Unlock()
	return err
}

func (l *serviceLife) drain(grace, cleanup time.Duration) bool {
	l.mu.Lock()
	l.closing = true
	var servers []*http.Server
	for srv := range l.servers {
		servers = append(servers, srv)
	}
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	var stops sync.WaitGroup
	for _, srv := range servers {
		stops.Go(func() {
			if err := srv.Shutdown(ctx); err != nil {
				_ = srv.Close()
			}
		})
	}
	done := make(chan struct{})
	go func() { stops.Wait(); l.work.Wait(); close(done) }()
	timer := time.NewTimer(grace + cleanup)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}
