// Package research implements the optional, project-scoped Research
// Enhancement plugin. It has no filesystem or network dependencies.
package research

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/core"
)

// Name identifies this plugin in manifests and API responses.
const Name = "research"

// New returns a stateless plugin. Every read uses the caller's snapshot and
// every mutation shares the project's receipt transaction.
func New() core.Plugin {
	return core.Plugin{
		Manifest: core.PluginManifest{
			Name: Name, Title: "Research Enhancement", Version: 1,
			Reads: []string{"ref.list", "ref.show", "ref.history", "ref.used",
				"baseline.list", "baseline.show", "baseline.history",
				"ledger.list", "ledger.search", "ledger.show", "ledger.history", "profile.show", "profile.history"},
			Writes: []string{"ref.add", "ref.revise", "ref.check",
				"baseline.add", "baseline.select", "baseline.clear",
				"ledger.add", "ledger.revise", "ledger.reopen", "profile.set"},
			Attachments: []string{"ref.cite"},
		},
		Read: read, Write: write, Preview: preview,
	}
}

func read(v core.PluginView, c core.PluginCall) (any, error) {
	var q Query
	if err := decode(c.Input, &q); err != nil {
		return nil, err
	}
	if q.Limit < 0 || q.Limit > 100 || q.Offset < 0 {
		return nil, invalid("use limit 1–100 and non-negative offset")
	}
	if q.Limit == 0 {
		q.Limit = 20
	}
	if err := validateText(4096, q.ID, q.Query, q.Topic, q.Track, q.State, q.Scope, q.Verdict); err != nil {
		return nil, err
	}
	if strings.HasPrefix(c.Action, "baseline.") {
		return readBaseline(v, c.Action, q)
	}
	if strings.HasPrefix(c.Action, "ledger.") || strings.HasPrefix(c.Action, "profile.") {
		return readLedger(v, c.Action, q)
	}
	return readCards(v.Records, c.Action, q)
}

func write(e core.PluginEdit, c core.PluginCall) (any, error) {
	if c.Action == "ref.cite" {
		return cite(e, c.Input)
	}
	if strings.HasPrefix(c.Action, "baseline.") {
		return writeBaseline(e, c)
	}
	if strings.HasPrefix(c.Action, "ledger.") || strings.HasPrefix(c.Action, "profile.") {
		return writeLedger(e, c)
	}
	return writeCard(e, c)
}

func preview(v core.PluginView, req core.Request, res core.Result) (any, error) {
	if req.Op == core.OpBrief {
		values := map[string]any{}
		baseline, err := baselineOverview(v, req.Track)
		if err != nil {
			return nil, err
		}
		if baseline != nil {
			values["baselines"] = baseline
		}
		ledger, err := ledgerOverview(v, req.Track)
		if err != nil {
			return nil, err
		}
		if ledger != nil {
			values["ledger"] = ledger
		}
		profile, err := profileOverview(v, req.Track)
		if err != nil {
			return nil, err
		}
		if profile != nil {
			values["profile"] = profile
		}
		if len(values) == 0 {
			return nil, nil
		}
		return values, nil
	}
	if req.Op == core.OpShow && res.Post != nil {
		page, err := citationsFor(v.Records, core.PluginQuery{Tag: res.Post.ID, Limit: 50})
		if err != nil || page.Total == 0 {
			return nil, err
		}
		return page, nil
	}
	return nil, nil
}

func invalid(format string, args ...any) error {
	return &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf(format, args...)}
}

func conflict(version int) error {
	return &core.Error{Code: core.ErrConflict, CurrentVersion: version, Message: "research record changed, reload it before editing"}
}

func missing(id string) error {
	return &core.Error{Code: core.ErrNotFound, Message: "research record not found: " + id}
}

