package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
)

// Use a sibling of the media host, or a child when media is the registrable domain.
func (c routeConfig) nodeSuffix() string {
	if c.Mode != "managed" && c.Mode != "custom" {
		return ""
	}
	media, _, _ := strings.Cut(c.Media, ":")
	root, err := publicsuffix.EffectiveTLDPlusOne(media)
	if err != nil {
		return ""
	}
	if media == root {
		return root
	}
	_, suffix, _ := strings.Cut(media, ".")
	return suffix
}
func (c routeConfig) allowsNode(host string) bool {
	_, suffix, _ := strings.Cut(host, ".")
	return validDomain(host) && suffix == c.nodeSuffix() && host != strings.Split(c.Panel, ":")[0] && host != strings.Split(c.Media, ":")[0]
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
	if s.db.QueryRow("SELECT node_id FROM node_entries WHERE node_domain=? AND node_domain<>''", host).Scan(&id) != nil {
		return false
	}
	req := r.WithContext(context.WithValue(r.Context(), verifiedHostKey{}, host))
	s.proxyForNode(w, req, id, strings.TrimPrefix(r.URL.Path, "/"), "")
	return true
}

func (s *Server) chooseDomain(old Node, slug string, use *bool, label string) (string, error) {
	if use == nil {
		return old.NodeDomain, nil
	}
	if !*use {
		return "", nil
	}
	c := s.access.active.Load()
	if c == nil || c.nodeSuffix() == "" {
		return "", errors.New("独立子域名需要启用域名托管")
	}
	label = strings.ToLower(strings.TrimSpace(label))
	if label == "" {
		label = slug
	}
	host := label + "." + c.nodeSuffix()
	if !domainLabel.MatchString(label) || !c.allowsNode(host) {
		return "", errors.New("子域名只能使用英文字母、数字和中间的连字符，不能与面板或影视域名相同")
	}
	var taken bool
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM node_entries WHERE node_domain=? AND node_id<>?)", host, old.ID).Scan(&taken); err != nil {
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

// Serialize with access switches and node edits. No SQLite transaction is held during ACME.
// Stage and verify the new vhost before retiring the previous one.
func (s *Server) changeDomain(from, to string, report func(string)) (func(), error) {
	if from == to {
		return func() {}, nil
	}
	a := &s.access
	c := a.active.Load()
	if c != nil && c.Mode == "custom" {
		return func() {}, nil
	}
	if c == nil || c.Mode != "managed" {
		return nil, errors.New("当前未启用域名托管，请刷新")
	}
	ip := s.setting("publicHost", "")
	apply := func(action, host string) error {
		if host == "" {
			return nil
		}
		_, err := a.helper(gatewayRequest{Action: action, Config: *c, IP: ip, NodeHost: host, progress: report})
		return err
	}
	if to != "" {
		if err := apply("add-node", to); err != nil {
			return nil, err
		}
		trialConfig := *c
		trialConfig.Panel = ""
		trialConfig.Media = to
		if report != nil {
			report("正在验证新入口的 HTTPS 证书和转发")
		}
		t := &trial{routeConfig: trialConfig, Token: rand.Text()}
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
