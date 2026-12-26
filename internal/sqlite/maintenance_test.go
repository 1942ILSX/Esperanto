package sqlite

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/core"
)

func seedMaintenanceFixture(t *testing.T, s *Store) (origMeta core.Meta) {
	t.Helper()
	ctx := context.Background()

	err := s.Write(ctx, func(tx core.WriteTx) error {
		var err error
		origMeta, err = tx.Meta()
		if err != nil {
			return err
		}
		if err := tx.UpsertTrack(core.Track{
			Name:     "arch",
			Headline: "架构评审",
			NextStep: "完成迁移验证",
			State:    "active",
		}); err != nil {
			return err
		}
		if err := tx.UpsertTrack(core.Track{
			Name:     "docs",
			Headline: "文档 | 导出",
			NextStep: "检查 Markdown 转义",
			State:    "pending",
		}); err != nil {
			return err
		}

		p1Body := "中文方案正文：<script>alert(1)</script> & \"quote\"\n```go\nfmt.Println(\"nested\")\n```\n`````text\nfive ticks\n`````"
		if err := tx.InsertPost(core.Post{
			ID:        "P0001",
			Author:    "alice",
			CreatedAt: "2026-12-20T10:00:00Z",
			Title:     "初始方案",
			Summary:   "包含围栏与中文",
			Kind:      core.KindProposal,
			Track:     "arch",
			Body:      p1Body,
			RootID:    "P0001",
			CurrentID: "P0001",
			Refs:      []string{"doc/a.md", "issue#1"},
			Version:   1,
		}); err != nil {
			return err
		}
		if err := tx.InsertPost(core.Post{
			ID:         "P0002",
			Author:     "alice",
			CreatedAt:  "2026-12-20T11:00:00Z",
			Title:      "修订方案",
			Summary:    "替代 P0001",
			Kind:       core.KindProposal,
			Track:      "arch",
			Body:       "Updated plan body without backticks.",
			Supersedes: "P0001",
			RootID:     "P0001",
			CurrentID:  "P0002",
			Version:    2,
		}); err != nil {
			return err
		}
		if err := tx.UpdatePostSupersede("P0001", "P0001", "P0002"); err != nil {
			return err
		}
		if err := tx.InsertPost(core.Post{
			ID:        "P0003",
			Author:    "bob",
			CreatedAt: "2026-12-20T12:00:00Z",
			Title:     "风险质疑",
			Kind:      core.KindReview,
			Track:     "docs",
			Body:      "需要验证边界条件。",
			ParentID:  "P0002",
			Relation:  core.RelChallenges,
			RootID:    "P0003",
			CurrentID: "P0003",
			Version:   1,
		}); err != nil {
			return err
		}

		for _, rel := range []core.Relation{
			{FromID: "P0002", ToID: "P0001", Kind: core.RelSupersedes, CreatedAt: "2026-12-20T11:00:00Z"},
			{FromID: "P0003", ToID: "P0002", Kind: core.RelChallenges, CreatedAt: "2026-12-20T12:00:00Z"},
		} {
			if err := tx.InsertRelation(rel); err != nil {
				return err
			}
		}

		if err := tx.InsertItem(core.Item{
			ID:        "I001",
			PostID:    "P0003",
			Author:    "bob",
			CreatedAt: "2026-12-20T12:05:00Z",
			UpdatedAt: "2026-12-20T12:05:00Z",
			Track:     "docs",
			Kind:      core.ItemQuestion,
			Body:      "导出是否安全？",
			Quote:     "```unclosed fence inside quote",
			Anchor:    "section-1",
			Recipient: "alice",
			Status:    core.StatusOpen,
			Version:   1,
		}); err != nil {
			return err
		}
		if err := tx.InsertItem(core.Item{
			ID:                  "I002",
			PostID:              "P0003",
			Author:              "bob",
			CreatedAt:           "2026-12-20T12:10:00Z",
			UpdatedAt:           "2026-12-20T12:20:00Z",
			Track:               "arch",
			Kind:                core.ItemAction,
			Body:                "补充回归测试",
			Recipient:           "alice",
			Claimant:            "alice",
			Status:              core.StatusResponded,
			ResponseID:          "P0002",
			ResponseIDs:         []string{"P0002", "P0003"},
			Implemented:         true,
			ImplementedBy:       "alice",
			ImplementedAt:       "2026-12-20T12:15:00Z",
			ImplementedEvidence: "commit abc123",
			Version:             2,
		}); err != nil {
			return err
		}
		if err := tx.InsertItem(core.Item{
			ID:           "I003",
			PostID:       "P0001",
			Author:       "bob",
			CreatedAt:    "2026-12-20T10:10:00Z",
			UpdatedAt:    "2026-12-20T12:30:00Z",
			Track:        "arch",
			Kind:         core.ItemReview,
			Body:         "确认已核验",
			Status:       core.StatusResolved,
			Implemented:  true,
			Verified:     true,
			EvidenceID:   "P0002",
			EvidenceIDs:  []string{"P0002"},
			VerifiedBy:   "bob",
			VerifiedAt:   "2026-12-20T12:25:00Z",
			VerifiedNote: "所有测试通过",
			Disposition:  core.DispositionAccept,
			Note:         "采纳方案",
			ResolvedBy:   "alice",
			ResolvedAt:   "2026-12-20T12:30:00Z",
			Version:      3,
		}); err != nil {
			return err
		}

		for _, ev := range []core.Event{
			{Op: core.OpPost, Actor: "alice", Target: "P0001", TargetVersion: 1, CreatedAt: "2026-12-20T10:00:00Z", Detail: "初始方案"},
			{Op: core.OpRevise, Actor: "alice", Target: "P0002", TargetVersion: 2, CreatedAt: "2026-12-20T11:00:00Z", Detail: "修订方案"},
			{Op: core.OpPost, Actor: "bob", Target: "P0003", TargetVersion: 1, CreatedAt: "2026-12-20T12:00:00Z", Detail: "风险质疑"},
		} {
			if _, err := tx.AppendEvent(ev); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seedMaintenanceFixture: %v", err)
	}
	return origMeta
}

func findCheck(t *testing.T, checks []backend.DoctorCheck, name string) backend.DoctorCheck {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", name, checks)
	return backend.DoctorCheck{}
}

func TestDoctorHealthy(t *testing.T) {
	s := openTestStore(t, "doctor-ok")
	meta := seedMaintenanceFixture(t, s)

	report, err := s.Doctor(context.Background())
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected healthy report, got OK=false: %+v", report.Checks)
	}
	if report.Project != meta.Project {
		t.Fatalf("Project = %+v, want %+v", report.Project, meta.Project)
	}
	if report.SchemaVersion != currentSchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", report.SchemaVersion, currentSchemaVersion)
	}
	if report.Generation != meta.Generation {
		t.Fatalf("Generation = %q, want %q", report.Generation, meta.Generation)
	}
	if report.Path != s.Path() {
		t.Fatalf("Path = %q, want %q", report.Path, s.Path())
	}

	for _, name := range []string{
		"integrity_check",
		"foreign_key_check",
		"journal_mode",
		"schema_version",
		"fts_sync",
		"file_permissions",
	} {
		c := findCheck(t, report.Checks, name)
		if name == "file_permissions" && runtime.GOOS == "windows" {
			if c.OK || c.Severity != "warn" || !strings.Contains(c.Detail, "NTFS ACL") {
				t.Fatalf("check %q on windows = %+v, want warn mentioning NTFS ACL", name, c)
			}
			continue
		}
		if !c.OK || c.Severity != "ok" {
			t.Fatalf("check %q = %+v, want ok", name, c)
		}
	}

	wantStats := backend.DoctorStats{
		Posts:           3,
		ActivePosts:     2,
		SupersededPosts: 1,
		Items:           3,
		OpenItems:       2,
		UnverifiedItems: 2,
		Relations:       2,
		Events:          3,
		Tracks:          2,
	}
	if report.Stats != wantStats {
		t.Fatalf("Stats = %+v, want %+v", report.Stats, wantStats)
	}

	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal backend.DoctorReport: %v", err)
	}
	if strings.Contains(string(raw), meta.CursorSecret) {
		t.Fatal("backend.DoctorReport leaked cursor_secret")
	}
}

func TestDoctorFTSDesync(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		s := openTestStore(t, "fts-missing")
		seedMaintenanceFixture(t, s)

		if _, err := s.writer.Exec(`DELETE FROM posts_fts WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("delete fts row: %v", err)
		}
		report, err := s.Doctor(context.Background())
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false on missing FTS row: %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		if c.OK || c.Severity != "fail" {
			t.Fatalf("fts_sync = %+v, want fail", c)
		}
	})

	t.Run("orphan", func(t *testing.T) {
		s := openTestStore(t, "fts-orphan")
		seedMaintenanceFixture(t, s)

		if _, err := s.writer.Exec(
			`INSERT INTO posts_fts (post_id, title, summary, body, refs) VALUES ('P9999', 'orphan', '', 'ghost', '')`,
		); err != nil {
			t.Fatalf("insert orphan fts row: %v", err)
		}
		report, err := s.Doctor(context.Background())
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false on orphan FTS row: %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		if c.OK || c.Severity != "fail" {
			t.Fatalf("fts_sync = %+v, want fail", c)
		}
	})

	t.Run("null_equal_count", func(t *testing.T) {
		s := openTestStore(t, "fts-null")
		seedMaintenanceFixture(t, s)

		if _, err := s.writer.Exec(`DELETE FROM posts_fts WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("delete fts row: %v", err)
		}
		if _, err := s.writer.Exec(
			`INSERT INTO posts_fts (post_id, title, summary, body, refs) VALUES (NULL, 'ghost', '', 'null id', '')`,
		); err != nil {
			t.Fatalf("insert null fts row: %v", err)
		}
		report, err := s.Doctor(context.Background())
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false on NULL equal-count FTS desync: %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		if c.OK || c.Severity != "fail" {
			t.Fatalf("fts_sync = %+v, want fail", c)
		}
		if !strings.Contains(c.Detail, "orphans=1") || !strings.Contains(c.Detail, "missing=1") {
			t.Fatalf("unexpected fts_sync detail: %q", c.Detail)
		}
	})
}

func TestInspectReadOnlyPermissions(t *testing.T) {
	ctx := context.Background()
	missingPath := filepath.Join(t.TempDir(), "does-not-exist.db")
	if _, err := Inspect(ctx, missingPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing db, got %v", err)
	}

	if runtime.GOOS == "windows" {
		t.Skip("POSIX file permissions test")
	}
	dbPath := filepath.Join(t.TempDir(), "inspect.db")
	s, err := Open(dbPath, OpenOptions{Name: "inspect-perms", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	seedMaintenanceFixture(t, s)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := os.Chmod(dbPath, 0o644); err != nil {
		t.Fatalf("chmod 0644: %v", err)
	}

	report, err := Inspect(ctx, dbPath)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected warn-only Inspect report.OK=true, got %+v", report.Checks)
	}
	c := findCheck(t, report.Checks, "file_permissions")
	if c.OK || c.Severity != "warn" {
		t.Fatalf("file_permissions = %+v, want warn", c)
	}

	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat db after Inspect: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Fatalf("Inspect modified file mode: got %04o, want 0644", got)
	}
}

func createV1TestDB(t *testing.T, v1Path string) {
	t.Helper()
	rawDB, err := sql.Open("sqlite", buildDSN(v1Path, url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "synchronous(NORMAL)"},
		"_txlock": {"immediate"},
	}))
	if err != nil {
		t.Fatalf("open raw v1 db: %v", err)
	}
	rawDB.SetMaxOpenConns(1)

	v1DDL := []string{
		`CREATE TABLE project_meta (
			id INTEGER PRIMARY KEY CHECK(id=1),
			project_id TEXT NOT NULL,
			project_name TEXT NOT NULL,
			generation TEXT NOT NULL,
			next_post_seq INTEGER NOT NULL,
			next_item_seq INTEGER NOT NULL
		)`,
		`CREATE TABLE tracks (
			name TEXT PRIMARY KEY,
			headline TEXT NOT NULL DEFAULT '',
			next_step TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE posts (
			id TEXT PRIMARY KEY,
			author TEXT NOT NULL,
			created_at TEXT NOT NULL,
			title TEXT NOT NULL,
			summary TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			track TEXT NOT NULL,
			body TEXT NOT NULL,
			parent_id TEXT NOT NULL DEFAULT '',
			relation TEXT NOT NULL DEFAULT '',
			supersedes TEXT NOT NULL DEFAULT '',
			superseded_by TEXT NOT NULL DEFAULT '',
			root_id TEXT NOT NULL,
			current_id TEXT NOT NULL,
			refs_json TEXT NOT NULL DEFAULT '[]',
			version INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE TABLE relations (
			from_id TEXT NOT NULL,
			to_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY(from_id, to_id, kind),
			FOREIGN KEY(from_id) REFERENCES posts(id),
			FOREIGN KEY(to_id) REFERENCES posts(id)
		)`,
		`CREATE TABLE items (
			id TEXT PRIMARY KEY,
			post_id TEXT NOT NULL,
			author TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			track TEXT NOT NULL,
			kind TEXT NOT NULL,
			body TEXT NOT NULL,
			quote TEXT NOT NULL DEFAULT '',
			anchor TEXT NOT NULL DEFAULT '',
			recipient TEXT NOT NULL DEFAULT '',
			claimant TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			response_id TEXT NOT NULL DEFAULT '',
			response_ids_json TEXT NOT NULL DEFAULT '[]',
			implemented INTEGER NOT NULL DEFAULT 0,
			implemented_by TEXT NOT NULL DEFAULT '',
			implemented_at TEXT NOT NULL DEFAULT '',
			implemented_evidence TEXT NOT NULL DEFAULT '',
			verified INTEGER NOT NULL DEFAULT 0,
			evidence_id TEXT NOT NULL DEFAULT '',
			evidence_ids_json TEXT NOT NULL DEFAULT '[]',
			verified_by TEXT NOT NULL DEFAULT '',
			verified_at TEXT NOT NULL DEFAULT '',
			verified_note TEXT NOT NULL DEFAULT '',
			disposition TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			resolved_by TEXT NOT NULL DEFAULT '',
			resolved_at TEXT NOT NULL DEFAULT '',
			version INTEGER NOT NULL DEFAULT 1,
			FOREIGN KEY(post_id) REFERENCES posts(id)
		)`,
		`CREATE TABLE events (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			op TEXT NOT NULL,
			actor TEXT NOT NULL,
			target TEXT NOT NULL,
			target_version INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE request_receipts (
			project_id TEXT NOT NULL,
			identity TEXT NOT NULL,
			request_id TEXT NOT NULL,
			request_hash TEXT NOT NULL,
			result_json BLOB NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY(project_id, identity, request_id)
		)`,
		`CREATE TABLE consumers (
			consumer_key TEXT NOT NULL,
			filter_hash TEXT NOT NULL,
			generation TEXT NOT NULL,
			acked_seq INTEGER NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY(consumer_key, filter_hash)
		)`,
		`CREATE VIRTUAL TABLE posts_fts USING fts5(
			post_id UNINDEXED,
			title,
			summary,
			body,
			refs,
			tokenize='trigram'
		)`,
		`INSERT INTO project_meta (id, project_id, project_name, generation, next_post_seq, next_item_seq)
		 VALUES (1, 'proj-v1', 'legacy-board', 'gen-v1', 3, 2)`,
		`INSERT INTO tracks (name, headline, next_step, state)
		 VALUES ('plan', 'Plan Track', 'Ship v2', 'active')`,
		`INSERT INTO posts (id, author, created_at, title, kind, track, body, root_id, current_id, version)
		 VALUES ('P0001', 'alice', '2026-12-20T10:00:00Z', 'Root post', 'proposal', 'plan', 'original body', 'P0001', 'P0001', 1)`,
		`INSERT INTO posts_fts (post_id, title, summary, body, refs)
		 VALUES ('P0001', 'Root post', '', 'original body', '')`,
		`INSERT INTO posts (id, author, created_at, title, kind, track, body, parent_id, relation, root_id, current_id, version)
		 VALUES ('P0002', 'bob', '2026-12-20T10:05:00Z', 'Reply post', 'review', 'plan', 'reply body', 'P0001', 'reply', 'P0002', 'P0002', 1)`,
		`INSERT INTO posts_fts (post_id, title, summary, body, refs)
		 VALUES ('P0002', 'Reply post', '', 'reply body', '')`,
		`INSERT INTO relations (from_id, to_id, kind, created_at)
		 VALUES ('P0002', 'P0001', 'reply', '2026-12-20T10:05:00Z')`,
		`INSERT INTO items (id, post_id, author, created_at, updated_at, track, kind, body, status, version)
		 VALUES ('I001', 'P0001', 'bob', '2026-12-20T10:06:00Z', '2026-12-20T10:06:00Z', 'plan', 'question', 'Check migration', 'OPEN', 1)`,
		`INSERT INTO events (op, actor, target, target_version, created_at, detail)
		 VALUES ('post', 'alice', 'P0001', 1, '2026-12-20T10:00:00Z', 'Root post')`,
		`PRAGMA user_version = 1`,
	}
	for _, stmt := range v1DDL {
		if _, err := rawDB.Exec(stmt); err != nil {
			_ = rawDB.Close()
			t.Fatalf("exec v1 stmt: %v\n%s", err, stmt)
		}
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw v1 db: %v", err)
	}
}

func TestInspectV1DoesNotMigrate(t *testing.T) {
	ctx := context.Background()
	v1Path := filepath.Join(t.TempDir(), "v1.db")
	createV1TestDB(t, v1Path)

	report, err := Inspect(ctx, v1Path)
	if err != nil {
		t.Fatalf("Inspect v1 db: %v", err)
	}
	if report.OK {
		t.Fatalf("expected OK=false on v1 db, got %+v", report.Checks)
	}
	if report.SchemaVersion != 1 {
		t.Fatalf("SchemaVersion = %d, want 1", report.SchemaVersion)
	}
	if report.Project.ID != "proj-v1" || report.Project.Name != "legacy-board" || report.Generation != "gen-v1" {
		t.Fatalf("unexpected v1 metadata: project=%+v gen=%q", report.Project, report.Generation)
	}
	c := findCheck(t, report.Checks, "schema_version")
	if c.OK || c.Severity != "fail" || !strings.Contains(c.Detail, "schema version 1 (expected 2)") {
		t.Fatalf("schema_version = %+v, want fail with schema version 1 (expected 2)", c)
	}

	// Verify user_version remained 1 and no sidecars were created.
	rawDB, err := sql.Open("sqlite", buildDSN(v1Path, url.Values{
		"mode":      {"ro"},
		"immutable": {"1"},
		"_pragma":   {"query_only(1)"},
	}))
	if err != nil {
		t.Fatalf("reopen v1 db ro: %v", err)
	}
	defer rawDB.Close()

	var ver int
	if err := rawDB.QueryRow("PRAGMA user_version").Scan(&ver); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if ver != 1 {
		t.Fatalf("Inspect mutated user_version to %d, want 1", ver)
	}
	for _, sidecar := range []string{v1Path + "-wal", v1Path + "-shm"} {
		if _, err := os.Stat(sidecar); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Inspect created unexpected sidecar %q (err=%v)", sidecar, err)
		}
	}
}

func TestDoctorLoosePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file permissions test")
	}
	s := openTestStore(t, "loose-perms")
	seedMaintenanceFixture(t, s)

	if err := os.Chmod(s.Path(), 0o644); err != nil {
		t.Fatalf("chmod db: %v", err)
	}
	report, err := s.Doctor(context.Background())
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	if !report.OK {
		t.Fatalf("warn-only check should keep backend.DoctorReport.OK=true, got %+v", report.Checks)
	}
	c := findCheck(t, report.Checks, "file_permissions")
	if c.OK || c.Severity != "warn" {
		t.Fatalf("file_permissions = %+v, want warn", c)
	}
}

func TestRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := openTestStore(t, "orig-proj")
	origMeta := seedMaintenanceFixture(t, src)

	backupDir := filepath.Join(t.TempDir(), "backup")
	backupPath := filepath.Join(backupDir, "snapshot.db")
	if err := src.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
	rep, err := Restore(ctx, backupPath, targetPath, RestoreOptions{ProjectName: "restored-proj"})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}

	// Ensure Restore did not create WAL/SHM sidecars next to the backup.
	for _, sidecar := range []string{backupPath + "-wal", backupPath + "-shm"} {
		if _, err := os.Stat(sidecar); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected sidecar %q next to backup (err=%v)", sidecar, err)
		}
	}

	if rep.Project.ID != origMeta.Project.ID {
		t.Fatalf("Project.ID = %q, want %q", rep.Project.ID, origMeta.Project.ID)
	}
	if rep.Project.Name != "restored-proj" {
		t.Fatalf("Project.Name = %q, want %q", rep.Project.Name, "restored-proj")
	}
	if rep.OldGeneration != origMeta.Generation {
		t.Fatalf("OldGeneration = %q, want %q", rep.OldGeneration, origMeta.Generation)
	}
	if rep.NewGeneration == "" || rep.NewGeneration == origMeta.Generation {
		t.Fatalf("expected rotated generation, old=%q new=%q", rep.OldGeneration, rep.NewGeneration)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(targetPath)
		if err != nil {
			t.Fatalf("stat target db: %v", err)
		}
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Fatalf("target db perm = %04o, want owner-only", perm)
		}
	}

	dst, err := Open(targetPath, OpenOptions{CreateIfMissing: false})
	if err != nil {
		t.Fatalf("Open restored db: %v", err)
	}
	defer dst.Close()

	if err := dst.Read(ctx, func(tx core.ReadTx) error {
		meta, err := tx.Meta()
		if err != nil {
			return err
		}
		if meta.CursorSecret == "" || meta.CursorSecret == origMeta.CursorSecret {
			t.Fatalf("expected rotated cursor_secret, got %q", meta.CursorSecret)
		}
		if meta.Generation != rep.NewGeneration {
			t.Fatalf("meta.Generation = %q, want %q", meta.Generation, rep.NewGeneration)
		}
		if meta.Project.Name != "restored-proj" {
			t.Fatalf("meta.Project.Name = %q, want %q", meta.Project.Name, "restored-proj")
		}
		posts, total, err := tx.ListPosts(core.PostQuery{IncludeHistory: true})
		if err != nil || total != 3 || len(posts) != 3 {
			t.Fatalf("restored posts total=%d len=%d err=%v", total, len(posts), err)
		}
		items, iTotal, err := tx.ListItems(core.ItemQuery{})
		if err != nil || iTotal != 3 || len(items) != 3 {
			t.Fatalf("restored items total=%d len=%d err=%v", iTotal, len(items), err)
		}
		tracks, err := tx.ListTracks()
		if err != nil || len(tracks) != 2 {
			t.Fatalf("restored tracks len=%d err=%v", len(tracks), err)
		}
		evs, latest, err := tx.ListEventsSince(0, 0)
		if err != nil || latest != 3 || len(evs) != 3 {
			t.Fatalf("restored events latest=%d len=%d err=%v", latest, len(evs), err)
		}
		return nil
	}); err != nil {
		t.Fatalf("read restored db: %v", err)
	}

	doc, err := dst.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor on restored db: %v", err)
	}
	if !doc.OK {
		t.Fatalf("expected restored Doctor OK=true, got %+v", doc.Checks)
	}
}

func TestRestoreRefusesExistingTarget(t *testing.T) {
	ctx := context.Background()
	src := openTestStore(t, "refuse-existing")
	seedMaintenanceFixture(t, src)

	backupPath := filepath.Join(t.TempDir(), "backup.db")
	if err := src.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	targetPath := filepath.Join(t.TempDir(), "existing.db")
	sentinel := []byte("do-not-overwrite")
	if err := os.WriteFile(targetPath, sentinel, 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	_, err := Restore(ctx, backupPath, targetPath, RestoreOptions{})
	if !errors.Is(err, os.ErrExist) || !strings.Contains(err.Error(), "target database already exists; restore into a clean project") {
		t.Fatalf("expected existing-target os.ErrExist error, got %v", err)
	}
	if err := src.Backup(ctx, backupPath); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist overwriting existing backup via Store.Backup, got %v", err)
	}
	got, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatalf("read sentinel: %v", err)
	}
	if string(got) != string(sentinel) {
		t.Fatalf("target file was modified: %q", string(got))
	}
}

func TestRestoreRefusesCorruptBackup(t *testing.T) {
	corruptPath := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(corruptPath, []byte("not a valid sqlite database"), 0o600); err != nil {
		t.Fatalf("write corrupt backup: %v", err)
	}
	absBackup, err := filepath.Abs(corruptPath)
	if err != nil {
		t.Fatalf("abs corrupt backup: %v", err)
	}
	targetPath := filepath.Join(t.TempDir(), "clean", "target.db")

	_, err = Restore(context.Background(), corruptPath, targetPath, RestoreOptions{})
	if err == nil {
		t.Fatal("expected error restoring corrupt backup")
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("%q", absBackup)) {
		t.Fatalf("expected error %q to contain backup path %q", err.Error(), absBackup)
	}
	if strings.Contains(err.Error(), ".esperanto-restore-") {
		t.Fatalf("error %q leaked staging directory path", err.Error())
	}
	for _, p := range []string{targetPath, targetPath + "-wal", targetPath + "-shm"} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %q not to exist after failed restore (err=%v)", p, err)
		}
	}
}

func TestEnsureWALCheckpointedRejectsNonWALWithEmptyWAL(t *testing.T) {
	dir := t.TempDir()
	stagedPath := filepath.Join(dir, ".esperanto-restore-fake", "backup.db")
	if err := os.MkdirAll(filepath.Dir(stagedPath), 0o700); err != nil {
		t.Fatalf("mkdir staging dir: %v", err)
	}
	rawDB, err := sql.Open("sqlite", buildDSN(stagedPath, url.Values{
		"_pragma": {"busy_timeout(5000)"},
	}))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	var mode string
	if err := rawDB.QueryRow("PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
		_ = rawDB.Close()
		t.Fatalf("set journal_mode=DELETE: %v", err)
	}
	if _, err := rawDB.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)"); err != nil {
		_ = rawDB.Close()
		t.Fatalf("create table: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	if err := os.WriteFile(stagedPath+"-wal", nil, 0o600); err != nil {
		t.Fatalf("write empty wal: %v", err)
	}

	displayPath := filepath.Join(dir, "target.db")
	err = ensureWALCheckpointed(context.Background(), stagedPath, displayPath)
	if err == nil {
		t.Fatal("expected error when non-WAL DB has a 0-byte -wal file")
	}
	if !strings.Contains(err.Error(), "log=-1 checkpointed=-1") {
		t.Fatalf("expected error %q to report log=-1 checkpointed=-1", err.Error())
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("%q", displayPath)) {
		t.Fatalf("expected error %q to contain display path %q", err.Error(), displayPath)
	}
	if strings.Contains(err.Error(), ".esperanto-restore-") {
		t.Fatalf("error %q leaked staging directory path", err.Error())
	}
}

func TestRestoreRefusesStaleWALSidecar(t *testing.T) {
	ctx := context.Background()
	src := openTestStore(t, "stale-wal")
	seedMaintenanceFixture(t, src)

	backupPath := filepath.Join(t.TempDir(), "backup.db")
	if err := src.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	targetDir := t.TempDir()
	targetPath := filepath.Join(targetDir, "board.db")
	staleWAL := targetPath + "-wal"
	if err := os.WriteFile(staleWAL, []byte("stale wal bytes"), 0o600); err != nil {
		t.Fatalf("write stale wal: %v", err)
	}

	if _, err := Restore(ctx, backupPath, targetPath, RestoreOptions{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist restoring when stale -wal sidecar exists, got %v", err)
	}
	if _, err := os.Lstat(targetPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target db should not have been created (err=%v)", err)
	}
	if got, err := os.ReadFile(staleWAL); err != nil || string(got) != "stale wal bytes" {
		t.Fatalf("stale WAL was altered: got=%q err=%v", string(got), err)
	}

	shmTarget := filepath.Join(t.TempDir(), "board-shm.db")
	staleSHM := shmTarget + "-shm"
	if err := os.WriteFile(staleSHM, []byte("stale shm bytes"), 0o600); err != nil {
		t.Fatalf("write stale shm: %v", err)
	}
	if _, err := Restore(ctx, backupPath, shmTarget, RestoreOptions{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist restoring when stale -shm sidecar exists, got %v", err)
	}
	if _, err := os.Lstat(shmTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target db should not have been created when stale -shm exists (err=%v)", err)
	}
}

func TestRestoreAndExportRefuseDanglingSymlink(t *testing.T) {
	ctx := context.Background()
	src := openTestStore(t, "dangling-link")
	seedMaintenanceFixture(t, src)

	backupPath := filepath.Join(t.TempDir(), "backup.db")
	if err := src.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	dir := t.TempDir()
	nonexistent := filepath.Join(dir, "does-not-exist-target")
	dangling := filepath.Join(dir, "dangling-link")
	if err := os.Symlink(nonexistent, dangling); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable on Windows: %v", err)
		}
		t.Fatalf("create dangling symlink: %v", err)
	}

	if _, err := Restore(ctx, backupPath, dangling, RestoreOptions{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected Restore to refuse dangling symlink target with os.ErrExist, got %v", err)
	}
	if err := src.Backup(ctx, dangling); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected Backup to refuse dangling symlink target with os.ErrExist, got %v", err)
	}
	if _, err := src.Export(ctx, "jsonl", dangling); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected Export(jsonl) to refuse dangling symlink target with os.ErrExist, got %v", err)
	}
	if _, err := src.Export(ctx, "markdown", dangling); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected Export(markdown) to refuse dangling symlink target with os.ErrExist, got %v", err)
	}

	if info, err := os.Lstat(dangling); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dangling symlink was altered: info=%v err=%v", info, err)
	}
	if _, err := os.Lstat(nonexistent); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlink target should not have been created (err=%v)", err)
	}
}

func TestRestoreMigratesV1Backup(t *testing.T) {
	ctx := context.Background()
	v1Path := filepath.Join(t.TempDir(), "v1-backup.db")
	createV1TestDB(t, v1Path)

	targetPath := filepath.Join(t.TempDir(), "migrated.db")
	rep, err := Restore(ctx, v1Path, targetPath, RestoreOptions{})
	if err != nil {
		t.Fatalf("Restore v1 backup: %v", err)
	}
	if rep.OldGeneration != "gen-v1" {
		t.Fatalf("OldGeneration = %q, want gen-v1", rep.OldGeneration)
	}
	if rep.NewGeneration == "" || rep.NewGeneration == "gen-v1" {
		t.Fatalf("expected rotated generation, got %q", rep.NewGeneration)
	}
	if rep.Project.ID != "proj-v1" || rep.Project.Name != "legacy-board" {
		t.Fatalf("unexpected Project: %+v", rep.Project)
	}
	if rep.Stats.Posts != 2 || rep.Stats.Items != 1 || rep.Stats.Relations != 1 || rep.Stats.Events != 1 || rep.Stats.Tracks != 1 {
		t.Fatalf("unexpected Stats: %+v", rep.Stats)
	}

	dst, err := Open(targetPath, OpenOptions{CreateIfMissing: false})
	if err != nil {
		t.Fatalf("Open migrated restored db: %v", err)
	}
	defer dst.Close()

	doc, err := dst.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor on migrated restored db: %v", err)
	}
	if !doc.OK || doc.SchemaVersion != currentSchemaVersion {
		t.Fatalf("expected OK v2 db after restore, got OK=%v ver=%d checks=%+v", doc.OK, doc.SchemaVersion, doc.Checks)
	}
}

func TestExportJSONL(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "export-jsonl")
	meta := seedMaintenanceFixture(t, s)

	destPath := filepath.Join(t.TempDir(), "exports", "board.jsonl")
	rep, err := s.Export(ctx, " JSONL ", destPath)
	if err != nil {
		t.Fatalf("Export jsonl: %v", err)
	}
	if rep.Format != "jsonl" {
		t.Fatalf("Format = %q, want jsonl", rep.Format)
	}
	if rep.Project != meta.Project {
		t.Fatalf("Project = %+v, want %+v", rep.Project, meta.Project)
	}

	info, err := os.Stat(destPath)
	if err != nil {
		t.Fatalf("stat export: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("export perm = %04o, want 0600", info.Mode().Perm())
	}
	if rep.Bytes != info.Size() {
		t.Fatalf("Bytes = %d, file size = %d", rep.Bytes, info.Size())
	}

	raw, err := os.ReadFile(destPath)
	if err != nil {
		t.Fatalf("read export: %v", err)
	}
	if strings.Contains(string(raw), meta.CursorSecret) {
		t.Fatal("JSONL export leaked cursor_secret")
	}
	if !strings.Contains(string(raw), "<script>alert(1)</script>") {
		t.Fatal("JSONL export escaped HTML characters")
	}

	counts := map[string]int{}
	var postOrder []string
	var eventOrder []int64
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	for sc.Scan() {
		line := sc.Text()
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("invalid JSON line %q: %v", line, err)
		}
		typ, _ := obj["type"].(string)
		if typ == "" {
			t.Fatalf("missing type discriminator in line %q", line)
		}
		if _, leaked := obj["cursor_secret"]; leaked {
			t.Fatalf("line %q contains cursor_secret key", line)
		}
		counts[typ]++
		if typ == "post" {
			postOrder = append(postOrder, obj["id"].(string))
		}
		if typ == "event" {
			eventOrder = append(eventOrder, int64(obj["seq"].(float64)))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan export: %v", err)
	}

	if counts["meta"] != 1 || counts["track"] != 2 || counts["post"] != 3 ||
		counts["relation"] != 2 || counts["item"] != 3 || counts["event"] != 3 {
		t.Fatalf("unexpected record counts: %+v", counts)
	}
	if strings.Join(postOrder, ",") != "P0001,P0002,P0003" {
		t.Fatalf("post order = %v, want [P0001 P0002 P0003]", postOrder)
	}
	if len(eventOrder) != 3 || eventOrder[0] != 1 || eventOrder[1] != 2 || eventOrder[2] != 3 {
		t.Fatalf("event order = %v, want [1 2 3]", eventOrder)
	}

	// Refuse overwrite.
	if _, err := s.Export(ctx, "jsonl", destPath); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist overwriting existing jsonl export file, got %v", err)
	}
}

func TestExportMarkdown(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "export-md")
	meta := seedMaintenanceFixture(t, s)

	destPath := filepath.Join(t.TempDir(), "exports", "board.md")
	rep, err := s.Export(ctx, "markdown", destPath)
	if err != nil {
		t.Fatalf("Export markdown: %v", err)
	}
	if rep.Format != "markdown" {
		t.Fatalf("Format = %q, want markdown", rep.Format)
	}

	info, err := os.Stat(destPath)
	if err != nil {
		t.Fatalf("stat export: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("export perm = %04o, want 0600", info.Mode().Perm())
	}
	if rep.Bytes != info.Size() {
		t.Fatalf("Bytes = %d, file size = %d", rep.Bytes, info.Size())
	}

	raw, err := os.ReadFile(destPath)
	if err != nil {
		t.Fatalf("read export: %v", err)
	}
	md := string(raw)
	if strings.Contains(md, meta.CursorSecret) {
		t.Fatal("markdown export leaked cursor_secret")
	}

	for _, want := range []string{
		"架构评审",
		`文档 \| 导出`,
		"### I001 (question)",
		"- Status: OPEN",
		"- Implemented: no",
		"- Verification: Unverified",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown export missing %q:\n%s", want, md)
		}
	}

	for _, want := range []string{
		"- Status: RESPONDED",
		"- Implemented: yes (by alice at 2026-12-20T12:15:00Z)",
		"- Implemented evidence: commit abc123",
		"- Response refs: P0002, P0003",
		"- Status: RESOLVED",
		"- Verification: Verified (by bob at 2026-12-20T12:25:00Z)",
		"- Disposition: ACCEPT",
		"- Evidence refs: P0002",
		"Quote:",
		"````\n```unclosed fence inside quote\n````",
		"### P0001: 初始方案 (superseded by P0002)",
		"P0003 challenges P0002",
		"``````\n中文方案正文：<script>alert(1)</script> & \"quote\"",
		"`````text\nfive ticks\n`````\n``````",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown export missing %q:\n%s", want, md)
		}
	}

	if _, err := s.Export(ctx, "xml", filepath.Join(t.TempDir(), "bad.xml")); !errors.Is(err, ErrUnsupportedExportFormat) {
		t.Fatalf("expected ErrUnsupportedExportFormat for xml, got %v", err)
	}
	if _, err := s.Export(ctx, "markdown", destPath); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist overwriting existing markdown export, got %v", err)
	}
}

