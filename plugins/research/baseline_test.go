package research_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/backend/sqlite"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/plugins/research"
)

func baselineProject(t *testing.T, home, name string, create bool) backend.Project {
	t.Helper()
	p, err := backend.Open(t.Context(), sqlite.WithPlugins(research.New()), home, name, create)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	if create {
		baselineRun(t, p, core.Request{Op: core.OpPluginSet, Plugin: &core.PluginCall{Name: research.Name, Version: core.PluginProtocol, Action: "enable"}})
		baselineRun(t, p, core.Request{Op: core.OpPost, Track: "alpha", Body: "Prior report"})
	}
	return p
}

func baselineRun(t *testing.T, p backend.Project, r core.Request) core.Result {
	t.Helper()
	result, err := p.Execute(t.Context(), r)
	if err != nil {
		t.Fatalf("%s %v: %v", r.Op, r.Plugin, err)
	}
	return result
}

func baselineRequest(action, input string) core.Request {
	op := core.OpPluginRead
	switch action {
	case "add", "select", "clear":
		op = core.OpPluginWrite
	}
	return core.Request{Op: op, Actor: "Taylor", Plugin: &core.PluginCall{
		Name: research.Name, Version: core.PluginProtocol, Action: "baseline." + action, Input: json.RawMessage(input),
	}}
}

func baselineResult[T any](t *testing.T, p backend.Project, action, input string) T {
	t.Helper()
	raw := baselineRun(t, p, baselineRequest(action, input)).Extensions[research.Name]
	var result T
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("baseline.%s: %v (%s)", action, err, raw)
	}
	return result
}

func baselineError(t *testing.T, p backend.Project, r core.Request, want string) *core.Error {
	t.Helper()
	_, err := p.Execute(t.Context(), r)
	var ce *core.Error
	if !errors.As(err, &ce) || ce.Code != want {
		t.Fatalf("%s %s: got %v, want %s", r.Plugin.Action, r.Plugin.Input, err, want)
	}
	return ce
}

func TestBaselineRecordsRetainScopeAndEvidence(t *testing.T) {
	home := t.TempDir()
	p := baselineProject(t, home, "catalog", true)
	a := baselineResult[research.Baseline](t, p, "add", `{"title":"Release A","revision":"v1","digest":"sha256:abc","protocol":"Protocol A","dataset":"Panel X","result":"60%","post_id":"p0001"}`)
	if a.ID != "B0001" || a.Version != 1 || a.PostID != "P0001" || a.ArtifactRevision != "v1" || a.Digest != "sha256:abc" || a.Protocol != "Protocol A" {
		t.Fatalf("record: %+v", a)
	}
	b := baselineResult[research.Baseline](t, p, "add", `{"title":"Control B","dataset":"Panel Y","result":"65%"}`)
	if b.ID != "B0002" || b.PostID != "" || b.Digest != "" || b.Protocol != "" {
		t.Fatalf("unknown fields populated: %+v", b)
	}
	initial := baselineResult[research.BaselineOverview](t, p, "show", "{}")
	if initial.Release.Baseline != nil || initial.Research.Baseline != nil || initial.Release.Version != 1 || initial.Research.Version != 1 {
		t.Fatalf("new records changed selection: %+v", initial)
	}
	first := baselineResult[research.Page[research.Baseline]](t, p, "list", `{"limit":1}`)
	second := baselineResult[research.Page[research.Baseline]](t, p, "list", `{"limit":1,"offset":1}`)
	if first.Total != 2 || !first.More || second.More || len(first.Entries) != 1 || len(second.Entries) != 1 || first.Entries[0] != b || second.Entries[0] != a {
		t.Fatalf("pages: %+v %+v", first, second)
	}
	filtered := baselineResult[research.Page[research.Baseline]](t, p, "list", `{"query":"panel X"}`)
	if filtered.Total != 1 || filtered.Entries[0] != a {
		t.Fatalf("query: %+v", filtered)
	}

	baselineRun(t, p, core.Request{Op: core.OpRevise, Target: "P0001", ExpectedVersion: 1, Body: "Correction", Track: "beta"})
	if got := baselineResult[research.Baseline](t, p, "show", `{"id":"B0001"}`); got != a {
		t.Fatalf("source changed under immutable record: %+v", got)
	}
	before := baselineRun(t, p, core.Request{Op: core.OpBrief})
	baselineResult[research.BaselineSelection](t, p, "select", `{"id":"B0001","scope":"release","reason":"Published","expected_version":1}`)
	baselineResult[research.BaselineSelection](t, p, "select", `{"id":"B0002","scope":"track","track":"alpha","reason":"New control","expected_version":1}`)
	selected := baselineResult[research.BaselineOverview](t, p, "show", `{"track":"alpha"}`)
	if selected.Release.Baseline == nil || *selected.Release.Baseline != a || selected.Research.Baseline == nil || *selected.Research.Baseline != b ||
		selected.Research.Source != "track" || selected.Research.Track != "alpha" || selected.Research.Inherited || selected.Research.Reason != "New control" {
		t.Fatalf("bad scopes: %+v", selected)
	}
	other := baselineResult[research.BaselineOverview](t, p, "show", `{"track":"beta"}`)
	if other.Research.Baseline != nil || other.Research.Source != "unknown" {
		t.Fatalf("release leaked to research: %+v", other)
	}
	brief := baselineRun(t, p, core.Request{Op: core.OpBrief, Track: "alpha", Compact: true})
	var ext struct {
		Baselines research.BaselineOverview `json:"baselines"`
	}
	if err := json.Unmarshal(brief.Extensions[research.Name], &ext); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ext.Baselines, selected) || brief.Latest != before.Latest || brief.Pending != before.Pending {
		t.Fatalf("brief: %+v", brief)
	}
	raw := string(brief.Extensions[research.Name])
	for _, word := range []string{"delta", "improvement", "promotion", "comparison"} {
		if strings.Contains(raw, word) {
			t.Fatalf("automatic comparison: %s", raw)
		}
	}
	// A restored snapshot has its own selection history and must not change the source.
	file := filepath.Join(t.TempDir(), "catalog.db")
	provider := sqlite.WithPlugins(research.New())
	if _, err := provider.(backend.BackupProvider).Backup(t.Context(), home, "catalog", file); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.(backend.RestoreProvider).Restore(t.Context(), home, "restored", file); err != nil {
		t.Fatal(err)
	}
	clone := baselineProject(t, home, "restored", false)
	if got := baselineResult[research.BaselineOverview](t, clone, "show", `{"track":"alpha"}`); !reflect.DeepEqual(got, selected) {
		t.Fatalf("restored: %+v", got)
	}
	baselineResult[research.BaselineSelection](t, clone, "clear", `{"scope":"track","track":"alpha","expected_version":2,"reason":"Replay"}`)
	if got := baselineResult[research.BaselineOverview](t, p, "show", `{"track":"alpha"}`); !reflect.DeepEqual(got, selected) {
		t.Fatalf("original changed: %+v", got)
	}
}

