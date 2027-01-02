package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Status runs outside systemd, even with the service stopped. Do not migrate
// the database, read credentials or open any network listeners here.
func accessSummary(dir string, compact bool) (string, error) {
	path, err := filepath.Abs(filepath.Join(dir, "emby-panel.db"))
	if err != nil {
		return "", err
	}
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(800)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return "", err
	}
	defer db.Close()
	s := &Server{db: db, dataDir: dir}
	if err = s.readAccess(); err != nil {
		return "", err
	}
	if err = s.initLocal(); err != nil {
		return "", err
	}
	if s.access.local.Load() {
		return "当前仅本机监听，请使用 SSH 隧道或在脚本中重试域名配置\n", nil
	}
	if !s.domain() {
		https := os.Getenv("TLS_CERT_FILE") != "" && os.Getenv("TLS_KEY_FILE") != ""
		for _, name := range []string{"active.pem", "shared"} {
			_, err = os.Stat(filepath.Join(dir, "managed-tls", name))
			if err == nil {
				https = true
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		}
		// Only the configured protocol is needed for display, never the private key.
		s.certs.shared.Store(https)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "管理面板: %s\n", terminalText(s.displayPanel()))
	var dual bool
	if err = db.QueryRow("SELECT count(*)=2 FROM pragma_table_info('node_entries') WHERE name IN ('relay_domain','relay_port')").Scan(&dual); err != nil {
		return "", err
	}
	extra := ", '', 0"
	if dual {
		extra = ",relay_domain,relay_port"
	}
	var cfColumn bool
	if err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('node_entries') WHERE name='cf_domain')").Scan(&cfColumn); err != nil {
		return "", err
	}
	cfField := ", ''"
	if cfColumn {
		cfField = ",cf_domain"
	}
	query := `SELECT id,name,enabled,ingress,public_port,short_id,node_domain` + extra + cfField + ` FROM nodes JOIN node_entries ON node_id=id ORDER BY enabled DESC,id DESC`
	if compact {
		query += " LIMIT 5"
	}
	rows, err := db.Query(query)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var nodes []Node
	for rows.Next() {
		var n Node
		if err = rows.Scan(&n.ID, &n.Name, &n.Enabled, &n.Ingress, &n.PublicPort, &n.ShortID, &n.NodeDomain, &n.RelayDomain, &n.RelayPort, &n.CFDomain); err != nil {
			return "", err
		}
		nodes = append(nodes, n)
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	if len(nodes) > 0 {
		b.WriteString("节点地址\n")
	}
	for i, n := range nodes {
		if compact && i == 4 {
			b.WriteString("  更多节点请到「入口管理 → 查看当前入口」\n")
			break
		}
		name := terminalText(n.Name)
		if !n.Enabled {
			name += "（已暂停）"
		}
		n = s.nodeShape(n)
		addr := n.PublicURL
		if n.RelayURL != "" {
			addr = "直连 " + n.PublicURL + "  VPS " + n.RelayURL
		}
		if n.CFURL != "" {
			if addr != "" {
				addr += "  "
			}
			addr += "CF " + n.CFURL
		}
		if addr == "" {
			addr = "待配置入口"
		}
		fmt.Fprintf(&b, "  %s  %s\n", name, terminalText(addr))
	}
	return b.String(), nil
}

// Prevent multiline names and terminal control sequences from altering the menu.
func terminalText(text string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, text)
}
