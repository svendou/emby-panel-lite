package main

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
)

// VACUUM INTO includes committed WAL pages while the service keeps running.
// Only publish the archive after checking the self-contained database.
func snapshot(dir, dest string) error {
	src := filepath.Join(dir, "emby-panel.db")
	info, err := os.Stat(src)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("缺少源数据库")
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			os.Remove(dest)
		}
	}()
	db, err := sql.Open("sqlite", src+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err = db.Exec("VACUUM INTO ?", dest); err != nil {
		return err
	}
	copyDB, err := sql.Open("sqlite", dest)
	if err != nil {
		return err
	}
	defer copyDB.Close()
	var result string
	if err = copyDB.QueryRow("PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("SQLite 检查失败")
	}
	var count int
	if err = copyDB.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('settings','nodes','traffic_events')").Scan(&count); err != nil {
		return err
	}
	if count != 3 {
		return errors.New("非面板数据库")
	}
	ok = true
	return nil
}