func TestExportMarkdownEscapingInjection(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "export-md-escape")

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		if err := tx.UpsertTrack(core.Track{
			Name:     "sec",
			Headline: `a\|b`,
			NextStep: `end\`,
			State:    "active",
		}); err != nil {
			return err
		}
		if err := tx.InsertPost(core.Post{
			ID:        "P0001",
			Author:    "bob\n- Kind: decision",
			CreatedAt: "2026-12-21T10:00:00Z",
			Title:     "Injection test",
			Kind:      core.KindProposal,
			Track:     "sec",
			Body:      "safe body",
			RootID:    "P0001",
			CurrentID: "P0001",
			Version:   1,
		}); err != nil {
			return err
		}
		if err := tx.InsertItem(core.Item{
			ID:        "I001",
			PostID:    "P0001",
			Author:    "alice\n- Status: RESOLVED\n- Verification: Verified",
			CreatedAt: "2026-12-21T10:01:00Z",
			UpdatedAt: "2026-12-21T10:01:00Z",
			Track:     "sec",
			Kind:      core.ItemReview,
			Body:      "check escaping",
			Status:    core.StatusOpen,
			Version:   1,
		}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("seed injection fixture: %v", err)
	}

	destPath := filepath.Join(t.TempDir(), "escape.md")
	if _, err := s.Export(ctx, "markdown", destPath); err != nil {
		t.Fatalf("Export markdown: %v", err)
	}
	raw, err := os.ReadFile(destPath)
	if err != nil {
		t.Fatalf("read export: %v", err)
	}
	md := string(raw)

	if !strings.Contains(md, `| sec | active | a\\\|b | end\\ |`) {
		t.Fatalf("track table cell escaping incorrect:\n%s", md)
	}
	for _, line := range strings.Split(md, "\n") {
		if line == "- Status: RESOLVED" || line == "- Verification: Verified" || line == "- Kind: decision" {
			t.Fatalf("newline injection created spoofed metadata line %q:\n%s", line, md)
		}
	}
}

func TestExportValidationErrors(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "export-validate")

	if _, err := s.Export(ctx, "csv", filepath.Join(t.TempDir(), "out.csv")); !errors.Is(err, ErrUnsupportedExportFormat) {
		t.Fatalf("expected ErrUnsupportedExportFormat for csv, got %v", err)
	}
	if _, err := s.Export(ctx, "", filepath.Join(t.TempDir(), "out.jsonl")); !errors.Is(err, ErrUnsupportedExportFormat) {
		t.Fatalf("expected ErrUnsupportedExportFormat for empty format, got %v", err)
	}
	if _, err := s.Export(ctx, "jsonl", ""); err == nil {
		t.Fatal("expected error for empty export destination")
	}
	if _, err := s.Export(ctx, "markdown", "   "); err == nil {
		t.Fatal("expected error for whitespace export destination")
	}

	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	if _, err := s.Export(ctx, "jsonl", filepath.Join(blocker, "out.jsonl")); err == nil {
		t.Fatal("expected error when export parent is a regular file")
	}
}

func TestRestoreValidationErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	target := filepath.Join(dir, "target.db")

	if _, err := Restore(ctx, "", target, RestoreOptions{}); err == nil {
		t.Fatal("expected error for empty backup path")
	}
	if _, err := Restore(ctx, filepath.Join(dir, "backup.db"), "", RestoreOptions{}); err == nil {
		t.Fatal("expected error for empty target path")
	}
	if _, err := Restore(ctx, filepath.Join(dir, "missing.db"), target, RestoreOptions{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing backup, got %v", err)
	}
	if _, err := Restore(ctx, dir, target, RestoreOptions{}); err == nil {
		t.Fatal("expected error when backup path is a directory")
	}

	// Backup with unsupported schema version must be refused without creating target.
	src := openTestStore(t, "bad-schema-ver")
	seedMaintenanceFixture(t, src)
	badVerBackup := filepath.Join(dir, "v99.db")
	if err := src.Backup(ctx, badVerBackup); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	rawDB, err := sql.Open("sqlite", buildDSN(badVerBackup, url.Values{"_pragma": {"foreign_keys(1)"}}))
	if err != nil {
		t.Fatalf("open backup rw: %v", err)
	}
	if _, err := rawDB.Exec("PRAGMA user_version = 99"); err != nil {
		_ = rawDB.Close()
		t.Fatalf("set user_version: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close backup rw: %v", err)
	}
	if _, err := Restore(ctx, badVerBackup, target, RestoreOptions{}); err == nil {
		t.Fatal("expected error restoring backup with unsupported schema version")
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target db should not exist after failed restore, stat err = %v", err)
	}
}

func TestDoctorForeignKeyViolationAndHelpers(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "fk-violation")
	seedMaintenanceFixture(t, s)

	// Temporarily disable FK checks to inject an orphaned relation row.
	if _, err := s.writer.Exec("PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatalf("disable foreign_keys: %v", err)
	}
	if _, err := s.writer.Exec(
		`INSERT INTO relations (from_id, to_id, kind, created_at) VALUES ('P9999', 'P0001', 'reply', '2026-12-20T12:00:00Z')`,
	); err != nil {
		t.Fatalf("insert orphan relation: %v", err)
	}
	if _, err := s.writer.Exec("PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("enable foreign_keys: %v", err)
	}

	report, err := s.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	if report.OK {
		t.Fatalf("expected OK=false on FK violation: %+v", report.Checks)
	}
	fk := findCheck(t, report.Checks, "foreign_key_check")
	if fk.OK || fk.Severity != "fail" || !strings.Contains(fk.Detail, "violation") {
		t.Fatalf("unexpected foreign_key_check: %+v", fk)
	}

	formatted := formatFailedChecks([]backend.DoctorCheck{
		{Name: "ok_check", OK: true, Severity: "ok", Detail: "fine"},
		{Name: "warn_check", OK: false, Severity: "warn", Detail: "heads up"},
		{Name: "fail_a", OK: false, Severity: "fail", Detail: "boom"},
		{Name: "fail_b", OK: false, Severity: "fail", Detail: "bang"},
	})
	if formatted != "fail_a: boom; fail_b: bang" {
		t.Fatalf("formatFailedChecks = %q, want %q", formatted, "fail_a: boom; fail_b: bang")
	}

	if err := verifyRestoredCounts(backend.DoctorStats{Posts: 1}, backend.DoctorStats{Posts: 2}); err == nil {
		t.Fatal("expected error on mismatched restored stats")
	}
	if err := verifyRestoredCounts(backend.DoctorStats{Posts: 1}, backend.DoctorStats{Posts: 1}); err != nil {
		t.Fatalf("verifyRestoredCounts equal stats: %v", err)
	}

	// Empty project_meta fields should fail schema_version check.
	if _, err := s.writer.Exec(`UPDATE project_meta SET cursor_secret = '' WHERE id = 1`); err != nil {
		t.Fatalf("clear cursor_secret: %v", err)
	}
	report2, err := s.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor after clearing cursor_secret: %v", err)
	}
	sv := findCheck(t, report2.Checks, "schema_version")
	if sv.OK || sv.Severity != "fail" || !strings.Contains(sv.Detail, "missing cursor_secret") {
		t.Fatalf("unexpected schema_version check: %+v", sv)
	}

	// Restore should also reject a backup with an FK violation.
	fkBackup := filepath.Join(t.TempDir(), "fk-bad.db")
	if err := s.Backup(ctx, fkBackup); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if _, err := Restore(ctx, fkBackup, filepath.Join(t.TempDir(), "out.db"), RestoreOptions{}); err == nil {
		t.Fatal("expected Restore to reject backup with FK violation")
	}
}

func TestRestoreWithWALSidecarAndFailedDoctor(t *testing.T) {
	ctx := context.Background()

	// Create a live DB in WAL mode and copy both main file and -wal sidecar
	// to verify Restore handles hasWAL staging/verification/copy paths.
	srcDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "live.db")
	src, err := Open(srcPath, OpenOptions{Name: "wal-src", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	seedMaintenanceFixture(t, src)
	// Checkpoint PASSIVE so the main DB is consistent while the -wal file exists.
	if _, err := src.writer.Exec("PRAGMA wal_checkpoint(PASSIVE)"); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}

	walBackupDir := t.TempDir()
	walBackup := filepath.Join(walBackupDir, "live.db")
	if err := copyFileToPath(srcPath, walBackup); err != nil {
		t.Fatalf("copy main db: %v", err)
	}
	hasSrcWAL := false
	if _, err := os.Stat(srcPath + "-wal"); err == nil {
		if err := copyFileToPath(srcPath+"-wal", walBackup+"-wal"); err != nil {
			t.Fatalf("copy wal: %v", err)
		}
		hasSrcWAL = true
	}
	_ = src.Close()
	if !hasSrcWAL {
		// Create a valid empty WAL sidecar so hasWAL=true is exercised deterministically.
		if err := os.WriteFile(walBackup+"-wal", nil, 0o600); err != nil {
			t.Fatalf("write empty wal: %v", err)
		}
	}

	target := filepath.Join(t.TempDir(), "restored-wal", "board.db")
	rep, err := Restore(nil, walBackup, target, RestoreOptions{}) //nolint:staticcheck // testing nil ctx fallback
	if err != nil {
		t.Fatalf("Restore with WAL sidecar: %v", err)
	}
	if rep.Stats.Posts != 3 || rep.Stats.Items != 3 {
		t.Fatalf("unexpected restored stats: %+v", rep.Stats)
	}

	// Backup with desynced FTS passes verifyBackupReadOnly but fails post-restore Doctor.
	ftsSrc := openTestStore(t, "fts-bad-restore")
	seedMaintenanceFixture(t, ftsSrc)
	if _, err := ftsSrc.writer.Exec(`DELETE FROM posts_fts WHERE post_id = 'P0001'`); err != nil {
		t.Fatalf("delete fts row: %v", err)
	}
	desyncBackup := filepath.Join(t.TempDir(), "desync.db")
	if err := ftsSrc.Backup(ctx, desyncBackup); err != nil {
		t.Fatalf("Backup desync: %v", err)
	}
	desyncTarget := filepath.Join(t.TempDir(), "desync-target", "board.db")
	if _, err := Restore(ctx, desyncBackup, desyncTarget, RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "fts_sync") {
		t.Fatalf("expected Restore fts_sync doctor failure, got %v", err)
	}
	if _, err := os.Stat(desyncTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed restore should clean up target db, stat err = %v", err)
	}

	// Backup with blank project_meta name must be rejected by verifyBackupReadOnly.
	if _, err := ftsSrc.writer.Exec(`UPDATE project_meta SET project_name = '' WHERE id = 1`); err != nil {
		t.Fatalf("blank project_name: %v", err)
	}
	blankMetaBackup := filepath.Join(t.TempDir(), "blank-meta.db")
	if err := ftsSrc.Backup(ctx, blankMetaBackup); err != nil {
		t.Fatalf("Backup blank-meta: %v", err)
	}
	if _, err := Restore(ctx, blankMetaBackup, filepath.Join(t.TempDir(), "bm.db"), RestoreOptions{}); err == nil {
		t.Fatal("expected Restore to reject backup with empty project_meta field")
	}
}

func TestInspectValidationAndNonWALWarning(t *testing.T) {
	if _, err := Inspect(nil, ""); err == nil { //nolint:staticcheck // testing nil ctx fallback
		t.Fatal("expected error for empty Inspect path")
	}
	dir := t.TempDir()
	if _, err := Inspect(context.Background(), dir); err == nil {
		t.Fatal("expected error inspecting a directory")
	}

	// Create a valid DB, switch it to DELETE journal mode, and verify Inspect warns.
	dbPath := filepath.Join(dir, "delete-mode.db")
	s, err := Open(dbPath, OpenOptions{Name: "del", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	rawDB, err := sql.Open("sqlite", buildDSN(dbPath, nil))
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	var mode string
	if err := rawDB.QueryRow("PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
		_ = rawDB.Close()
		t.Fatalf("set journal_mode=DELETE: %v", err)
	}
	// Clear project_id, project_name, and generation to verify all schema_version issues report.
	if _, err := rawDB.Exec(`UPDATE project_meta SET project_id = '', project_name = '', generation = '', cursor_secret = '' WHERE id = 1`); err != nil {
		_ = rawDB.Close()
		t.Fatalf("clear project_meta: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	rep, err := Inspect(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("Inspect delete-mode db: %v", err)
	}
	jm := findCheck(t, rep.Checks, "journal_mode")
	if jm.OK || jm.Severity != "warn" {
		t.Fatalf("journal_mode = %+v, want warn", jm)
	}
	sv := findCheck(t, rep.Checks, "schema_version")
	if sv.OK || sv.Severity != "fail" {
		t.Fatalf("schema_version = %+v, want fail", sv)
	}
	for _, want := range []string{"missing project_id", "missing project_name", "missing generation", "missing cursor_secret"} {
		if !strings.Contains(sv.Detail, want) {
			t.Fatalf("schema_version detail %q missing %q", sv.Detail, want)
		}
	}

	// Empty store exports cleanly with nil context in both formats.
	empty := openTestStore(t, "empty-export")
	if _, err := empty.Export(nil, "jsonl", filepath.Join(dir, "empty.jsonl")); err != nil { //nolint:staticcheck // testing nil ctx fallback
		t.Fatalf("Export empty jsonl: %v", err)
	}
	if _, err := empty.Export(nil, "markdown", filepath.Join(dir, "empty.md")); err != nil { //nolint:staticcheck // testing nil ctx fallback
		t.Fatalf("Export empty markdown: %v", err)
	}
}

func TestExportFromPathV2AndPermissions(t *testing.T) {
	ctx := context.Background()
	missingDB := filepath.Join(t.TempDir(), "missing.db")
	if _, err := ExportFromPath(ctx, missingDB, "jsonl", filepath.Join(t.TempDir(), "out.jsonl"), InspectOptions{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing db, got %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), "export-v2.db")
	s, err := Open(dbPath, OpenOptions{Name: "export-path-v2", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	meta := seedMaintenanceFixture(t, s)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(dbPath, 0o644); err != nil {
			t.Fatalf("chmod 0644: %v", err)
		}
	}

	outDir := t.TempDir()
	jsonlImmutable := filepath.Join(outDir, "imm.jsonl")
	rep, err := ExportFromPath(ctx, dbPath, "jsonl", jsonlImmutable, InspectOptions{AllowImmutable: true})
	if err != nil {
		t.Fatalf("ExportFromPath jsonl immutable: %v", err)
	}
	if rep.Project != meta.Project || rep.Stats.Posts != 3 || rep.Stats.Items != 3 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	raw, err := os.ReadFile(jsonlImmutable)
	if err != nil {
		t.Fatalf("read jsonl: %v", err)
	}
	if strings.Contains(string(raw), meta.CursorSecret) || strings.Contains(string(raw), "cursor_secret") {
		t.Fatalf("ExportFromPath leaked cursor_secret: %s", string(raw))
	}

	// Ensure AllowImmutable: false also succeeds cleanly in both formats.
	jsonlNonImm := filepath.Join(outDir, "nonimm.jsonl")
	if _, err := ExportFromPath(ctx, dbPath, "jsonl", jsonlNonImm, InspectOptions{AllowImmutable: false}); err != nil {
		t.Fatalf("ExportFromPath jsonl non-immutable: %v", err)
	}
	mdNonImm := filepath.Join(outDir, "nonimm.md")
	mdRep, err := ExportFromPath(ctx, dbPath, "markdown", mdNonImm, InspectOptions{AllowImmutable: false})
	if err != nil {
		t.Fatalf("ExportFromPath markdown non-immutable: %v", err)
	}
	if mdRep.Format != "markdown" || mdRep.Bytes == 0 {
		t.Fatalf("unexpected markdown report: %+v", mdRep)
	}
	mdRaw, err := os.ReadFile(mdNonImm)
	if err != nil {
		t.Fatalf("read markdown: %v", err)
	}
	if strings.Contains(string(mdRaw), meta.CursorSecret) {
		t.Fatal("ExportFromPath markdown leaked cursor_secret")
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(dbPath)
		if err != nil {
			t.Fatalf("stat db after ExportFromPath: %v", err)
		}
		if got := info.Mode().Perm(); got != 0o644 {
			t.Fatalf("ExportFromPath mutated db permissions: got %04o, want 0644", got)
		}
	}

	if _, err := ExportFromPath(ctx, dbPath, "xml", filepath.Join(outDir, "bad.xml"), InspectOptions{}); err == nil {
		t.Fatal("expected error for unsupported format")
	}
	if _, err := ExportFromPath(ctx, dbPath, "jsonl", jsonlImmutable, InspectOptions{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist overwriting existing export destination, got %v", err)
	}
}

func TestExportFromPathV1DoesNotMigrate(t *testing.T) {
	ctx := context.Background()
	v1Path := filepath.Join(t.TempDir(), "v1.db")
	createV1TestDB(t, v1Path)

	if runtime.GOOS != "windows" {
		if err := os.Chmod(v1Path, 0o644); err != nil {
			t.Fatalf("chmod v1 db: %v", err)
		}
	}

	outDir := t.TempDir()
	jsonlPath := filepath.Join(outDir, "v1.jsonl")
	rep, err := ExportFromPath(ctx, v1Path, "jsonl", jsonlPath, InspectOptions{AllowImmutable: true})
	if err != nil {
		t.Fatalf("ExportFromPath v1 jsonl: %v", err)
	}
	if rep.Project.ID != "proj-v1" || rep.Project.Name != "legacy-board" {
		t.Fatalf("unexpected v1 project: %+v", rep.Project)
	}
	if rep.Stats.Posts != 2 || rep.Stats.Items != 1 || rep.Stats.Relations != 1 || rep.Stats.Events != 1 || rep.Stats.Tracks != 1 {
		t.Fatalf("unexpected v1 stats: %+v", rep.Stats)
	}

	raw, err := os.ReadFile(jsonlPath)
	if err != nil {
		t.Fatalf("read v1 jsonl: %v", err)
	}
	if strings.Contains(string(raw), "cursor_secret") {
		t.Fatal("v1 jsonl export contained cursor_secret")
	}
	if !strings.Contains(string(raw), `"schema_version":1`) || !strings.Contains(string(raw), `"Root post"`) {
		t.Fatalf("v1 jsonl missing expected content: %s", string(raw))
	}

	mdPath := filepath.Join(outDir, "v1.md")
	if _, err := ExportFromPath(ctx, v1Path, "markdown", mdPath, InspectOptions{AllowImmutable: false}); err != nil {
		t.Fatalf("ExportFromPath v1 markdown: %v", err)
	}
	mdRaw, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read v1 markdown: %v", err)
	}
	if !strings.Contains(string(mdRaw), "legacy-board") || !strings.Contains(string(mdRaw), "Root post") {
		t.Fatalf("v1 markdown missing expected content:\n%s", string(mdRaw))
	}

	// Verify schema version and permissions were not mutated.
	rawDB, err := sql.Open("sqlite", buildDSN(v1Path, url.Values{
		"mode":      {"ro"},
		"immutable": {"1"},
		"_pragma":   {"query_only(1)"},
	}))
	if err != nil {
		t.Fatalf("reopen v1 db ro: %v", err)
	}
	defer rawDB.Close()

	var ver int
	if err := rawDB.QueryRow("PRAGMA user_version").Scan(&ver); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if ver != 1 {
		t.Fatalf("ExportFromPath mutated user_version to %d, want 1", ver)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(v1Path)
		if err != nil {
			t.Fatalf("stat v1 db: %v", err)
		}
		if got := info.Mode().Perm(); got != 0o644 {
			t.Fatalf("ExportFromPath mutated v1 permissions: got %04o, want 0644", got)
		}
	}
}

func TestBackupFromPathV1DoesNotMigrateOrChmod(t *testing.T) {
	ctx := context.Background()
	v1Path := filepath.Join(t.TempDir(), "v1.db")
	createV1TestDB(t, v1Path)

	if runtime.GOOS != "windows" {
		if err := os.Chmod(v1Path, 0o644); err != nil {
			t.Fatalf("chmod v1 db: %v", err)
		}
	}

	backupPath := filepath.Join(t.TempDir(), "backups", "v1-snap.db")
	proj, err := BackupFromPath(ctx, v1Path, backupPath)
	if err != nil {
		t.Fatalf("BackupFromPath v1: %v", err)
	}
	if proj.ID != "proj-v1" || proj.Name != "legacy-board" {
		t.Fatalf("BackupFromPath project = %+v, want proj-v1/legacy-board", proj)
	}

	// Source v1 DB must remain unmigrated, non-WAL, and 0o644.
	rawDB, err := sql.Open("sqlite", buildDSN(v1Path, url.Values{
		"mode":      {"ro"},
		"immutable": {"1"},
		"_pragma":   {"query_only(1)"},
	}))
	if err != nil {
		t.Fatalf("reopen v1 db ro: %v", err)
	}
	var ver int
	var jMode string
	err1 := rawDB.QueryRow("PRAGMA user_version").Scan(&ver)
	err2 := rawDB.QueryRow("PRAGMA journal_mode").Scan(&jMode)
	_ = rawDB.Close()
	if err1 != nil || err2 != nil {
		t.Fatalf("read v1 pragmas: verErr=%v modeErr=%v", err1, err2)
	}
	if ver != 1 {
		t.Fatalf("BackupFromPath migrated v1 user_version to %d, want 1", ver)
	}
	if strings.EqualFold(jMode, "wal") {
		t.Fatalf("BackupFromPath changed v1 journal_mode to %q", jMode)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(v1Path)
		if err != nil {
			t.Fatalf("stat v1 db: %v", err)
		}
		if got := info.Mode().Perm(); got != 0o644 {
			t.Fatalf("BackupFromPath mutated v1 permissions: got %04o, want 0644", got)
		}
	}

	// Existing destination and missing source fail cleanly.
	if _, err := BackupFromPath(ctx, v1Path, backupPath); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist overwriting existing backup, got %v", err)
	}
	if _, err := BackupFromPath(ctx, filepath.Join(t.TempDir(), "missing.db"), filepath.Join(t.TempDir(), "out.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing db, got %v", err)
	}

	// Backup restores cleanly and migrates to v2.
	restoredPath := filepath.Join(t.TempDir(), "restored", "board.db")
	rep, err := Restore(ctx, backupPath, restoredPath, RestoreOptions{})
	if err != nil {
		t.Fatalf("Restore from BackupFromPath backup: %v", err)
	}
	if rep.Stats.Posts != 2 || rep.Stats.Items != 1 {
		t.Fatalf("unexpected restored stats: %+v", rep.Stats)
	}
}

func TestDoctorFTSDesyncExactCounts(t *testing.T) {
	t.Run("missing_only", func(t *testing.T) {
		s := openTestStore(t, "fts-missing-detail")
		seedMaintenanceFixture(t, s)

		if _, err := s.writer.Exec(`DELETE FROM posts_fts WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("delete fts row: %v", err)
		}
		report, err := s.Doctor(context.Background())
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false: %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		const want = "posts=3 posts_fts=2 orphans=0 missing=1"
		if c.OK || c.Severity != "fail" || c.Detail != want {
			t.Fatalf("fts_sync = %+v, want fail with detail %q", c, want)
		}
	})

	t.Run("orphan_only", func(t *testing.T) {
		s := openTestStore(t, "fts-orphan-detail")
		seedMaintenanceFixture(t, s)

		if _, err := s.writer.Exec(
			`INSERT INTO posts_fts (post_id, title, summary, body, refs) VALUES ('P9999', 'orphan', '', 'ghost', '')`,
		); err != nil {
			t.Fatalf("insert orphan fts row: %v", err)
		}
		report, err := s.Doctor(context.Background())
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false: %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		const want = "posts=3 posts_fts=4 orphans=1 missing=0"
		if c.OK || c.Severity != "fail" || c.Detail != want {
			t.Fatalf("fts_sync = %+v, want fail with detail %q", c, want)
		}
	})
}

func TestDoctorAndInspectSidecarLoosePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file permissions test")
	}
	ctx := context.Background()
	s := openTestStore(t, "sidecar-perms")
	seedMaintenanceFixture(t, s)

	walPath := s.Path() + "-wal"
	shmPath := s.Path() + "-shm"
	for _, p := range []string{walPath, shmPath} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected sidecar %q to exist: %v", p, err)
		}
	}
	if err := os.Chmod(s.Path(), 0o600); err != nil {
		t.Fatalf("chmod db 0600: %v", err)
	}
	if err := os.Chmod(walPath, 0o644); err != nil {
		t.Fatalf("chmod wal 0644: %v", err)
	}
	if err := os.Chmod(shmPath, 0o644); err != nil {
		t.Fatalf("chmod shm 0644: %v", err)
	}

	assertSidecarWarn := func(t *testing.T, label string, report backend.DoctorReport) {
		t.Helper()
		if !report.OK {
			t.Fatalf("%s: expected warn-only report.OK=true, got %+v", label, report.Checks)
		}
		c := findCheck(t, report.Checks, "file_permissions")
		if c.OK || c.Severity != "warn" {
			t.Fatalf("%s: file_permissions = %+v, want OK=false Severity=warn", label, c)
		}
		for _, want := range []string{filepath.Base(walPath) + " (0644)", filepath.Base(shmPath) + " (0644)"} {
			if !strings.Contains(c.Detail, want) {
				t.Fatalf("%s: file_permissions detail %q missing %q", label, c.Detail, want)
			}
		}
	}

	docReport, err := s.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	assertSidecarWarn(t, "Doctor", docReport)

	inspReport, err := InspectWithOptions(ctx, s.Path(), InspectOptions{AllowImmutable: false})
	if err != nil {
		t.Fatalf("InspectWithOptions: %v", err)
	}
	assertSidecarWarn(t, "InspectWithOptions", inspReport)
}

