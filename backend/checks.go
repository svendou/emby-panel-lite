package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

func (s *Server) checkNode(id int64) error { return s.checkNodeContext(context.Background(), id) }
func (s *Server) checkNodeContext(ctx context.Context, id int64) error {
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probe, nil)
	if err != nil {
		return s.setNodeHealth(id, target, "offline", 0)
	}
	req.Header.Set("User-Agent", "EmbyPanelLite/1.0 health-check")
	resp, err := s.client.Do(req)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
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
	s.checkAllContext(ctx)
	for {
		select {
		case <-ticker.C:
			s.checkAllContext(ctx)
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

func (s *Server) checkAllNodes() error { return s.checkAllContext(context.Background()) }
func (s *Server) checkAllContext(ctx context.Context) error {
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
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			if err := s.checkNodeContext(ctx, id); err != nil {
				once.Do(func() { failure = err })
			}
		}()
	}
	wg.Wait()
	return failure
}
