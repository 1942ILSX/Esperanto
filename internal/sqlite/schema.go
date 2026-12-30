package sqlite

import (
	"crypto/rand"
	"database/sql"
	"fmt"

	"github.com/1942ILSX/Esperanto/core"
)

const currentSchemaVersion = 2

var schemaV2Statements = []string{
	`CREATE TABLE IF NOT EXISTS project_meta (
		id INTEGER PRIMARY KEY CHECK(id=1),
		project_id TEXT NOT NULL,
		project_name TEXT NOT NULL,
		generation TEXT NOT NULL,
		cursor_secret TEXT NOT NULL,
		next_post_seq INTEGER NOT NULL,
		next_item_seq INTEGER NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS tracks (
		name TEXT PRIMARY KEY,
		headline TEXT NOT NULL DEFAULT '',
		next_step TEXT NOT NULL DEFAULT '',
		state TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE TABLE IF NOT EXISTS posts (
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
	`CREATE TABLE IF NOT EXISTS relations (
		from_id TEXT NOT NULL,
		to_id TEXT NOT NULL,
		kind TEXT NOT NULL,
		created_at TEXT NOT NULL,
		PRIMARY KEY(from_id, to_id, kind),
		FOREIGN KEY(from_id) REFERENCES posts(id),
		FOREIGN KEY(to_id) REFERENCES posts(id)
	)`,
	`CREATE TABLE IF NOT EXISTS items (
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
	`CREATE TABLE IF NOT EXISTS events (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		op TEXT NOT NULL,
		actor TEXT NOT NULL,
		target TEXT NOT NULL,
		target_version INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		detail TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE TABLE IF NOT EXISTS request_receipts (
		project_id TEXT NOT NULL,
		identity TEXT NOT NULL,
		request_id TEXT NOT NULL,
		request_hash TEXT NOT NULL,
		result_json BLOB NOT NULL,
		created_at TEXT NOT NULL,
		PRIMARY KEY(project_id, identity, request_id)
	)`,
	`CREATE TABLE IF NOT EXISTS consumers (
		consumer_key TEXT NOT NULL,
		filter_hash TEXT NOT NULL,
		generation TEXT NOT NULL,
		acked_seq INTEGER NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY(consumer_key, filter_hash)
	)`,
	`CREATE VIRTUAL TABLE IF NOT EXISTS posts_fts USING fts5(
		post_id UNINDEXED,
		title,
		summary,
		body,
		refs,
		tokenize='trigram'
	)`,
	// In SQLite rowid tables, every secondary index implicitly ends with rowid.
	`CREATE INDEX IF NOT EXISTS idx_posts_track ON posts(track)`,
	`CREATE INDEX IF NOT EXISTS idx_posts_parent_id ON posts(parent_id)`,
	`CREATE INDEX IF NOT EXISTS idx_posts_root_id ON posts(root_id)`,
	`CREATE INDEX IF NOT EXISTS idx_posts_superseded_by ON posts(superseded_by)`,
	`CREATE INDEX IF NOT EXISTS idx_relations_to_id_kind ON relations(to_id, kind)`,
	`CREATE INDEX IF NOT EXISTS idx_items_post_id ON items(post_id)`,
	`CREATE INDEX IF NOT EXISTS idx_items_status_recipient ON items(status, recipient)`,
	`CREATE INDEX IF NOT EXISTS idx_events_target ON events(target)`,
}

var schemaV2Indexes = []string{
	`CREATE INDEX IF NOT EXISTS idx_posts_kind_active ON posts(kind, superseded_by)`,
	`CREATE INDEX IF NOT EXISTS idx_posts_track_active ON posts(track, superseded_by)`,
	`CREATE INDEX IF NOT EXISTS idx_items_track_status ON items(track, status)`,
}

func migrate(db *sql.DB, defaultName string) (core.Project, error) {
	tx, err := db.Begin()
	if err != nil {
		return core.Project{}, fmt.Errorf("begin migration tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return core.Project{}, fmt.Errorf("read user_version: %w", err)
	}
	if version < 0 || version > currentSchemaVersion {
		return core.Project{}, fmt.Errorf("unsupported schema version %d (expected 0..%d)", version, currentSchemaVersion)
	}

	switch version {
	case 0:
		for _, stmt := range schemaV2Statements {
			if _, err := tx.Exec(stmt); err != nil {
				return core.Project{}, fmt.Errorf("exec schema statement: %w", err)
			}
		}
		projectID := rand.Text()
		generation := rand.Text()
		cursorSecret := rand.Text()
		if _, err := tx.Exec(
			`INSERT INTO project_meta (id, project_id, project_name, generation, cursor_secret, next_post_seq, next_item_seq)
			 VALUES (1, ?, ?, ?, ?, 1, 1)
			 ON CONFLICT(id) DO NOTHING`,
			projectID, defaultName, generation, cursorSecret,
		); err != nil {
			return core.Project{}, fmt.Errorf("init project_meta: %w", err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", currentSchemaVersion)); err != nil {
			return core.Project{}, fmt.Errorf("set user_version: %w", err)
		}

	case 1:
		if _, err := tx.Exec(`ALTER TABLE project_meta ADD COLUMN cursor_secret TEXT NOT NULL DEFAULT ''`); err != nil {
			return core.Project{}, fmt.Errorf("add cursor_secret column: %w", err)
		}
		if _, err := tx.Exec(`UPDATE project_meta SET cursor_secret = ? WHERE id = 1`, rand.Text()); err != nil {
			return core.Project{}, fmt.Errorf("populate cursor_secret: %w", err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", currentSchemaVersion)); err != nil {
			return core.Project{}, fmt.Errorf("set user_version: %w", err)
		}
	}

	for _, stmt := range schemaV2Indexes {
		if _, err := tx.Exec(stmt); err != nil {
			return core.Project{}, fmt.Errorf("ensure secondary index: %w", err)
		}
	}

	var proj core.Project
	if err := tx.QueryRow("SELECT project_id, project_name FROM project_meta WHERE id = 1").Scan(&proj.ID, &proj.Name); err != nil {
		return core.Project{}, fmt.Errorf("read project_meta: %w", err)
	}
	if err := ensureHistory(tx, proj.ID); err != nil {
		return core.Project{}, fmt.Errorf("initialize history: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return core.Project{}, fmt.Errorf("commit migration tx: %w", err)
	}
	return proj, nil
}
