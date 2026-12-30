package research

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/core"
)

const (
	ledger   = "ledger"
	recorded = "RECORDED"
	reopened = "REOPENED"
)

// LedgerEntry is one immutable assessment of a hypothesis under the named
// conditions. On a reopened entry Verdict describes the previous finding,
// while ChangeReason explains why it deserves another look.
type LedgerEntry struct {
	Revision
	Topic        string `json:"topic"`
	Track        string `json:"track"`
	Hypothesis   string `json:"hypothesis"`
	Conditions   string `json:"conditions"`
	Verdict      string `json:"verdict"`
	Reason       string `json:"reason"`
	From         string `json:"from,omitempty"`
	Evidence     string `json:"evidence,omitempty"`
	RetryWhen    string `json:"retry_when"`
	Status       string `json:"status"`
	ChangeReason string `json:"change_reason,omitempty"`
	Truncated    bool   `json:"truncated,omitempty"`
}

// LedgerEdit replaces only explicitly supplied values. ChangeReason records
// the basis of the correction separately from the experiment's original reason.
type LedgerEdit struct {
	ID              string  `json:"id,omitempty"`
	ExpectedVersion int     `json:"expected_version,omitempty"`
	Topic           *string `json:"topic,omitempty"`
	Track           *string `json:"track,omitempty"`
	Hypothesis      *string `json:"hypothesis,omitempty"`
	Conditions      *string `json:"conditions,omitempty"`
	Verdict         *string `json:"verdict,omitempty"`
	Reason          *string `json:"reason,omitempty"`
	From            *string `json:"from,omitempty"`
	Evidence        *string `json:"evidence,omitempty"`
	RetryWhen       *string `json:"retry_when,omitempty"`
	ChangeReason    string  `json:"change_reason,omitempty"`
}

func ledgerFrom(record core.PluginRecord) (LedgerEntry, error) {
	var entry LedgerEntry
	if err := json.Unmarshal(record.Data, &entry); err != nil {
		return entry, err
	}
	entry.Revision = revision(record)
	return entry, nil
}

func checkVerdict(value string) error {
	switch value {
	case "REFUTED", "NULL", "CLOSED":
		return nil
	default:
		return invalid("verdict must be REFUTED, NULL or CLOSED")
	}
}

func readLedger(v core.PluginView, action string, q Query) (any, error) {
	if strings.HasPrefix(action, "profile.") {
		return readProfile(v, action, q)
	}
	switch action {
	case "ledger.list", "ledger.search":
		filter := q.records()
		filter.Track = strings.TrimSpace(q.Track)
		filter.Tag = strings.TrimSpace(q.Topic)
		filter.Query = strings.TrimSpace(q.Query)
		if action == "ledger.search" && filter.Query == "" {
			return nil, invalid("ledger.search requires a keyword")
		}
		if q.Verdict != "" {
			filter.Link = strings.ToUpper(strings.TrimSpace(q.Verdict))
			if err := checkVerdict(filter.Link); err != nil {
				return nil, err
			}
		}
		filter.State = strings.ToUpper(strings.TrimSpace(q.State))
		if filter.State != "" && filter.State != recorded && filter.State != reopened {
			return nil, invalid("state must be RECORDED or REOPENED")
		}
		return list(v.Records, ledger, filter, ledgerFrom)
	case "ledger.show", "ledger.history":
		id, version, err := parseID(q.ID, "L")
		if err != nil {
			return nil, err
		}
		if action == "ledger.history" && version != 0 {
			return nil, invalid("use a stable ledger ID for history")
		}
		row, err := get(v.Records, ledger, id, version)
		if err != nil {
			return nil, err
		}
		if action == "ledger.show" {
			return ledgerFrom(row)
		}
		return list(v.Records, ledger, core.PluginQuery{ID: id, History: true, Limit: q.Limit, Offset: q.Offset}, ledgerFrom)
	default:
		return nil, invalid("unknown ledger read")
	}
}