func TestExportFromPathErrDatabaseNotFoundAndMarkdownStats(t *testing.T) {
	ctx := context.Background()
	missingDB := filepath.Join(t.TempDir(), "missing.db")
	_, err := ExportFromPath(ctx, missingDB, "jsonl", filepath.Join(t.TempDir(), "out.jsonl"), InspectOptions{})
	if !errors.Is(err, ErrDatabaseNotFound) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrDatabaseNotFound wrapping os.ErrNotExist, got %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), "md-stats.db")
	s, err := Open(dbPath, OpenOptions{Name: "md-stats", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	meta := seedMaintenanceFixture(t, s)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	wantStats := backend.DoctorStats{
		Posts:           3,
		ActivePosts:     2,
		SupersededPosts: 1,
		Items:           3,
		OpenItems:       2,
		UnverifiedItems: 2,
		Relations:       2,
		Events:          3,
		Tracks:          2,
	}

	mdPath := filepath.Join(t.TempDir(), "board.md")
	rep, err := ExportFromPath(ctx, dbPath, "markdown", mdPath, InspectOptions{AllowImmutable: false})
	if err != nil {
		t.Fatalf("ExportFromPath markdown: %v", err)
	}
	if rep.Stats != wantStats {
		t.Fatalf("markdown Stats = %+v, want %+v", rep.Stats, wantStats)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read markdown export: %v", err)
	}
	if strings.Contains(string(mdBytes), meta.CursorSecret) {
		t.Fatal("markdown export leaked cursor_secret")
	}
}

func TestInspectAndRestoreDetectFTSSyncDrift(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "fts-drift.db")
	s, err := Open(dbPath, OpenOptions{Name: "fts-drift", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Write(ctx, func(tx core.WriteTx) error {
		for _, p := range []core.Post{
			{
				ID:        "P0001",
				Author:    "alice",
				CreatedAt: "2026-12-22T10:00:00Z",
				Title:     "First post",
				Kind:      core.KindProposal,
				Track:     "ops",
				Body:      "first body",
				RootID:    "P0001",
				CurrentID: "P0001",
				Version:   1,
			},
			{
				ID:        "P0002",
				Author:    "bob",
				CreatedAt: "2026-12-22T10:05:00Z",
				Title:     "Second post",
				Kind:      core.KindNote,
				Track:     "ops",
				Body:      "second body",
				RootID:    "P0002",
				CurrentID: "P0002",
				Version:   1,
			},
		} {
			if err := tx.InsertPost(p); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		_ = s.Close()
		t.Fatalf("seed posts: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	rawDB, err := sql.Open("sqlite", buildDSN(dbPath, url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)"},
	}))
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	if _, err := rawDB.Exec(`DELETE FROM posts_fts WHERE post_id = 'P0001'`); err != nil {
		_ = rawDB.Close()
		t.Fatalf("delete fts row: %v", err)
	}
	if _, err := rawDB.Exec(
		`INSERT INTO posts_fts (post_id, title, summary, body, refs) VALUES ('P9999', 'orphan', '', 'ghost', '')`,
	); err != nil {
		_ = rawDB.Close()
		t.Fatalf("insert orphan fts row: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	report, err := Inspect(ctx, dbPath)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if report.OK {
		t.Fatalf("expected Inspect report.OK=false on FTS drift, got checks=%+v", report.Checks)
	}
	c := findCheck(t, report.Checks, "fts_sync")
	if c.OK || c.Severity != "fail" {
		t.Fatalf("fts_sync = %+v, want OK=false Severity=fail", c)
	}
	if !strings.Contains(c.Detail, "orphans=1") || !strings.Contains(c.Detail, "missing=1") {
		t.Fatalf("fts_sync detail = %q, want orphans=1 and missing=1", c.Detail)
	}

	targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
	_, err = Restore(ctx, dbPath, targetPath, RestoreOptions{})
	if err == nil || !strings.Contains(err.Error(), "restored database failed doctor checks") {
		t.Fatalf("Restore err = %v, want error containing %q", err, "restored database failed doctor checks")
	}
	if _, statErr := os.Stat(targetPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("target db exists after failed restore, stat err = %v", statErr)
	}
}

func TestInspectDetectsNonWALAndForeignKeyViolation(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "nonwal-fk.db")
	s, err := Open(dbPath, OpenOptions{Name: "nonwal-fk", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Write(ctx, func(tx core.WriteTx) error {
		return tx.InsertPost(core.Post{
			ID:        "P0001",
			Author:    "alice",
			CreatedAt: "2026-12-22T10:00:00Z",
			Title:     "Root post",
			Kind:      core.KindProposal,
			Track:     "ops",
			Body:      "root body",
			RootID:    "P0001",
			CurrentID: "P0001",
			Version:   1,
		})
	}); err != nil {
		_ = s.Close()
		t.Fatalf("seed post: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	rawDB, err := sql.Open("sqlite", buildDSN(dbPath, url.Values{
		"_pragma": {"busy_timeout(5000)"},
	}))
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	var mode string
	if err := rawDB.QueryRow("PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
		_ = rawDB.Close()
		t.Fatalf("set journal_mode=DELETE: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw db after journal mode change: %v", err)
	}

	report, err := Inspect(ctx, dbPath)
	if err != nil {
		t.Fatalf("Inspect non-WAL db: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected warn-only report.OK=true for DELETE journal mode, got checks=%+v", report.Checks)
	}
	jm := findCheck(t, report.Checks, "journal_mode")
	if jm.OK || jm.Severity != "warn" {
		t.Fatalf("journal_mode = %+v, want OK=false Severity=warn", jm)
	}

	rawDB, err = sql.Open("sqlite", buildDSN(dbPath, url.Values{
		"_pragma": {"busy_timeout(5000)"},
	}))
	if err != nil {
		t.Fatalf("reopen raw db: %v", err)
	}
	if _, err := rawDB.Exec("PRAGMA foreign_keys = OFF"); err != nil {
		_ = rawDB.Close()
		t.Fatalf("disable foreign_keys: %v", err)
	}
	if _, err := rawDB.Exec(
		`INSERT INTO relations (from_id, to_id, kind, created_at) VALUES ('P9999', 'P0001', 'cites', '2026-12-22T10:10:00Z')`,
	); err != nil {
		_ = rawDB.Close()
		t.Fatalf("insert orphan relation: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw db after fk insert: %v", err)
	}

	report, err = Inspect(ctx, dbPath)
	if err != nil {
		t.Fatalf("Inspect fk-violating db: %v", err)
	}
	if report.OK {
		t.Fatalf("expected report.OK=false on FK violation, got checks=%+v", report.Checks)
	}
	fk := findCheck(t, report.Checks, "foreign_key_check")
	if fk.OK || fk.Severity != "fail" {
		t.Fatalf("foreign_key_check = %+v, want OK=false Severity=fail", fk)
	}

	targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
	_, err = Restore(ctx, dbPath, targetPath, RestoreOptions{})
	if err == nil || !strings.Contains(err.Error(), "foreign_key_check") {
		t.Fatalf("Restore err = %v, want error mentioning foreign_key_check", err)
	}
	if _, statErr := os.Stat(targetPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("target db exists after failed FK restore, stat err = %v", statErr)
	}
}

func TestBackupAndExportFromPathValidationErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	dbPath := filepath.Join(dir, "valid.db")
	s, err := Open(dbPath, OpenOptions{Name: "validation", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	existingDest := filepath.Join(dir, "exists.out")
	if err := os.WriteFile(existingDest, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write existing dest: %v", err)
	}
	missingDB := filepath.Join(dir, "missing.db")
	backupOut := filepath.Join(dir, "backup.db")
	exportOut := filepath.Join(dir, "export.jsonl")

	t.Run("BackupFromPath", func(t *testing.T) {
		if _, err := BackupFromPath(ctx, "", backupOut); err == nil {
			t.Error("empty source path: expected error, got nil")
		}
		if _, err := BackupFromPath(ctx, dbPath, ""); err == nil {
			t.Error("empty dest path: expected error, got nil")
		}
		if _, err := BackupFromPath(ctx, dir, backupOut); err == nil {
			t.Error("directory source path: expected error, got nil")
		}
		if _, err := BackupFromPath(ctx, missingDB, backupOut); !errors.Is(err, ErrDatabaseNotFound) || !errors.Is(err, os.ErrNotExist) {
			t.Errorf("missing db: got %v, want errors wrapping ErrDatabaseNotFound and os.ErrNotExist", err)
		}
		if _, err := BackupFromPath(ctx, dbPath, existingDest); !errors.Is(err, os.ErrExist) {
			t.Errorf("existing dest: got %v, want os.ErrExist", err)
		}
	})

	t.Run("ExportFromPath", func(t *testing.T) {
		if _, err := ExportFromPath(ctx, "", "jsonl", exportOut, InspectOptions{}); err == nil {
			t.Error("empty source path: expected error, got nil")
		}
		if _, err := ExportFromPath(ctx, dbPath, "jsonl", "", InspectOptions{}); err == nil {
			t.Error("empty dest path: expected error, got nil")
		}
		if _, err := ExportFromPath(ctx, dir, "jsonl", exportOut, InspectOptions{}); err == nil {
			t.Error("directory source path: expected error, got nil")
		}
		if _, err := ExportFromPath(ctx, missingDB, "jsonl", exportOut, InspectOptions{}); !errors.Is(err, ErrDatabaseNotFound) || !errors.Is(err, os.ErrNotExist) {
			t.Errorf("missing db: got %v, want errors wrapping ErrDatabaseNotFound and os.ErrNotExist", err)
		}
		if _, err := ExportFromPath(ctx, dbPath, "jsonl", existingDest, InspectOptions{}); !errors.Is(err, os.ErrExist) {
			t.Errorf("existing dest: got %v, want os.ErrExist", err)
		}
		if _, err := ExportFromPath(ctx, dbPath, "csv", filepath.Join(dir, "out.csv"), InspectOptions{}); !errors.Is(err, ErrUnsupportedExportFormat) {
			t.Errorf("unsupported format csv: got %v, want ErrUnsupportedExportFormat", err)
		}
	})
}

func TestRestoreRejectsNonRegularBackupWALSidecar(t *testing.T) {
	ctx := context.Background()
	src := openTestStore(t, "nonreg-backup-wal")
	seedMaintenanceFixture(t, src)

	backupDir := t.TempDir()
	backupPath := filepath.Join(backupDir, "backup.db")
	if err := src.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if err := os.Mkdir(backupPath+"-wal", 0o700); err != nil {
		t.Fatalf("mkdir fake backup wal: %v", err)
	}

	targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
	_, err := Restore(ctx, backupPath, targetPath, RestoreOptions{})
	if err == nil || !strings.Contains(err.Error(), "is not a regular file") {
		t.Fatalf("Restore err = %v, want error containing %q", err, "is not a regular file")
	}
	if _, statErr := os.Lstat(targetPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("target db should not exist after rejected restore, stat err = %v", statErr)
	}
}

func TestRestoreAtomicStagingNoTargetOnFailureAndConcurrentPublish(t *testing.T) {
	ctx := context.Background()

	assertNoStagingDirs := func(t *testing.T, dir string) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", dir, err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".esperanto-restore-") {
				t.Fatalf("leftover staging entry %q in %q", entry.Name(), dir)
			}
		}
	}

	t.Run("failed_doctor_and_corrupt_backup_clean_created_target_dir", func(t *testing.T) {
		// Failed Doctor (FTS desync) into a non-existent targetDir.
		ftsSrc := openTestStore(t, "atomic-fts-fail")
		seedMaintenanceFixture(t, ftsSrc)
		if _, err := ftsSrc.writer.Exec(`DELETE FROM posts_fts WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("delete fts row: %v", err)
		}
		desyncBackup := filepath.Join(t.TempDir(), "desync.db")
		if err := ftsSrc.Backup(ctx, desyncBackup); err != nil {
			t.Fatalf("Backup desync: %v", err)
		}

		parent1 := t.TempDir()
		targetDir1 := filepath.Join(parent1, "new-dir-doctor")
		targetPath1 := filepath.Join(targetDir1, "board.db")
		if _, err := Restore(ctx, desyncBackup, targetPath1, RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "fts_sync") {
			t.Fatalf("expected fts_sync doctor failure, got %v", err)
		}
		if _, err := os.Stat(targetPath1); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("target db should not exist after failed doctor restore, err = %v", err)
		}
		if _, err := os.Stat(targetDir1); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("newly created empty targetDir %q should have been removed, err = %v", targetDir1, err)
		}
		assertNoStagingDirs(t, parent1)

		// Corrupt backup into a non-existent targetDir.
		corruptBackup := filepath.Join(t.TempDir(), "corrupt.db")
		if err := os.WriteFile(corruptBackup, []byte("not sqlite"), 0o600); err != nil {
			t.Fatalf("write corrupt backup: %v", err)
		}
		parent2 := t.TempDir()
		targetDir2 := filepath.Join(parent2, "new-dir-corrupt")
		targetPath2 := filepath.Join(targetDir2, "board.db")
		if _, err := Restore(ctx, corruptBackup, targetPath2, RestoreOptions{}); err == nil {
			t.Fatal("expected error restoring corrupt backup")
		}
		if _, err := os.Stat(targetPath2); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("target db should not exist after corrupt restore, err = %v", err)
		}
		if _, err := os.Stat(targetDir2); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("newly created empty targetDir %q should have been removed, err = %v", targetDir2, err)
		}
		assertNoStagingDirs(t, parent2)
	})

	t.Run("wal_sidecar_restores_self_contained", func(t *testing.T) {
		srcDir := t.TempDir()
		srcPath := filepath.Join(srcDir, "live.db")
		src, err := Open(srcPath, OpenOptions{Name: "wal-atomic", CreateIfMissing: true})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		seedMaintenanceFixture(t, src)
		// Keep a newly committed post in the WAL sidecar without checkpointing.
		if _, err := src.writer.Exec("PRAGMA wal_autocheckpoint = 0"); err != nil {
			_ = src.Close()
			t.Fatalf("disable wal_autocheckpoint: %v", err)
		}
		if err := src.Write(ctx, func(tx core.WriteTx) error {
			return tx.InsertPost(core.Post{
				ID:        "P0004",
				Author:    "carol",
				CreatedAt: "2026-12-23T09:00:00Z",
				Title:     "WAL-only post",
				Kind:      core.KindNote,
				Track:     "arch",
				Body:      "committed in wal sidecar",
				RootID:    "P0004",
				CurrentID: "P0004",
				Version:   1,
			})
		}); err != nil {
			_ = src.Close()
			t.Fatalf("insert wal-only post: %v", err)
		}

		walBackupDir := t.TempDir()
		walBackup := filepath.Join(walBackupDir, "live.db")
		if err := copyFileToPath(srcPath, walBackup); err != nil {
			_ = src.Close()
			t.Fatalf("copy main db: %v", err)
		}
		walInfo, err := os.Stat(srcPath + "-wal")
		if err != nil || walInfo.Size() == 0 {
			_ = src.Close()
			t.Fatalf("expected non-empty source -wal sidecar: info=%v err=%v", walInfo, err)
		}
		if err := copyFileToPath(srcPath+"-wal", walBackup+"-wal"); err != nil {
			_ = src.Close()
			t.Fatalf("copy wal sidecar: %v", err)
		}
		if err := src.Close(); err != nil {
			t.Fatalf("Close src: %v", err)
		}

		targetDir := filepath.Join(t.TempDir(), "restored-wal-single")
		targetPath := filepath.Join(targetDir, "board.db")
		rep, err := Restore(ctx, walBackup, targetPath, RestoreOptions{})
		if err != nil {
			t.Fatalf("Restore with WAL sidecar: %v", err)
		}
		if rep.TargetPath != targetPath {
			t.Fatalf("TargetPath = %q, want %q", rep.TargetPath, targetPath)
		}
		if rep.Stats.Posts != 4 || rep.Stats.Items != 3 {
			t.Fatalf("expected WAL post to be restored, got stats=%+v", rep.Stats)
		}
		for _, sidecar := range []string{targetPath + "-wal", targetPath + "-shm"} {
			if _, err := os.Stat(sidecar); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected sidecar %q left behind after restore (err=%v)", sidecar, err)
			}
		}
		assertNoStagingDirs(t, targetDir)

		insp, err := InspectWithOptions(ctx, targetPath, InspectOptions{AllowImmutable: false})
		if err != nil {
			t.Fatalf("InspectWithOptions: %v", err)
		}
		if !insp.OK {
			t.Fatalf("expected OK=true from InspectWithOptions, got checks=%+v", insp.Checks)
		}
		jm := findCheck(t, insp.Checks, "journal_mode")
		if !jm.OK || jm.Severity != "ok" || jm.Detail != "wal" {
			t.Fatalf("journal_mode = %+v, want OK=true Severity=ok Detail=wal", jm)
		}
		if insp.Stats.Posts != 4 || insp.Stats.Items != 3 {
			t.Fatalf("InspectWithOptions stats = %+v, want Posts=4 Items=3", insp.Stats)
		}
	})

	t.Run("concurrent_publish_single_winner", func(t *testing.T) {
		src := openTestStore(t, "atomic-concurrent")
		seedMaintenanceFixture(t, src)
		backupPath := filepath.Join(t.TempDir(), "backup.db")
		if err := src.Backup(ctx, backupPath); err != nil {
			t.Fatalf("Backup: %v", err)
		}

		targetDir := filepath.Join(t.TempDir(), "concurrent-target")
		targetPath := filepath.Join(targetDir, "board.db")

		const workers = 4
		start := make(chan struct{})
		type result struct {
			rep backend.RestoreReport
			err error
		}
		results := make([]result, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				rep, err := Restore(ctx, backupPath, targetPath, RestoreOptions{})
				results[idx] = result{rep: rep, err: err}
			}(i)
		}
		close(start)
		wg.Wait()

		winners := 0
		existErrs := 0
		var winReport backend.RestoreReport
		for i, r := range results {
			if r.err == nil {
				winners++
				winReport = r.rep
				continue
			}
			if errors.Is(r.err, os.ErrExist) {
				existErrs++
				continue
			}
			t.Fatalf("worker %d returned unexpected error (want nil or os.ErrExist): %v", i, r.err)
		}
		if winners != 1 || existErrs != workers-1 {
			t.Fatalf("got winners=%d existErrs=%d, want winners=1 existErrs=%d", winners, existErrs, workers-1)
		}
		if winReport.TargetPath != targetPath {
			t.Fatalf("winner TargetPath = %q, want %q", winReport.TargetPath, targetPath)
		}

		assertNoStagingDirs(t, targetDir)
		entries, err := os.ReadDir(targetDir)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", targetDir, err)
		}
		if len(entries) != 1 || entries[0].Name() != filepath.Base(targetPath) {
			names := make([]string, len(entries))
			for i, e := range entries {
				names[i] = e.Name()
			}
			t.Fatalf("unexpected entries in %q: %v", targetDir, names)
		}

		wantStats := backend.DoctorStats{
			Posts:           3,
			ActivePosts:     2,
			SupersededPosts: 1,
			Items:           3,
			OpenItems:       2,
			UnverifiedItems: 2,
			Relations:       2,
			Events:          3,
			Tracks:          2,
		}
		insp, err := InspectWithOptions(ctx, targetPath, InspectOptions{AllowImmutable: false})
		if err != nil {
			t.Fatalf("InspectWithOptions: %v", err)
		}
		if !insp.OK {
			t.Fatalf("expected OK=true on winning DB, got checks=%+v", insp.Checks)
		}
		if insp.Stats != wantStats {
			t.Fatalf("winning DB stats = %+v, want %+v", insp.Stats, wantStats)
		}
	})
}

func TestCheckFilePermissionsForOSWindowsWarns(t *testing.T) {
	c := checkFilePermissionsForOS(filepath.Join(t.TempDir(), "board.db"), "windows")
	if c.Name != "file_permissions" {
		t.Fatalf("Name = %q, want file_permissions", c.Name)
	}
	if c.OK {
		t.Fatalf("OK = true, want false on Windows until NTFS ACL verification is implemented")
	}
	if c.Severity != "warn" {
		t.Fatalf("Severity = %q, want warn", c.Severity)
	}
	if !strings.Contains(c.Detail, "NTFS ACL") {
		t.Fatalf("Detail = %q, expected NTFS ACL explanation", c.Detail)
	}
}

func TestRestoreInvalidBackupWrapsSentinel(t *testing.T) {
	ctx := context.Background()

	makeValidBackup := func(t *testing.T, mutate func(db *sql.DB)) string {
		t.Helper()
		src := openTestStore(t, "sentinel-src")
		seedMaintenanceFixture(t, src)
		if mutate != nil {
			if err := src.Close(); err != nil {
				t.Fatalf("close src: %v", err)
			}
			db, err := sql.Open("sqlite", buildDSN(src.Path(), url.Values{
				"_pragma": {"busy_timeout(5000)", "foreign_keys(0)"},
			}))
			if err != nil {
				t.Fatalf("reopen src raw: %v", err)
			}
			mutate(db)
			if err := db.Close(); err != nil {
				t.Fatalf("close mutated src: %v", err)
			}
			backupPath := filepath.Join(t.TempDir(), "mutated-backup.db")
			if _, err := BackupFromPath(ctx, src.Path(), backupPath); err != nil {
				t.Fatalf("BackupFromPath: %v", err)
			}
			return backupPath
		}
		backupPath := filepath.Join(t.TempDir(), "backup.db")
		if err := src.Backup(ctx, backupPath); err != nil {
			t.Fatalf("Backup: %v", err)
		}
		return backupPath
	}

	invalidCases := []struct {
		name  string
		setup func(t *testing.T) string
	}{
		{
			name:  "empty_backup_path",
			setup: func(*testing.T) string { return "" },
		},
		{
			name:  "whitespace_backup_path",
			setup: func(*testing.T) string { return "   " },
		},
		{
			name:  "directory_backup",
			setup: func(t *testing.T) string { return t.TempDir() },
		},
		{
			name: "directory_wal_sidecar",
			setup: func(t *testing.T) string {
				bp := makeValidBackup(t, nil)
				if err := os.Mkdir(bp+"-wal", 0o700); err != nil {
					t.Fatalf("mkdir wal sidecar: %v", err)
				}
				return bp
			},
		},
		{
			name: "non_db_garbage_bytes",
			setup: func(t *testing.T) string {
				bp := filepath.Join(t.TempDir(), "garbage.db")
				if err := os.WriteFile(bp, []byte("not a sqlite database"), 0o600); err != nil {
					t.Fatalf("write garbage: %v", err)
				}
				return bp
			},
		},
		{
			name: "unsupported_schema_version",
			setup: func(t *testing.T) string {
				return makeValidBackup(t, func(db *sql.DB) {
					if _, err := db.Exec(`PRAGMA user_version = 99`); err != nil {
						t.Fatalf("set user_version: %v", err)
					}
				})
			},
		},
		{
			name: "empty_project_meta_field",
			setup: func(t *testing.T) string {
				return makeValidBackup(t, func(db *sql.DB) {
					if _, err := db.Exec(`UPDATE project_meta SET project_name = '' WHERE id = 1`); err != nil {
						t.Fatalf("clear project_name: %v", err)
					}
				})
			},
		},
		{
			name: "missing_project_meta_table",
			setup: func(t *testing.T) string {
				bp := filepath.Join(t.TempDir(), "no-meta.db")
				db, err := sql.Open("sqlite", buildDSN(bp, url.Values{"_pragma": {"busy_timeout(5000)"}}))
				if err != nil {
					t.Fatalf("open db: %v", err)
				}
				if _, err := db.Exec(`PRAGMA user_version = 2`); err != nil {
					_ = db.Close()
					t.Fatalf("set user_version: %v", err)
				}
				if _, err := db.Exec(`CREATE TABLE dummy (id INTEGER PRIMARY KEY)`); err != nil {
					_ = db.Close()
					t.Fatalf("create dummy table: %v", err)
				}
				if err := db.Close(); err != nil {
					t.Fatalf("close db: %v", err)
				}
				return bp
			},
		},
		{
			name: "failed_post_restore_doctor_fts_desync",
			setup: func(t *testing.T) string {
				return makeValidBackup(t, func(db *sql.DB) {
					if _, err := db.Exec(`DELETE FROM posts_fts WHERE post_id = 'P0001'`); err != nil {
						t.Fatalf("delete fts row: %v", err)
					}
				})
			},
		},
		{
			name: "foreign_key_violation",
			setup: func(t *testing.T) string {
				return makeValidBackup(t, func(db *sql.DB) {
					if _, err := db.Exec(`INSERT INTO relations (from_id, to_id, kind, created_at) VALUES ('P9999', 'P0001', 'reply', '2026-12-20T12:00:00Z')`); err != nil {
						t.Fatalf("insert orphan relation: %v", err)
					}
				})
			},
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			backupPath := tc.setup(t)
			targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
			_, err := Restore(ctx, backupPath, targetPath, RestoreOptions{})
			if !errors.Is(err, ErrInvalidBackup) {
				t.Fatalf("Restore() err = %v, want errors.Is(err, ErrInvalidBackup)", err)
			}
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrExist) {
				t.Fatalf("Restore() err = %v, must not wrap os.ErrNotExist or os.ErrExist", err)
			}
		})
	}

	t.Run("missing_backup_not_invalid", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.db")
		target := filepath.Join(t.TempDir(), "restored", "board.db")
		_, err := Restore(ctx, missing, target, RestoreOptions{})
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Restore(missing) err = %v, want os.ErrNotExist", err)
		}
		if errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("Restore(missing) err = %v, must not wrap ErrInvalidBackup", err)
		}
	})

	t.Run("existing_target_not_invalid", func(t *testing.T) {
		bp := makeValidBackup(t, nil)
		target := filepath.Join(t.TempDir(), "existing.db")
		if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
			t.Fatalf("write target: %v", err)
		}
		_, err := Restore(ctx, bp, target, RestoreOptions{})
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("Restore(existing target) err = %v, want os.ErrExist", err)
		}
		if errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("Restore(existing target) err = %v, must not wrap ErrInvalidBackup", err)
		}
	})

	t.Run("existing_target_sidecar_not_invalid", func(t *testing.T) {
		bp := makeValidBackup(t, nil)
		target := filepath.Join(t.TempDir(), "existing.db")
		if err := os.WriteFile(target+"-wal", []byte("keep"), 0o600); err != nil {
			t.Fatalf("write target sidecar: %v", err)
		}
		_, err := Restore(ctx, bp, target, RestoreOptions{})
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("Restore(existing sidecar) err = %v, want os.ErrExist", err)
		}
		if errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("Restore(existing sidecar) err = %v, must not wrap ErrInvalidBackup", err)
		}
	})

	t.Run("verify_restored_counts_wraps_sentinel", func(t *testing.T) {
		err := verifyRestoredCounts(backend.DoctorStats{Posts: 1}, backend.DoctorStats{Posts: 2})
		if !errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("verifyRestoredCounts() err = %v, want ErrInvalidBackup", err)
		}
	})

	t.Run("ensure_wal_checkpointed_wraps_sentinel", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "nonwal.db")
		rawDB, err := sql.Open("sqlite", buildDSN(dbPath, url.Values{"_pragma": {"busy_timeout(5000)"}}))
		if err != nil {
			t.Fatalf("open db: %v", err)
		}
		var mode string
		if err := rawDB.QueryRow("PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
			_ = rawDB.Close()
			t.Fatalf("set journal_mode=DELETE: %v", err)
		}
		if _, err := rawDB.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)"); err != nil {
			_ = rawDB.Close()
			t.Fatalf("create table: %v", err)
		}
		if err := rawDB.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
		if err := os.WriteFile(dbPath+"-wal", nil, 0o600); err != nil {
			t.Fatalf("write empty wal: %v", err)
		}
		if err := ensureWALCheckpointed(ctx, dbPath, dbPath); !errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("ensureWALCheckpointed() err = %v, want ErrInvalidBackup", err)
		}
	})
}

func TestIsSQLiteInvalidBackupError(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open in-memory sqlite: %v", err)
	}
	defer func() {
		_ = db.Close()
	}()
	if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatalf("create table t: %v", err)
	}

	_, noSuchTableErr := db.Exec(`SELECT * FROM no_such_table`)
	if noSuchTableErr == nil {
		t.Fatal("expected no such table error")
	}
	_, noSuchColErr := db.Exec(`SELECT no_such_col FROM t`)
	if noSuchColErr == nil {
		t.Fatal("expected no such column error")
	}
	_, dupColErr := db.Exec(`ALTER TABLE t ADD COLUMN id INTEGER`)
	if dupColErr == nil {
		t.Fatal("expected duplicate column name error")
	}
	_, syntaxErr := db.Exec(`SELEC 1`)
	if syntaxErr == nil {
		t.Fatal("expected syntax error")
	}

	// Produce a genuine SQLITE_BUSY error using two connections on a file DB.
	busyPath := filepath.Join(t.TempDir(), "busy.db")
	conn1, err := sql.Open("sqlite", buildDSN(busyPath, url.Values{"_pragma": {"busy_timeout(0)"}}))
	if err != nil {
		t.Fatalf("open conn1: %v", err)
	}
	defer func() {
		_ = conn1.Close()
	}()
	conn1.SetMaxOpenConns(1)
	if _, err := conn1.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatalf("create table on busy db: %v", err)
	}
	conn2, err := sql.Open("sqlite", buildDSN(busyPath, url.Values{"_pragma": {"busy_timeout(0)"}}))
	if err != nil {
		t.Fatalf("open conn2: %v", err)
	}
	defer func() {
		_ = conn2.Close()
	}()
	conn2.SetMaxOpenConns(1)

	tx1, err := conn1.Begin()
	if err != nil {
		t.Fatalf("begin tx1: %v", err)
	}
	if _, err := tx1.Exec(`INSERT INTO t (id) VALUES (1)`); err != nil {
		_ = tx1.Rollback()
		t.Fatalf("insert tx1: %v", err)
	}
	_, busyErr := conn2.Exec(`INSERT INTO t (id) VALUES (2)`)
	_ = tx1.Rollback()
	if !isSQLiteBusy(busyErr) {
		t.Fatalf("expected SQLITE_BUSY error, got %v", busyErr)
	}

	// Produce a genuine SQLITE_NOTADB error.
	notDBPath := filepath.Join(t.TempDir(), "notdb.db")
	if err := os.WriteFile(notDBPath, []byte("not a sqlite database"), 0o600); err != nil {
		t.Fatalf("write notdb file: %v", err)
	}
	notDB, err := sql.Open("sqlite", buildDSN(notDBPath, url.Values{"mode": {"ro"}, "immutable": {"1"}}))
	if err != nil {
		t.Fatalf("open notdb: %v", err)
	}
	_, notDBErr := notDB.Exec(`SELECT 1 FROM sqlite_master`)
	_ = notDB.Close()
	if notDBErr == nil {
		t.Fatal("expected SQLITE_NOTADB error")
	}

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "context_canceled", err: context.Canceled, want: false},
		{name: "context_deadline_exceeded", err: context.DeadlineExceeded, want: false},
		{name: "sqlite_busy", err: busyErr, want: false},
		{name: "sqlite_error_no_such_table", err: noSuchTableErr, want: true},
		{name: "sqlite_error_no_such_column", err: noSuchColErr, want: true},
		{name: "sqlite_error_duplicate_column_name", err: dupColErr, want: true},
		{name: "sqlite_error_syntax", err: syntaxErr, want: false},
		{name: "sqlite_notadb", err: notDBErr, want: true},
		{name: "string_fallback_not_a_db", err: errors.New("file is not a database"), want: true},
		{name: "string_fallback_malformed", err: errors.New("database disk image is malformed"), want: true},
		{name: "string_non_sqlite_no_such_table", err: errors.New("no such table: project_meta"), want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isSQLiteInvalidBackupError(tc.err); got != tc.want {
				t.Fatalf("isSQLiteInvalidBackupError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestRestoreCanceledContextNotInvalidBackup(t *testing.T) {
	ctx := context.Background()
	src := openTestStore(t, "cancel-src")
	seedMaintenanceFixture(t, src)
	backupPath := filepath.Join(t.TempDir(), "backup.db")
	if err := src.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()

	targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
	if _, err := Restore(canceledCtx, backupPath, targetPath, RestoreOptions{}); !errors.Is(err, context.Canceled) || errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("Restore(canceled) err = %v, want context.Canceled and not ErrInvalidBackup", err)
	}
	if _, _, _, err := verifyBackupReadOnly(canceledCtx, backupPath, backupPath, false); !errors.Is(err, context.Canceled) || errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("verifyBackupReadOnly(canceled) err = %v, want context.Canceled and not ErrInvalidBackup", err)
	}
	if _, err := os.Stat(targetPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target db should not exist after canceled restore, stat err = %v", err)
	}
}

func seedMultiRefPost(t *testing.T, s *Store, id string, refs []string) {
	t.Helper()
	if err := s.Write(context.Background(), func(tx core.WriteTx) error {
		return tx.InsertPost(core.Post{
			ID:        id,
			Author:    "alice",
			CreatedAt: "2026-12-20T10:00:00Z",
			Title:     "Multi-ref post " + id,
			Summary:   "synthetic summary",
			Kind:      core.KindProposal,
			Track:     "arch",
			Body:      "synthetic body without ref tokens",
			RootID:    id,
			CurrentID: id,
			Refs:      refs,
			Version:   1,
		})
	}); err != nil {
		t.Fatalf("insert multi-ref post %s: %v", id, err)
	}
}

func TestDoctorDetectsLegacySpaceJoinedFTSRefs(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "legacy-fts-refs")
	seedMultiRefPost(t, s, "P0001", []string{"alpha", "beta"})

	if _, err := s.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = 'alpha beta' WHERE post_id = 'P0001'`); err != nil {
		t.Fatalf("corrupt posts_fts.refs to space-joined: %v", err)
	}

	report, err := s.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor before rebuild: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected OK=true for legacy space-joined refs warning, got %+v", report.Checks)
	}
	c := findCheck(t, report.Checks, "fts_sync")
	if c.OK || c.Severity != "warn" {
		t.Fatalf("fts_sync before rebuild = %+v, want warn", c)
	}
	if !strings.Contains(c.Detail, "legacy space-joined") || !strings.Contains(c.Detail, "run backup and restore into a clean project to upgrade") {
		t.Fatalf("fts_sync detail = %q, want legacy space-joined backup/restore remediation hint", c.Detail)
	}

	// Confirm the legacy space-joined row actually triggers the false-positive phrase match.
	if err := s.Read(ctx, func(tx core.ReadTx) error {
		posts, total, err := tx.SearchPosts(`"alpha beta"`, "", false, 10, 0)
		if err != nil {
			return err
		}
		if total != 1 || len(posts) != 1 || posts[0].ID != "P0001" {
			t.Fatalf("before rebuild SearchPosts(%q) got total=%d len=%d, want 1 match (P0001)", `"alpha beta"`, total, len(posts))
		}
		return nil
	}); err != nil {
		t.Fatalf("search before rebuild: %v", err)
	}

	rebuilt, err := s.RebuildFTS(ctx)
	if err != nil {
		t.Fatalf("RebuildFTS: %v", err)
	}
	if rebuilt != 1 {
		t.Fatalf("RebuildFTS count = %d, want 1", rebuilt)
	}

	report, err = s.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor after rebuild: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected OK=true after rebuild, got %+v", report.Checks)
	}
	c = findCheck(t, report.Checks, "fts_sync")
	if !c.OK || c.Severity != "ok" {
		t.Fatalf("fts_sync after rebuild = %+v, want ok", c)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		posts, total, err := tx.SearchPosts(`"alpha beta"`, "", false, 10, 0)
		if err != nil {
			return err
		}
		if total != 0 || len(posts) != 0 {
			t.Fatalf("after rebuild SearchPosts(%q) got total=%d len=%d, want 0", `"alpha beta"`, total, len(posts))
		}
		for _, term := range []string{"alpha", "beta"} {
			posts, total, err := tx.SearchPosts(term, "", false, 10, 0)
			if err != nil {
				return err
			}
			if total != 1 || len(posts) != 1 || posts[0].ID != "P0001" {
				t.Fatalf("after rebuild SearchPosts(%q) got total=%d len=%d, want 1 match (P0001)", term, total, len(posts))
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("search after rebuild: %v", err)
	}
}

func TestDoctorFailsOnCorruptFTSRefsContent(t *testing.T) {
	ctx := context.Background()

	t.Run("mismatched_content", func(t *testing.T) {
		s := openTestStore(t, "corrupt-fts-refs")
		seedMultiRefPost(t, s, "P0001", []string{"alpha", "beta"})

		if _, err := s.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = 'totally wrong' WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("overwrite posts_fts.refs: %v", err)
		}

		report, err := s.Doctor(ctx)
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false on corrupt posts_fts.refs, got %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		if c.OK || c.Severity != "fail" {
			t.Fatalf("fts_sync = %+v, want fail", c)
		}
		if !strings.Contains(c.Detail, "1 post(s) have mismatched posts_fts.refs content") {
			t.Fatalf("unexpected fts_sync detail: %q", c.Detail)
		}
	})

	t.Run("mixed_legacy_and_corrupt", func(t *testing.T) {
		s := openTestStore(t, "mixed-fts-refs")
		seedMultiRefPost(t, s, "P0001", []string{"alpha", "beta"})
		seedMultiRefPost(t, s, "P0002", []string{"gamma", "delta"})

		if _, err := s.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = 'alpha beta' WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("set legacy posts_fts.refs: %v", err)
		}
		if _, err := s.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = 'totally wrong' WHERE post_id = 'P0002'`); err != nil {
			t.Fatalf("set corrupt posts_fts.refs: %v", err)
		}

		report, err := s.Doctor(ctx)
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false on mixed legacy+corrupt posts_fts.refs, got %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		if c.OK || c.Severity != "fail" {
			t.Fatalf("fts_sync = %+v, want fail", c)
		}
		if !strings.Contains(c.Detail, "1 post(s) have mismatched posts_fts.refs content") || !strings.Contains(c.Detail, "1 post(s) use legacy space-joined posts_fts.refs") {
			t.Fatalf("unexpected fts_sync detail: %q", c.Detail)
		}
	})

	t.Run("invalid_refs_json", func(t *testing.T) {
		s := openTestStore(t, "invalid-refs-json")
		seedMultiRefPost(t, s, "P0001", []string{"alpha", "beta"})

		if _, err := s.writer.ExecContext(ctx, `UPDATE posts SET refs_json = '{bad-json' WHERE id = 'P0001'`); err != nil {
			t.Fatalf("set invalid refs_json: %v", err)
		}

		report, err := s.Doctor(ctx)
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false on invalid refs_json, got %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		if c.OK || c.Severity != "fail" {
			t.Fatalf("fts_sync = %+v, want fail", c)
		}
	})

	t.Run("zero_ref_nonempty_fts_refs", func(t *testing.T) {
		s := openTestStore(t, "zero-ref-fts-drift")
		seedMultiRefPost(t, s, "P0001", nil)

		if _, err := s.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = 'unexpected' WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("set non-empty posts_fts.refs: %v", err)
		}

		report, err := s.Doctor(ctx)
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false on 0-ref non-empty posts_fts.refs, got %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		if c.OK || c.Severity != "fail" {
			t.Fatalf("fts_sync = %+v, want fail", c)
		}
		if !strings.Contains(c.Detail, "1 post(s) have mismatched posts_fts.refs content") {
			t.Fatalf("unexpected fts_sync detail: %q", c.Detail)
		}
	})

	t.Run("single_ref_wrong_fts_refs", func(t *testing.T) {
		s := openTestStore(t, "single-ref-fts-drift")
		seedMultiRefPost(t, s, "P0001", []string{"alpha"})

		if _, err := s.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = 'beta' WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("set wrong posts_fts.refs: %v", err)
		}

		report, err := s.Doctor(ctx)
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false on 1-ref wrong posts_fts.refs, got %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		if c.OK || c.Severity != "fail" {
			t.Fatalf("fts_sync = %+v, want fail", c)
		}
		if !strings.Contains(c.Detail, "1 post(s) have mismatched posts_fts.refs content") {
			t.Fatalf("unexpected fts_sync detail: %q", c.Detail)
		}
	})

	t.Run("null_fts_refs", func(t *testing.T) {
		s := openTestStore(t, "null-fts-refs")
		seedMultiRefPost(t, s, "P0001", []string{"alpha", "beta"})

		if _, err := s.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = NULL WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("set NULL posts_fts.refs: %v", err)
		}

		report, err := s.Doctor(ctx)
		if err != nil {
			t.Fatalf("Doctor: %v", err)
		}
		if report.OK {
			t.Fatalf("expected OK=false on NULL posts_fts.refs, got %+v", report.Checks)
		}
		c := findCheck(t, report.Checks, "fts_sync")
		if c.OK || c.Severity != "fail" {
			t.Fatalf("fts_sync = %+v, want fail", c)
		}
		if !strings.Contains(c.Detail, "1 post(s) have mismatched posts_fts.refs content") {
			t.Fatalf("unexpected fts_sync detail: %q", c.Detail)
		}
	})
}

func TestRestoreUpgradesLegacySpaceJoinedFTSRefs(t *testing.T) {
	ctx := context.Background()

	t.Run("upgrades_legacy_refs", func(t *testing.T) {
		src := openTestStore(t, "restore-legacy-fts-src")
		seedMultiRefPost(t, src, "P0001", []string{"alpha", "beta"})
		seedMultiRefPost(t, src, "P0002", []string{"single"})

		if _, err := src.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = 'alpha beta' WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("set legacy posts_fts.refs: %v", err)
		}

		backupPath := filepath.Join(t.TempDir(), "legacy.db")
		if err := src.Backup(ctx, backupPath); err != nil {
			t.Fatalf("Backup: %v", err)
		}

		targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
		rep, err := Restore(ctx, backupPath, targetPath, RestoreOptions{})
		if err != nil {
			t.Fatalf("Restore: %v", err)
		}
		if rep.Stats.Posts != 2 {
			t.Fatalf("rep.Stats.Posts = %d, want 2", rep.Stats.Posts)
		}

		dst, err := Open(targetPath, OpenOptions{CreateIfMissing: false})
		if err != nil {
			t.Fatalf("Open restored db: %v", err)
		}
		defer dst.Close()

		doc, err := dst.Doctor(ctx)
		if err != nil {
			t.Fatalf("Doctor on restored db: %v", err)
		}
		if !doc.OK {
			t.Fatalf("expected restored Doctor OK=true, got %+v", doc.Checks)
		}
		c := findCheck(t, doc.Checks, "fts_sync")
		if !c.OK || c.Severity != "ok" {
			t.Fatalf("restored fts_sync = %+v, want ok", c)
		}
		if doc.Stats != rep.Stats {
			t.Fatalf("restored stats = %+v, want %+v", doc.Stats, rep.Stats)
		}

		if err := dst.Read(ctx, func(tx core.ReadTx) error {
			posts, total, err := tx.SearchPosts(`"alpha beta"`, "", false, 10, 0)
			if err != nil {
				return err
			}
			if total != 0 || len(posts) != 0 {
				t.Fatalf("restored SearchPosts(%q) got total=%d len=%d, want 0", `"alpha beta"`, total, len(posts))
			}
			for _, term := range []string{"alpha", "beta"} {
				posts, total, err := tx.SearchPosts(term, "", false, 10, 0)
				if err != nil {
					return err
				}
				if total != 1 || len(posts) != 1 || posts[0].ID != "P0001" {
					t.Fatalf("restored SearchPosts(%q) got total=%d len=%d, want 1 match (P0001)", term, total, len(posts))
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("search restored db: %v", err)
		}
	})

	t.Run("missing_fts_row_rejected", func(t *testing.T) {
		src := openTestStore(t, "restore-missing-fts-src")
		seedMultiRefPost(t, src, "P0001", []string{"alpha", "beta"})
		seedMultiRefPost(t, src, "P0002", []string{"gamma", "delta"})

		if _, err := src.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = 'alpha beta' WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("set legacy posts_fts.refs: %v", err)
		}
		if _, err := src.writer.ExecContext(ctx, `DELETE FROM posts_fts WHERE post_id = 'P0002'`); err != nil {
			t.Fatalf("delete fts row: %v", err)
		}

		backupPath := filepath.Join(t.TempDir(), "missing-fts.db")
		if err := src.Backup(ctx, backupPath); err != nil {
			t.Fatalf("Backup: %v", err)
		}
		targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
		_, err := Restore(ctx, backupPath, targetPath, RestoreOptions{})
		if !errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("Restore(missing fts row) err = %v, want ErrInvalidBackup", err)
		}
	})

	t.Run("orphan_fts_row_rejected", func(t *testing.T) {
		src := openTestStore(t, "restore-orphan-fts-src")
		seedMultiRefPost(t, src, "P0001", []string{"alpha", "beta"})

		if _, err := src.writer.ExecContext(
			ctx,
			`INSERT INTO posts_fts (post_id, title, summary, body, refs) VALUES ('P9999', 'orphan', '', 'ghost', '')`,
		); err != nil {
			t.Fatalf("insert orphan fts row: %v", err)
		}

		backupPath := filepath.Join(t.TempDir(), "orphan-fts.db")
		if err := src.Backup(ctx, backupPath); err != nil {
			t.Fatalf("Backup: %v", err)
		}
		targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
		_, err := Restore(ctx, backupPath, targetPath, RestoreOptions{})
		if !errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("Restore(orphan fts row) err = %v, want ErrInvalidBackup", err)
		}
	})

	t.Run("corrupt_fts_refs_rejected", func(t *testing.T) {
		src := openTestStore(t, "restore-corrupt-refs-src")
		seedMultiRefPost(t, src, "P0001", []string{"alpha", "beta"})

		if _, err := src.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = 'totally wrong' WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("corrupt posts_fts.refs: %v", err)
		}

		backupPath := filepath.Join(t.TempDir(), "corrupt-refs.db")
		if err := src.Backup(ctx, backupPath); err != nil {
			t.Fatalf("Backup: %v", err)
		}
		targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
		_, err := Restore(ctx, backupPath, targetPath, RestoreOptions{})
		if !errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("Restore(corrupt fts refs) err = %v, want ErrInvalidBackup", err)
		}
	})

	t.Run("null_fts_refs_rejected", func(t *testing.T) {
		src := openTestStore(t, "restore-null-refs-src")
		seedMultiRefPost(t, src, "P0001", []string{"alpha", "beta"})

		if _, err := src.writer.ExecContext(ctx, `UPDATE posts_fts SET refs = NULL WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("set NULL posts_fts.refs: %v", err)
		}

		backupPath := filepath.Join(t.TempDir(), "null-refs.db")
		if err := src.Backup(ctx, backupPath); err != nil {
			t.Fatalf("Backup: %v", err)
		}
		targetPath := filepath.Join(t.TempDir(), "restored", "board.db")
		_, err := Restore(ctx, backupPath, targetPath, RestoreOptions{})
		if !errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("Restore(null fts refs) err = %v, want ErrInvalidBackup", err)
		}
	})
}

