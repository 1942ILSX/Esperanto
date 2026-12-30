package sqlite

import (
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/1942ILSX/Esperanto/core"
)

// Older versions saved the result of each retryable write. Recover only the
// public fields of an exact event match. Receipts can contain an inherited
// Note and must never be presented as verbatim requests.
func recoverHistory(tx *sql.Tx, projectID string) error {
	rows, err := tx.Query(`SELECT e.seq, e.op, e.target, e.target_version, e.created_at, e.detail,
		r.request_id, r.result_json
		FROM request_receipts r JOIN events e ON e.seq = CASE
			WHEN json_valid(CAST(r.result_json AS TEXT))
			THEN json_extract(CAST(r.result_json AS TEXT), '$.latest') END
			AND e.created_at = r.created_at
		WHERE r.project_id = ? AND e.op IN ('respond','implement','verify','resolve','reopen','set_track')`, projectID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var ev core.Event
		var id string
		var raw []byte
		if err := rows.Scan(&ev.Seq, &ev.Op, &ev.Target, &ev.TargetVersion, &ev.CreatedAt, &ev.Detail, &id, &raw); err != nil {
			return err
		}
		var result core.Result
		if json.Unmarshal(raw, &result) != nil || result.Latest != ev.Seq ||
			result.Project.ID != projectID || result.RequestID != id || result.Replayed {
			continue
		}
		if c := recoveredChange(ev, result); c != nil {
			if err := saveChange(tx, ev.Seq, c); err != nil {
				return err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	// Native clients could also write without a request ID. Preserve the
	// remaining state before a new action replaces it. A snapshot records
	// what was visible at the time, not who originally supplied the note.
	for _, stmt := range []string{
		`INSERT OR IGNORE INTO event_changes
		 SELECT e.seq, json_object('snapshot',json('true'),'note',i.note,
			'post_id',CASE WHEN e.op='respond' THEN e.detail END,
			'evidence',CASE WHEN e.op='implement' THEN i.implemented_evidence END,
			'disposition',CASE WHEN e.op='resolve' THEN e.detail END,
			'reason',CASE WHEN e.op='reopen' THEN substr(e.detail,1,instr(e.detail||':',':')-1) END)
		 FROM items i JOIN events e ON e.seq = (
			SELECT max(seq) FROM events WHERE target=i.id AND op IN ('respond','implement','resolve','reopen'))
		 WHERE i.note != ''`,
		`INSERT OR IGNORE INTO event_changes
		 SELECT e.seq, json_object('snapshot',json('true'),'note',i.verified_note,'evidence',i.evidence_id)
		 FROM items i JOIN events e ON e.seq = (
			SELECT max(seq) FROM events WHERE target=i.id AND op='verify')
		 WHERE i.verified_at=e.created_at AND i.verified_by=e.actor AND i.evidence_id=e.detail`,
		`INSERT OR IGNORE INTO event_changes
		 SELECT max(e.seq), json_object('snapshot',json('true'),'headline',t.headline,'next_step',t.next_step,'state',t.state)
		 FROM tracks t JOIN events e ON e.target=t.name AND e.op='set_track' GROUP BY t.name`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func recoveredChange(ev core.Event, result core.Result) *core.Change {
	if ev.Op == core.OpSetTrack {
		for _, tr := range result.Tracks {
			if tr.Name == ev.Target {
				return &core.Change{Snapshot: true, Headline: tr.Headline, NextStep: tr.NextStep, State: tr.State}
			}
		}
		return nil
	}
	it := result.Item
	if it == nil || it.ID != ev.Target || it.Version != ev.TargetVersion || it.UpdatedAt != ev.CreatedAt {
		return nil
	}
	c := &core.Change{Snapshot: true, Note: it.Note}
	switch ev.Op {
	case core.OpRespond:
		c.PostID = ev.Detail
	case core.OpImplement:
		c.Evidence = it.ImplementedEvidence
	case core.OpVerify:
		c.Note = it.VerifiedNote
		c.Evidence = it.EvidenceID
	case core.OpResolve:
		c.Disposition = it.Disposition
	case core.OpReopen:
		c.Reason, _, _ = strings.Cut(ev.Detail, ":")
	}
	return c
}
