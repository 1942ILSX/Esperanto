package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/core"
)

func TestMigrateV1ToV2(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "v1.db")

	v1Query := url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "synchronous(NORMAL)"},
		"_txlock": {"immediate"},
	}
	rawDB, err := sql.Open("sqlite", buildDSN(dbPath, v1Query))
	if err != nil {
		t.Fatalf("open raw v1 db: %v", err)
	}
	rawDB.SetMaxOpenConns(1)

	v1DDL := []string{
		`PRAGMA journal_mode=WAL`,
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
		 VALUES ('I0001', 'P0001', 'bob', '2026-12-20T10:06:00Z', '2026-12-20T10:06:00Z', 'plan', 'question', 'Check migration', 'OPEN', 1)`,
		`INSERT INTO events (op, actor, target, target_version, created_at, detail)
		 VALUES ('post', 'alice', 'P0001', 1, '2026-12-20T10:00:00Z', 'Root post')`,
		`PRAGMA user_version = 1`,
	}
	for _, stmt := range v1DDL {
		if _, err := rawDB.Exec(stmt); err != nil {
			_ = rawDB.Close()
			t.Fatalf("exec v1 stmt failed: %v\n%s", err, stmt)
		}
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw v1 db: %v", err)
	}

	s1, err := Open(dbPath, OpenOptions{CreateIfMissing: false})
	if err != nil {
		t.Fatalf("Open v1 db for migration: %v", err)
	}
	defer s1.Close()

	var userVersion int
	if err := s1.writer.QueryRow("PRAGMA user_version").Scan(&userVersion); err != nil {
		t.Fatalf("query user_version: %v", err)
	}
	if userVersion != 2 {
		t.Fatalf("user_version = %d, want 2", userVersion)
	}
	assertSecondaryIndexes(t, s1.reader)

	ctx := context.Background()
	var secret1 string
	if err := s1.Read(ctx, func(tx core.ReadTx) error {
		meta, err := tx.Meta()
		if err != nil {
			return err
		}
		if meta.Project.ID != "proj-v1" || meta.Project.Name != "legacy-board" || meta.Generation != "gen-v1" {
			t.Fatalf("unexpected migrated project meta: %+v", meta)
		}
		if meta.NextPostSeq != 3 || meta.NextItemSeq != 2 {
			t.Fatalf("unexpected migrated counters: %+v", meta)
		}
		if meta.CursorSecret == "" {
			t.Fatal("expected non-empty CursorSecret after v1->v2 migration")
		}
		secret1 = meta.CursorSecret

		p1, ok, err := tx.GetPost("P0001")
		if err != nil || !ok || p1.Title != "Root post" || p1.Replies != 1 {
			t.Fatalf("unexpected P0001: %+v ok=%v err=%v", p1, ok, err)
		}
		replies, err := tx.ListReplies("P0001", false, 10)
		if err != nil || len(replies) != 1 || replies[0].ID != "P0002" {
			t.Fatalf("unexpected replies: %+v err=%v", replies, err)
		}
		rels, err := tx.ListRelations("P0001")
		if err != nil || len(rels) != 1 || rels[0].FromID != "P0002" || rels[0].ToID != "P0001" {
			t.Fatalf("unexpected relations: %+v err=%v", rels, err)
		}
		item, ok, err := tx.GetItem("I0001")
		if err != nil || !ok || item.Body != "Check migration" {
			t.Fatalf("unexpected item: %+v ok=%v err=%v", item, ok, err)
		}
		evs, latest, err := tx.ListEventsSince(0, 10)
		if err != nil || latest != 1 || len(evs) != 1 || evs[0].Target != "P0001" {
			t.Fatalf("unexpected events: %+v latest=%d err=%v", evs, latest, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("read migrated db: %v", err)
	}

	if err := s1.Close(); err != nil {
		t.Fatalf("close s1: %v", err)
	}

	// Reopen and verify CursorSecret persists unchanged.
	s2, err := Open(dbPath, OpenOptions{CreateIfMissing: false})
	if err != nil {
		t.Fatalf("reopen migrated db: %v", err)
	}
	defer s2.Close()

	if err := s2.Read(ctx, func(tx core.ReadTx) error {
		meta, err := tx.Meta()
		if err != nil {
			return err
		}
		if meta.CursorSecret != secret1 {
			t.Fatalf("CursorSecret changed on reopen: %q -> %q", secret1, meta.CursorSecret)
		}
		return nil
	}); err != nil {
		t.Fatalf("read reopened db: %v", err)
	}
}

func TestMigrateRejectsUnsupportedVersions(t *testing.T) {
	for _, ver := range []int{-1, 3} {
		t.Run(fmt.Sprintf("v%d", ver), func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "badver.db")
			rawDB, err := sql.Open("sqlite", buildDSN(dbPath, url.Values{
				"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "synchronous(NORMAL)"},
				"_txlock": {"immediate"},
			}))
			if err != nil {
				t.Fatalf("open raw db: %v", err)
			}
			if _, err := rawDB.Exec("PRAGMA journal_mode=WAL"); err != nil {
				_ = rawDB.Close()
				t.Fatalf("set WAL: %v", err)
			}
			if _, err := rawDB.Exec(fmt.Sprintf("PRAGMA user_version = %d", ver)); err != nil {
				_ = rawDB.Close()
				t.Fatalf("set user_version=%d: %v", ver, err)
			}
			if err := rawDB.Close(); err != nil {
				t.Fatalf("close raw db: %v", err)
			}

			if _, err := Open(dbPath, OpenOptions{CreateIfMissing: false}); err == nil {
				t.Fatalf("expected error opening db with user_version = %d", ver)
			}
		})
	}
}

func TestEnsureTrackRejectsEmpty(t *testing.T) {
	s := openTestStore(t, "ensure-empty")
	err := s.Write(context.Background(), func(tx core.WriteTx) error {
		return tx.EnsureTrack("   ")
	})
	if err == nil {
		t.Fatal("expected error for blank track name")
	}
}

func assertSecondaryIndexes(t *testing.T, db *sql.DB) {
	t.Helper()
	want := []string{
		"idx_posts_kind_active",
		"idx_posts_track_active",
		"idx_items_track_status",
	}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'index'`)
	if err != nil {
		t.Fatalf("query sqlite_master indexes: %v", err)
	}
	defer rows.Close()
	got := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index name: %v", err)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate indexes: %v", err)
	}
	for _, idx := range want {
		if !got[idx] {
			t.Errorf("missing expected secondary index %q", idx)
		}
	}
}

