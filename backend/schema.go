package main

import (
	"database/sql"
	"os"
)

func migrate(db *sql.DB) error {
	_, err := db.Exec(`PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS nodes (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 name TEXT NOT NULL,
 target_url TEXT NOT NULL,
 public_url TEXT NOT NULL DEFAULT '',
 public_port INTEGER NOT NULL DEFAULT 443,
 ingress TEXT NOT NULL DEFAULT 'root',
 status TEXT NOT NULL DEFAULT 'checking',
 latency INTEGER NOT NULL DEFAULT 0,
 traffic_gb REAL NOT NULL DEFAULT 0,
 enabled INTEGER NOT NULL DEFAULT 1,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS traffic_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 node_id INTEGER NOT NULL,
 bytes INTEGER NOT NULL DEFAULT 0,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_traffic_events_created ON traffic_events(created_at);
CREATE INDEX IF NOT EXISTS idx_traffic_events_node ON traffic_events(node_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_enabled_port_nodes ON nodes(public_port) WHERE ingress='port' AND enabled=1;
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS panel_security(id INTEGER PRIMARY KEY CHECK(id=1),allowlist TEXT NOT NULL DEFAULT '',secret BLOB,last_step INTEGER NOT NULL DEFAULT 0);
INSERT OR IGNORE INTO panel_security(id) VALUES(1);
INSERT OR IGNORE INTO settings(key,value) VALUES
 ('publicPort','58443'),('panelPort','58442'),('proxyPort','58443'),('upstream','wfc.vban.xyz');`)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT OR IGNORE INTO settings(key,value) VALUES('publicHost',?)`, os.Getenv("PUBLIC_HOST"))
	if err != nil {
		return err
	}
	if err = migrateEntries(db); err != nil {
		return err
	}
	return migrateRouting(db)
}
