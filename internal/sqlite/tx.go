package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/1942ILSX/Esperanto/core"
)

// Most posts have no successor. In reply queries likely() lets SQLite
// look up the parent first, even on a new database without statistics.
// Otherwise each row of a post list can revisit every active post.
const postSelectCols = `
	p.id, p.author, p.created_at, p.title, p.summary, p.kind, p.track, p.body,
	p.parent_id, p.relation, p.supersedes, p.superseded_by, p.root_id, p.current_id,
	p.refs_json, p.version,
	(SELECT count(*) FROM posts r WHERE r.parent_id = p.id AND likely(r.superseded_by = ''))`

const itemSelectCols = `
	id, post_id, author, created_at, updated_at, track, kind, body,
	quote, anchor, recipient, claimant, current_status, response_id, response_ids_json,
	implemented, implemented_by, implemented_at, implemented_evidence,
	current_verified, evidence_id, evidence_ids_json, verified_by, verified_at, verified_note,
	disposition, note, resolved_by, resolved_at, version,
	implementation_version, verified_implementation_version, status`

type readTx struct {
	tx *sql.Tx
}

type writeTx struct {
	readTx
}

var (
	_ core.ReadTx  = (*readTx)(nil)
	_ core.WriteTx = (*writeTx)(nil)
)

func (r *readTx) Meta() (core.Meta, error) {
	var m core.Meta
	err := r.tx.QueryRow(
		`SELECT project_id, project_name, generation, cursor_secret, next_post_seq, next_item_seq
		 FROM project_meta WHERE id = 1`,
	).Scan(&m.Project.ID, &m.Project.Name, &m.Generation, &m.CursorSecret, &m.NextPostSeq, &m.NextItemSeq)
	if err != nil {
		return core.Meta{}, fmt.Errorf("read project_meta: %w", err)
	}
	return m, nil
}

func (r *readTx) GetPost(id string) (core.Post, bool, error) {
	row := r.tx.QueryRow(`SELECT `+postSelectCols+` FROM posts p WHERE p.id = ?`, id)
	p, err := scanPost(row)
	if errors.Is(err, sql.ErrNoRows) {
		return core.Post{}, false, nil
	}
	if err != nil {
		return core.Post{}, false, fmt.Errorf("get post %q: %w", id, err)
	}
	return p, true, nil
}

func (r *readTx) ListPosts(q core.PostQuery) ([]core.Post, int, error) {
	var conds []string
	var args []any
	if q.Track != "" {
		conds = append(conds, "p.track = ?")
		args = append(args, q.Track)
	}
	if q.Kind != "" {
		conds = append(conds, "p.kind = ?")
		args = append(args, q.Kind)
	}
	if q.Author != "" {
		conds = append(conds, "p.author = ?")
		args = append(args, q.Author)
	}
	if !q.IncludeHistory {
		conds = append(conds, "p.superseded_by = ''")
	}

	where := buildWhere(conds)

	var total int
	if err := r.tx.QueryRow(`SELECT count(*) FROM posts p`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count posts: %w", err)
	}

	querySQL := `SELECT ` + postSelectCols + ` FROM posts p` + where + ` ORDER BY p.rowid DESC`
	querySQL, pageArgs := appendPagination(querySQL, args, q.Limit, q.Offset)

	rows, err := r.tx.Query(querySQL, pageArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list posts: %w", err)
	}
	defer rows.Close()

	posts, err := scanPosts(rows)
	if err != nil {
		return nil, 0, fmt.Errorf("scan posts: %w", err)
	}
	return posts, total, nil
}

func (r *readTx) ReplyCount(postID string) (int, error) {
	var n int
	if err := r.tx.QueryRow(`SELECT count(*) FROM posts WHERE parent_id = ? AND likely(superseded_by = '')`, postID).Scan(&n); err != nil {
		return 0, fmt.Errorf("reply count for %q: %w", postID, err)
	}
	return n, nil
}

