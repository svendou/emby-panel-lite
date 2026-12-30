package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

// The installer writes a one-shot request before systemd starts the web process.
// A failed or interrupted first deployment must never fall back to a public HTTP listener.
type bootstrapRequest struct {
	Config  routeConfig
	IP      string
	Install bool
}

func (s *Server) setupFile(name string) string { return filepath.Join(s.dataDir, "access-"+name) }
func (s *Server) bootstrapCommand(args []string) error {
	switch args[0] {
	case "--init-domain":
		if len(args) != 6 {
			return errors.New("需要模式、面板域名、影视域名、公网 IP 和依赖安装选择")
		}
		req := bootstrapRequest{routeConfig{args[1], args[2], args[3]}, args[4], args[5] == "yes"}
		if err := req.Config.validate(); err != nil {
			return err
		}
		if req.Config.Mode == "managed" && !publicIPv4(req.IP) {
			return errors.New("请填写 VPS 的公网 IPv4")
		}
		if active := s.access.active.Load(); active != nil {
			if *active != req.Config {
				return errors.New("已有域名入口，变更域名前请先在入口管理中恢复本机模式")
			}
			return nil
		}
		if err := writePrivate(s.setupFile("local"), []byte("1")); err != nil {
			return err
		}
		if err := writePrivate(s.setupFile("result"), []byte("等待服务启动")); err != nil {
			return err
		}
		b, err := json.Marshal(req)
		if err != nil {
			return err
		}
		return writePrivate(s.setupFile("request"), b)
	case "--local-only", "--direct":
		if args[0] == "--local-only" {
			if err := writePrivate(s.setupFile("local"), []byte("1")); err != nil {
				return err
			}
		}
		if _, err := s.db.Exec("BEGIN; DELETE FROM access_state; UPDATE node_entries SET node_domain=''; COMMIT"); err != nil {
			return err
		}
		for _, suffix := range []string{"request", "result", "local"} {
			if suffix == "local" && args[0] == "--local-only" {
				continue
			}
			if err := os.Remove(s.setupFile(suffix)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	return errors.New("不支持的部署操作")
}
func (s *Server) initLocal() error {
	_, err := os.Stat(s.setupFile("local"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.access.local.Store(err == nil && !s.domain())
	return nil
}
func (s *Server) localOnly() bool { return s.domain() || s.access.local.Load() }
func (s *Server) startBootstrap() {
	if !s.access.local.Load() {
		return
	}
	raw, err := os.ReadFile(s.setupFile("request"))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var req bootstrapRequest
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err == nil {
		err = req.Config.validate()
	}
	if err == nil {
		err = os.Remove(s.setupFile("request"))
	}
	if err != nil {
		s.setupResult("失败：" + err.Error())
		return
	}
	a := &s.access
	t := &trial{routeConfig: req.Config, Token: rand.Text(), Deadline: time.Now().Add(20 * time.Minute)}
	a.mu.Lock()
	a.busy = true
	a.pending.Store(t)
	a.mu.Unlock()
	go func() {
		s.setupResult("正在检查 DNS、反代和 HTTPS 证书")
		s.prepareAccess(t, "prepare", req.Install, req.IP)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.active.Load() != nil {
			s.setupResult("完成")
			return
		}
		if a.pending.Load() != t || !a.ready {
			s.setupResult("失败：" + a.failure)
			return
		}
		if err := s.switchAccess(&t.routeConfig); err != nil {
			e := errors.Join(err, s.cancelTrial(""))
			s.setupResult("失败：" + e.Error())
			return
		}
		if req.Config.Mode == "managed" {
			if _, err := s.db.Exec("INSERT OR REPLACE INTO settings(key,value) VALUES('publicHost',?)", req.IP); err != nil {
				log.Printf("保存托管公网地址失败: %v", err)
			}
		}
		s.setupResult("完成")
	}()
}
func (s *Server) setupResult(msg string) {
	log.Print(msg)
	if err := writePrivate(s.setupFile("result"), []byte(msg+"\n")); err != nil {
		log.Print(fmt.Errorf("保存部署结果: %w", err))
	}
}