func TestBaselineInheritanceAndHistory(t *testing.T) {
	p := baselineProject(t, t.TempDir(), "inheritance", true)
	for _, title := range []string{"A", "B", "C"} {
		baselineResult[research.Baseline](t, p, "add", fmt.Sprintf(`{"title":%q}`, title))
	}
	change := func(input string) research.BaselineSelection {
		t.Helper()
		return baselineResult[research.BaselineSelection](t, p, "select", input)
	}
	view := func() research.BaselineSelection {
		t.Helper()
		return baselineResult[research.BaselineOverview](t, p, "show", `{"track":"alpha"}`).Research
	}
	change(`{"scope":"default","id":"B0001","reason":"Initial","expected_version":1}`)
	if cur := view(); cur.Version != 2 || cur.Source != "default" || !cur.Inherited || cur.Baseline.ID != "B0001" || cur.Reason != "Initial" {
		t.Fatalf("no inheritance: %+v", cur)
	}
	change(`{"scope":"default","id":"B0002","reason":"Cycle","expected_version":2}`)
	change(`{"scope":"default","id":"B0001","reason":"Restore","expected_version":3}`)
	stale := baselineRequest("select", `{"scope":"track","track":"alpha","id":"B0003","expected_version":2,"reason":"Stale inherited selection"}`)
	if ce := baselineError(t, p, stale, core.ErrConflict); ce.CurrentVersion != 4 {
		t.Fatalf("stale version: %+v", ce)
	}
	pin := change(`{"scope":"track","track":"alpha","id":"B0003","reason":"Pin C","expected_version":4}`)
	change(`{"scope":"default","id":"B0002","reason":"Control B","expected_version":4}`)
	if got := view(); !reflect.DeepEqual(got, pin) || pin.Version != 5 {
		t.Fatalf("explicit selection changed: %+v", got)
	}
	cleared := baselineResult[research.BaselineSelection](t, p, "clear", `{"scope":"track","track":"alpha","reason":"Inherit B","expected_version":5}`)
	if cleared.Version != 6 || !cleared.Inherited || cleared.Baseline.ID != "B0002" || cleared.Reason != "Control B" {
		t.Fatalf("clear: %+v", cleared)
	}
	change(`{"scope":"default","id":"B0001","reason":"Reset","expected_version":5}`)
	if got := view(); got.Version != 7 || got.Baseline.ID != "B0001" || !got.Inherited {
		t.Fatalf("inherit after clear: %+v", got)
	}
	baselineError(t, p, baselineRequest("select", `{"scope":"track","track":"alpha","id":"B0003","expected_version":6,"reason":"Stale"}`), core.ErrConflict)
	page := baselineResult[research.Page[research.BaselineChange]](t, p, "history", `{"scope":"track","track":"alpha","limit":1}`)
	if page.Total != 2 || !page.More || len(page.Entries) != 1 {
		t.Fatalf("history: %+v", page)
	}
	last := page.Entries[0]
	if last.Action != "clear" || last.OldSource != "track" || last.OldID != "B0003" || last.NewID != "B0002" || last.NewSource != "default" ||
		last.DefaultVersion != 5 || last.Version != 6 || last.Reason != "Inherit B" || last.Actor != "Taylor" {
		t.Fatalf("clear snapshot: %+v", last)
	}
	if _, err := time.Parse(time.RFC3339Nano, last.Time); err != nil {
		t.Fatal(err)
	}
	original := baselineResult[research.Page[research.BaselineChange]](t, p, "history", `{"scope":"track","track":"alpha","limit":1,"offset":1}`)
	if original.More || len(original.Entries) != 1 || original.Entries[0].OldID != "B0001" || original.Entries[0].NewID != "B0003" || original.Entries[0].Reason != "Pin C" {
		t.Fatalf("old selection: %+v", original)
	}
	baselineResult[research.BaselineSelection](t, p, "clear", `{"scope":"default","reason":"Withdraw","expected_version":6}`)
	if got := view(); got.Baseline != nil || got.Source != "unknown" || got.Version != 8 || got.Inherited {
		t.Fatalf("withdrawn default: %+v", got)
	}
}

