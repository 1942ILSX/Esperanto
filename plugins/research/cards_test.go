package research_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/backend/sqlite"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/plugins/research"
)

// Exercise the public backend boundary, including the host's validation,
// transaction, persisted request receipts and JSON result envelope.
func cardOpen(t *testing.T, provider backend.Provider, home, name string, create bool) backend.Project {
	t.Helper()
	project, err := backend.Open(t.Context(), provider, home, name, create)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := project.Close(); err != nil {
			t.Error(err)
		}
	})
	if create {
		cardRun(t, project, core.Request{Op: core.OpPluginSet, Plugin: cardCall("enable", "")})
	}
	return project
}

func cardProject(t *testing.T) backend.Project {
	t.Helper()
	return cardOpen(t, sqlite.WithPlugins(research.New()), t.TempDir(), "atlas", true)
}

func cardCall(action, input string) *core.PluginCall {
	call := &core.PluginCall{Name: research.Name, Version: core.PluginProtocol, Action: action}
	if input != "" {
		call.Input = json.RawMessage(input)
	}
	return call
}

func cardRun(t *testing.T, project backend.Project, req core.Request) core.Result {
	t.Helper()
	result, err := project.Execute(t.Context(), req)
	if err != nil {
		t.Fatalf("%s %v: %v", req.Op, req.Plugin, err)
	}
	return result
}

func cardError(t *testing.T, project backend.Project, req core.Request, code string) *core.Error {
	t.Helper()
	_, err := project.Execute(t.Context(), req)
	var ce *core.Error
	if !errors.As(err, &ce) || ce.Code != code || ce.RequestID != req.RequestID {
		t.Fatalf("%s error = %v, want %q with request ID %q", req.Op, err, code, req.RequestID)
	}
	return ce
}

func cardData[T any](t *testing.T, result core.Result) T {
	t.Helper()
	var data T
	if err := json.Unmarshal(result.Extensions[research.Name], &data); err != nil {
		t.Fatalf("decode research result: %v", err)
	}
	return data
}

func cardRead[T any](t *testing.T, project backend.Project, action, input string) T {
	t.Helper()
	return cardData[T](t, cardRun(t, project, core.Request{Op: core.OpPluginRead, Plugin: cardCall(action, input)}))
}