func writeLedger(e core.PluginEdit, c core.PluginCall) (any, error) {
	if c.Action == "profile.set" {
		return writeProfile(e, c.Input)
	}
	var patch LedgerEdit
	if err := decode(c.Input, &patch); err != nil {
		return nil, err
	}
	var entry LedgerEntry
	switch c.Action {
	case "ledger.add":
		if patch.ID != "" || patch.ExpectedVersion != 0 || patch.ChangeReason != "" {
			return nil, invalid("new ledger entries have no ID, expected version or change reason")
		}
		id, err := e.Writer.NextID(ledger, "L")
		if err != nil {
			return nil, err
		}
		entry.ID = id
	case "ledger.revise", "ledger.reopen":
		if patch.ExpectedVersion < 1 || strings.TrimSpace(patch.ChangeReason) == "" {
			return nil, invalid("expected_version and change_reason are required")
		}
		id, version, err := parseID(patch.ID, "L")
		if err != nil {
			return nil, err
		}
		if version != 0 {
			return nil, invalid("use a stable ledger ID with expected_version")
		}
		row, err := get(e.Records, ledger, id, 0)
		if err != nil {
			return nil, err
		}
		if row.Version != patch.ExpectedVersion {
			return nil, conflict(row.Version)
		}
		entry, err = ledgerFrom(row)
		if err != nil {
			return nil, err
		}
	default:
		return nil, invalid("unknown ledger write")
	}
	if err := entry.apply(patch, c.Action); err != nil {
		return nil, err
	}
	if err := entry.validate(e.Project); err != nil {
		return nil, err
	}

	row := core.PluginRecord{
		ID: entry.ID, Version: entry.Version + 1, Actor: e.Actor, Time: e.Time,
		Track: entry.Track, Tag: entry.Topic, State: entry.Status, Link: entry.Verdict,
	}
	entry.Revision = revision(row)
	row, err := indexed(row, entry, "")
	if err != nil {
		return nil, err
	}
	if err := e.Writer.Append(ledger, row); err != nil {
		return nil, err
	}
	return entry, nil
}

func patchText(dst *string, src *string) {
	if src != nil {
		*dst = strings.TrimSpace(*src)
	}
}

func (entry *LedgerEntry) apply(p LedgerEdit, action string) error {
	entry.ChangeReason = strings.TrimSpace(p.ChangeReason)
	patchText(&entry.From, p.From)
	patchText(&entry.Evidence, p.Evidence)
	if action == "ledger.reopen" {
		if entry.Status == reopened {
			return invalid("this entry is already reopened")
		}
		if p.Verdict != nil || p.Reason != nil || p.Topic != nil || p.Track != nil || p.Hypothesis != nil || p.Conditions != nil || p.RetryWhen != nil {
			return invalid("use ledger.revise to change the finding or its conditions")
		}
		entry.Status = reopened
		return nil
	}
	if entry.Status == reopened && p.Verdict == nil {
		return invalid("record an explicit verdict after reopening")
	}
	patchText(&entry.Topic, p.Topic)
	patchText(&entry.Track, p.Track)
	patchText(&entry.Hypothesis, p.Hypothesis)
	patchText(&entry.Conditions, p.Conditions)
	patchText(&entry.Verdict, p.Verdict)
	patchText(&entry.Reason, p.Reason)
	patchText(&entry.RetryWhen, p.RetryWhen)
	entry.Verdict = strings.ToUpper(entry.Verdict)
	entry.Status = recorded
	return nil
}

func (entry *LedgerEntry) validate(project core.PluginProject) error {
	if err := checkVerdict(entry.Verdict); err != nil {
		return err
	}
	if entry.Topic == "" || entry.Hypothesis == "" || entry.Conditions == "" || entry.Reason == "" || entry.RetryWhen == "" {
		return invalid("provide topic, hypothesis, conditions, reason and retry_when")
	}
	if err := validateText(1024, entry.Topic, entry.Track); err != nil {
		return err
	}
	if err := validateText(4096, entry.Hypothesis, entry.Conditions, entry.Reason, entry.Evidence, entry.RetryWhen, entry.ChangeReason); err != nil {
		return err
	}
	if entry.From == "" && entry.Evidence == "" {
		return invalid("provide a source post (from) or evidence")
	}
	if entry.From != "" {
		// An exact Post ID continues to point to the cited report even if a
		// revision changes its conclusion or moves to another track.
		id, version, err := parseID(entry.From, "P")
		if err != nil || version != 0 {
			return invalid("from requires an exact post ID")
		}
		post, ok, err := project.GetPost(id)
		if err != nil {
			return err
		}
		if !ok {
			return &core.Error{Code: core.ErrNotFound, Message: "source post not found: " + id}
		}
		entry.From = post.ID
		if entry.Track == "" {
			entry.Track = post.Track
		}
		if entry.Track == post.Track {
			return nil
		}
	}
	return requireResearchTrack(project, entry.Track)
}

// ledgerOverview leaves the query entry point visible even for an empty track.
// Conditions and the reason to retry travel with every preview.
func ledgerOverview(v core.PluginView, track string) (any, error) {
	page, err := list(v.Records, ledger, core.PluginQuery{Track: track, Limit: 3}, ledgerFrom)
	if err != nil {
		return nil, err
	}
	for i := range page.Entries {
		e := &page.Entries[i]
		for _, text := range []*string{&e.Hypothesis, &e.Conditions, &e.Reason, &e.Evidence, &e.RetryWhen, &e.ChangeReason} {
			if utf8.RuneCountInString(*text) > 160 {
				*text = string([]rune(*text)[:159]) + "…"
				e.Truncated = true
			}
		}
	}
	return struct {
		Page[LedgerEntry]
		Action string `json:"action"`
		Track  string `json:"track,omitempty"`
	}{page, "ledger.list", track}, nil
}
