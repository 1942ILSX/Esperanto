package sqlite

import (
	"context"
	"database/sql"
)

// Inspection also runs on incomplete and unsupported schemas. Keep basic
// counts available when no event metadata can identify the implementation.
func inspectionItems(ctx context.Context, tx *sql.Tx) (string, error) {
	var available bool
	err := tx.QueryRowContext(ctx, `SELECT count(*) = 4 FROM pragma_table_info('events')
    WHERE name IN ('seq', 'target', 'op', 'target_version')`).Scan(&available)
	if err != nil {
		return "", err
	}
	if !available {
		return `(SELECT rowid, items.*, status AS current_status, verified AS current_verified,
     0 AS implementation_version, 0 AS verified_implementation_version FROM items)`, nil
	}
	return reviewItems, nil
}

// Use the event sequence, not wall time or evidence equality, to bind each
// check to the implementation the reviewer saw. Older writers allowed a new
// implementation after resolution. Project those items as open until someone
// resolves them again, preserving the original events and receipts. This also
// covers read-only export, doctor and backups without rewriting a project.
//
// idx_events_target orders each item's events by seq. SQLite can skip the
// version lookups in count queries and for items with no implementation.
const reviewItems = `(
	SELECT rowid, items.*,
		CASE WHEN implemented THEN COALESCE((
			SELECT target_version FROM events WHERE target=items.id AND op='implement'
			ORDER BY seq DESC LIMIT 1),0) ELSE 0 END AS implementation_version,
		CASE WHEN implemented AND verified_at != '' THEN COALESCE((
			SELECT target_version FROM events WHERE target=items.id AND op='implement'
			AND seq < (SELECT max(seq) FROM events WHERE target=items.id AND op='verify')
			ORDER BY seq DESC LIMIT 1),0) ELSE 0 END AS verified_implementation_version,
		CASE WHEN implemented AND verified AND (
			SELECT op FROM events WHERE target=items.id AND op IN ('implement','verify')
			ORDER BY seq DESC LIMIT 1)='implement' THEN 0 ELSE verified END AS current_verified,
		CASE WHEN implemented AND status='RESOLVED' AND (
			SELECT op FROM events WHERE target=items.id AND op IN ('implement','resolve')
			ORDER BY seq DESC LIMIT 1)='implement' THEN 'OPEN' ELSE status END AS current_status
	FROM items
) AS review_items`