func decode(data json.RawMessage, dst any) error {
	if len(data) == 0 {
		data = json.RawMessage("{}")
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' {
		return invalid("plugin input must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return invalid("invalid research input: %v", err)
	}
	return nil
}

func validateText(maxBytes int, values ...string) error {
	for _, v := range values {
		if len(v) > maxBytes || strings.ContainsRune(v, 0) || !utf8.ValidString(v) {
			return invalid("invalid text or field exceeds %d bytes", maxBytes)
		}
	}
	return nil
}

// Revision identifies the saved revision, including who recorded it.
type Revision struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	Actor   string `json:"actor"`
	Time    string `json:"time"`
}

func revision(r core.PluginRecord) Revision { return Revision{r.ID, r.Version, r.Actor, r.Time} }

// Query is the common paging and search input for research reads.
type Query struct {
	Scope   string `json:"scope,omitempty"`
	Verdict string `json:"verdict,omitempty"`
	ID      string `json:"id,omitempty"`
	Track   string `json:"track,omitempty"`
	Topic   string `json:"topic,omitempty"`
	Query   string `json:"query,omitempty"`
	State   string `json:"state,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	Offset  int    `json:"offset,omitempty"`
}

func (q Query) records() core.PluginQuery {
	return core.PluginQuery{Track: q.Track, Tag: q.Topic, State: q.State, Query: q.Query, Limit: q.Limit, Offset: q.Offset}
}

// Page contains index entries only. Request one ID to read full text.
type Page[T any] struct {
	Entries []T  `json:"entries"`
	Total   int  `json:"total"`
	Offset  int  `json:"offset"`
	More    bool `json:"more"`
}

func list[T any](store core.PluginReader, collection string, q core.PluginQuery, convert func(core.PluginRecord) (T, error)) (Page[T], error) {
	rows, n, err := store.List(collection, q)
	if err != nil {
		return Page[T]{}, err
	}
	page := Page[T]{Entries: make([]T, 0, len(rows)), Total: n, Offset: q.Offset, More: q.Offset+len(rows) < n}
	for _, r := range rows {
		entry, err := convert(r)
		if err != nil {
			return Page[T]{}, err
		}
		page.Entries = append(page.Entries, entry)
	}
	return page, nil
}

// A missing version means resolve once at write time or show the latest
// revision on an explicit read. Persisted references always include a version.
func parseID(raw, prefix string) (string, int, error) {
	raw = strings.TrimSpace(raw)
	id, suffix, pinned := strings.Cut(strings.ToUpper(raw), "@")
	if !strings.HasPrefix(id, prefix) || len(id) > 32 || len(id) < len(prefix)+1 {
		return "", 0, invalid("invalid %s ID", prefix)
	}
	for _, c := range id[len(prefix):] {
		if c < '0' || c > '9' {
			return "", 0, invalid("invalid %s ID", prefix)
		}
	}
	if !pinned {
		return id, 0, nil
	}
	version, err := strconv.Atoi(strings.TrimPrefix(suffix, "V"))
	if err != nil || version < 1 {
		return "", 0, invalid("invalid revision, use %s@v1", id)
	}
	return id, version, nil
}

func get(store core.PluginReader, collection, id string, version int) (core.PluginRecord, error) {
	r, ok, err := store.Get(collection, id, version)
	if err != nil {
		return r, err
	}
	if !ok {
		return r, missing(id)
	}
	return r, nil
}

func indexed(r core.PluginRecord, data any, body string) (core.PluginRecord, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return r, err
	}
	r.Data = raw
	r.Body = body
	// Search the displayed text, never JSON field names or escaped syntax.
	var index any
	if err := json.Unmarshal(raw, &index); err != nil {
		return r, err
	}
	terms := []string{r.ID, body}
	terms = appendValues(terms, index)
	r.Search = strings.Join(terms, "\n")
	return r, nil
}

func appendValues(terms []string, value any) []string {
	switch v := value.(type) {
	case string:
		return append(terms, v)
	case []any:
		for _, item := range v {
			terms = appendValues(terms, item)
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			terms = appendValues(terms, v[key])
		}
	}
	return terms
}
