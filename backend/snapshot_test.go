package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestWALSnapshot(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "copy.db")
	if snapshot(dir, dest) == nil {
		t.Fatal("missing source")
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "emby-panel.db"))
	mustOK(t, err)
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE wrong(x)"); err != nil {
		t.Fatal(err)
	}
	if snapshot(dir, dest) == nil {
		t.Fatal("not a panel database")
	}
	mustOK(t, migrate(db))
	_, err = db.Exec("INSERT INTO nodes(name,target_url) VALUES('committed','https://example.test')")
	mustOK(t, err)
	mustOK(t, snapshot(dir, dest))
	if snapshot(dir, dest) == nil {
		t.Fatal("overwrote snapshot")
	}
	info, err := os.Stat(dest)
	mustOK(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	backup, err := sql.Open("sqlite", dest)
	mustOK(t, err)
	defer backup.Close()
	var name string
	mustOK(t, backup.QueryRow("SELECT name FROM nodes").Scan(&name))
	if name != "committed" {
		t.Fatal("missing WAL data")
	}
}