func (r *readTx) ListReplies(parentID string, includeHistory bool, limit int) ([]core.Post, error) {
	querySQL := `SELECT ` + postSelectCols + ` FROM posts p WHERE p.parent_id = ?`
	if !includeHistory {
		querySQL += ` AND likely(p.superseded_by = '')`
	}
	querySQL += ` ORDER BY p.rowid ASC`
	args := []any{parentID}
	if limit > 0 {
		querySQL += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := r.tx.Query(querySQL, args...)
	if err != nil {
		return nil, fmt.Errorf("list replies for %q: %w", parentID, err)
	}
	defer rows.Close()

	posts, err := scanPosts(rows)
	if err != nil {
		return nil, fmt.Errorf("scan replies for %q: %w", parentID, err)
	}
	return posts, nil
}

func (r *readTx) ListLineage(rootID string) ([]core.Post, error) {
	rows, err := r.tx.Query(
		`SELECT `+postSelectCols+` FROM posts p WHERE p.root_id = ? ORDER BY p.rowid ASC`,
		rootID,
	)
	if err != nil {
		return nil, fmt.Errorf("list lineage for %q: %w", rootID, err)
	}
	defer rows.Close()

	posts, err := scanPosts(rows)
	if err != nil {
		return nil, fmt.Errorf("scan lineage for %q: %w", rootID, err)
	}
	return posts, nil
}

func (r *readTx) ListRelations(postID string) ([]core.Relation, error) {
	rows, err := r.tx.Query(
		`SELECT from_id, to_id, kind, created_at
		 FROM relations
		 WHERE from_id = ? OR to_id = ?
		 ORDER BY created_at, from_id, to_id, kind`,
		postID, postID,
	)
	if err != nil {
		return nil, fmt.Errorf("list relations for %q: %w", postID, err)
	}
	defer rows.Close()

	var rels []core.Relation
	for rows.Next() {
		var rel core.Relation
		if err := rows.Scan(&rel.FromID, &rel.ToID, &rel.Kind, &rel.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan relation: %w", err)
		}
		rels = append(rels, rel)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate relations: %w", err)
	}
	return rels, nil
}

func (r *readTx) GetItem(id string) (core.Item, bool, error) {
	row := r.tx.QueryRow(`SELECT `+itemSelectCols+` FROM `+reviewItems+` WHERE id = ?`, id)
	item, err := scanItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return core.Item{}, false, nil
	}
	if err != nil {
		return core.Item{}, false, fmt.Errorf("get item %q: %w", id, err)
	}
	return item, true, nil
}

func (r *readTx) ListItems(q core.ItemQuery) ([]core.Item, int, error) {
	var conds []string
	var args []any
	if q.PostID != "" {
		conds = append(conds, "post_id = ?")
		args = append(args, q.PostID)
	}
	if q.Track != "" {
		conds = append(conds, "track = ?")
		args = append(args, q.Track)
	}
	if q.Status != "" {
		conds = append(conds, "current_status = ?")
		args = append(args, q.Status)
	}
	if q.Recipient != "" {
		conds = append(conds, "recipient = ?")
		args = append(args, q.Recipient)
	}
	if q.Claimant != "" {
		conds = append(conds, "claimant = ? AND current_status = status")
		args = append(args, q.Claimant)
	}
	if q.Author != "" {
		conds = append(conds, "author = ?")
		args = append(args, q.Author)
	}
	if q.OpenOnly {
		conds = append(conds, "current_status != ?")
		args = append(args, core.StatusResolved)
	}
	if q.UnverifiedOnly {
		conds = append(conds, "current_verified = 0")
	}

	where := buildWhere(conds)

	var total int
	if err := r.tx.QueryRow(`SELECT count(*) FROM `+reviewItems+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count items: %w", err)
	}

	querySQL := `SELECT ` + itemSelectCols + ` FROM ` + reviewItems + where + ` ORDER BY rowid ASC`
	querySQL, pageArgs := appendPagination(querySQL, args, q.Limit, q.Offset)

	rows, err := r.tx.Query(querySQL, pageArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list items: %w", err)
	}
	defer rows.Close()

	var items []core.Item
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan item: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate items: %w", err)
	}
	return items, total, nil
}

func (r *readTx) ListTracks() ([]core.Track, error) {
	return r.listTracks(reviewItems)
}

