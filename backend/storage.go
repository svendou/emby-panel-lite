package main

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type storageHealth struct {
	traffic      sync.Mutex
	trafficError atomic.Bool
	usageError   atomic.Bool
	Next         atomic.Int64
	Last         atomic.Int64
	Failed       atomic.Bool
}

func migrateRouting(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
 CREATE TABLE IF NOT EXISTS traffic_daily(node_id INTEGER,day TEXT,bytes INTEGER,requests INTEGER,PRIMARY KEY(node_id,day));
 CREATE INDEX IF NOT EXISTS traffic_by_day ON traffic_daily(day);
 CREATE TABLE IF NOT EXISTS traffic_size(id INTEGER PRIMARY KEY,n INTEGER);
 INSERT OR REPLACE INTO traffic_size SELECT 1,count(*) FROM traffic_events;
 CREATE TABLE IF NOT EXISTS traffic_hourly(node_id INTEGER,day TEXT,hour INTEGER,bytes INTEGER,PRIMARY KEY(day,hour,node_id));
 CREATE TRIGGER IF NOT EXISTS cleanup_node_hours AFTER DELETE ON nodes BEGIN DELETE FROM traffic_hourly WHERE node_id=old.id; END;
 CREATE TABLE IF NOT EXISTS traffic_intervals(node_id INTEGER,bucket INTEGER,bytes INTEGER,requests INTEGER,PRIMARY KEY(bucket,node_id));
 CREATE TRIGGER IF NOT EXISTS cleanup_node_intervals AFTER DELETE ON nodes BEGIN DELETE FROM traffic_intervals WHERE node_id=old.id; END;
 DROP TRIGGER IF EXISTS traffic_limit;
 CREATE TRIGGER traffic_limit BEFORE INSERT ON traffic_events WHEN (SELECT n FROM traffic_size WHERE id=1)>=200000
 BEGIN
 INSERT INTO traffic_intervals VALUES(new.node_id,` + trafficBucketSQL("new.created_at") + `,new.bytes,1)
 ON CONFLICT(bucket,node_id) DO UPDATE SET bytes=bytes+excluded.bytes,requests=requests+1;
 INSERT INTO traffic_daily VALUES(new.node_id,date(new.created_at),new.bytes,1)
 ON CONFLICT(node_id,day) DO UPDATE SET bytes=bytes+excluded.bytes,requests=requests+1;
 SELECT RAISE(IGNORE);
 END;
 CREATE TRIGGER IF NOT EXISTS traffic_add AFTER INSERT ON traffic_events BEGIN UPDATE traffic_size SET n=n+1 WHERE id=1; END;
 CREATE TRIGGER IF NOT EXISTS traffic_sub AFTER DELETE ON traffic_events BEGIN UPDATE traffic_size SET n=n-1 WHERE id=1; END;
 CREATE TABLE IF NOT EXISTS playback_usage(id INTEGER PRIMARY KEY AUTOINCREMENT,node INTEGER NOT NULL,at INTEGER NOT NULL,last INTEGER NOT NULL,mode TEXT NOT NULL,route TEXT NOT NULL,client TEXT NOT NULL,state TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS usage_time ON playback_usage(at);
 CREATE INDEX IF NOT EXISTS usage_node ON playback_usage(node,id);
 CREATE TRIGGER IF NOT EXISTS usage_limit AFTER INSERT ON playback_usage BEGIN
 DELETE FROM playback_usage WHERE id<=new.id-50000;
 END;
 DROP TRIGGER IF EXISTS reset_node_usage;
 CREATE TRIGGER IF NOT EXISTS delete_node_usage AFTER DELETE ON nodes BEGIN DELETE FROM playback_usage WHERE node=old.id; END;
 CREATE TABLE IF NOT EXISTS playback_attempts(id INTEGER PRIMARY KEY,node INTEGER,device TEXT,at INTEGER,summary TEXT);
 CREATE TRIGGER IF NOT EXISTS attempt_limit AFTER INSERT ON playback_attempts BEGIN
 DELETE FROM playback_attempts WHERE id<=new.id-50000;
 END;
 CREATE INDEX IF NOT EXISTS attempt_recent ON playback_attempts(node,id);
 CREATE INDEX IF NOT EXISTS attempt_time ON playback_attempts(at);
 CREATE INDEX IF NOT EXISTS attempt_node ON playback_attempts(node,device);
 CREATE TABLE IF NOT EXISTS route_results(
 id INTEGER PRIMARY KEY AUTOINCREMENT,play INTEGER NOT NULL,at INTEGER NOT NULL,node INTEGER NOT NULL,
 device TEXT NOT NULL,network TEXT NOT NULL,source TEXT NOT NULL,band TEXT NOT NULL,
 route TEXT NOT NULL,reason TEXT NOT NULL,score INTEGER,grade TEXT NOT NULL,gain INTEGER,bytes INTEGER NOT NULL);
 CREATE INDEX IF NOT EXISTS results_time ON route_results(at);
 CREATE INDEX IF NOT EXISTS results_node ON route_results(node,device,network,source,band,at);
 CREATE INDEX IF NOT EXISTS results_play ON route_results(play,at);
 CREATE TRIGGER IF NOT EXISTS limit_results AFTER INSERT ON route_results BEGIN DELETE FROM route_results WHERE id<=new.id-100000; END;
 CREATE TRIGGER IF NOT EXISTS remove_results AFTER DELETE ON nodes BEGIN DELETE FROM route_results WHERE node=old.id; END;
 CREATE TRIGGER IF NOT EXISTS reset_results AFTER UPDATE OF target_url ON nodes WHEN old.target_url<>new.target_url BEGIN DELETE FROM route_results WHERE node=old.id; END;
 CREATE TABLE IF NOT EXISTS route_checkpoint(node INTEGER PRIMARY KEY,at INTEGER NOT NULL,state TEXT NOT NULL);
 CREATE TRIGGER IF NOT EXISTS remove_checkpoint AFTER DELETE ON nodes BEGIN DELETE FROM route_checkpoint WHERE node=old.id; END;
 CREATE TRIGGER IF NOT EXISTS reset_checkpoint AFTER UPDATE OF target_url,enabled ON nodes
 WHEN old.target_url<>new.target_url OR old.enabled<>new.enabled BEGIN DELETE FROM route_checkpoint WHERE node=old.id; END;
 CREATE TABLE IF NOT EXISTS route_state(k TEXT PRIMARY KEY,node INTEGER,device TEXT,updated INTEGER,state TEXT);
 CREATE TABLE IF NOT EXISTS route_budget(id INTEGER PRIMARY KEY,quota REAL);
 INSERT OR IGNORE INTO route_budget(id,quota) VALUES(1,0);
 CREATE TABLE IF NOT EXISTS traffic_month(month TEXT PRIMARY KEY,bytes INTEGER NOT NULL);
 INSERT OR IGNORE INTO traffic_month SELECT strftime('%Y-%m','now'),
   coalesce((SELECT sum(bytes) FROM traffic_events WHERE created_at>=date('now','start of month')),0)
   +coalesce((SELECT sum(bytes) FROM traffic_daily WHERE day>=date('now','start of month')),0);
 CREATE TABLE IF NOT EXISTS route_networks(node INTEGER,network TEXT,alias TEXT NOT NULL,mode TEXT NOT NULL,PRIMARY KEY(node,network));
 CREATE TRIGGER IF NOT EXISTS remove_networks AFTER DELETE ON nodes BEGIN DELETE FROM route_networks WHERE node=old.id; END;
 CREATE TRIGGER IF NOT EXISTS reset_networks AFTER UPDATE OF target_url ON nodes WHEN old.target_url<>new.target_url BEGIN DELETE FROM route_networks WHERE node=old.id; END;
 CREATE TABLE IF NOT EXISTS route_devices(node INTEGER NOT NULL,device TEXT NOT NULL,alias TEXT NOT NULL,mode TEXT NOT NULL,PRIMARY KEY(node,device));
 CREATE TRIGGER IF NOT EXISTS remove_device_preferences AFTER DELETE ON nodes BEGIN DELETE FROM route_devices WHERE node=old.id; END;
 CREATE TRIGGER IF NOT EXISTS reset_device_preferences AFTER UPDATE OF target_url ON nodes WHEN old.target_url<>new.target_url BEGIN DELETE FROM route_devices WHERE node=old.id; END;
 CREATE INDEX IF NOT EXISTS state_habits ON route_state(node,device,` + habitSource + `,` + habitBand + `,updated DESC,k);
 CREATE INDEX IF NOT EXISTS state_source_pool ON route_state(node,` + habitSource + `,` + habitBand + `,updated DESC,k);
 CREATE INDEX IF NOT EXISTS state_time ON route_state(updated);
 CREATE INDEX IF NOT EXISTS state_node ON route_state(node,device);
 CREATE TABLE IF NOT EXISTS route_days(k TEXT,day INTEGER,node INTEGER,device TEXT,total INTEGER,failed INTEGER,PRIMARY KEY(k,day));
 CREATE INDEX IF NOT EXISTS day_time ON route_days(day);
 CREATE INDEX IF NOT EXISTS day_node ON route_days(node,device);
 CREATE INDEX IF NOT EXISTS day_pool ON route_days(node,k,day);
 CREATE TRIGGER IF NOT EXISTS cleanup_node AFTER DELETE ON nodes BEGIN
 DELETE FROM traffic_daily WHERE node_id=old.id;
 DELETE FROM traffic_events WHERE node_id=old.id;
 DELETE FROM playback_attempts WHERE node=old.id;
 DELETE FROM route_state WHERE node=old.id;
 DELETE FROM route_days WHERE node=old.id;
 END;
 CREATE TRIGGER IF NOT EXISTS reset_source AFTER UPDATE OF target_url ON nodes WHEN old.target_url<>new.target_url BEGIN
 DELETE FROM playback_attempts WHERE node=old.id;
 DELETE FROM route_state WHERE node=old.id;
 DELETE FROM route_days WHERE node=old.id;
 END;`)
	if err != nil {
		return err
	}
	if err = migrateQuality(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// A single writer transaction moves exactly one indexed prefix, including ties.
func compactTraffic(db *sql.DB, pressure bool) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	days := -90
	if pressure {
		days = 1
	}
	bound := time.Now().UTC().AddDate(0, 0, days).Format("2006-01-02 15:04:05")
	batch := "SELECT id FROM traffic_events WHERE created_at < ? ORDER BY created_at,id LIMIT 1000"
	// Keep five-minute totals for the full trend window, including its first partial UTC day.
	_, err = tx.Exec(`INSERT INTO traffic_intervals SELECT node_id,`+trafficBucketSQL("created_at")+` AS bucket,SUM(bytes),COUNT(*)
 FROM traffic_events WHERE created_at>=date('now','-7 days') AND id IN (`+batch+`) GROUP BY node_id,2
 ON CONFLICT(bucket,node_id) DO UPDATE SET bytes=bytes+excluded.bytes,requests=requests+excluded.requests`, bound)
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(`INSERT INTO traffic_daily SELECT node_id,date(created_at),SUM(bytes),COUNT(*) FROM traffic_events
 WHERE id IN (`+batch+`) GROUP BY node_id,date(created_at)
 ON CONFLICT(node_id,day) DO UPDATE SET bytes=bytes+excluded.bytes,requests=requests+excluded.requests`, bound)
	if err != nil {
		return 0, err
	}
	res, err := tx.Exec("DELETE FROM traffic_events WHERE id IN ("+batch+")", bound)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}
func databaseSize(db *sql.DB) (size, used int64, err error) {
	err = db.QueryRow("SELECT page_size*page_count,page_size*(page_count-freelist_count) FROM pragma_page_size,pragma_page_count,pragma_freelist_count").Scan(&size, &used)
	return
}

// Keep bounded short transactions off the playback settlement path.
// Use actual row counts, as REPLACE creates gaps in rowids.
func (rt *router) pruneLearning(ctx context.Context) error {
	for _, spec := range []struct {
		table string
		limit int
	}{{"route_days", 100000}, {"route_state", 50000}} {
		var n int
		if err := rt.db.QueryRowContext(ctx, "SELECT count(*) FROM "+spec.table).Scan(&n); err != nil {
			return err
		}
		for excess := n - spec.limit; excess > 0; excess -= 500 {
			if _, err := rt.db.ExecContext(ctx, "DELETE FROM "+spec.table+" WHERE rowid IN (SELECT rowid FROM "+spec.table+" ORDER BY rowid LIMIT ?)", min(500, excess)); err != nil {
				return err
			}
		}
	}
	return nil
}
func (rt *router) clean(ctx context.Context) error {
	if err := rt.pruneLearning(ctx); err != nil {
		return err
	}
	_, used, err := databaseSize(rt.db)
	if err != nil {
		return err
	}
	for {
		var n int
		if err = rt.db.QueryRow("SELECT n FROM traffic_size WHERE id=1").Scan(&n); err != nil {
			return err
		}
		rt.health.traffic.Lock()
		moved, err := compactTraffic(rt.db, n > 180000 || used >= 256<<20 && n > 10000)
		rt.health.traffic.Unlock()
		if err != nil {
			return err
		}
		if moved < 1000 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	today := localDay(time.Now())
	for _, q := range []string{
		"DELETE FROM traffic_hourly WHERE day<date('now','-7 days')",
		"DELETE FROM traffic_intervals WHERE bucket<unixepoch(date('now','-7 days'))",
		"DELETE FROM traffic_daily WHERE day<date('now','-179 days')",
		"DELETE FROM playback_attempts WHERE at<=unixepoch('now','-1 day')",
		"DELETE FROM route_quality WHERE started<" + strconv.FormatInt(dayStart(today-29), 10),
		"DELETE FROM route_results WHERE at<" + strconv.FormatInt(dayStart(today-6), 10),
		"DELETE FROM playback_usage WHERE at<=unixepoch('now','-1 day')",
		"DELETE FROM route_days WHERE day<" + strconv.FormatInt(today-179, 10),
		"DELETE FROM route_state WHERE updated<unixepoch('now','-180 days')",
	} {
		parts, cond, _ := strings.Cut(q, " WHERE ")
		table := strings.TrimPrefix(parts, "DELETE FROM ")
		for {
			res, err := rt.db.ExecContext(ctx, parts+" WHERE rowid IN (SELECT rowid FROM "+table+" WHERE "+cond+" LIMIT 1000)")
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n < 1000 {
				break
			}
		}
	}
	if _, err = rt.db.Exec("PRAGMA wal_checkpoint(PASSIVE)"); err != nil {
		return err
	}
	rt.health.Last.Store(time.Now().Unix())
	return nil
}
func nextClean(t time.Time) time.Time {
	return time.Unix(dayStart(localDay(t)+1), 0).In(viewZone)
}
func (rt *router) run(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var due time.Time
	for {
		now := time.Now()
		if !now.Before(due) {
			err := rt.clean(ctx)
			rt.health.Failed.Store(err != nil)
			due = nextClean(time.Now())
			if err != nil {
				log.Print("SQLite maintenance failed, retrying in 15 minutes")
				due = now.Add(15 * time.Minute)
			}
		}
		rt.health.Next.Store(due.Unix())
		select {
		case <-ctx.Done():
			return
		case t := <-ticker.C:
			rt.expire(t)
			if t.Minute()%5 == 0 && t.Second() < 15 {
				if err := rt.pruneLearning(ctx); err != nil {
					rt.health.Failed.Store(true)
					due = t
				}
			}
			if t.Minute()%10 == 0 && t.Second() < 15 && !rt.health.Failed.Load() {
				var n int
				err := rt.db.QueryRow("SELECT n FROM traffic_size WHERE id=1").Scan(&n)
				_, used, e := databaseSize(rt.db)
				if err == nil && e == nil && (n >= 195000 || used >= 256<<20) {
					due = t
				}
			}
		}
	}
}

// Expose storage health separately from the retired scoring dashboard.
func (rt *router) storageAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" {
		http.Error(w, "method not allowed", 405)
		return
	}
	size, used, err := databaseSize(rt.db)
	var n int
	if err != nil || rt.db.QueryRow("SELECT n FROM traffic_size WHERE id=1").Scan(&n) != nil {
		http.Error(w, "读取存储状态失败", 500)
		return
	}
	jsonOut(w, map[string]any{"size": size, "used": used, "events": n, "last": rt.health.Last.Load(), "next": rt.health.Next.Load(), "pressure": used >= 256<<20, "failure": rt.health.Failed.Load() || rt.health.trafficError.Load() || rt.health.usageError.Load()})
}