func TestBaselineTwoClientsAndReceiptReplay(t *testing.T) {
	home := t.TempDir()
	first := baselineProject(t, home, "race", true)
	second := baselineProject(t, home, "race", false)
	for _, title := range []string{"X", "Y"} {
		baselineResult[research.Baseline](t, first, "add", fmt.Sprintf(`{"title":%q}`, title))
	}
	type outcome struct {
		request  core.Request
		response core.Result
		err      error
	}
	ready := make(chan struct{})
	done := make(chan outcome, 2)
	for i, p := range []backend.Project{first, second} {
		go func() {
			req := baselineRequest("select", fmt.Sprintf(`{"scope":"release","id":"B%04d","expected_version":1,"reason":"Release candidate"}`, i+1))
			req.Actor = fmt.Sprintf("client-%d", i)
			req.RequestID = fmt.Sprintf("request-%d", i)
			<-ready
			res, err := p.Execute(t.Context(), req)
			done <- outcome{req, res, err}
		}()
	}
	close(ready)
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	var ce *core.Error
	if winner.err != nil || !errors.As(loser.err, &ce) || ce.Code != core.ErrConflict || ce.CurrentVersion != 2 || ce.RequestID != loser.request.RequestID {
		t.Fatalf("first %v, second %v, want one winner and current version 2", winner.err, loser.err)
	}
	retried := baselineRun(t, second, winner.request)
	if !retried.Replayed || !reflect.DeepEqual(retried.Extensions, winner.response.Extensions) {
		t.Fatalf("replay mismatch: %+v", retried)
	}
	changed := winner.request
	changed.Plugin = loser.request.Plugin
	baselineError(t, first, changed, core.ErrConflict)
	history := baselineResult[research.Page[research.BaselineChange]](t, second, "history", `{"scope":"release"}`)
	if history.Total != 1 || len(history.Entries) != 1 || history.Entries[0].Actor != winner.request.Actor {
		t.Fatalf("history: %+v", history)
	}
}

