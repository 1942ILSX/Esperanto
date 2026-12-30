package sqlite

import (
	"context"
	"database/sql"
	"fmt"
)

// Stream only actions with saved changes. There is no need to walk every
// post event or hold the project's history in memory.
func streamMarkdownHistory(ctx context.Context, tx *sql.Tx, bw *errWriter) error {
	if ok, err := hasHistory(tx); err != nil || !ok {
		return err
	}
	var anyChanges bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM event_changes)").Scan(&anyChanges); err != nil || !anyChanges {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.seq, e.op, e.actor, e.target, e.target_version, e.created_at, e.detail, c.data
		FROM event_changes c JOIN events e ON e.seq = c.seq ORDER BY c.seq`)
	if err != nil {
		return fmt.Errorf("query history for export: %w", err)
	}
	defer rows.Close()
	bw.printf("## Review and track history\n\n")
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return err
		}
		c := ev.Change
		bw.printf("### #%d %s · %s\n\n", ev.Seq, escapeInlineHeading(ev.Target), escapeInlineHeading(ev.Op))
		bw.printf("- %s · %s\n", escapeInlineHeading(ev.Actor), escapeInlineHeading(ev.CreatedAt))
		if ev.TargetVersion > 0 {
			bw.printf("- Version: %d\n", ev.TargetVersion)
		}
		if c.Snapshot {
			bw.printf("- Recovered snapshot. Notes may carry over from earlier actions.\n")
		}
		if detail := ev.ActionDetail(); detail != "" {
			bw.printf("- %s\n", escapeInlineHeading(detail))
		}
		bw.printf("\n")
		if c.Note != "" {
			writeFencedBlock(bw, c.Note)
		}
		if bw.err != nil {
			return bw.err
		}
	}
	return rows.Err()
}
