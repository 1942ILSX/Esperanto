package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/1942ILSX/Esperanto/core"
)

// Tables are created lazily, inside the transaction that first enables a
// plugin. The plugin's data version is independent of PRAGMA user_version.
const pluginSchema = `
CREATE TABLE IF NOT EXISTS plugin_state (
 name TEXT PRIMARY KEY, version INTEGER NOT NULL CHECK(version>0),
 enabled INTEGER NOT NULL CHECK(enabled IN (0,1))
);
CREATE TABLE IF NOT EXISTS plugin_revisions (
 seq INTEGER PRIMARY KEY,
 plugin TEXT NOT NULL REFERENCES plugin_state(name),
 collection TEXT NOT NULL, id TEXT NOT NULL, version INTEGER NOT NULL CHECK(version>0),
 actor TEXT NOT NULL, created TEXT NOT NULL, data BLOB NOT NULL, body TEXT NOT NULL,
 track TEXT NOT NULL, tag TEXT NOT NULL, state TEXT NOT NULL, link TEXT NOT NULL, search TEXT NOT NULL,
 UNIQUE(plugin,collection,id,version)
);
CREATE INDEX IF NOT EXISTS plugin_by_link ON plugin_revisions(plugin,collection,link,seq);
CREATE INDEX IF NOT EXISTS plugin_by_track ON plugin_revisions(plugin,collection,track,seq);
CREATE INDEX IF NOT EXISTS plugin_by_seq ON plugin_revisions(plugin,collection,seq);
`

func (r *readTx) PluginStates() (map[string]core.PluginState, error) {
	var exists bool
	if err := r.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='plugin_state')").Scan(&exists); err != nil || !exists {
		return nil, err
	}
	rows, err := r.tx.Query("SELECT name,version,enabled FROM plugin_state")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := map[string]core.PluginState{}
	for rows.Next() {
		var name string
		var s core.PluginState
		if err := rows.Scan(&name, &s.Version, &s.Enabled); err != nil {
			return nil, err
		}
		states[name] = s
	}
	return states, rows.Err()
}

func (w *writeTx) SetPluginState(name string, s core.PluginState) error {
	if _, err := w.tx.Exec(pluginSchema); err != nil {
		return err
	}
	_, err := w.tx.Exec(`INSERT INTO plugin_state(name,version,enabled) VALUES(?,?,?)
 ON CONFLICT(name) DO UPDATE SET enabled=excluded.enabled`, name, s.Version, s.Enabled)
	return err
}

type records struct {
	tx     *sql.Tx
	plugin string
}

func (r *readTx) PluginReader(name string) core.PluginReader { return records{r.tx, name} }

type recordWriter struct{ records }

func (w *writeTx) PluginWriter(name string) core.PluginWriter {
	return recordWriter{records{w.tx, name}}
}

func (w recordWriter) NextID(collection, prefix string) (string, error) {
	var n int64
	err := w.tx.QueryRow(`SELECT count(*)+1 FROM plugin_revisions
 WHERE plugin=? AND collection=? AND version=1`, w.plugin, collection).Scan(&n)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%04d", prefix, n), nil
}

func (w recordWriter) Append(collection string, r core.PluginRecord) error {
	if collection == "" || r.ID == "" || !json.Valid(r.Data) || len(r.Data) > 64<<10 || len(r.Body) > 256<<10 {
		return &core.Error{Code: core.ErrInvalid, Message: "invalid plugin record or size"}
	}
	var current int
	if err := w.tx.QueryRow(`SELECT coalesce(max(version),0) FROM plugin_revisions
 WHERE plugin=? AND collection=? AND id=?`, w.plugin, collection, r.ID).Scan(&current); err != nil {
		return err
	}
	if r.Version != current+1 {
		return &core.Error{Code: core.ErrConflict, CurrentVersion: current, Message: "record changed; read the latest revision"}
	}
	_, err := w.tx.Exec(`INSERT INTO plugin_revisions
 (plugin,collection,id,version,actor,created,data,body,track,tag,state,link,search)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, w.plugin, collection, r.ID, r.Version, r.Actor, r.Time, []byte(r.Data), r.Body, r.Track, r.Tag, r.State, r.Link, strings.ToLower(r.Search))
	return err
}

const recordFields = "id,version,actor,created,data,track,tag,state,link"

func scanRecord(row interface{ Scan(...any) error }) (core.PluginRecord, error) {
	var r core.PluginRecord
	var data []byte
	err := row.Scan(&r.ID, &r.Version, &r.Actor, &r.Time, &data, &r.Track, &r.Tag, &r.State, &r.Link, &r.Body)
	r.Data = data
	return r, err
}

func (s records) Get(collection, id string, version int) (core.PluginRecord, bool, error) {
	q := "SELECT " + recordFields + ",body FROM plugin_revisions WHERE plugin=? AND collection=? AND id=?"
	args := []any{s.plugin, collection, id}
	if version != 0 {
		q += " AND version=?"
		args = append(args, version)
	}
	r, err := scanRecord(s.tx.QueryRow(q+" ORDER BY version DESC LIMIT 1", args...))
	if errors.Is(err, sql.ErrNoRows) {
		return core.PluginRecord{}, false, nil
	}
	return r, err == nil, err
}

func (s records) List(collection string, q core.PluginQuery) ([]core.PluginRecord, int, error) {
	if q.Limit < 0 || q.Limit > 200 || q.Offset < 0 {
		return nil, 0, &core.Error{Code: core.ErrInvalid, Message: "invalid plugin page"}
	}
	if q.Limit == 0 {
		q.Limit = 20
	}
	where := " FROM plugin_revisions p WHERE plugin=? AND collection=?"
	args := []any{s.plugin, collection}
	if !q.History {
		where += ` AND NOT EXISTS (SELECT 1 FROM plugin_revisions n WHERE n.plugin=p.plugin
   AND n.collection=p.collection AND n.id=p.id AND n.version>p.version)`
	}
	for _, f := range []struct{ col, value string }{{"id", q.ID}, {"track", q.Track}, {"tag", q.Tag}, {"state", q.State}, {"link", q.Link}} {
		if f.value != "" {
			where += " AND " + f.col + "=?"
			args = append(args, f.value)
		}
	}
	if q.Query != "" {
		where += " AND instr(search,?)>0"
		args = append(args, strings.ToLower(q.Query))
	}
	var total int
	if err := s.tx.QueryRow("SELECT count(*)"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.tx.Query("SELECT "+recordFields+",''"+where+" ORDER BY seq DESC LIMIT ? OFFSET ?", append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []core.PluginRecord
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}
