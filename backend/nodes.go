package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Node struct {
	CFSmart           bool     `json:"cfSmart"`
	CFDomain          string   `json:"cfDomain"`
	CFPreferredDomain string   `json:"cfPreferredDomain"`
	CFURL             string   `json:"cfUrl"`
	CFBytes           int64    `json:"cfBytes"`
	RelayDomain       string   `json:"relayDomain"`
	RelayPort         int      `json:"relayPort"`
	RelayURL          string   `json:"relayUrl"`
	DirectBytes       int64    `json:"directBytes"`
	RelayBytes        int64    `json:"relayBytes"`
	Strategy          strategy `json:"strategy"`
	FullProxy         bool     `json:"fullProxy"`
	MediaBytes        int64    `json:"mediaBytes"`
	ShortID           string   `json:"shortId"`
	HasCredentials    bool     `json:"hasCredentials"`
	ID                int64    `json:"id"`
	Name              string   `json:"name"`
	TargetURL         string   `json:"targetUrl"`
	PublicURL         string   `json:"publicUrl"`
	PublicPort        int      `json:"publicPort"`
	Ingress           string   `json:"ingress"`
	Status            string   `json:"status"`
	Latency           int      `json:"latency"`
	Traffic           float64  `json:"traffic"`
	Mode              string   `json:"mode"`
	NodeDomain        string   `json:"nodeDomain"`
	Updated           string   `json:"updated"`
	Enabled           bool     `json:"enabled"`
}

func modeFor(ingress string) string {
	return map[string]string{"root": "独立域名", "port": "独立端口"}[ingress]
}

func (s *Server) nodeShape(n Node) Node {
	n.Mode = "待配置入口"
	n.PublicURL, n.RelayURL, n.CFURL = "", "", ""
	if c := s.access.active.Load(); c != nil && c.allowsNode(n.CFDomain) {
		n.Mode = "独立域名"
		n.CFURL = "https://" + n.CFDomain
	}
	if n.Ingress == "path" {
		n.Ingress = "root"
	}
	if c := s.access.active.Load(); c != nil && c.allowsNode(n.NodeDomain) {
		n.Mode = "独立域名"
		n.PublicURL = "https://" + n.NodeDomain
		if c.allowsNode(n.RelayDomain) {
			n.RelayURL = "https://" + n.RelayDomain
		}
	} else if n.Ingress == "port" && !s.localOnly() {
		n.Mode = "独立端口"
		base, err := url.Parse(s.publicBase())
		if err == nil {
			base.Host = net.JoinHostPort(base.Hostname(), strconv.Itoa(n.PublicPort))
			n.PublicURL = strings.TrimRight(base.String(), "/")
			if n.RelayPort > 0 {
				base.Host = net.JoinHostPort(base.Hostname(), strconv.Itoa(n.RelayPort))
				n.RelayURL = strings.TrimRight(base.String(), "/")
			}
		} else {
			n.PublicURL = fmt.Sprintf("%s:%d", s.publicBase(), n.PublicPort)
		}
	}
	return n
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	jsonOut(w, map[string]any{"ok": true, "database": "sqlite", "proxy": os.Getenv("PROXY_ADDR") != "", "version": version, "viewZone": viewZone.String(), "time": now, "zoneOffsets": zoneOffsets(now, viewZone)})
}

func (s *Server) nodes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.listNodes(w)
	case http.MethodPost:
		s.saveNode(w, r, 0)
	default:
		jsonErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

func (s *Server) listNodes(w http.ResponseWriter) {
	rows, err := s.db.Query(nodeQuery + " ORDER BY id DESC")
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()
	items := []Node{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			jsonErr(w, 500, err)
			return
		}
		items = append(items, n)
	}
	if err := rows.Err(); err != nil {
		jsonErr(w, 500, err)
		return
	}
	for i := range items {
		items[i] = s.nodeShape(items[i])
	}
	jsonOut(w, map[string]any{"items": items})
}

func (s *Server) nodeAction(w http.ResponseWriter, r *http.Request) {
	raw := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/nodes/"), "/")
	parts := strings.Split(raw, "/")
	idText := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil {
		jsonErr(w, 400, err)
		return
	}
	if len(parts) > 2 || id <= 0 || (action != "" && r.Method != http.MethodPost) {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodPost && action == "credentials" {
		s.showCredentials(w, r, id)
		return
	}
	if r.Method == http.MethodPut {
		s.saveNode(w, r, id)
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	switch r.Method {
	case http.MethodPost:
		if action != "toggle" {
			jsonErr(w, http.StatusNotFound, errors.New("unknown node action"))
			return
		}
		n, err := scanNode(s.db.QueryRow(nodeQuery+" WHERE id=?", id))
		if err != nil {
			jsonErr(w, 404, errors.New("node not found"))
			return
		}
		nextEnabled := !n.Enabled
		var listeners heldPorts
		if nextEnabled && n.Ingress == "port" && !s.localOnly() {
			var code int
			listeners, code, err = s.preparePorts(&nodeInput{Ingress: "port", PublicPort: n.PublicPort, RelayPort: n.RelayPort}, Node{ID: id})
			if err != nil {
				jsonErr(w, code, err)
				return
			}
			defer listeners.close()
		}
		nextStatus := "offline"
		if nextEnabled {
			nextStatus = "checking"
		}
		release := s.smart.guardChange(id)
		defer release(false)
		if _, err := s.db.Exec(`UPDATE nodes SET status=?,enabled=?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, nextStatus, boolInt(nextEnabled), id); err != nil {
			jsonErr(w, 500, err)
			return
		}
		release(true)
		if nextEnabled {
			listeners.start(s, id)
			s.life.task(func() { s.checkNode(id) })
		}
		s.reconcilePortProxies()
		jsonOut(w, map[string]any{"status": nextStatus, "enabled": nextEnabled})
	case http.MethodDelete:
		n, err := scanNode(s.db.QueryRow(nodeQuery+" WHERE id=?", id))
		if err != nil {
			http.Error(w, "节点不存在，请刷新", 404)
			return
		}
		undo, err := s.changeDomains(n, "", "", "", nil)
		if err != nil {
			jsonErr(w, 409, err)
			return
		}
		release := s.smart.guardChange(id)
		defer release(false)
		if _, err := s.db.Exec(`DELETE FROM nodes WHERE id=?`, id); err != nil {
			undo()
			jsonErr(w, 500, err)
			return
		}

		release(true)
		s.diagnostics.forget(id)
		s.reconcilePortProxies()
		jsonOut(w, map[string]bool{"deleted": true})
	default:
		jsonErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}
