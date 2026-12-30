package research_test

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/backend/sqlite"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/plugins/research"
)

func TestProfileKeepsPinnedCardsWithTrack(t *testing.T) {
	provider, home := sqlite.WithPlugins(research.New()), t.TempDir()
	p := cardOpen(t, provider, home, "lab", true)
	cardRun(t, p, core.Request{Op: core.OpPost, Track: "alpha", Body: "A"})
	cardRun(t, p, core.Request{Op: core.OpSetTrack, Track: "beta", Headline: "B"})
	cardRun(t, p, ledgerWrite("ref.add", `{"title":"Initial","sources":["methods.md"]}`))
	old := cardRead[research.Profile](t, p, "profile.show", `{"track":"alpha"}`)
	if old.ID != "alpha" || old.Version != 0 || old.Track != "alpha" || len(old.Cards) != 0 {
		t.Fatalf("unset profile = %+v", old)
	}
	create := ledgerWrite("profile.set", `{"track":"alpha","objective":"Trial","hypothesis":"A improves B","protocol":"Panel X","cards":["R0001"]}`)
	create.RequestID = "profile-alpha"
	first := cardData[research.Profile](t, cardRun(t, p, create))
	if first.ID != "alpha" || first.Track != "alpha" || first.Actor != "Ada" || first.Version != 1 || first.Time == "" || !slices.Equal(first.Cards, []string{"R0001@v1"}) {
		t.Fatalf("initial profile = %+v", first)
	}
	cardRun(t, p, ledgerWrite("ref.revise", `{"id":"R0001","expected_version":1,"title":"Revised"}`))
	if replay := cardRun(t, p, create); !replay.Replayed || !reflect.DeepEqual(cardData[research.Profile](t, replay), first) {
		t.Fatalf("wrong replay: %+v", replay)
	}
	if ce := cardError(t, p, ledgerWrite("profile.set", `{"track":"alpha","objective":"Lost update"}`), core.ErrConflict); ce.CurrentVersion != 1 {
		t.Fatalf("conflict = %+v", ce)
	}
	updated := ledgerWrite("profile.set", `{"track":"alpha","protocol":"Panel Y","expected_version":1}`)
	updated.Actor = "Grace"
	second := cardData[research.Profile](t, cardRun(t, p, updated))
	if second.Version != 2 || second.Protocol != "Panel Y" || second.Actor != "Grace" || second.Objective != first.Objective || second.Hypothesis != first.Hypothesis || !slices.Equal(second.Cards, first.Cards) {
		t.Fatalf("patch changed unrelated data: %+v", second)
	}
	cardError(t, p, updated, core.ErrConflict)
	cardRun(t, p, ledgerWrite("ledger.add", ledgerFixture))
	type overview struct {
		Profile *research.Profile                   `json:"profile"`
		Ledger  research.Page[research.LedgerEntry] `json:"ledger"`
	}
	brief := cardData[overview](t, cardRun(t, p, core.Request{Op: core.OpBrief, Track: "alpha"}))
	if !reflect.DeepEqual(brief.Profile, &second) || brief.Ledger.Total != 1 {
		t.Fatalf("wrong brief: %+v", brief)
	}
	for _, track := range []string{"", "beta"} {
		other := cardData[overview](t, cardRun(t, p, core.Request{Op: core.OpBrief, Track: track}))
		if other.Profile != nil {
			t.Errorf("profile leaked to %q: %+v", track, other.Profile)
		}
	}
	// Restore into a second project and mutate only the restored profile.
	path := filepath.Join(t.TempDir(), "snapshot.db")
	if _, err := provider.(backend.BackupProvider).Backup(t.Context(), home, "lab", path); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.(backend.RestoreProvider).Restore(t.Context(), home, "copy", path); err != nil {
		t.Fatal(err)
	}
	copyProject := cardOpen(t, provider, home, "copy", false)
	restored := cardData[overview](t, cardRun(t, copyProject, core.Request{Op: core.OpBrief, Track: "alpha"}))
	if !reflect.DeepEqual(brief, restored) {
		t.Fatalf("restore changed brief: %+v, want %+v", restored, brief)
	}
	card := cardRead[research.CardDetail](t, copyProject, "ref.show", `{"id":"R0001@v1"}`)
	if card.Card.Title != "Initial" || card.CurrentVersion != 2 {
		t.Fatalf("lost card history: %+v", card)
	}
	clear := ledgerWrite("profile.set", `{"track":"alpha","cards":[],"expected_version":2}`)
	third := cardData[research.Profile](t, cardRun(t, copyProject, clear))
	if len(third.Cards) != 0 || third.Version != 3 {
		t.Fatalf("clearing cards = %+v", third)
	}
	history := cardRead[research.Page[research.Profile]](t, copyProject, "profile.history", `{"track":"alpha","offset":2,"limit":1}`)
	if history.Total != 3 || len(history.Entries) != 1 || !reflect.DeepEqual(history.Entries[0], first) || history.More {
		t.Fatalf("history = %+v", history)
	}
	if original := cardRead[research.Profile](t, p, "profile.show", `{"track":"alpha"}`); !reflect.DeepEqual(original, second) {
		t.Fatalf("original changed: %+v", original)
	}
}

func TestProfileValidation(t *testing.T) {
	p := cardProject(t)
	cardRun(t, p, core.Request{Op: core.OpSetTrack, Track: "alpha"})
	cardRun(t, p, ledgerWrite("ref.add", `{"title":"Initial","sources":["methods.md"]}`))
	for _, input := range []string{
		`{"track":"alpha"}`,
		`{"track":"alpha","objective":"  "}`,
		`{"track":"alpha","cards":["R0001","R0001@v1"]}`,
		`{"track":"alpha","cards":["P0001"]}`,
		`{"track":"alpha","objective":"trial","expected_version":-1}`,
		`{"track":"alpha","trial":"unexpected"}`,
		`{"track":"alpha","objective":"\u0000"}`,
		`{"track":"alpha","hypothesis":"` + strings.Repeat("x", 4097) + `"}`,
		`{"track":"","objective":"trial"}`,
	} {
		cardError(t, p, ledgerWrite("profile.set", input), core.ErrInvalid)
	}
	for _, input := range []string{
		`{"track":"absent","objective":"trial"}`,
		`{"track":"alpha","cards":["R0001@v99"]}`,
		`{"track":"alpha","cards":["R0001","R0002"]}`,
	} {
		cardError(t, p, ledgerWrite("profile.set", input), core.ErrNotFound)
	}
	cardError(t, p, core.Request{Op: core.OpPluginRead, Plugin: cardCall("profile.show", `{"track":"absent"}`)}, core.ErrNotFound)
	if h := cardRead[research.Page[research.Profile]](t, p, "profile.history", `{"track":"alpha"}`); h.Total != 0 {
		t.Fatalf("invalid profile persisted: %+v", h)
	}
}