func (r *readTx) listTracks(items string) ([]core.Track, error) {
	rows, err := r.tx.Query(
		`WITH post_stats(track, active_count) AS MATERIALIZED (
			SELECT track, COUNT(CASE WHEN superseded_by = '' THEN 1 END)
			FROM posts
			WHERE track != ''
			GROUP BY track
		),
		item_stats(track, open_count) AS MATERIALIZED (
			SELECT track, COUNT(CASE WHEN current_status != ? THEN 1 END)
			FROM `+items+`
			WHERE track != ''
			GROUP BY track
		),
		all_tracks(name) AS (
			SELECT name FROM tracks WHERE name != ''
			UNION
			SELECT track FROM post_stats
			UNION
			SELECT track FROM item_stats
		)
		SELECT
			a.name,
			COALESCE(t.headline, ''),
			COALESCE(t.next_step, ''),
			COALESCE(t.state, ''),
			COALESCE(ps.active_count, 0),
			COALESCE(ist.open_count, 0)
		FROM all_tracks a
		LEFT JOIN tracks t ON t.name = a.name
		LEFT JOIN post_stats ps ON ps.track = a.name
		LEFT JOIN item_stats ist ON ist.track = a.name
		ORDER BY a.name ASC`,
		core.StatusResolved,
	)
	if err != nil {
		return nil, fmt.Errorf("list tracks: %w", err)
	}
	defer rows.Close()

	var tracks []core.Track
	for rows.Next() {
		var tr core.Track
		if err := rows.Scan(&tr.Name, &tr.Headline, &tr.NextStep, &tr.State, &tr.Count, &tr.OpenItems); err != nil {
			return nil, fmt.Errorf("scan track: %w", err)
		}
		tracks = append(tracks, tr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate tracks: %w", err)
	}
	return tracks, nil
}

func (r *readTx) ListEventsSince(afterSeq int64, limit int) ([]core.Event, int64, error) {
	latest, err := r.LatestEventSeq()
	if err != nil {
		return nil, 0, err
	}

	querySQL := eventSelect + ` WHERE e.seq > ? ORDER BY e.seq`
	args := []any{afterSeq}
	if limit > 0 {
		querySQL += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := r.tx.Query(querySQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list events since %d: %w", afterSeq, err)
	}
	defer rows.Close()

	events, err := scanEvents(rows)
	return events, latest, err
}

func (r *readTx) LatestEventSeq() (int64, error) {
	var latest int64
	if err := r.tx.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&latest); err != nil {
		return 0, fmt.Errorf("latest event seq: %w", err)
	}
	return latest, nil
}

func (r *readTx) GetConsumerAck(consumerKey, filterHash string) (core.ConsumerState, bool, error) {
	var st core.ConsumerState
	err := r.tx.QueryRow(
		`SELECT consumer_key, filter_hash, generation, acked_seq, updated_at
		 FROM consumers
		 WHERE consumer_key = ? AND filter_hash = ?`,
		consumerKey, filterHash,
	).Scan(&st.ConsumerKey, &st.FilterHash, &st.Generation, &st.AckedSeq, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return core.ConsumerState{}, false, nil
	}
	if err != nil {
		return core.ConsumerState{}, false, fmt.Errorf("get consumer ack: %w", err)
	}
	return st, true, nil
}

func (w *writeTx) NextPostID() (string, int64, error) {
	var seq int64
	err := w.tx.QueryRow(
		`UPDATE project_meta
		 SET next_post_seq = next_post_seq + 1
		 WHERE id = 1
		 RETURNING next_post_seq - 1`,
	).Scan(&seq)
	if err != nil {
		return "", 0, fmt.Errorf("allocate next post id: %w", err)
	}
	return fmt.Sprintf("P%04d", seq), seq, nil
}

func (w *writeTx) NextItemID() (string, int64, error) {
	var seq int64
	err := w.tx.QueryRow(
		`UPDATE project_meta
		 SET next_item_seq = next_item_seq + 1
		 WHERE id = 1
		 RETURNING next_item_seq - 1`,
	).Scan(&seq)
	if err != nil {
		return "", 0, fmt.Errorf("allocate next item id: %w", err)
	}
	return fmt.Sprintf("I%03d", seq), seq, nil
}

func (w *writeTx) GetReceipt(projectID, identity, requestID string) (core.Receipt, bool, error) {
	var rc core.Receipt
	err := w.tx.QueryRow(
		`SELECT project_id, identity, request_id, request_hash, result_json, created_at
		 FROM request_receipts
		 WHERE project_id = ? AND identity = ? AND request_id = ?`,
		projectID, identity, requestID,
	).Scan(&rc.ProjectID, &rc.Identity, &rc.RequestID, &rc.RequestHash, &rc.ResultJSON, &rc.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return core.Receipt{}, false, nil
	}
	if err != nil {
		return core.Receipt{}, false, fmt.Errorf("get receipt: %w", err)
	}
	return rc, true, nil
}

func (w *writeTx) SaveReceipt(rc core.Receipt) error {
	_, err := w.tx.Exec(
		`INSERT INTO request_receipts (project_id, identity, request_id, request_hash, result_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		rc.ProjectID, rc.Identity, rc.RequestID, rc.RequestHash, rc.ResultJSON, rc.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("save receipt: %w", err)
	}
	return nil
}

func (w *writeTx) InsertPost(p core.Post) error {
	refsJSON, err := encodeStringSlice(p.Refs)
	if err != nil {
		return fmt.Errorf("encode post refs: %w", err)
	}
	version := p.Version
	if version <= 0 {
		version = 1
	}
	if _, err := w.tx.Exec(
		`INSERT INTO posts (
			id, author, created_at, title, summary, kind, track, body,
			parent_id, relation, supersedes, superseded_by, root_id, current_id,
			refs_json, version
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Author, p.CreatedAt, p.Title, p.Summary, p.Kind, p.Track, p.Body,
		p.ParentID, p.Relation, p.Supersedes, p.SupersededBy, p.RootID, p.CurrentID,
		refsJSON, version,
	); err != nil {
		return fmt.Errorf("insert post %q: %w", p.ID, err)
	}

	if _, err := w.tx.Exec(
		`INSERT INTO posts_fts (post_id, title, summary, body, refs)
		 VALUES (?, ?, ?, ?, ?)`,
		p.ID, p.Title, p.Summary, p.Body, strings.Join(p.Refs, "\n"),
	); err != nil {
		return fmt.Errorf("index post %q in FTS: %w", p.ID, err)
	}
	return nil
}

func (w *writeTx) UpdatePostSupersede(targetID, rootID, newID string) error {
	res, err := w.tx.Exec(`UPDATE posts SET superseded_by = ? WHERE id = ?`, newID, targetID)
	if err != nil {
		return fmt.Errorf("mark post %q superseded by %q: %w", targetID, newID, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("post %q not found", targetID)
	}
	if _, err := w.tx.Exec(`UPDATE posts SET current_id = ? WHERE root_id = ?`, newID, rootID); err != nil {
		return fmt.Errorf("update current_id for lineage %q: %w", rootID, err)
	}
	return nil
}

func (w *writeTx) InsertRelation(rel core.Relation) error {
	_, err := w.tx.Exec(
		`INSERT INTO relations (from_id, to_id, kind, created_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(from_id, to_id, kind) DO NOTHING`,
		rel.FromID, rel.ToID, rel.Kind, rel.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert relation %s->%s (%s): %w", rel.FromID, rel.ToID, rel.Kind, err)
	}
	return nil
}

func (w *writeTx) InsertItem(item core.Item) error {
	respJSON, err := encodeStringSlice(item.ResponseIDs)
	if err != nil {
		return fmt.Errorf("encode item response_ids: %w", err)
	}
	evidJSON, err := encodeStringSlice(item.EvidenceIDs)
	if err != nil {
		return fmt.Errorf("encode item evidence_ids: %w", err)
	}
	version := item.Version
	if version <= 0 {
		version = 1
	}
	_, err = w.tx.Exec(
		`INSERT INTO items (
			id, post_id, author, created_at, updated_at, track, kind, body,
			quote, anchor, recipient, claimant, status, response_id, response_ids_json,
			implemented, implemented_by, implemented_at, implemented_evidence,
			verified, evidence_id, evidence_ids_json, verified_by, verified_at, verified_note,
			disposition, note, resolved_by, resolved_at, version
		) VALUES (
			?, ?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?
		)`,
		item.ID, item.PostID, item.Author, item.CreatedAt, item.UpdatedAt, item.Track, item.Kind, item.Body,
		item.Quote, item.Anchor, item.Recipient, item.Claimant, item.Status, item.ResponseID, respJSON,
		boolToInt(item.Implemented), item.ImplementedBy, item.ImplementedAt, item.ImplementedEvidence,
		boolToInt(item.Verified), item.EvidenceID, evidJSON, item.VerifiedBy, item.VerifiedAt, item.VerifiedNote,
		item.Disposition, item.Note, item.ResolvedBy, item.ResolvedAt, version,
	)
	if err != nil {
		return fmt.Errorf("insert item %q: %w", item.ID, err)
	}
	return nil
}

func (w *writeTx) UpdateItem(item core.Item) error {
	respJSON, err := encodeStringSlice(item.ResponseIDs)
	if err != nil {
		return fmt.Errorf("encode item response_ids: %w", err)
	}
	evidJSON, err := encodeStringSlice(item.EvidenceIDs)
	if err != nil {
		return fmt.Errorf("encode item evidence_ids: %w", err)
	}
	res, err := w.tx.Exec(
		`UPDATE items SET
			post_id = ?, author = ?, created_at = ?, updated_at = ?, track = ?, kind = ?, body = ?,
			quote = ?, anchor = ?, recipient = ?, claimant = ?, status = ?, response_id = ?, response_ids_json = ?,
			implemented = ?, implemented_by = ?, implemented_at = ?, implemented_evidence = ?,
			verified = ?, evidence_id = ?, evidence_ids_json = ?, verified_by = ?, verified_at = ?, verified_note = ?,
			disposition = ?, note = ?, resolved_by = ?, resolved_at = ?, version = ?
		 WHERE id = ?`,
		item.PostID, item.Author, item.CreatedAt, item.UpdatedAt, item.Track, item.Kind, item.Body,
		item.Quote, item.Anchor, item.Recipient, item.Claimant, item.Status, item.ResponseID, respJSON,
		boolToInt(item.Implemented), item.ImplementedBy, item.ImplementedAt, item.ImplementedEvidence,
		boolToInt(item.Verified), item.EvidenceID, evidJSON, item.VerifiedBy, item.VerifiedAt, item.VerifiedNote,
		item.Disposition, item.Note, item.ResolvedBy, item.ResolvedAt, item.Version,
		item.ID,
	)
	if err != nil {
		return fmt.Errorf("update item %q: %w", item.ID, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("item %q not found", item.ID)
	}
	return nil
}

func (w *writeTx) EnsureTrack(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("track name must not be empty")
	}
	_, err := w.tx.Exec(
		`INSERT INTO tracks (name) VALUES (?) ON CONFLICT(name) DO NOTHING`,
		name,
	)
	if err != nil {
		return fmt.Errorf("ensure track %q: %w", name, err)
	}
	return nil
}

func (w *writeTx) UpsertTrack(t core.Track) error {
	if strings.TrimSpace(t.Name) == "" {
		return errors.New("track name must not be empty")
	}
	_, err := w.tx.Exec(
		`INSERT INTO tracks (name, headline, next_step, state)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(name) DO UPDATE SET
			headline = excluded.headline,
			next_step = excluded.next_step,
			state = excluded.state`,
		t.Name, t.Headline, t.NextStep, t.State,
	)
	if err != nil {
		return fmt.Errorf("upsert track %q: %w", t.Name, err)
	}
	return nil
}

func (w *writeTx) AppendEvent(ev core.Event) (int64, error) {
	res, err := w.tx.Exec(
		`INSERT INTO events (op, actor, target, target_version, created_at, detail)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		ev.Op, ev.Actor, ev.Target, ev.TargetVersion, ev.CreatedAt, ev.Detail,
	)
	if err != nil {
		return 0, fmt.Errorf("append event %q: %w", ev.Op, err)
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("read appended event seq: %w", err)
	}
	if ev.Change != nil {
		if err := saveChange(w.tx, seq, ev.Change); err != nil {
			return 0, err
		}
	}
	return seq, nil
}

func (w *writeTx) SaveConsumerAck(state core.ConsumerState) error {
	_, err := w.tx.Exec(
		`INSERT INTO consumers (consumer_key, filter_hash, generation, acked_seq, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(consumer_key, filter_hash) DO UPDATE SET
			generation = excluded.generation,
			acked_seq = excluded.acked_seq,
			updated_at = excluded.updated_at`,
		state.ConsumerKey, state.FilterHash, state.Generation, state.AckedSeq, state.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("save consumer ack: %w", err)
	}
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanPost(s scanner) (core.Post, error) {
	var p core.Post
	var refsJSON string
	err := s.Scan(
		&p.ID, &p.Author, &p.CreatedAt, &p.Title, &p.Summary, &p.Kind, &p.Track, &p.Body,
		&p.ParentID, &p.Relation, &p.Supersedes, &p.SupersededBy, &p.RootID, &p.CurrentID,
		&refsJSON, &p.Version, &p.Replies,
	)
	if err != nil {
		return core.Post{}, err
	}
	refs, err := decodeStringSlice(refsJSON)
	if err != nil {
		return core.Post{}, fmt.Errorf("decode post refs: %w", err)
	}
	p.Refs = refs
	return p, nil
}

func scanPosts(rows *sql.Rows) ([]core.Post, error) {
	var posts []core.Post
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return nil, err
		}
		posts = append(posts, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return posts, nil
}

func scanItem(s scanner) (core.Item, error) {
	var item core.Item
	var storedStatus string
	var respJSON, evidJSON string
	var implemented, verified int
	err := s.Scan(
		&item.ID, &item.PostID, &item.Author, &item.CreatedAt, &item.UpdatedAt, &item.Track, &item.Kind, &item.Body,
		&item.Quote, &item.Anchor, &item.Recipient, &item.Claimant, &item.Status, &item.ResponseID, &respJSON,
		&implemented, &item.ImplementedBy, &item.ImplementedAt, &item.ImplementedEvidence,
		&verified, &item.EvidenceID, &evidJSON, &item.VerifiedBy, &item.VerifiedAt, &item.VerifiedNote,
		&item.Disposition, &item.Note, &item.ResolvedBy, &item.ResolvedAt, &item.Version,
		&item.ImplementationVersion, &item.VerifiedImplementationVersion, &storedStatus,
	)
	if err != nil {
		return core.Item{}, err
	}
	item.Implemented = implemented != 0
	item.Verified = verified != 0
	if storedStatus != item.Status {
		item.Claimant, item.Disposition, item.ResolvedBy, item.ResolvedAt = "", "", "", ""
	}
	if item.ResponseIDs, err = decodeStringSlice(respJSON); err != nil {
		return core.Item{}, fmt.Errorf("decode item response_ids: %w", err)
	}
	if item.EvidenceIDs, err = decodeStringSlice(evidJSON); err != nil {
		return core.Item{}, fmt.Errorf("decode item evidence_ids: %w", err)
	}
	if item.HasPriorVerification() {
		item.VerificationKind = core.VerificationOrdinary
	}
	return item, nil
}

func encodeStringSlice(vals []string) (string, error) {
	if len(vals) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(vals)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeStringSlice(raw string) ([]string, error) {
	if raw == "" || raw == "[]" || raw == "null" {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func buildWhere(conds []string) string {
	if len(conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(conds, " AND ")
}

func appendPagination(querySQL string, args []any, limit, offset int) (string, []any) {
	if limit > 0 {
		querySQL += " LIMIT ? OFFSET ?"
		args = append(args, limit, max(offset, 0))
	} else if offset > 0 {
		querySQL += " LIMIT -1 OFFSET ?"
		args = append(args, offset)
	}
	return querySQL, args
}