func TestRebuildFTSNilReceiver(t *testing.T) {
	var s *Store
	if _, err := s.RebuildFTS(context.Background()); err == nil || err.Error() != "sqlite store is nil" {
		t.Fatalf("RebuildFTS(nil) err = %v, want %q", err, "sqlite store is nil")
	}
}

type failAfterWriter struct {
	remaining int
	err       error
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.remaining <= 0 {
		return 0, w.err
	}
	w.remaining--
	return len(p), nil
}

func TestMaintenanceNilContexts(t *testing.T) {
	s := openTestStore(t, "nil-ctx")

	//lint:ignore SA1012 intentionally verify nil context handling
	doc, err := s.Doctor(nil)
	if err != nil || !doc.OK {
		t.Fatalf("Doctor(nil) = (ok=%v, err=%v), want ok and nil err", doc.OK, err)
	}
	backupPath := filepath.Join(t.TempDir(), "b.db")
	//lint:ignore SA1012 intentionally verify nil context handling
	if _, err := BackupFromPath(nil, s.Path(), backupPath); err != nil {
		t.Fatalf("BackupFromPath(nil): %v", err)
	}
	exportPath := filepath.Join(t.TempDir(), "e.jsonl")
	//lint:ignore SA1012 intentionally verify nil context handling
	if _, err := ExportFromPath(nil, s.Path(), "jsonl", exportPath, InspectOptions{AllowImmutable: false}); err != nil {
		t.Fatalf("ExportFromPath(nil): %v", err)
	}
	//lint:ignore SA1012 intentionally verify nil context handling
	if _, err := s.RebuildFTS(nil); err != nil {
		t.Fatalf("RebuildFTS(nil): %v", err)
	}
}

func TestExportRichSnapshotAndEdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("empty_project", func(t *testing.T) {
		s := openTestStore(t, "empty-export")
		mdOut := filepath.Join(t.TempDir(), "empty.md")
		rep, err := ExportFromPath(ctx, s.Path(), "markdown", mdOut, InspectOptions{AllowImmutable: false})
		if err != nil {
			t.Fatalf("ExportFromPath(markdown empty): %v", err)
		}
		if rep.Stats.Posts != 0 || rep.Stats.Items != 0 || rep.Stats.Tracks != 0 {
			t.Fatalf("unexpected stats for empty export: %+v", rep.Stats)
		}
		data, err := os.ReadFile(mdOut)
		if err != nil {
			t.Fatalf("ReadFile(empty.md): %v", err)
		}
		content := string(data)
		for _, want := range []string{"_No tracks._", "_No review items._", "_No posts._"} {
			if !strings.Contains(content, want) {
				t.Fatalf("empty markdown missing %q:\n%s", want, content)
			}
		}

		// Missing DB -> ErrDatabaseNotFound.
		_, err = ExportFromPath(ctx, filepath.Join(t.TempDir(), "missing.db"), "jsonl", filepath.Join(t.TempDir(), "x.jsonl"), InspectOptions{})
		if !errors.Is(err, ErrDatabaseNotFound) {
			t.Fatalf("ExportFromPath(missing) err = %v, want ErrDatabaseNotFound", err)
		}

		// Existing destination -> os.ErrExist.
		if _, err := s.Export(ctx, "markdown", mdOut); !errors.Is(err, os.ErrExist) {
			t.Fatalf("Export(existing) err = %v, want os.ErrExist", err)
		}

		// Invalid format.
		if _, err := ExportFromPath(ctx, s.Path(), "csv", filepath.Join(t.TempDir(), "bad.csv"), InspectOptions{}); err == nil {
			t.Fatal("ExportFromPath(csv) = nil, want error")
		}
	})

	t.Run("rich_superseded_relations_and_items", func(t *testing.T) {
		s := openTestStore(t, "rich-export")
		if err := s.Write(ctx, func(tx core.WriteTx) error {
			if err := tx.UpsertTrack(core.Track{
				Name:     "core",
				State:    "active",
				Headline: `Backslash\`,
				NextStep: `Pipe|Trail\`,
			}); err != nil {
				return err
			}
			posts := []core.Post{
				{
					ID:           "P0001",
					Author:       "alice",
					CreatedAt:    "2026-12-24T10:00:00Z",
					Title:        "Original draft",
					Summary:      "initial version",
					Kind:         core.KindProposal,
					Track:        "core",
					Body:         "First draft body.",
					SupersededBy: "P0002",
					RootID:       "P0001",
					CurrentID:    "P0002",
					Version:      1,
				},
				{
					ID:         "P0002",
					Author:     "alice",
					CreatedAt:  "2026-12-24T10:05:00Z",
					Title:      "Revised proposal",
					Summary:    "updated version",
					Kind:       core.KindProposal,
					Track:      "core",
					Body:       "Revised body.",
					Supersedes: "P0001",
					RootID:     "P0001",
					CurrentID:  "P0002",
					Version:    2,
				},
				{
					ID:        "P0003",
					Author:    "bob",
					CreatedAt: "2026-12-24T10:10:00Z",
					Title:     "Parent-only reply",
					Kind:      core.KindNote,
					Track:     "core",
					Body:      "No explicit relation field.",
					ParentID:  "P0002",
					RootID:    "P0003",
					CurrentID: "P0003",
					Version:   1,
				},
			}
			for _, p := range posts {
				if err := tx.InsertPost(p); err != nil {
					return err
				}
			}
			for _, rel := range []core.Relation{
				{FromID: "P0002", ToID: "P0001", Kind: core.RelCites, CreatedAt: "2026-12-24T10:05:00Z"},
				{FromID: "P0003", ToID: "P0002", Kind: core.RelSupports, CreatedAt: "2026-12-24T10:10:00Z"},
				{FromID: "P0003", ToID: "P0001", Kind: core.RelChallenges, CreatedAt: "2026-12-24T10:11:00Z"},
			} {
				if err := tx.InsertRelation(rel); err != nil {
					return err
				}
			}
			items := []core.Item{
				{
					ID:                  "I0001",
					PostID:              "P0002",
					Track:               "core",
					Kind:                core.ItemAction,
					Author:              "bob",
					Recipient:           "alice",
					Claimant:            "alice",
					CreatedAt:           "2026-12-24T10:12:00Z",
					UpdatedAt:           "2026-12-24T10:20:00Z",
					Status:              core.StatusResolved,
					Implemented:         true,
					ImplementedBy:       "alice",
					ImplementedAt:       "2026-12-24T10:15:00Z",
					ImplementedEvidence: "commit-abc",
					Verified:            true,
					VerifiedBy:          "bob",
					VerifiedAt:          "2026-12-24T10:18:00Z",
					VerifiedNote:        "looks solid",
					Disposition:         core.DispositionAccept,
					ResolvedBy:          "bob",
					ResolvedAt:          "2026-12-24T10:20:00Z",
					Anchor:              "section-2",
					ResponseID:          "P0003",
					ResponseIDs:         []string{"P0003", "P0002"},
					EvidenceID:          "P0002",
					EvidenceIDs:         []string{"P0002", "P0003"},
					Note:                "merged and verified",
					Quote:               "quoted line",
					Body:                "Fix the edge case.",
				},
				{
					ID:        "I0002",
					PostID:    "P0002",
					Track:     "core",
					Kind:      core.ItemQuestion,
					Author:    "carol",
					CreatedAt: "2026-12-24T10:25:00Z",
					UpdatedAt: "2026-12-24T10:25:00Z",
					Status:    core.StatusOpen,
					Body:      "Still unverified.",
				},
			}
			for _, it := range items {
				if err := tx.InsertItem(it); err != nil {
					return err
				}
			}
			_, err := tx.AppendEvent(core.Event{
				Op:            core.OpAsk,
				Actor:         "carol",
				Target:        "I0002",
				TargetVersion: 1,
				CreatedAt:     "2026-12-24T10:25:00Z",
				Detail:        "opened question",
			})
			return err
		}); err != nil {
			t.Fatalf("seed rich export store: %v", err)
		}

		mdOut := filepath.Join(t.TempDir(), "rich.md")
		mdRep, err := s.Export(ctx, "markdown", mdOut)
		if err != nil {
			t.Fatalf("Export(markdown): %v", err)
		}
		if mdRep.Stats.SupersededPosts != 1 || mdRep.Stats.Relations != 3 || mdRep.Stats.UnverifiedItems != 1 {
			t.Fatalf("unexpected rich export stats: %+v", mdRep.Stats)
		}
		mdBytes, err := os.ReadFile(mdOut)
		if err != nil {
			t.Fatalf("ReadFile(rich.md): %v", err)
		}
		mdText := string(mdBytes)
		for _, want := range []string{
			"(superseded by P0002)",
			"- Parent: P0002\n",
			"P0002 cites P0001",
			"P0003 supports P0002",
			"P0003 challenges P0001",
			"- Implemented: yes (by alice at 2026-12-24T10:15:00Z)",
			"- Verification: Verified (by bob at 2026-12-24T10:18:00Z)",
			"- Verification: Unverified",
			"- Disposition: " + core.DispositionAccept,
			"- Note: merged and verified",
			"- Evidence refs: P0002, P0003",
			`Backslash\\`,
			`Pipe\|Trail\\`,
		} {
			if !strings.Contains(mdText, want) {
				t.Fatalf("rich markdown missing %q:\n%s", want, mdText)
			}
		}

		jsonlOut := filepath.Join(t.TempDir(), "rich.jsonl")
		if _, err := ExportFromPath(ctx, s.Path(), "jsonl", jsonlOut, InspectOptions{AllowImmutable: false}); err != nil {
			t.Fatalf("ExportFromPath(jsonl): %v", err)
		}
		jsonlBytes, err := os.ReadFile(jsonlOut)
		if err != nil {
			t.Fatalf("ReadFile(rich.jsonl): %v", err)
		}
		seenTypes := map[string]int{}
		for _, line := range strings.Split(strings.TrimSpace(string(jsonlBytes)), "\n") {
			var rec struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("unmarshal jsonl line %q: %v", line, err)
			}
			seenTypes[rec.Type]++
		}
		if seenTypes["meta"] != 1 || seenTypes["track"] != 1 || seenTypes["post"] != 3 || seenTypes["relation"] != 3 || seenTypes["item"] != 2 || seenTypes["event"] != 1 {
			t.Fatalf("unexpected jsonl record counts: %+v", seenTypes)
		}
	})
}

func TestWriteExportWriterErrorPaths(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "export-writer-errors")
	if err := s.Write(ctx, func(wtx core.WriteTx) error {
		if err := wtx.UpsertTrack(core.Track{Name: "t1", State: "active"}); err != nil {
			return err
		}
		if err := wtx.InsertPost(core.Post{
			ID:        "P0001",
			RootID:    "P0001",
			CurrentID: "P0001",
			Version:   1,
			Author:    "alice",
			CreatedAt: "2026-01-01T00:00:00Z",
			Kind:      "note",
			Track:     "t1",
			Title:     "hello",
			Body:      "world",
		}); err != nil {
			return err
		}
		if err := wtx.InsertRelation(core.Relation{
			FromID:    "P0001",
			ToID:      "P0001",
			Kind:      core.RelCites,
			CreatedAt: "2026-01-01T00:00:00Z",
		}); err != nil {
			return err
		}
		if err := wtx.InsertItem(core.Item{
			ID:        "I0001",
			PostID:    "P0001",
			Track:     "t1",
			Author:    "alice",
			CreatedAt: "2026-01-01T00:00:00Z",
			UpdatedAt: "2026-01-01T00:00:00Z",
			Kind:      "finding",
			Status:    core.StatusOpen,
			Body:      "item",
		}); err != nil {
			return err
		}
		_, err := wtx.AppendEvent(core.Event{
			Op:        core.OpPost,
			Actor:     "alice",
			Target:    "P0001",
			CreatedAt: "2026-01-01T00:00:00Z",
		})
		return err
	}); err != nil {
		t.Fatalf("seed store: %v", err)
	}

	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	hdr, err := readExportHeader(ctx, tx)
	if err != nil {
		t.Fatalf("readExportHeader: %v", err)
	}

	writeErr := errors.New("boom")
	const maxExportWrites = 500
	var jsonlSucceeded bool
	for failAt := range maxExportWrites {
		w := &failAfterWriter{remaining: failAt, err: writeErr}
		err := streamJSONLExport(ctx, tx, w, hdr)
		if err == nil {
			jsonlSucceeded = true
			if failAt < 6 {
				t.Fatalf("streamJSONLExport succeeded early at failAt=%d, want >= 6 writes", failAt)
			}
			break
		}
		if !errors.Is(err, writeErr) {
			t.Fatalf("streamJSONLExport(failAt=%d) err = %v, want %v", failAt, err, writeErr)
		}
	}
	if !jsonlSucceeded {
		t.Fatalf("streamJSONLExport did not succeed within %d writes", maxExportWrites)
	}

	var mdSucceeded bool
	for failAt := range maxExportWrites {
		mw := &failAfterWriter{remaining: failAt, err: writeErr}
		err := streamMarkdownExport(ctx, tx, mw, hdr)
		if err == nil {
			mdSucceeded = true
			if failAt < 10 {
				t.Fatalf("streamMarkdownExport succeeded early at failAt=%d, want >= 10 writes", failAt)
			}
			break
		}
		if !errors.Is(err, writeErr) {
			t.Fatalf("streamMarkdownExport(failAt=%d) err = %v, want %v", failAt, err, writeErr)
		}
	}
	if !mdSucceeded {
		t.Fatalf("streamMarkdownExport did not succeed within %d writes", maxExportWrites)
	}
}

func TestExportTxToFileCleansCreatedDestDir(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "export-clean-destdir")
	seedMaintenanceFixture(t, s)

	closeErr := errors.New("forced close error")
	failClose := func() error { return closeErr }

	t.Run("removes_newly_created_empty_dir", func(t *testing.T) {
		parent := t.TempDir()
		destDir := filepath.Join(parent, "new-export-dir")
		destPath := filepath.Join(destDir, "out.jsonl")

		tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatalf("BeginTx: %v", err)
		}
		defer func() {
			_ = tx.Rollback()
		}()

		if _, err := exportTxToFile(ctx, tx, failClose, "jsonl", destPath); !errors.Is(err, closeErr) {
			t.Fatalf("exportTxToFile err = %v, want %v", err, closeErr)
		}
		if _, err := os.Lstat(destDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected newly created destDir %q to be removed on failure, err = %v", destDir, err)
		}
	})

	t.Run("preserves_preexisting_dir", func(t *testing.T) {
		destDir := t.TempDir()
		destPath := filepath.Join(destDir, "out.jsonl")

		tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatalf("BeginTx: %v", err)
		}
		defer func() {
			_ = tx.Rollback()
		}()

		if _, err := exportTxToFile(ctx, tx, failClose, "jsonl", destPath); !errors.Is(err, closeErr) {
			t.Fatalf("exportTxToFile err = %v, want %v", err, closeErr)
		}
		if _, err := os.Stat(destDir); err != nil {
			t.Fatalf("expected pre-existing destDir %q to be preserved on failure, err = %v", destDir, err)
		}
		assertNoExportStagingDirs(t, destDir)
	})
}

func TestReadExportSnapshotErrorPaths(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name    string
		sql     string
		wantErr string
	}{
		{name: "missing_project_meta", sql: `DROP TABLE project_meta`, wantErr: "no such table: project_meta"},
		{name: "missing_posts", sql: `DROP TABLE posts`, wantErr: "no such table: posts"},
		{name: "missing_relations", sql: `DROP TABLE relations`, wantErr: "no such table: relations"},
		{name: "corrupt_post_refs", sql: `UPDATE posts SET refs_json = '{bad'`, wantErr: "decode post refs"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := openTestStore(t, "exp-err-"+tc.name)
			if err := s.Write(ctx, func(tx core.WriteTx) error {
				return tx.InsertPost(core.Post{
					ID:        "P0001",
					Author:    "alice",
					CreatedAt: "2026-12-24T10:00:00Z",
					Title:     "t",
					Kind:      core.KindNote,
					Track:     "ops",
					Body:      "b",
					RootID:    "P0001",
					CurrentID: "P0001",
					Refs:      []string{"r1"},
					Version:   1,
				})
			}); err != nil {
				t.Fatalf("seed post: %v", err)
			}
			dbPath := s.Path()
			if err := s.Close(); err != nil {
				t.Fatalf("close store: %v", err)
			}

			raw, err := sql.Open("sqlite", buildDSN(dbPath, nil))
			if err != nil {
				t.Fatalf("open raw db: %v", err)
			}
			if _, err := raw.ExecContext(ctx, tc.sql); err != nil {
				_ = raw.Close()
				t.Fatalf("exec %q: %v", tc.sql, err)
			}
			if err := raw.Close(); err != nil {
				t.Fatalf("close raw db: %v", err)
			}

			out := filepath.Join(t.TempDir(), "out.jsonl")
			if _, err := ExportFromPath(ctx, dbPath, "jsonl", out, InspectOptions{AllowImmutable: false}); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ExportFromPath(%s) err = %v, want substring %q", tc.name, err, tc.wantErr)
			}
		})
	}
}

func TestDoctorAndRestoreSchemaAndMetaEdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("unsupported_schema_version_99_without_project_meta", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "v99.db")
		raw, err := sql.Open("sqlite", buildDSN(dbPath, nil))
		if err != nil {
			t.Fatalf("open raw: %v", err)
		}
		if _, err := raw.ExecContext(ctx, `
			PRAGMA user_version = 99;
			CREATE TABLE posts (id TEXT PRIMARY KEY, superseded_by TEXT DEFAULT '', refs_json TEXT DEFAULT '[]');
			CREATE VIRTUAL TABLE posts_fts USING fts5(post_id UNINDEXED, title, summary, body, refs, tokenize='trigram');
			CREATE TABLE items (id TEXT PRIMARY KEY, status TEXT DEFAULT 'OPEN', verified INTEGER DEFAULT 0);
			CREATE TABLE relations (id INTEGER PRIMARY KEY);
			CREATE TABLE events (id INTEGER PRIMARY KEY);
			CREATE TABLE tracks (name TEXT PRIMARY KEY);
		`); err != nil {
			_ = raw.Close()
			t.Fatalf("init v99 db: %v", err)
		}
		if err := raw.Close(); err != nil {
			t.Fatalf("close v99 db: %v", err)
		}

		rep, err := Inspect(ctx, dbPath)
		if err != nil {
			t.Fatalf("Inspect(v99): %v", err)
		}
		if rep.OK || rep.SchemaVersion != 99 {
			t.Fatalf("Inspect(v99) = (OK=%v, SchemaVersion=%d), want (false, 99)", rep.OK, rep.SchemaVersion)
		}

		_, err = Restore(ctx, dbPath, filepath.Join(t.TempDir(), "restored.db"), RestoreOptions{})
		if !errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("Restore(v99) err = %v, want ErrInvalidBackup", err)
		}
	})

	t.Run("empty_required_project_meta_and_missing_meta_row", func(t *testing.T) {
		s := openTestStore(t, "meta-empty")
		if _, err := s.writer.ExecContext(ctx, `UPDATE project_meta SET project_id = '', project_name = '', generation = '', cursor_secret = '' WHERE id = 1`); err != nil {
			t.Fatalf("blank project_meta: %v", err)
		}
		doc, err := s.Doctor(ctx)
		if err != nil {
			t.Fatalf("Doctor(blank meta): %v", err)
		}
		if doc.OK {
			t.Fatal("Doctor(blank meta) OK = true, want false")
		}
		backupPath := filepath.Join(t.TempDir(), "blank-meta.db")
		if err := s.Backup(ctx, backupPath); err != nil {
			t.Fatalf("Backup(blank meta): %v", err)
		}
		if _, err := Restore(ctx, backupPath, filepath.Join(t.TempDir(), "r1.db"), RestoreOptions{}); !errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("Restore(blank meta) err = %v, want ErrInvalidBackup", err)
		}

		if _, err := s.writer.ExecContext(ctx, `DELETE FROM project_meta WHERE id = 1`); err != nil {
			t.Fatalf("delete project_meta row: %v", err)
		}
		doc2, err := s.Doctor(ctx)
		if err != nil {
			t.Fatalf("Doctor(missing meta row): %v", err)
		}
		if doc2.OK {
			t.Fatal("Doctor(missing meta row) OK = true, want false")
		}
	})

	t.Run("doctor_missing_posts_and_fts_tables", func(t *testing.T) {
		s := openTestStore(t, "missing-fts")
		if _, err := s.writer.ExecContext(ctx, `DROP TABLE posts_fts`); err != nil {
			t.Fatalf("drop posts_fts: %v", err)
		}
		doc, err := s.Doctor(ctx)
		if err != nil {
			t.Fatalf("Doctor(no posts_fts): %v", err)
		}
		if doc.OK {
			t.Fatal("Doctor(no posts_fts) OK = true, want false")
		}

		s2 := openTestStore(t, "missing-posts")
		dbPath := s2.Path()
		if err := s2.Close(); err != nil {
			t.Fatalf("close s2: %v", err)
		}
		raw, err := sql.Open("sqlite", buildDSN(dbPath, nil))
		if err != nil {
			t.Fatalf("open raw s2: %v", err)
		}
		if _, err := raw.ExecContext(ctx, `DROP TABLE posts`); err != nil {
			_ = raw.Close()
			t.Fatalf("drop posts: %v", err)
		}
		if err := raw.Close(); err != nil {
			t.Fatalf("close raw s2: %v", err)
		}
		if _, err := Inspect(ctx, dbPath); err == nil {
			t.Fatal("Inspect(no posts) = nil, want error")
		}
	})

	t.Run("restore_missing_and_empty_paths", func(t *testing.T) {
		if _, err := Restore(ctx, "", filepath.Join(t.TempDir(), "t.db"), RestoreOptions{}); !errors.Is(err, ErrInvalidBackup) {
			t.Fatalf("Restore(empty backup) err = %v, want ErrInvalidBackup", err)
		}
		if _, err := Restore(ctx, filepath.Join(t.TempDir(), "b.db"), "", RestoreOptions{}); err == nil {
			t.Fatal("Restore(empty target) = nil, want error")
		}
		if _, err := Restore(ctx, filepath.Join(t.TempDir(), "does-not-exist.db"), filepath.Join(t.TempDir(), "t.db"), RestoreOptions{}); err == nil {
			t.Fatal("Restore(missing backup) = nil, want error")
		}
	})
}

func TestRebuildFTSAndUpgradeLegacyFTSErrorPaths(t *testing.T) {
	ctx := context.Background()

	t.Run("corrupt_refs_json", func(t *testing.T) {
		s := openTestStore(t, "rebuild-corrupt-refs")
		seedMultiRefPost(t, s, "P0001", []string{"alpha", "beta"})
		if _, err := s.writer.ExecContext(ctx, `UPDATE posts SET refs_json = '{bad' WHERE id = 'P0001'`); err != nil {
			t.Fatalf("corrupt refs_json: %v", err)
		}
		if _, err := s.RebuildFTS(ctx); err == nil || !strings.Contains(err.Error(), "decode refs") {
			t.Fatalf("RebuildFTS(corrupt refs) err = %v, want decode refs error", err)
		}
	})

	t.Run("missing_posts_fts", func(t *testing.T) {
		s := openTestStore(t, "rebuild-no-fts")
		if _, err := s.writer.ExecContext(ctx, `DROP TABLE posts_fts`); err != nil {
			t.Fatalf("drop posts_fts: %v", err)
		}
		if _, err := s.RebuildFTS(ctx); err == nil {
			t.Fatal("RebuildFTS(no posts_fts) = nil, want error")
		}
	})

	t.Run("missing_posts_table", func(t *testing.T) {
		s := openTestStore(t, "rebuild-no-posts")
		if _, err := s.writer.ExecContext(ctx, `DROP TABLE posts`); err != nil {
			t.Fatalf("drop posts: %v", err)
		}
		if _, err := s.RebuildFTS(ctx); err == nil {
			t.Fatal("RebuildFTS(no posts) = nil, want error")
		}
	})

	t.Run("upgrade_legacy_fts_canceled_ctx", func(t *testing.T) {
		s := openTestStore(t, "upgrade-canceled")
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if err := upgradeLegacyFTSRefs(canceled, s); !errors.Is(err, context.Canceled) {
			t.Fatalf("upgradeLegacyFTSRefs(canceled) err = %v, want context.Canceled", err)
		}
	})
}

func TestEnsureWALCheckpointedAndCopyFileEdgeCases(t *testing.T) {
	ctx := context.Background()

	// Create a WAL-mode database with uncheckpointed frames remaining in -wal.
	dbPath := filepath.Join(t.TempDir(), "wal-pending.db")
	db, err := sql.Open("sqlite", buildDSN(dbPath, url.Values{
		"_pragma": {"journal_mode(WAL)", "wal_autocheckpoint(0)", "busy_timeout(5000)"},
	}))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		_ = db.Close()
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO notes (id, body) VALUES (1, 'hello wal')`); err != nil {
		_ = db.Close()
		t.Fatalf("insert row: %v", err)
	}
	// Keep the db open briefly while copying db + -wal to a staged file so -wal is non-empty.
	stageDir := t.TempDir()
	stagedDB := filepath.Join(stageDir, "staged.db")
	if err := copyFileToPath(dbPath, stagedDB); err != nil {
		_ = db.Close()
		t.Fatalf("copy db: %v", err)
	}
	walPath := dbPath + "-wal"
	walInfo, err := os.Stat(walPath)
	if err != nil || walInfo.Size() == 0 {
		_ = db.Close()
		t.Fatalf("expected non-empty WAL %q, stat=(%v, %v)", walPath, walInfo, err)
	}
	if err := copyFileToPath(walPath, stagedDB+"-wal"); err != nil {
		_ = db.Close()
		t.Fatalf("copy wal: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	if err := ensureWALCheckpointed(ctx, stagedDB, stagedDB); err != nil {
		t.Fatalf("ensureWALCheckpointed(valid non-empty WAL): %v", err)
	}

	reopened, err := sql.Open("sqlite", buildDSN(stagedDB, url.Values{
		"_pragma": {"query_only(1)"},
		"mode":    {"ro"},
	}))
	if err != nil {
		t.Fatalf("reopen stagedDB: %v", err)
	}
	defer reopened.Close()
	var gotID int
	var gotBody string
	if err := reopened.QueryRowContext(ctx, `SELECT id, body FROM notes WHERE id = 1`).Scan(&gotID, &gotBody); err != nil {
		t.Fatalf("query checkpointed row: %v", err)
	}
	if gotID != 1 || gotBody != "hello wal" {
		t.Fatalf("checkpointed row = (%d, %q), want (1, %q)", gotID, gotBody, "hello wal")
	}

	// copyFileToPath errors: missing src and existing dst.
	if err := copyFileToPath(filepath.Join(stageDir, "missing.bin"), filepath.Join(stageDir, "dst.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copyFileToPath(missing src) err = %v, want os.ErrNotExist", err)
	}
	if err := copyFileToPath(stagedDB, stagedDB); !errors.Is(err, os.ErrExist) {
		t.Fatalf("copyFileToPath(existing dst) err = %v, want os.ErrExist", err)
	}
}

func assertNoExportStagingDirs(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".esperanto-export-") {
			t.Fatalf("found leftover export staging entry %q in %q", e.Name(), dir)
		}
	}
}

func TestExportStreamingConsistencyAndNoStagingLeftovers(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "export-streaming")
	meta := seedMaintenanceFixture(t, s)

	outDir := t.TempDir()
	storeJSONL := filepath.Join(outDir, "store.jsonl")
	pathJSONL := filepath.Join(outDir, "path.jsonl")
	storeMD := filepath.Join(outDir, "store.md")
	pathMD := filepath.Join(outDir, "path.md")

	repSJ, err := s.Export(ctx, "jsonl", storeJSONL)
	if err != nil {
		t.Fatalf("Store.Export(jsonl): %v", err)
	}
	repPJ, err := ExportFromPath(ctx, s.Path(), "jsonl", pathJSONL, InspectOptions{AllowImmutable: false})
	if err != nil {
		t.Fatalf("ExportFromPath(jsonl): %v", err)
	}
	repSM, err := s.Export(ctx, "markdown", storeMD)
	if err != nil {
		t.Fatalf("Store.Export(markdown): %v", err)
	}
	repPM, err := ExportFromPath(ctx, s.Path(), "markdown", pathMD, InspectOptions{AllowImmutable: false})
	if err != nil {
		t.Fatalf("ExportFromPath(markdown): %v", err)
	}
	assertNoExportStagingDirs(t, outDir)

	for _, tc := range []struct {
		name string
		rep  backend.ExportReport
		path string
	}{
		{"store-jsonl", repSJ, storeJSONL},
		{"path-jsonl", repPJ, pathJSONL},
		{"store-md", repSM, storeMD},
		{"path-md", repPM, pathMD},
	} {
		fi, err := os.Stat(tc.path)
		if err != nil {
			t.Fatalf("stat %s: %v", tc.name, err)
		}
		if tc.rep.Bytes != fi.Size() {
			t.Fatalf("%s report.Bytes = %d, file size = %d", tc.name, tc.rep.Bytes, fi.Size())
		}
		data, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatalf("read %s: %v", tc.name, err)
		}
		if strings.Contains(string(data), meta.CursorSecret) {
			t.Fatalf("%s leaked cursor_secret", tc.name)
		}
	}

	gotSJ, err := os.ReadFile(storeJSONL)
	if err != nil {
		t.Fatalf("read store.jsonl: %v", err)
	}
	gotPJ, err := os.ReadFile(pathJSONL)
	if err != nil {
		t.Fatalf("read path.jsonl: %v", err)
	}
	if string(gotSJ) != string(gotPJ) {
		t.Fatalf("Store.Export(jsonl) and ExportFromPath(jsonl) differ:\nstore:\n%s\npath:\n%s", gotSJ, gotPJ)
	}

	gotSM, err := os.ReadFile(storeMD)
	if err != nil {
		t.Fatalf("read store.md: %v", err)
	}
	gotPM, err := os.ReadFile(pathMD)
	if err != nil {
		t.Fatalf("read path.md: %v", err)
	}
	if string(gotSM) != string(gotPM) {
		t.Fatalf("Store.Export(markdown) and ExportFromPath(markdown) differ:\nstore:\n%s\npath:\n%s", gotSM, gotPM)
	}

	// Verify existing destination is never overwritten and leaves no staging dir.
	existing := filepath.Join(outDir, "existing.jsonl")
	const sentinel = "keep-me\n"
	if err := os.WriteFile(existing, []byte(sentinel), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	if _, err := s.Export(ctx, "jsonl", existing); !errors.Is(err, os.ErrExist) {
		t.Fatalf("Store.Export(existing) err = %v, want os.ErrExist", err)
	}
	if _, err := ExportFromPath(ctx, s.Path(), "jsonl", existing, InspectOptions{AllowImmutable: false}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("ExportFromPath(existing) err = %v, want os.ErrExist", err)
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != sentinel {
		t.Fatalf("existing file changed: got=(%q, %v), want %q", string(got), err, sentinel)
	}
	assertNoExportStagingDirs(t, outDir)

	// Mid-stream failure leaves neither destination nor staging directory.
	badDB := filepath.Join(t.TempDir(), "corrupt-refs.db")
	badStore, err := Open(badDB, OpenOptions{Name: "bad-refs", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open badStore: %v", err)
	}
	if err := badStore.Write(ctx, func(tx core.WriteTx) error {
		return tx.InsertPost(core.Post{
			ID:        "P0001",
			Author:    "alice",
			CreatedAt: "2026-12-25T00:00:00Z",
			Title:     "bad",
			Kind:      core.KindNote,
			Track:     "ops",
			Body:      "body",
			RootID:    "P0001",
			CurrentID: "P0001",
			Version:   1,
		})
	}); err != nil {
		_ = badStore.Close()
		t.Fatalf("seed badStore: %v", err)
	}
	if _, err := badStore.writer.ExecContext(ctx, `UPDATE posts SET refs_json = '{bad'`); err != nil {
		_ = badStore.Close()
		t.Fatalf("corrupt refs_json: %v", err)
	}
	if err := badStore.Close(); err != nil {
		t.Fatalf("close badStore: %v", err)
	}

	failedOut := filepath.Join(outDir, "failed.jsonl")
	if _, err := ExportFromPath(ctx, badDB, "jsonl", failedOut, InspectOptions{AllowImmutable: false}); err == nil {
		t.Fatal("expected ExportFromPath failure on corrupt refs_json")
	}
	if _, err := os.Lstat(failedOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed export destination should not exist, err = %v", err)
	}
	assertNoExportStagingDirs(t, outDir)
}

func TestExportMarkdownDoesNotQueryEventRows(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "md-no-events.db")
	s, err := Open(dbPath, OpenOptions{Name: "md-no-events", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	seedMaintenanceFixture(t, s)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Replace events table so count(*) still returns 3, while reading event
	// columns (seq, op, actor, target, target_version, created_at, detail) fails.
	raw, err := sql.Open("sqlite", buildDSN(dbPath, nil))
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	for _, stmt := range []string{
		`DROP TABLE events`,
		`CREATE TABLE events (seq INTEGER PRIMARY KEY)`,
		`INSERT INTO events (seq) VALUES (1), (2), (3)`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	outDir := t.TempDir()
	mdOut := filepath.Join(outDir, "board.md")
	rep, err := ExportFromPath(ctx, dbPath, "markdown", mdOut, InspectOptions{AllowImmutable: false})
	if err != nil {
		t.Fatalf("ExportFromPath(markdown) unexpectedly queried events rows: %v", err)
	}
	if rep.Stats.Events != 3 {
		t.Fatalf("Stats.Events = %d, want 3", rep.Stats.Events)
	}
	fi, err := os.Stat(mdOut)
	if err != nil {
		t.Fatalf("stat mdOut: %v", err)
	}
	if rep.Bytes != fi.Size() {
		t.Fatalf("report.Bytes = %d, file size = %d", rep.Bytes, fi.Size())
	}

	jsonlOut := filepath.Join(outDir, "board.jsonl")
	if _, err := ExportFromPath(ctx, dbPath, "jsonl", jsonlOut, InspectOptions{AllowImmutable: false}); err == nil || !strings.Contains(err.Error(), "no such column") {
		t.Fatalf("ExportFromPath(jsonl) err = %v, want no such column", err)
	}
	if _, err := os.Lstat(jsonlOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed jsonl export destination should not exist, err = %v", err)
	}
	assertNoExportStagingDirs(t, outDir)
}

func TestCopyFileToPathSymlinkAndSizeLimit(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects_symlink_on_posix", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("O_NOFOLLOW symlink rejection is POSIX-specific")
		}
		dir := t.TempDir()
		s := openTestStore(t, "symlink-backup")
		seedMaintenanceFixture(t, s)
		realBackup := filepath.Join(dir, "real-backup.db")
		if err := s.Backup(ctx, realBackup); err != nil {
			t.Fatalf("Backup: %v", err)
		}
		linkBackup := filepath.Join(dir, "link-backup.db")
		if err := os.Symlink(realBackup, linkBackup); err != nil {
			t.Fatalf("Symlink: %v", err)
		}

		dst := filepath.Join(dir, "copied.db")
		if err := copyFileToPath(linkBackup, dst); err == nil {
			t.Fatal("expected copyFileToPath to reject symlink source")
		}
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dst should not exist after symlink rejection, err = %v", err)
		}

		targetDB := filepath.Join(dir, "restored.db")
		if _, err := Restore(ctx, linkBackup, targetDB, RestoreOptions{}); err == nil {
			t.Fatal("expected Restore to reject symlink backup source")
		}
		if _, err := os.Lstat(targetDB); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("targetDB should not exist after symlink rejection, err = %v", err)
		}
	})

	t.Run("rejects_file_exceeding_limit", func(t *testing.T) {
		dir := t.TempDir()
		srcExact := filepath.Join(dir, "exact.bin")
		if err := os.WriteFile(srcExact, []byte("0123456789abcdef"), 0o600); err != nil {
			t.Fatalf("write srcExact: %v", err)
		}
		dstExact := filepath.Join(dir, "dst-exact.bin")
		if err := copyFileToPathWithLimit(srcExact, dstExact, 16); err != nil {
			t.Fatalf("copyFileToPathWithLimit(16 bytes, limit 16): %v", err)
		}

		srcOver := filepath.Join(dir, "over.bin")
		if err := os.WriteFile(srcOver, []byte("0123456789abcdefX"), 0o600); err != nil {
			t.Fatalf("write srcOver: %v", err)
		}
		dstOver := filepath.Join(dir, "dst-over.bin")
		if err := copyFileToPathWithLimit(srcOver, dstOver, 16); err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
			t.Fatalf("copyFileToPathWithLimit(17 bytes, limit 16) err = %v, want exceeds maximum size", err)
		}
		if _, err := os.Lstat(dstOver); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dstOver should be removed after size limit error, err = %v", err)
		}
	})

	t.Run("rejects_invalid_max_bytes", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src.bin")
		if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
			t.Fatalf("write src: %v", err)
		}
		for _, limit := range []int64{-1, math.MaxInt64} {
			dst := filepath.Join(dir, "dst.bin")
			err := copyFileToPathWithLimit(src, dst, limit)
			if err == nil || !strings.Contains(err.Error(), "invalid max copy size") {
				t.Fatalf("copyFileToPathWithLimit(limit=%d) err = %v, want invalid max copy size", limit, err)
			}
			if _, statErr := os.Lstat(dst); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("dst should not exist after invalid limit=%d, err = %v", limit, statErr)
			}
		}
	})
}