func TestCardCitationsPinVersionsAcrossTracks(t *testing.T) {
	p := cardProject(t)
	create := core.Request{
		Op: core.OpPluginWrite, Actor: "Ada", RequestID: "create-card",
		Plugin: cardCall("ref.add", `{"title":"Initial","topic":"Signal","summary":"Draft","sources":["paper.md"],"body":"original","conditions":"Panel A","limitations":"pilot"}`),
	}
	first := cardData[research.Card](t, cardRun(t, p, create))
	if first.ID != "R0001" || first.Version != 1 || first.Actor != "Ada" || first.Time == "" {
		t.Fatalf("initial card = %+v", first)
	}

	post := core.Request{
		Op: core.OpPost, Track: "alpha", Body: "Experiment", RequestID: "post-1",
		Refs:   []string{"notes.md", "https://example.org/reference"},
		Plugin: cardCall("ref.cite", `{"cards":["R0001"]}`),
	}
	cardRun(t, p, post)
	cardRun(t, p, core.Request{
		Op: core.OpReply, Target: "P0001", Track: "beta", Body: "Response",
		Plugin: cardCall("ref.cite", `{"cards":["R0001@v1"]}`),
	})
	change := core.Request{
		Op: core.OpPluginWrite, Actor: "Bo", RequestID: "revise-card",
		Plugin: cardCall("ref.revise", `{"id":"R0001","expected_version":1,"title":"Corrected","body":"revised"}`),
	}
	updated := cardData[research.Card](t, cardRun(t, p, change))
	if updated.Version != 2 || updated.Title != "Corrected" || updated.Actor != "Bo" ||
		updated.Topic != first.Topic || updated.Conditions != first.Conditions ||
		updated.Limitations != first.Limitations || !slices.Equal(updated.Sources, first.Sources) {
		t.Fatalf("partial revision = %+v", updated)
	}

	// A retry after a correction returns the original result, even when the
	// original citation did not explicitly specify a version.
	for _, req := range []core.Request{create, post, change} {
		if r := cardRun(t, p, req); !r.Replayed {
			t.Errorf("missing replay for %q", req.RequestID)
		}
	}
	changed := post
	changed.Plugin = cardCall("ref.cite", `{"cards":["R0001@v2"]}`)
	cardError(t, p, changed, core.ErrConflict)
	cardRun(t, p, core.Request{
		Op: core.OpRevise, Target: "P0001", ExpectedVersion: 1, Track: "gamma", Body: "New result",
		Plugin: cardCall("ref.cite", `{"cards":["R0001"]}`),
	})
	shown := cardRun(t, p, core.Request{Op: core.OpShow, Target: "P0001", Compact: true})
	if shown.Post.CurrentID != "P0003" || !slices.Equal(shown.Post.Refs, post.Refs) {
		t.Fatalf("original post = %+v", shown.Post)
	}
	links := cardData[research.Page[research.Citation]](t, shown)
	if len(links.Entries) != 1 || links.Entries[0].Title != first.Title ||
		links.Entries[0].Version != 1 || links.Entries[0].CurrentVersion != 2 {
		t.Fatalf("pinned citation = %+v", links)
	}
	old := cardRead[research.CardDetail](t, p, "ref.show", `{"id":"R0001@v1"}`)
	if old.Card.Body != "original" || old.CurrentVersion != 2 || old.Backlinks.Total != 2 ||
		len(old.Backlinks.Entries) != 2 || old.Backlinks.Entries[0].PostID != "P0002" ||
		old.Backlinks.Entries[1].PostID != "P0001" {
		t.Fatalf("historical card = %+v", old)
	}
	current := cardRead[research.CardDetail](t, p, "ref.show", `{"id":"R0001","limit":1}`)
	if current.Card.Body != "revised" || current.Backlinks.Total != 3 || !current.Backlinks.More ||
		len(current.Backlinks.Entries) != 1 || current.Backlinks.Entries[0].Version != 2 {
		t.Fatalf("current card = %+v", current)
	}
	used := cardRead[research.Page[research.Citation]](t, p, "ref.used", `{"track":"alpha"}`)
	if used.Total != 1 || len(used.Entries) != 1 || used.Entries[0].PostID != "P0001" || used.Entries[0].Track != "alpha" {
		t.Fatalf("historical track links = %+v", used)
	}
}

func TestCardIndexSearchesCurrentContent(t *testing.T) {
	p := cardProject(t)
	for _, input := range []string{
		`{"title":"First","topic":"A","sources":["one.md"],"body":"obsolete"}`,
		`{"title":"Second","topic":"B","sources":["two.md"],"body":"Calibration"}`,
	} {
		cardRun(t, p, core.Request{Op: core.OpPluginWrite, Plugin: cardCall("ref.add", input)})
	}
	cardRun(t, p, core.Request{Op: core.OpPluginWrite, Plugin: cardCall("ref.revise",
		`{"id":"R0001","expected_version":1,"title":"A&B","topic":"C","body":"Calibration \n 信号重建"}`)})
	for _, tc := range []struct {
		input string
		total int
	}{
		{`{"topic":"C","query":"calibration"}`, 1},
		{`{"query":"信号重建"}`, 1},
		{`{"query":"A&B"}`, 1},
		{`{"query":"sources"}`, 0},
		{`{"query":"obsolete"}`, 0},
		{`{"topic":"A"}`, 0},
		{`{"query":"CALIBRATION"}`, 2},
	} {
		page := cardRead[research.Page[research.Card]](t, p, "ref.list", tc.input)
		if page.Total != tc.total || len(page.Entries) != tc.total {
			t.Errorf("search %s = %+v, want %d entries", tc.input, page, tc.total)
		}
		for _, entry := range page.Entries {
			if entry.Body != "" {
				t.Errorf("list exposed full body for %s", entry.ID)
			}
		}
	}
	history := cardRead[research.Page[research.Card]](t, p, "ref.history", `{"id":"R0001","limit":1,"offset":1}`)
	if history.Total != 2 || history.More || history.Offset != 1 || len(history.Entries) != 1 ||
		history.Entries[0].Version != 1 || history.Entries[0].Body != "" {
		t.Fatalf("paged revision history = %+v", history)
	}
}

