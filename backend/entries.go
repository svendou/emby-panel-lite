package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const nodeQuery = `SELECT id,name,target_url,public_port,ingress,status,latency,traffic_gb,enabled,updated_at,short_id,secret IS NOT NULL,full_proxy,media_bytes
FROM nodes JOIN node_entries ON node_id=id`

func scanNode(row interface{ Scan(...any) error }) (Node, error) {
	var n Node
	err := row.Scan(&n.ID, &n.Name, &n.TargetURL, &n.PublicPort, &n.Ingress, &n.Status, &n.Latency, &n.Traffic, &n.Enabled, &n.Updated, &n.ShortID, &n.HasCredentials, &n.FullProxy, &n.MediaBytes)
	return n, err
}

func migrateEntries(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS node_entries (
 node_id INTEGER PRIMARY KEY, short_id TEXT NOT NULL UNIQUE, secret BLOB);
 CREATE TRIGGER IF NOT EXISTS remove_entry AFTER DELETE ON nodes
 BEGIN DELETE FROM node_entries WHERE node_id=old.id; END;`)
	if err != nil {
		return err
	}
	// Existing installations keep their redirect behaviour until the owner opts in.
	for _, column := range []string{"full_proxy", "media_bytes"} {
		var present bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('node_entries') WHERE name=?)", column).Scan(&present); err != nil {
			return err
		}
		if !present {
			if _, err = tx.Exec("ALTER TABLE node_entries ADD COLUMN " + column + " INTEGER NOT NULL DEFAULT 0"); err != nil {
				return err
			}
		}
	}
	rows, err := tx.Query("SELECT id FROM nodes WHERE id NOT IN (SELECT node_id FROM node_entries)")
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := addEntry(tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func addEntry(tx *sql.Tx, id int64) error {
	for i := 0; i < 8; i++ {
		slug := "n" + rand.Text()[:7]
		slug = strings.ToLower(slug)
		res, err := tx.Exec("INSERT INTO node_entries(node_id,short_id) VALUES(?,?) ON CONFLICT(short_id) DO NOTHING", id, slug)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return nil
		}
	}
	return errors.New("无法分配短地址")
}

func (s *Server) shortProxy(w http.ResponseWriter, r *http.Request) {
	s.proxyShortEntry(w, r, strings.TrimPrefix(r.URL.Path, "/"), "/")
}

func (s *Server) proxyShortEntry(w http.ResponseWriter, r *http.Request, raw, prefix string) {
	slug, rest, _ := strings.Cut(raw, "/")
	var id int64
	if len(slug) != 8 || s.db.QueryRow("SELECT node_id FROM node_entries WHERE short_id=?", slug).Scan(&id) != nil {
		http.NotFound(w, r)
		return
	}
	s.proxyForNode(w, r, id, rest, prefix+slug)
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// The SQLite database alone cannot decrypt credentials. Never replace a lost key.
func (s *Server) vault(create bool) (cipher.AEAD, error) {
	path := filepath.Join(s.dataDir, "node-credentials.key")
	key, err := os.ReadFile(path)
	if create && errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, e
		}
		_, err = f.Write(key)
		if e = f.Close(); e != nil {
			return nil, e
		}
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("无效的密钥")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (s *Server) showCredentials(w http.ResponseWriter, r *http.Request, id int64) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("X-Panel-Action") != "reveal" {
		http.Error(w, "请从面板查看", 403)
		return
	}
	var blob []byte
	var slug string
	if err := s.db.QueryRow("SELECT secret,short_id FROM node_entries WHERE node_id=?", id).Scan(&blob, &slug); err != nil || len(blob) == 0 {
		http.Error(w, "未保存账号密码", 404)
		return
	}
	aead, err := s.vault(false)
	if err == nil {
		plain, err := aead.Open(nil, nil, blob, []byte(slug))
		if err == nil {
			w.Header().Set("Content-Type", "application/json")
			w.Write(plain)
			return
		}
	}
	http.Error(w, "无法解密，请检查原密钥或重新填写账号密码", 500)
}

func (s *Server) saveNode(w http.ResponseWriter, r *http.Request, id int64) {
	var in struct {
		Name        string
		TargetURL   string
		PublicPort  int
		Ingress     string
		Enabled     bool
		Credentials *credentials
		FullProxy   *bool
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&in) != nil {
		http.Error(w, "节点格式有误", 400)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.TargetURL = strings.TrimRight(strings.TrimSpace(in.TargetURL), "/")
	u, err := url.Parse(in.TargetURL)
	if err != nil || in.Name == "" || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		http.Error(w, "请填写节点名称和有效的 HTTPS 上游地址，不含账号或查询参数", 400)
		return
	}
	if in.Ingress == "" || in.Ingress == "path" {
		in.Ingress = "root"
	}
	if modeFor(in.Ingress) == "" {
		http.Error(w, "入口模式无效", 400)
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var old Node
	if id != 0 {
		old, err = scanNode(s.db.QueryRow(nodeQuery+" WHERE id=?", id))
		if err != nil {
			http.Error(w, "节点不存在，请刷新", 404)
			return
		}
		in.Enabled = old.Enabled
	}
	if in.Ingress == "port" {
		if s.localOnly() && (old.Ingress != "port" || in.PublicPort != old.PublicPort) {
			http.Error(w, "域名模式统一使用影视入口", 409)
			return
		}
		port := strconv.Itoa(in.PublicPort)
		_, panel, _ := net.SplitHostPort(os.Getenv("LISTEN_ADDR"))
		if in.PublicPort < 1 || in.PublicPort > 65535 || port == panel || port == os.Getenv("PANEL_PORT") || port == s.proxyPort() {
			http.Error(w, "请使用 1 到 65535 之间的端口，避开面板和公共代理端口", 400)
			return
		}
		if !s.domain() && in.Enabled && (old.Ingress != "port" || old.PublicPort != in.PublicPort) {
			listener, err := net.Listen("tcp", ":"+port)
			if err != nil {
				http.Error(w, "端口已被占用或无法监听", 409)
				return
			}
			listener.Close()
		}
	} else {
		in.PublicPort, _ = strconv.Atoi(s.proxyPort())
	}

	tx, err := s.db.Begin()
	if err != nil {
		http.Error(w, "无法写入数据库", 500)
		return
	}
	defer tx.Rollback()
	status := "offline"
	if in.Enabled {
		status = "checking"
	}
	if id == 0 {
		var res sql.Result
		res, err = tx.Exec(`INSERT INTO nodes(name,target_url,public_port,ingress,status,enabled) VALUES(?,?,?,?,?,?)`, in.Name, in.TargetURL, in.PublicPort, in.Ingress, status, in.Enabled)
		if err == nil {
			id, err = res.LastInsertId()
		}
		if err == nil {
			err = addEntry(tx, id)
		}
	} else {
		_, err = tx.Exec(`UPDATE nodes SET name=?,target_url=?,public_port=?,ingress=?,status=?,latency=0,updated_at=CURRENT_TIMESTAMP WHERE id=?`, in.Name, in.TargetURL, in.PublicPort, in.Ingress, status, id)
	}
	if err != nil {
		http.Error(w, "保存失败，请检查端口是否冲突", 409)
		return
	}
	full := old.ID == 0 || old.FullProxy
	if in.FullProxy != nil {
		full = *in.FullProxy
	}
	var slug string
	if err = tx.QueryRow("UPDATE node_entries SET full_proxy=? WHERE node_id=? RETURNING short_id", full, id).Scan(&slug); err != nil {
		http.Error(w, "无法读取短地址", 500)
		return
	}
	// Omitted keeps the old secret. An explicitly empty pair clears it.
	if c := in.Credentials; c != nil {
		var blob []byte
		if c.Username != "" || c.Password != "" {
			var count int
			if err = tx.QueryRow("SELECT COUNT(*) FROM node_entries WHERE secret IS NOT NULL").Scan(&count); err != nil {
				http.Error(w, "无法读取密钥状态", 500)
				return
			}
			aead, err := s.vault(count == 0)
			if err != nil {
				http.Error(w, "无法打开凭据密钥，请检查数据目录", 500)
				return
			}
			plain, _ := json.Marshal(c)
			blob = aead.Seal(nil, nil, plain, []byte(slug))
		}
		if _, err = tx.Exec("UPDATE node_entries SET secret=? WHERE node_id=?", blob, id); err != nil {
			http.Error(w, "保存凭据失败", 500)
			return
		}
	}
	n, err := scanNode(tx.QueryRow(nodeQuery+" WHERE id=?", id))
	if err != nil || tx.Commit() != nil {
		http.Error(w, "节点保存失败", 500)
		return
	}
	s.reconcilePortProxies()
	if n.Enabled {
		go s.checkNode(id)
	}
	jsonOut(w, map[string]any{"node": s.nodeShape(n)})
}
