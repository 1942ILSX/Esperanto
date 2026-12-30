package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/1942ILSX/Esperanto/core"
)

const eventSelect = `SELECT e.seq, e.op, e.actor, e.target, e.target_version, e.created_at, e.detail, c.data
	FROM events e LEFT JOIN event_changes c ON c.seq = e.seq`

var _ core.HistoryReader = (*readTx)(nil)

func (r *readTx) ListHistory(target string, track bool, limit, offset int) ([]core.Event, int, error) {
	where := " WHERE e.target = ? AND e.op != 'set_track'"
	if track {
		where = " WHERE e.target = ? AND e.op = 'set_track'"
	}
	var total int
	if err := r.tx.QueryRow("SELECT count(*) FROM events e"+where, target).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count history: %w", err)
	}
	rows, err := r.tx.Query(eventSelect+where+" ORDER BY e.seq LIMIT ? OFFSET ?", target, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list history: %w", err)
	}
	defer rows.Close()
	events, err := scanEvents(rows)
	return events, total, err
}

func scanEvents(rows *sql.Rows) ([]core.Event, error) {
	var events []core.Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, rows.Err()
}

func scanEvent(row scanner) (core.Event, error) {
	var ev core.Event
	var data []byte
	if err := row.Scan(&ev.Seq, &ev.Op, &ev.Actor, &ev.Target, &ev.TargetVersion, &ev.CreatedAt, &ev.Detail, &data); err != nil {
		return core.Event{}, fmt.Errorf("scan event: %w", err)
	}
	if data != nil {
		ev.Change = &core.Change{}
		if err := json.Unmarshal(data, ev.Change); err != nil {
			return core.Event{}, fmt.Errorf("decode change for event %d: %w", ev.Seq, err)
		}
	}
	return ev, nil
}

func saveChange(tx *sql.Tx, seq int64, change *core.Change) error {
	data, err := json.Marshal(change)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO event_changes (seq, data) VALUES (?, ?)", seq, string(data)); err != nil {
		return fmt.Errorf("save change for event %d: %w", seq, err)
	}
	return nil
}

func hasHistory(tx *sql.Tx) (bool, error) {
	var exists bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='event_changes')`).Scan(&exists)
	return exists, err
}

// The extension leaves v2 tables and the cursor generation intact. Old
// readers can still open the project. Creation and recovery commit together.
func ensureHistory(tx *sql.Tx, projectID string) error {
	if exists, err := hasHistory(tx); err != nil || exists {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE event_changes (
		seq INTEGER PRIMARY KEY REFERENCES events(seq),
		data TEXT NOT NULL CHECK(json_valid(data) AND json_type(data) = 'object')
	)`); err != nil {
		return err
	}
	return recoverHistory(tx, projectID)
}
