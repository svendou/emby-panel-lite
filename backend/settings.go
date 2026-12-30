package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"
)

func (s *Server) setting(key, fallback string) string {
	var value string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&value); err != nil || value == "" {
		return fallback
	}
	return value
}

func (s *Server) publicBase() string {
	if c := s.access.active.Load(); c != nil {
		return "https://" + c.Media
	}
	host := s.setting("publicHost", "")
	if host == "" {
		if base := strings.TrimRight(os.Getenv("PUBLIC_BASE_URL"), "/"); base != "" {
			return base
		}
		host = "127.0.0.1"
	}
	port := s.proxyPort()
	scheme := "http"
	if s.certs.current.Load() != nil || s.certs.shared.Load() {
		scheme = "https"
	}
	if (port == "80" && scheme == "http") || (port == "443" && scheme == "https") {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.db.Query(`SELECT key,value FROM settings`)
		if err != nil {
			jsonErr(w, 500, err)
			return
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err == nil {
				if strings.HasPrefix(k, "panel_") {
					continue
				}
				out[k] = v
			}
		}
		out["proxyPort"] = s.proxyPort()
		out["panelPort"] = panelPort()
		out["publicBase"] = s.publicBase()
		out["panelURL"] = s.displayPanel()
		out["accessMode"] = "direct"
		out["nodeSuffix"] = ""
		if s.access.local.Load() {
			out["localOnly"] = "true"
		}
		if c := s.access.active.Load(); c != nil {
			out["accessMode"] = c.Mode
			out["nodeSuffix"] = c.nodeSuffix()
			out["certificateWarning"] = s.domainWarning()
		} else {
			out["certificateWarning"] = s.certs.warning()
		}
		jsonOut(w, out)
		return
	}
	if r.Method == http.MethodPut {
		var input map[string]string
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			jsonErr(w, 400, err)
			return
		}
		s.certs.mu.Lock()
		defer s.certs.mu.Unlock()
		if host, ok := input["publicHost"]; ok && host != s.setting("publicHost", "") {
			if s.configuring() || s.certs.busy || s.certs.shared.Load() || (!s.certs.manual && s.certs.current.Load() != nil) {
				http.Error(w, "请先停用自动 HTTPS 再更改公网 IP", 409)
				return
			}
			if strings.Trim(host, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-") != "" || host == "" {
				http.Error(w, "请填写 IPv4 地址或域名", 400)
				return
			}
			s.certs.failure = ""
			s.certs.retry = time.Time{}
		}
		tx, err := s.db.Begin()
		if err != nil {
			jsonErr(w, 500, err)
			return
		}
		stmt, err := tx.Prepare(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`)
		if err != nil {
			_ = tx.Rollback()
			jsonErr(w, 500, err)
			return
		}
		defer stmt.Close()
		for k, v := range input {
			if strings.HasPrefix(k, "panel_") {
				continue
			}
			if _, err := stmt.Exec(k, v); err != nil {
				_ = tx.Rollback()
				jsonErr(w, 500, err)
				return
			}
		}
		if err := tx.Commit(); err != nil {
			jsonErr(w, 500, err)
			return
		}
		jsonOut(w, input)
		return
	}
	jsonErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
}
