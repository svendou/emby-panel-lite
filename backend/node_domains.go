package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

func (c routeConfig) allowsNode(host string) bool {
	return (c.Mode == "managed" || c.Mode == "custom") && validDomain(host) && host != hostname(c.Panel)
}

type verifiedHostKey struct{}

func verifiedNodeHost(r *http.Request) string {
	host, _ := r.Context().Value(verifiedHostKey{}).(string)
	return host
}

// Select the node before dispatching paths, including legacy /proxy/ and /wfc/ paths.
func (s *Server) routeNodeHost(w http.ResponseWriter, r *http.Request, c routeConfig) bool {
	host := strings.ToLower(strings.TrimSuffix(r.Host, ":443"))
	if !loopback(r) || r.Header.Get("X-Forwarded-Proto") != "https" || !c.allowsNode(host) {
		return false
	}
	var id int64
	if s.db.QueryRow("SELECT node_id FROM node_entries WHERE ?1 IN (node_domain,relay_domain,cf_domain)", host).Scan(&id) != nil {
		return false
	}
	req := r.WithContext(context.WithValue(r.Context(), verifiedHostKey{}, host))
	s.proxyEntry(w, req, id, strings.TrimPrefix(r.URL.Path, "/"), 0)
	return true
}

func (s *Server) chooseDomain(old Node, input string) (string, error) {
	host := strings.ToLower(strings.TrimSpace(input))
	if host == "" {
		return "", nil
	}
	c := s.access.active.Load()
	if c == nil || !c.allowsNode(host) {
		return "", errors.New("请输入完整节点域名，不含协议、端口或路径，且不能与面板域名相同")
	}
	var taken bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM node_entries WHERE ?1 IN (node_domain,relay_domain,cf_domain) AND node_id<>?2)", host, old.ID).Scan(&taken); err != nil {
		return "", err
	}
	if taken {
		return "", fmt.Errorf("%s 已被其他节点使用", host)
	}
	return host, nil
}

type domainProgress struct{ key, stage string }

func (s *Server) domainProgress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "仅支持 GET", 405)
		return
	}
	stage := ""
	if p := s.access.nodeProgress.Load(); p != nil && p.key == r.Header.Get("X-Node-Task") {
		stage = p.stage
	}
	jsonOut(w, map[string]string{"stage": stage})
}

// Compare sets so promoting an existing address never replaces its certificate.
func (s *Server) changeDomains(old Node, host, relay, cf string, report func(string)) (func(), error) {
	var undo []func()
	rollback := func() {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
	}
	var changes [][2]string
	previous := []string{old.NodeDomain, old.RelayDomain, old.CFDomain}
	next := []string{host, relay, cf}
	for _, h := range next {
		if h != "" && !slices.Contains(previous, h) {
			changes = append(changes, [2]string{"", h})
		}
	}
	for _, h := range previous {
		if h != "" && !slices.Contains(next, h) {
			changes = append(changes, [2]string{h, ""})
		}
	}
	for _, change := range changes {
		revert, err := s.changeDomain(change[0], change[1], report)
		if err != nil {
			rollback()
			return nil, err
		}
		undo = append(undo, revert)
	}
	return rollback, nil
}

// Serialize with access switches and node edits. No SQLite transaction is held during ACME.
// Stage and verify the new vhost before retiring the previous one.
func (s *Server) changeDomain(from, to string, report func(string)) (func(), error) {
	if from == to {
		return func() {}, nil
	}
	a := &s.access
	c := a.active.Load()
	if c == nil || (c.Mode != "managed" && c.Mode != "custom") {
		return nil, errors.New("当前未启用域名托管，请刷新")
	}
	ip := s.setting("publicHost", "")
	apply := func(action, host string) error {
		if host == "" || c.Mode == "custom" {
			return nil
		}
		_, err := a.helper(gatewayRequest{Action: action, Config: *c, IP: ip, NodeHost: host, progress: report})
		return err
	}
	if to != "" {
		if err := apply("add-node", to); err != nil {
			return nil, err
		}
		trialConfig := routeConfig{Mode: c.Mode}

		if report != nil {
			report("正在验证新入口的 HTTPS 证书和转发")
		}
		t := &trial{routeConfig: trialConfig, NodeHost: to, Token: rand.Text()}
		a.nodeTrial.Store(t)
		var err error
		for i := 0; i < 5; i++ {
			if i > 0 {
				time.Sleep(500 * time.Millisecond)
			}
			if _, err = a.probe(t); err == nil {
				break
			}
		}
		a.nodeTrial.Store(nil)
		if err != nil {
			return nil, errors.Join(err, apply("drop-node", to))
		}
	}
	if err := apply("drop-node", from); err != nil {
		return nil, errors.Join(err, apply("drop-node", to))
	}
	return func() {
		if err := errors.Join(apply("restore-node", from), apply("drop-node", to)); err != nil {
			log.Printf("节点域名回滚失败: %v", err)
		}
	}, nil
}
