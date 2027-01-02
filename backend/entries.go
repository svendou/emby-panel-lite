package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const nodeQuery = `SELECT id,name,target_url,public_port,ingress,status,latency,traffic_gb,enabled,updated_at,short_id,secret IS NOT NULL,full_proxy,media_bytes,coalesce(node_domain,''),CASE WHEN policy<>'' THEN policy WHEN full_proxy THEN 'vps' ELSE 'direct' END,relay_domain,relay_port,direct_bytes,relay_bytes,cf_domain,cf_preferred_domain,cf_bytes,cf_smart
FROM nodes JOIN node_entries ON node_id=id`

func scanNode(row interface{ Scan(...any) error }) (Node, error) {
	var n Node
	err := row.Scan(&n.ID, &n.Name, &n.TargetURL, &n.PublicPort, &n.Ingress, &n.Status, &n.Latency, &n.Traffic, &n.Enabled, &n.Updated, &n.ShortID, &n.HasCredentials, &n.FullProxy, &n.MediaBytes, &n.NodeDomain, &n.Strategy, &n.RelayDomain, &n.RelayPort, &n.DirectBytes, &n.RelayBytes, &n.CFDomain, &n.CFPreferredDomain, &n.CFBytes, &n.CFSmart)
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
	for name, definition := range map[string]string{"cf_smart": "INTEGER NOT NULL DEFAULT 0", "cf_domain": "TEXT NOT NULL DEFAULT ''", "cf_preferred_domain": "TEXT NOT NULL DEFAULT ''", "cf_bytes": "INTEGER NOT NULL DEFAULT 0", "relay_domain": "TEXT NOT NULL DEFAULT ''", "relay_port": "INTEGER NOT NULL DEFAULT 0", "direct_bytes": "INTEGER NOT NULL DEFAULT 0", "relay_bytes": "INTEGER NOT NULL DEFAULT 0", "schedule": "TEXT NOT NULL DEFAULT '[]'", "full_proxy": "INTEGER NOT NULL DEFAULT 0", "media_bytes": "INTEGER NOT NULL DEFAULT 0", "node_domain": "TEXT NOT NULL DEFAULT ''", "policy": "TEXT NOT NULL DEFAULT ''"} {
		var present bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('node_entries') WHERE name=?)", name).Scan(&present); err != nil {
			return err
		}
		if !present {
			if _, err = tx.Exec("ALTER TABLE node_entries ADD COLUMN " + name + " " + definition); err != nil {
				return err
			}
		}
	}
	// A former automatic endpoint retains its address as a direct entry.
	if _, err = tx.Exec("UPDATE node_entries SET policy='',full_proxy=0 WHERE policy IN ('schedule','smart','suggest')"); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE node_entries SET schedule='[]' WHERE schedule<>'[]'"); err != nil {
		return err
	}
	if _, err = tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_relay_domain ON node_entries(relay_domain) WHERE relay_domain<>''"); err != nil {
		return err
	}
	if _, err = tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_node_entries_domain ON node_entries(node_domain) WHERE node_domain <> ''"); err != nil {
		return err
	}
	if _, err = tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_cf_domain ON node_entries(cf_domain) WHERE cf_domain <> ''"); err != nil {
		return err
	}
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS cf_reports (node_id INTEGER PRIMARY KEY, report TEXT NOT NULL);
	CREATE TRIGGER IF NOT EXISTS remove_cf_report AFTER DELETE ON nodes
	BEGIN DELETE FROM cf_reports WHERE node_id=old.id; END;`); err != nil {
		return err
	}
	// Older databases may contain duplicate paused ports. Keep them editable while preventing new collisions.
	if _, err = tx.Exec(`CREATE TRIGGER IF NOT EXISTS reserve_port_insert BEFORE INSERT ON nodes
    WHEN NEW.ingress='port' AND EXISTS(SELECT 1 FROM nodes WHERE ingress='port' AND public_port=NEW.public_port)
    BEGIN SELECT RAISE(ABORT,'port in use'); END;
    CREATE TRIGGER IF NOT EXISTS reserve_port_update BEFORE UPDATE OF ingress,public_port ON nodes
    WHEN NEW.ingress='port' AND (OLD.ingress<>'port' OR OLD.public_port<>NEW.public_port)
      AND EXISTS(SELECT 1 FROM nodes WHERE ingress='port' AND public_port=NEW.public_port AND id<>NEW.id)
    BEGIN SELECT RAISE(ABORT,'port in use'); END;`); err != nil {
		return err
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
	return errors.New("无法生成节点标识")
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

const defaultCFPreferredDomain = "emby.cloudflare.182682.xyz"

type nodeInput struct {
	CFSmart           *bool
	CFDomain          *string
	CFPreferredDomain *string
	Name              string
	TargetURL         string
	PublicPort        int
	Ingress           string
	Enabled           bool
	Credentials       *credentials
	Strategy          strategy
	RelayDomain       string
	RelayPort         int
	FullProxy         *bool
	NodeDomain        string
}

func (s *Server) saveNode(w http.ResponseWriter, r *http.Request, id int64) {
	var in nodeInput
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
	if in.Ingress == "" {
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
	if in.Strategy == "" {
		in.Strategy = old.Strategy
		if in.FullProxy != nil || old.ID == 0 {
			in.Strategy = forceRelay
			if in.FullProxy != nil && !*in.FullProxy {
				in.Strategy = forceDirect
			}
		}
	}
	if !in.Strategy.valid() {
		http.Error(w, "无效的播放入口类型", 400)
		return
	}
	if err := in.validatePair(); err != nil {
		jsonErr(w, 400, err)
		return
	}
	cfDomain, cfPreferred := old.CFDomain, old.CFPreferredDomain
	cfSmart := old.CFSmart
	if in.CFSmart != nil {
		cfSmart = *in.CFSmart
	}
	if in.CFDomain != nil {
		cfDomain = strings.ToLower(strings.TrimSpace(*in.CFDomain))
	}
	if in.CFPreferredDomain != nil && !(old.CFSmart && cfSmart && cfDomain == old.CFDomain) {
		cfPreferred = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(*in.CFPreferredDomain), "."))
	}
	if cfDomain == "" {
		cfPreferred = ""
		cfSmart = false
	} else {
		if cfPreferred == "" {
			cfPreferred = defaultCFPreferredDomain
		}
		if !validDomain(cfPreferred) || cfPreferred == cfDomain {
			jsonErr(w, 400, errors.New("请填写有效的 CF 优选域名，且不能与播放域名相同"))
			return
		}
	}
	if in.Ingress == "root" && ((strings.TrimSpace(in.NodeDomain) == "" && cfDomain == "") || !s.domain()) {
		http.Error(w, "请配置完整节点域名或独立端口", 409)
		return
	}
	if in.Ingress == "port" && (s.localOnly() || in.NodeDomain != "" || cfDomain != "") {
		http.Error(w, "此模式需要完整节点域名", 409)
		return
	}
	listeners, code, err := s.preparePorts(&in, old)
	if err != nil {
		jsonErr(w, code, err)
		return
	}
	defer listeners.close()
	slug := old.ShortID
	if id == 0 {
		slug = "n" + strings.ToLower(rand.Text()[:7])
	}
	host, err := s.chooseDomain(old, in.NodeDomain)
	if err != nil {
		jsonErr(w, 409, err)
		return
	}
	relay, err := s.chooseDomain(old, in.RelayDomain)
	if err != nil {
		jsonErr(w, 409, err)
		return
	}
	cfDomain, err = s.chooseDomain(old, cfDomain)
	if err != nil {
		jsonErr(w, 409, err)
		return
	}
	if cfDomain != "" && (cfDomain == host || cfDomain == relay) {
		jsonErr(w, 409, errors.New("CF 中转必须使用独立的播放域名"))
		return
	}
	var report func(string)
	if key := r.Header.Get("X-Node-Task"); key != "" && len(key) <= 64 && (old.NodeDomain != host || old.RelayDomain != relay || old.CFDomain != cfDomain) {
		defer s.access.nodeProgress.Store(nil)
		report = func(stage string) { s.access.nodeProgress.Store(&domainProgress{key, stage}) }
		report("正在等待托管服务")
	}
	undo, err := s.changeDomains(old, host, relay, cfDomain, report)
	if err != nil {
		jsonErr(w, 409, err)
		return
	}
	defer func() {
		if undo != nil {
			undo()
		}
	}()
	changed := old.ID != 0 && (old.TargetURL != in.TargetURL || old.Strategy != in.Strategy || old.NodeDomain != host || old.RelayDomain != relay || old.CFDomain != cfDomain || old.PublicPort != in.PublicPort || old.RelayPort != in.RelayPort || old.Ingress != in.Ingress)
	var release func(bool)
	if changed {
		release = s.smart.guardChange(id)
		defer release(false)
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
			_, err = tx.Exec("INSERT INTO node_entries(node_id,short_id) VALUES(?,?)", id, slug)
		}
	} else {
		_, err = tx.Exec(`UPDATE nodes SET name=?,target_url=?,public_port=?,ingress=?,status=?,latency=0,updated_at=CURRENT_TIMESTAMP WHERE id=?`, in.Name, in.TargetURL, in.PublicPort, in.Ingress, status, id)
	}
	if err != nil {
		http.Error(w, "保存失败，请检查端口是否冲突", 409)
		return
	}
	policy := ""
	if in.Strategy == dualEntry {
		policy = string(dualEntry)
	}
	_, err = tx.Exec("UPDATE node_entries SET node_domain=?,relay_domain=?,relay_port=?,policy=?,full_proxy=?,cf_domain=?,cf_preferred_domain=?,cf_smart=? WHERE node_id=?", host, relay, in.RelayPort, policy, in.Strategy == forceRelay, cfDomain, cfPreferred, cfSmart, id)
	if err != nil {
		http.Error(w, "无法保存节点入口", 409)
		return
	}
	if old.ID != 0 && (old.CFDomain != cfDomain || old.TargetURL != in.TargetURL || old.CFSmart != cfSmart) {
		if _, err = tx.Exec("DELETE FROM cf_reports WHERE node_id=?", id); err != nil {
			jsonErr(w, 500, errors.New("无法清理旧检测记录"))
			return
		}
	}
	if err = s.saveCredentials(tx, id, slug, in.Credentials); err != nil {
		jsonErr(w, 500, err)
		return
	}
	n, err := scanNode(tx.QueryRow(nodeQuery+" WHERE id=?", id))
	if err != nil || tx.Commit() != nil {
		http.Error(w, "节点保存失败", 500)
		return
	}
	undo = nil
	if changed {
		release(true)
	}
	if n.Enabled {
		listeners.start(s, id)
	}
	s.reconcilePortProxies()
	if n.Enabled {
		s.life.task(func() { s.checkNode(id) })
	}
	jsonOut(w, map[string]any{"node": s.nodeShape(n)})
}

// Hold the actual socket until the transaction commits and transfer it to the server.
func (s *Server) reservePort(id int64, port int) (net.Listener, int, error) {
	p := strconv.Itoa(port)
	if port < 1 || port > 65535 || p == panelPort() || p == os.Getenv("PANEL_PORT") || p == s.proxyPort() {
		return nil, 400, errors.New("请使用 1 到 65535 之间的端口，避开面板和网关端口")
	}
	var name string
	err := s.db.QueryRow("SELECT name FROM nodes LEFT JOIN node_entries ON node_id=id WHERE ingress='port' AND ? IN (public_port,relay_port) AND id<>? LIMIT 1", port, id).Scan(&name)
	if err == nil {
		return nil, 409, fmt.Errorf("端口 %d 已分配给「%s」，请更换端口", port, name)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, 500, errors.New("无法检查端口分配")
	}
	// Winsock can allow a wildcard listener alongside a listener bound only to loopback.
	if runtime.GOOS == "windows" {
		probe, e := net.Listen("tcp4", "127.0.0.1:"+p)
		if e != nil {
			return nil, 409, fmt.Errorf("端口 %d 已被系统占用或无法监听", port)
		}
		probe.Close()
	}
	ln, err := net.Listen("tcp", "0.0.0.0:"+p)
	if err != nil {
		return nil, 409, fmt.Errorf("端口 %d 已被系统占用或无法监听", port)
	}
	return ln, 0, nil
}

func (s *Server) saveCredentials(tx *sql.Tx, id int64, slug string, c *credentials) error {
	// Omitted keeps the old secret. An explicitly empty pair clears it.
	if c != nil {
		var blob []byte
		if c.Username != "" || c.Password != "" {
			var count int
			if err := tx.QueryRow("SELECT COUNT(*) FROM node_entries WHERE secret IS NOT NULL").Scan(&count); err != nil {
				return errors.New("无法读取密钥状态")
			}
			aead, err := s.vault(count == 0)
			if err != nil {
				return errors.New("无法打开凭据密钥，请检查数据目录")
			}
			plain, _ := json.Marshal(c)
			blob = aead.Seal(nil, nil, plain, []byte(slug))
		}
		if _, err := tx.Exec("UPDATE node_entries SET secret=? WHERE node_id=?", blob, id); err != nil {
			return errors.New("保存凭据失败")
		}
	}
	return nil
}

func (in nodeInput) validatePair() error {
	if in.Strategy != dualEntry {
		if in.RelayPort != 0 || in.RelayDomain != "" {
			return errors.New("请确认入口类型")
		}
		return nil
	}
	if in.Ingress == "port" {
		if in.RelayDomain != "" || in.RelayPort == 0 || in.RelayPort == in.PublicPort {
			return errors.New("直连和 VPS 请填写两个不同的端口")
		}
	} else if in.RelayPort != 0 || strings.TrimSpace(in.RelayDomain) == "" || strings.EqualFold(strings.TrimSpace(in.NodeDomain), strings.TrimSpace(in.RelayDomain)) {
		return errors.New("直连和 VPS 请填写两个不同的域名")
	}
	return nil
}

type heldPorts map[int]net.Listener

func (h heldPorts) close() {
	for _, ln := range h {
		ln.Close()
	}
}
func (h heldPorts) start(s *Server, id int64) {
	for p, ln := range h {
		s.startPort(ln, p, id)
		delete(h, p)
	}
}

func (s *Server) preparePorts(in *nodeInput, old Node) (heldPorts, int, error) {
	if in.Ingress != "port" {
		in.PublicPort, _ = strconv.Atoi(s.proxyPort())
		return nil, 0, nil
	}
	h := heldPorts{}
	ports := []int{in.PublicPort}
	if in.RelayPort != 0 {
		ports = append(ports, in.RelayPort)
	}
	for _, p := range ports {
		if p > 0 && old.Ingress == "port" && (p == old.PublicPort || p == old.RelayPort) {
			continue
		}
		ln, code, err := s.reservePort(old.ID, p)
		if err != nil {
			h.close()
			return nil, code, err
		}
		h[p] = ln
	}
	return h, 0, nil
}