func TestMigrateCreatesIndexesOnExistingV2AndInspectIsReadOnly(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "existing-v2.db")

	// Create a fresh v2 DB at dbPath, then drop the 3 new indexes to simulate an older v2 DB.
	s1, err := Open(dbPath, OpenOptions{Name: "existing-v2", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open new v2: %v", err)
	}
	assertSecondaryIndexes(t, s1.reader)
	for _, idx := range []string{"idx_posts_kind_active", "idx_posts_track_active", "idx_items_track_status"} {
		if _, err := s1.writer.Exec("DROP INDEX " + idx); err != nil {
			_ = s1.Close()
			t.Fatalf("drop index %s: %v", idx, err)
		}
	}
	if err := s1.Close(); err != nil {
		t.Fatalf("close s1: %v", err)
	}

	// Inspect must remain strictly read-only and NOT recreate the dropped indexes.
	if _, err := Inspect(context.Background(), dbPath); err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	ro, err := sql.Open("sqlite", buildDSN(dbPath, url.Values{"mode": {"ro"}, "_pragma": {"query_only(1)"}}))
	if err != nil {
		t.Fatalf("open ro: %v", err)
	}
	var count int
	if err := ro.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name IN ('idx_posts_kind_active','idx_posts_track_active','idx_items_track_status')`).Scan(&count); err != nil {
		_ = ro.Close()
		t.Fatalf("count indexes after Inspect: %v", err)
	}
	_ = ro.Close()
	if count != 0 {
		t.Fatalf("Inspect modified DB and created %d indexes, want 0", count)
	}

	// Open (migrate) on existing v2 must recreate all 3 indexes idempotently without bumping version.
	s2, err := Open(dbPath, OpenOptions{CreateIfMissing: false})
	if err != nil {
		t.Fatalf("reopen v2: %v", err)
	}
	defer s2.Close()

	var version int
	if err := s2.reader.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != 2 {
		t.Fatalf("user_version = %d, want 2", version)
	}
	assertSecondaryIndexes(t, s2.reader)
}
