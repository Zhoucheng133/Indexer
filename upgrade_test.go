package main

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	netstat "github.com/shirou/gopsutil/v4/net"
)

func TestUpgradeExistingSites(t *testing.T) {
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite3", filepath.Join(dir, "indexer.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`CREATE TABLE sites (id INTEGER PRIMARY KEY, name TEXT, url TEXT, category TEXT, description TEXT NOT NULL DEFAULT '');
		INSERT INTO sites VALUES(17,'Go','https://go.dev','开发','原有简介')`)
	legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err := openDatabase(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := initializeSchema(db); err != nil {
		t.Fatal(err)
	}
	var name, category, icon string
	if err := db.QueryRow("SELECT name, category, icon FROM sites WHERE id=17").Scan(&name, &category, &icon); err != nil {
		t.Fatal(err)
	}
	if name != "Go" || category != "开发" || icon != "" {
		t.Fatal("upgrade did not preserve the existing site")
	}
}

func TestNetworkRates(t *testing.T) {
	now := time.Now()
	before := networkSample{now, map[string]netstat.IOCountersStat{"a": {BytesSent: 10, BytesRecv: 40}, "b": {BytesSent: 20, BytesRecv: 50}}}
	after := networkSample{now.Add(2 * time.Second), map[string]netstat.IOCountersStat{"a": {BytesSent: 24, BytesRecv: 58}, "b": {BytesSent: 2, BytesRecv: 54}, "new": {BytesSent: 999, BytesRecv: 999}}}
	up, down := networkRates(before, after)
	if up == nil || *up != 7 || down == nil || *down != 11 {
		t.Fatal("unexpected per-second rates across counter reset and interface addition")
	}
	up, down = networkRates(networkSample{}, after)
	if up != nil || down != nil {
		t.Fatal("rate reported without a baseline")
	}
}

func TestMetricWindow(t *testing.T) {
	window := metricWindow{}
	for i := int64(0); i < 70; i++ {
		window = window.withSample(metricSample{Timestamp: i * 1000})
	}
	if len(window) != 60 || window[0].Timestamp != 10000 || window[59].Timestamp != 69000 {
		t.Fatal("expected the last 60 ordered samples")
	}
	if got := window.recent(70000); len(got) != 59 || got[0].Timestamp != 11000 {
		t.Fatal("history must expire by elapsed time")
	}
	next := window.withSample(metricSample{Timestamp: 130000})
	if len(next) != 1 || len(window.recent(130000)) != 0 || window[0].Timestamp != 10000 {
		t.Fatal("a sampling gap must expire old records and preserve published snapshots")
	}
}