func TestCardAttachmentRollback(t *testing.T) {
	p := cardProject(t)
	cardRun(t, p, core.Request{Op: core.OpPluginWrite,
		Plugin: cardCall("ref.add", `{"title":"Only card","sources":["paper.md"]}`)})
	post := core.Request{Op: core.OpPost, Track: "alpha", Body: "Trial", RequestID: "attach"}
	for _, tc := range []struct{ input, code string }{
		{`{"cards":["R0001","R0002"]}`, core.ErrNotFound},
		{`{"cards":["R0001","R0001@v1"]}`, core.ErrInvalid},
		{`{"cards":["R0001@v0"]}`, core.ErrInvalid},
		{`{"cards":["R0001@v2"]}`, core.ErrNotFound},
	} {
		post.Plugin = cardCall("ref.cite", tc.input)
		cardError(t, p, post, tc.code)
	}
	if page := cardRead[research.Page[research.Citation]](t, p, "ref.used", "{}"); page.Total != 0 {
		t.Fatalf("failed attachments left links: %+v", page)
	}
	post.Plugin = cardCall("ref.cite", `{"cards":["R0001"]}`)
	if r := cardRun(t, p, post); r.Post.ID != "P0001" || r.Latest != 1 || r.Replayed {
		t.Fatalf("failed attachments consumed a post, event or receipt: %+v", r)
	}
}

func TestCardConcurrentRevisionConflict(t *testing.T) {
	p := cardProject(t)
	cardRun(t, p, core.Request{Op: core.OpPluginWrite,
		Plugin: cardCall("ref.add", `{"title":"Card","sources":["paper.md"]}`)})
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, actor := range []string{"Ada", "Bo"} {
		go func() {
			<-start
			_, err := p.Execute(t.Context(), core.Request{
				Op: core.OpPluginWrite, RequestID: actor, Actor: actor,
				Plugin: cardCall("ref.revise", `{"id":"R0001","expected_version":1,"body":"`+actor+`"}`),
			})
			results <- err
		}()
	}
	close(start)
	var conflicts int
	for range 2 {
		if err := <-results; err != nil {
			var ce *core.Error
			if !errors.As(err, &ce) || ce.Code != core.ErrConflict || ce.CurrentVersion != 2 {
				t.Errorf("unexpected revision error: %v", err)
			}
			conflicts++
		}
	}
	if conflicts != 1 {
		t.Fatalf("revision conflicts = %d, want 1", conflicts)
	}
	current := cardRead[research.CardDetail](t, p, "ref.show", `{"id":"R0001"}`)
	if current.Card.Version != 2 || current.Card.Actor != current.Card.Body {
		t.Fatalf("lost update: %+v", current.Card)
	}
}

func TestCardExternalSourceIsAName(t *testing.T) {
	p := cardProject(t)
	for _, name := range []string{"../notes.md", "C:\\private\\notes.md", "/var/notes.md", ".", ".."} {
		input, err := json.Marshal(map[string]any{"title": "External", "external": name, "sources": []string{"report.md"}})
		if err != nil {
			t.Fatal(err)
		}
		cardError(t, p, core.Request{Op: core.OpPluginWrite, Plugin: cardCall("ref.add", string(input))}, core.ErrInvalid)
	}
}