func TestBaselineValidationDoesNotCreateState(t *testing.T) {
	p := baselineProject(t, t.TempDir(), "validation", true)
	for _, tc := range []struct{ action, input, code string }{
		{"add", `{"title":"   "}`, core.ErrInvalid},
		{"add", `{"title":"T","post_id":"P9999"}`, core.ErrNotFound},
		{"add", `{"title":"T","post_id":"P0001@v1"}`, core.ErrInvalid},
		{"add", `{"title":"T","revision":"prefix\u0000suffix"}`, core.ErrInvalid},
		{"add", `{"title":"T","id":"B0001"}`, core.ErrInvalid},
		{"add", `{"title":"T","promote":true}`, core.ErrInvalid},
		{"select", `{"id":"B0001","scope":"other","expected_version":1,"reason":"test"}`, core.ErrInvalid},
		{"select", `{"id":"B0001","scope":"release","track":"alpha","expected_version":1,"reason":"test"}`, core.ErrInvalid},
		{"select", `{"id":"B0001","scope":"track","track":"ghost","expected_version":1,"reason":"test"}`, core.ErrNotFound},
		{"select", `{"id":"B0001","scope":"track","expected_version":1,"reason":"test"}`, core.ErrInvalid},
		{"select", `{"id":"B0001","scope":"release","reason":"test"}`, core.ErrInvalid},
		{"select", `{"id":"B0001","scope":"release","expected_version":1,"reason":"  "}`, core.ErrInvalid},
		{"select", `{"id":"B0001","scope":"release","expected_version":1,"reason":"test"}`, core.ErrNotFound},
		{"clear", `{"scope":"default","reason":"No selection","expected_version":1}`, core.ErrInvalid},
		{"clear", `{"scope":"default","id":"B0001","reason":"Unexpected ID","expected_version":1}`, core.ErrInvalid},
		{"show", `{"id":"B0001","track":"alpha"}`, core.ErrInvalid},
		{"show", `{"track":"ghost"}`, core.ErrNotFound},
		{"history", `{"scope":"track"}`, core.ErrInvalid},
	} {
		baselineError(t, p, baselineRequest(tc.action, tc.input), tc.code)
	}
	current := baselineResult[research.Baseline](t, p, "add", `{"title":"A"}`)
	if current.ID != "B0001" {
		t.Fatalf("ID consumed by invalid call: %s", current.ID)
	}
	r := baselineRun(t, p, core.Request{Op: core.OpBrief})
	if r.Latest != 1 || len(r.Tracks) != 1 || r.Tracks[0].Name != "alpha" || strings.Contains(string(r.Extensions[research.Name]), "baselines") {
		t.Fatalf("failed operations left project state: %+v", r)
	}
}

func TestBaselineBoundedPreviewAndUnassignedTrack(t *testing.T) {
	p := baselineProject(t, t.TempDir(), "preview", true)
	long := strings.Repeat("資料", 330)
	digest := strings.Repeat("b", 256)
	in := research.BaselineFields{Title: long, Protocol: long, Dataset: long, Result: long, Digest: digest, PostID: "P0001"}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	baselineResult[research.Baseline](t, p, "add", string(raw))
	baselineResult[research.BaselineSelection](t, p, "select", fmt.Sprintf(`{"id":"B0001","track":"alpha","scope":"track","reason":%q,"expected_version":1}`, long))
	brief := baselineRun(t, p, core.Request{Op: core.OpBrief, Track: "alpha"})
	var ext struct {
		Baselines research.BaselineOverview `json:"baselines"`
	}
	if err := json.Unmarshal(brief.Extensions[research.Name], &ext); err != nil {
		t.Fatal(err)
	}
	s := ext.Baselines.Research
	b := s.Baseline
	if !s.Truncated || b == nil || b.ID != "B0001" || b.PostID != "P0001" || b.Digest != digest {
		t.Fatalf("preview lost source: %+v", s)
	}
	for _, v := range []string{b.Title, b.Protocol, b.Dataset, b.Result, s.Reason} {
		if len([]rune(v)) != 160 || !strings.HasSuffix(v, "…") || strings.ContainsRune(v, '�') {
			t.Fatalf("invalid preview: %q", v)
		}
	}
	full := baselineResult[research.BaselineOverview](t, p, "show", `{"track":"alpha"}`).Research
	if full.Truncated || full.Reason != long || full.Baseline == nil || full.Baseline.BaselineFields != in {
		t.Fatalf("data truncated at rest: %+v", full)
	}
	cleared := baselineResult[research.BaselineSelection](t, p, "clear", `{"scope":"track","track":"alpha","reason":"No control","expected_version":2}`)
	if cleared.Baseline != nil || cleared.Inherited || cleared.Source != "unknown" || cleared.Reason != "No control" || cleared.Version != 3 {
		t.Fatalf("clear: %+v", cleared)
	}
	baselineResult[research.BaselineSelection](t, p, "select", `{"id":"B0001","scope":"default","reason":"New research default","expected_version":1}`)
	inherited := baselineResult[research.BaselineOverview](t, p, "show", `{"track":"alpha"}`).Research
	if !inherited.Inherited || inherited.Version != 4 || inherited.Source != "default" || inherited.Reason != "New research default" {
		t.Fatalf("new inherited control: %+v", inherited)
	}
}
