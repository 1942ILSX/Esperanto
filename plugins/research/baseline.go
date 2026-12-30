package research

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/core"
)

const (
	baselines       = "baselines"
	baselineChanges = "baseline_changes"
	releaseScope    = "release"
	defaultScope    = "default"
	trackScope      = "track"
	unknownSource   = "unknown"
)

// BaselineFields describes an artifact under its original evaluation
// conditions. The result is reported verbatim, without inferring a ranking.
type BaselineFields struct {
	Title            string `json:"title"`
	ArtifactRevision string `json:"revision,omitempty"`
	Digest           string `json:"digest,omitempty"`
	Protocol         string `json:"protocol,omitempty"`
	Dataset          string `json:"dataset,omitempty"`
	Result           string `json:"result,omitempty"`
	PostID           string `json:"post_id,omitempty"`
}

// Baseline is an immutable catalog entry. Selection is a separate operation.
type Baseline struct {
	Revision
	BaselineFields
}

// BaselineSelection is the effective choice for a single scope. Version is
// the optimistic concurrency token to pass back to select or clear. The
// baseline's own record version does not change when it is selected.
type BaselineSelection struct {
	Scope     string    `json:"scope"`
	Track     string    `json:"track,omitempty"`
	Version   int       `json:"version"`
	Source    string    `json:"source"`
	Inherited bool      `json:"inherited"`
	Truncated bool      `json:"truncated,omitempty"`
	Baseline  *Baseline `json:"baseline,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Actor     string    `json:"actor,omitempty"`
	Time      string    `json:"time,omitempty"`
}

// BaselineOverview keeps the official release and the research control
// independent, including when no control has been selected.
type BaselineOverview struct {
	Release  BaselineSelection `json:"release"`
	Research BaselineSelection `json:"research"`
}

// BaselineChange freezes both effective choices at the time of the change.
// DefaultVersion is the reference point for later inherited changes.
type BaselineChange struct {
	Scope          string `json:"scope"`
	Track          string `json:"track,omitempty"`
	Version        int    `json:"version"`
	Actor          string `json:"actor"`
	Time           string `json:"time"`
	Reason         string `json:"reason"`
	Action         string `json:"action"`
	OldID          string `json:"old_id,omitempty"`
	NewID          string `json:"new_id,omitempty"`
	OldSource      string `json:"old_source"`
	NewSource      string `json:"new_source"`
	DefaultVersion int    `json:"default_version,omitempty"`
}

func requireResearchTrack(project core.PluginProject, track string) error {
	if track == "" {
		return invalid("a track name is required")
	}
	tracks, err := project.ListTracks()
	if err != nil {
		return err
	}
	for _, t := range tracks {
		if t.Name == track {
			return nil
		}
	}
	return &core.Error{Code: core.ErrNotFound, Message: "unknown track: " + track}
}

func validateBaselineScope(project core.PluginProject, scope, track string) error {
	switch scope {
	case trackScope:
		return requireResearchTrack(project, track)
	case defaultScope, releaseScope:
		if track != "" {
			return invalid("only track scope accepts a track")
		}
		return nil
	default:
		return invalid("scope must be release, default or track")
	}
}

func baselineFrom(r core.PluginRecord) (Baseline, error) {
	b := Baseline{Revision: revision(r)}
	err := json.Unmarshal(r.Data, &b.BaselineFields)
	return b, err
}

func getBaseline(store core.PluginReader, target string) (Baseline, error) {
	id, version, err := parseID(target, "B")
	if err != nil {
		return Baseline{}, err
	}
	r, err := get(store, baselines, id, version)
	if err != nil {
		return Baseline{}, err
	}
	return baselineFrom(r)
}

func addBaseline(e core.PluginEdit, raw json.RawMessage) (Baseline, error) {
	var fields BaselineFields
	if err := decode(raw, &fields); err != nil {
		return Baseline{}, err
	}
	for _, f := range []*string{
		&fields.Title, &fields.ArtifactRevision, &fields.Digest, &fields.Protocol,
		&fields.Dataset, &fields.Result, &fields.PostID,
	} {
		*f = strings.TrimSpace(*f)
	}
	if fields.Title == "" {
		return Baseline{}, invalid("baseline title is required")
	}
	if err := validateText(2048, fields.Title, fields.ArtifactRevision, fields.Digest); err != nil {
		return Baseline{}, err
	}
	if err := validateText(8192, fields.Protocol, fields.Dataset, fields.Result); err != nil {
		return Baseline{}, err
	}
	if fields.PostID != "" {
		id, version, err := parseID(fields.PostID, "P")
		if err != nil || version != 0 {
			return Baseline{}, invalid("post_id must identify a specific post")
		}
		if _, ok, err := e.Project.GetPost(id); err != nil {
			return Baseline{}, err
		} else if !ok {
			return Baseline{}, &core.Error{Code: core.ErrNotFound, Message: "source post not found: " + id}
		}
		fields.PostID = id
	}
	id, err := e.Writer.NextID(baselines, "B")
	if err != nil {
		return Baseline{}, err
	}
	r, err := indexed(core.PluginRecord{ID: id, Version: 1, Actor: e.Actor, Time: e.Time, Link: fields.PostID}, fields, "")
	if err != nil {
		return Baseline{}, err
	}
	if err := e.Writer.Append(baselines, r); err != nil {
		return Baseline{}, err
	}
	return Baseline{Revision: revision(r), BaselineFields: fields}, nil
}

func baselineKey(scope, track string) string {
	if scope == trackScope {
		return trackScope + ":" + track
	}
	return scope
}

func changeFrom(r core.PluginRecord) (BaselineChange, error) {
	var c BaselineChange
	if err := json.Unmarshal(r.Data, &c); err != nil {
		return c, err
	}
	c.Actor = r.Actor
	c.Time = r.Time
	return c, nil
}

// A cleared track follows the project default without duplicating its
// history. While inherited, each change to that default advances the track's
// effective version too. Once overridden, only local changes advance it.
// This rejects stale edits even after a default changes away and back.
type baselineState struct {
	choice       BaselineSelection
	localVersion int
}

func readSelection(store core.PluginReader, scope, track string) (baselineState, error) {
	r, ok, err := store.Get(baselineChanges, baselineKey(scope, track), 0)
	if err != nil {
		return baselineState{}, err
	}
	change := BaselineChange{Version: 1, NewSource: unknownSource, DefaultVersion: 1}
	if ok {
		change, err = changeFrom(r)
		if err != nil {
			return baselineState{}, err
		}
	}
	state := baselineState{
		choice: BaselineSelection{
			Scope: scope, Track: track, Version: change.Version, Source: change.NewSource,
			Reason: change.Reason, Actor: change.Actor, Time: change.Time,
		},
		localVersion: r.Version,
	}
	if scope == trackScope && change.NewSource != trackScope {
		parent, err := readSelection(store, defaultScope, "")
		if err != nil {
			return baselineState{}, err
		}
		// Keep the cause of an explicit clear if the default was empty.
		// A later change to the default supersedes that explanation.
		if parent.choice.Baseline == nil && ok && parent.choice.Version == change.DefaultVersion {
			return state, nil
		}
		state.choice = parent.choice
		state.choice.Scope = trackScope
		state.choice.Track = track
		state.choice.Version = change.Version + (parent.choice.Version - change.DefaultVersion)
		state.choice.Inherited = parent.choice.Baseline != nil
	} else if change.NewID != "" {
		b, err := getBaseline(store, change.NewID)
		if err != nil {
			return baselineState{}, err
		}
		state.choice.Baseline = &b
	}
	return state, nil
}

func baselineChoices(store core.PluginReader, track string) (BaselineOverview, error) {
	release, err := readSelection(store, releaseScope, "")
	if err != nil {
		return BaselineOverview{}, err
	}
	scope := defaultScope
	if track != "" {
		scope = trackScope
	}
	selected, err := readSelection(store, scope, track)
	if err != nil {
		return BaselineOverview{}, err
	}
	return BaselineOverview{Release: release.choice, Research: selected.choice}, nil
}

func baselineOverview(v core.PluginView, track string) (any, error) {
	choices, err := baselineChoices(v.Records, track)
	if err != nil {
		return nil, err
	}
	if choices.Release.Version == 1 && choices.Research.Version == 1 {
		return nil, nil
	}
	// Keep revision identifiers and digests exact. Larger prose remains
	// available through baseline.show for the same track or record ID.
	for _, slot := range []*BaselineSelection{&choices.Release, &choices.Research} {
		texts := []*string{&slot.Reason}
		if b := slot.Baseline; b != nil {
			texts = append(texts, &b.Title, &b.Protocol, &b.Dataset, &b.Result)
		}
		for _, text := range texts {
			if utf8.RuneCountInString(*text) > 160 {
				*text = string([]rune(*text)[:159]) + "…"
				slot.Truncated = true
			}
		}
	}
	return choices, nil
}

func readBaseline(v core.PluginView, action string, q Query) (any, error) {
	q.Track = strings.TrimSpace(q.Track)
	switch action {
	case "baseline.list":
		return list(v.Records, baselines, core.PluginQuery{Query: q.Query, Limit: q.Limit, Offset: q.Offset}, baselineFrom)
	case "baseline.show":
		if q.ID != "" {
			if q.Track != "" {
				return nil, invalid("choose one baseline ID or one track")
			}
			return getBaseline(v.Records, q.ID)
		}
		if q.Track != "" {
			if err := requireResearchTrack(v.Project, q.Track); err != nil {
				return nil, err
			}
		}
		return baselineChoices(v.Records, q.Track)
	case "baseline.history":
		if err := validateBaselineScope(v.Project, q.Scope, q.Track); err != nil {
			return nil, err
		}
		return list(v.Records, baselineChanges, core.PluginQuery{
			ID: baselineKey(q.Scope, q.Track), History: true, Limit: q.Limit, Offset: q.Offset,
		}, changeFrom)
	default:
		return nil, invalid("unknown baseline read")
	}
}

type baselineEdit struct {
	ID              string `json:"id"`
	Scope           string `json:"scope"`
	Track           string `json:"track"`
	Reason          string `json:"reason"`
	ExpectedVersion int    `json:"expected_version"`
}

func writeBaseline(e core.PluginEdit, c core.PluginCall) (any, error) {
	if c.Action == "baseline.add" {
		return addBaseline(e, c.Input)
	}
	var in baselineEdit
	if err := decode(c.Input, &in); err != nil {
		return nil, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	in.Track = strings.TrimSpace(in.Track)
	if in.Reason == "" || in.ExpectedVersion < 1 {
		return nil, invalid("reason and a positive expected_version are required")
	}
	if err := validateText(4096, in.Track, in.Reason); err != nil {
		return nil, err
	}
	if err := validateBaselineScope(e.Project, in.Scope, in.Track); err != nil {
		return nil, err
	}
	old, err := readSelection(e.Records, in.Scope, in.Track)
	if err != nil {
		return nil, err
	}
	if old.choice.Version != in.ExpectedVersion {
		return nil, conflict(old.choice.Version)
	}
	change := BaselineChange{
		Scope: in.Scope, Track: in.Track, Reason: in.Reason,
		Version: old.choice.Version + 1, OldSource: old.choice.Source, NewSource: unknownSource,
	}
	if old.choice.Baseline != nil {
		change.OldID = old.choice.Baseline.ID
	}
	switch c.Action {
	case "baseline.select":
		target, err := getBaseline(e.Records, in.ID)
		if err != nil {
			return nil, err
		}
		change.Action = "select"
		change.NewID = target.ID
		change.NewSource = in.Scope
	case "baseline.clear":
		if in.ID != "" {
			return nil, invalid("clear takes no baseline ID")
		}
		if old.choice.Source != in.Scope {
			return nil, invalid("no explicit baseline selection to clear")
		}
		change.Action = "clear"
		if in.Scope == trackScope {
			parent, err := readSelection(e.Records, defaultScope, "")
			if err != nil {
				return nil, err
			}
			change.DefaultVersion = parent.choice.Version
			change.NewSource = parent.choice.Source
			if parent.choice.Baseline != nil {
				change.NewID = parent.choice.Baseline.ID
			}
		}
	default:
		return nil, invalid("unknown baseline write")
	}
	row, err := indexed(core.PluginRecord{
		ID: baselineKey(in.Scope, in.Track), Version: old.localVersion + 1, Actor: e.Actor, Time: e.Time,
		Track: in.Track, Tag: in.Scope, Link: change.NewID,
	}, change, "")
	if err != nil {
		return nil, err
	}
	if err := e.Writer.Append(baselineChanges, row); err != nil {
		return nil, err
	}
	current, err := readSelection(e.Records, in.Scope, in.Track)
	return current.choice, err
}