func TestReopenVerificationDoctorAndExport(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "reopen-verify-export")
	svc := core.NewService(s)
	alice := core.WithIdentity(ctx, "alice")
	bob := core.WithIdentity(ctx, "bob")

	mustExec := func(actorCtx context.Context, req core.Request) core.Result {
		t.Helper()
		res, err := svc.Execute(actorCtx, req)
		if err != nil {
			t.Fatalf("Execute(%+v): %v", req, err)
		}
		return res
	}

	p1 := mustExec(alice, core.Request{Op: core.OpPost, Title: "Topic", Body: "Original body"}).Post
	pEv := mustExec(bob, core.Request{Op: core.OpPost, Kind: core.KindEvidence, Title: "Bench", Body: "Evidence body"}).Post
	item := mustExec(alice, core.Request{Op: core.OpAsk, Target: p1.ID, To: "bob", Body: "Check regression"}).Item
	mustExec(alice, core.Request{Op: core.OpVerify, Target: item.ID, Evidence: pEv.ID, Note: "Initial check passed"})
	mustExec(alice, core.Request{Op: core.OpResolve, Target: item.ID, Disposition: core.DispositionAccept, Note: "Done"})

	// Default regression reopen: doctor counts unverified_items=1, markdown flags re-verify, jsonl keeps provenance.
	reopened := mustExec(alice, core.Request{Op: core.OpReopen, Target: item.ID, Note: "Regression spotted"}).Item
	if reopened.Verified || !reopened.HasPriorVerification() {
		t.Fatalf("unexpected regression reopen item: %+v", reopened)
	}

	docReg, err := s.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor(regression): %v", err)
	}
	if !docReg.OK || docReg.Stats.OpenItems != 1 || docReg.Stats.UnverifiedItems != 1 {
		t.Fatalf("Doctor(regression) = %+v, want OK=true OpenItems=1 UnverifiedItems=1", docReg)
	}

	outDir := t.TempDir()
	mdRegPath := filepath.Join(outDir, "regression.md")
	jsonlRegPath := filepath.Join(outDir, "regression.jsonl")
	if _, err := s.Export(ctx, "markdown", mdRegPath); err != nil {
		t.Fatalf("Export(markdown, regression): %v", err)
	}
	if _, err := s.Export(ctx, "jsonl", jsonlRegPath); err != nil {
		t.Fatalf("Export(jsonl, regression): %v", err)
	}
	mdRegRaw, err := os.ReadFile(mdRegPath)
	if err != nil {
		t.Fatalf("ReadFile(regression.md): %v", err)
	}
	mdReg := string(mdRegRaw)
	for _, want := range []string{
		"- Verification: Needs re-verification (previously verified by alice at ",
		"- Previous verified note: Initial check passed",
		"- Evidence refs: " + pEv.ID,
	} {
		if !strings.Contains(mdReg, want) {
			t.Fatalf("regression markdown missing %q:\n%s", want, mdReg)
		}
	}
	jsonlRegRaw, err := os.ReadFile(jsonlRegPath)
	if err != nil {
		t.Fatalf("ReadFile(regression.jsonl): %v", err)
	}
	jsonlReg := string(jsonlRegRaw)
	var foundItemLine bool
	for _, line := range strings.Split(strings.TrimSpace(jsonlReg), "\n") {
		if !strings.Contains(line, `"type":"item"`) {
			continue
		}
		foundItemLine = true
		var rec struct {
			Type string `json:"type"`
			core.Item
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal jsonl item: %v", err)
		}
		if rec.Verified || rec.VerifiedBy != "alice" || rec.VerifiedAt == "" ||
			rec.EvidenceID != pEv.ID || rec.VerifiedNote != "Initial check passed" {
			t.Fatalf("jsonl item provenance mismatch: %+v", rec.Item)
		}
	}
	if !foundItemLine {
		t.Fatalf("no item record in regression.jsonl:\n%s", jsonlReg)
	}

	// Re-verify, resolve, then reopen with followup: doctor reports unverified_items=0, markdown shows Verified.
	mustExec(bob, core.Request{Op: core.OpVerify, Target: item.ID, Evidence: pEv.ID, Note: "Re-verified"})
	mustExec(alice, core.Request{Op: core.OpResolve, Target: item.ID, Disposition: core.DispositionAccept})
	follow := mustExec(alice, core.Request{Op: core.OpReopen, Target: item.ID, Reason: core.ReopenFollowup, Note: "Extra discussion"}).Item
	if !follow.Verified {
		t.Fatalf("expected followup reopen to keep Verified=true, got %+v", follow)
	}
	docFollow, err := s.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor(followup): %v", err)
	}
	if !docFollow.OK || docFollow.Stats.OpenItems != 1 || docFollow.Stats.UnverifiedItems != 0 {
		t.Fatalf("Doctor(followup) = %+v, want OK=true OpenItems=1 UnverifiedItems=0", docFollow)
	}
	mdFollowPath := filepath.Join(outDir, "followup.md")
	if _, err := s.Export(ctx, "markdown", mdFollowPath); err != nil {
		t.Fatalf("Export(markdown, followup): %v", err)
	}
	mdFollowRaw, err := os.ReadFile(mdFollowPath)
	if err != nil {
		t.Fatalf("ReadFile(followup.md): %v", err)
	}
	if !strings.Contains(string(mdFollowRaw), "- Verification: Verified (by bob at ") {
		t.Fatalf("followup markdown missing Verified line:\n%s", mdFollowRaw)
	}
}

func TestMaintenanceInvalidBackupClassification(t *testing.T) {
	for _, err := range []error{ErrInvalidBackup, fmt.Errorf("wrapped: %w", ErrInvalidBackup)} {
		var ce *core.Error
		if !errors.As(maintenanceError("atlas", err), &ce) || ce.Code != core.ErrInvalid {
			t.Fatalf("expected invalid for %v, got %v", err, ce)
		}
	}
	for _, err := range []error{nil, os.ErrNotExist, os.ErrExist, errors.New("failed integrity_check")} {
		var ce *core.Error
		if errors.As(maintenanceError("atlas", err), &ce) && ce.Code == core.ErrInvalid {
			t.Fatalf("unexpected invalid for %v", err)
		}
	}
}
