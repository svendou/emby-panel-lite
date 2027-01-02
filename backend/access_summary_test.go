package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMenuSummary(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LISTEN_ADDR", "0.0.0.0:58442")
	t.Setenv("PROXY_ADDR", "0.0.0.0:58443")
	t.Setenv("PUBLIC_HOST", "203.0.113.17")
	t.Setenv("TLS_CERT_FILE", "")
	t.Setenv("TLS_KEY_FILE", "")
	db, err := sql.Open("sqlite", filepath.Join(dir, "emby-panel.db"))
	mustOK(t, err)
	defer db.Close()
	mustOK(t, migrate(db))
	s := &Server{db: db, dataDir: dir}
	mustOK(t, s.loadAccess())
	check := func(compact bool, want ...string) {
		out, err := accessSummary(dir, compact)
		mustOK(t, err)
		for _, v := range want {
			if !strings.Contains(out, v) {
				t.Fatalf("missing %q in %s", v, out)
			}
		}
		for _, v := range []string{"\033", "private", "公共代理:", "影视入口:"} {
			if strings.Contains(out, v) {
				t.Fatal(out)
			}
		}
	}
	check(true, "管理面板: http://203.0.113.17:58442")
	_, err = db.Exec("INSERT INTO nodes(name,target_url,ingress,public_port) VALUES('蘑菇','https://private','port',58444),('墨云阁','https://private','root',58443)")
	mustOK(t, err)
	mustOK(t, migrate(db))
	_, err = db.Exec("UPDATE node_entries SET short_id='nabcdef'||node_id")
	mustOK(t, err)
	check(true, "蘑菇  http://203.0.113.17:58444", "墨云阁  待配置入口")
	mustOK(t, os.Mkdir(filepath.Join(dir, "managed-tls"), 0700))
	mustOK(t, os.WriteFile(filepath.Join(dir, "managed-tls", "shared"), []byte("ip"), 0600))
	check(false, "https://203.0.113.17:58442", "https://203.0.113.17:58444")
	c, _ := json.Marshal(exampleRoutes())
	_, err = db.Exec("INSERT INTO access_state VALUES(1,?)", string(c))
	mustOK(t, err)
	_, err = db.Exec("UPDATE node_entries SET node_domain='mogu.example.test' WHERE node_id=1")
	mustOK(t, err)
	check(true, "https://panel.example.test", "蘑菇  https://mogu.example.test", "墨云阁  待配置入口")
	_, err = db.Exec("UPDATE node_entries SET cf_domain='cf.example.test' WHERE node_id=2")
	mustOK(t, err)
	check(false, "墨云阁  CF https://cf.example.test")
	_, err = db.Exec("UPDATE nodes SET enabled=0,name=? WHERE id=1", "蘑菇\n\033[31m")
	mustOK(t, err)
	_, err = db.Exec("INSERT INTO nodes(name,target_url) VALUES('3','https://private'),('4','https://private'),('5','https://private')")
	mustOK(t, err)
	mustOK(t, migrate(db))
	check(true, "更多节点")
	check(false, "蘑菇  [31m（已暂停）")
}
