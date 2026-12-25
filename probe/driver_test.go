package probe

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"
)

func probeSQLiteURI(path, rawQuery string) string {
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return (&url.URL{
		Scheme:   "file",
		Path:     slash,
		RawQuery: rawQuery,
	}).String()
}

func TestLocalBoard(t *testing.T) {
	dsn := probeSQLiteURI(filepath.Join(t.TempDir(), "probe.db"), "_pragma=busy_timeout(3500)&_pragma=foreign_keys(1)&_txlock=immediate")
	open := func() *sql.DB {
		d, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		d.SetMaxOpenConns(1)
		t.Cleanup(func() { d.Close() })
		return d
	}
	a, b := open(), open()
	var version, mode string
	if err := a.QueryRow("SELECT sqlite_version()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := a.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		t.Fatal(mode, err)
	}
	t.Log("SQLite", version, mode)
	for _, stmt := range []string{
		"CREATE TABLE request(k TEXT PRIMARY KEY, v TEXT NOT NULL)",
		"CREATE VIRTUAL TABLE ft USING fts5(content,tokenize='trigram')",
		"INSERT INTO ft VALUES('第七回合对空不足与漏怪 R14 Fill')",
	} {
		if _, err := a.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	for _, stmt := range []string{
		"SELECT count(*) FROM ft WHERE ft MATCH '第七回'",
		"SELECT count(*) FROM ft WHERE instr(content,'对空')>0",
		"SELECT count(*) FROM ft WHERE ft MATCH 'Fill'",
		"SELECT json_array_length('[1]')",
	} {
		if err := b.QueryRow(stmt).Scan(&n); err != nil || n != 1 {
			t.Fatal(stmt, n, err)
		}
	}
	t.Log("trigram / short Chinese term / JSON ok")
	start := make(chan struct{})
	var wg sync.WaitGroup
	for h, d := range []*sql.DB{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < 25; i++ {
				tx, err := d.Begin()
				if err != nil {
					t.Error(err)
					return
				}
				for _, k := range []string{"same", fmt.Sprintf("%d-%d", h, i)} {
					if _, err = tx.Exec("INSERT INTO request VALUES (?,?) ON CONFLICT(k) DO NOTHING", k, k); err != nil {
						tx.Rollback()
						t.Error(err)
						return
					}
				}
				if err = tx.Commit(); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	if err := a.QueryRow("SELECT count(*) FROM request").Scan(&n); err != nil || n != 51 {
		t.Fatal(n, err)
	}
	t.Log("2 connections / 50 transactions / 100 attempted inserts / 51 distinct keys", n)
	path := filepath.Join(t.TempDir(), "copy.db")
	if _, err := a.Exec("VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	cp, err := sql.Open("sqlite", probeSQLiteURI(path, "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close()
	var ok string
	if err = cp.QueryRow("pragma integrity_check").Scan(&ok); err != nil || ok != "ok" {
		t.Fatal(ok, err)
	}
	if err = cp.QueryRow("select count(*) from request").Scan(&n); err != nil || n != 51 {
		t.Fatal(n, err)
	}
	t.Log("read-only VACUUM INTO snapshot", ok, n)
}
