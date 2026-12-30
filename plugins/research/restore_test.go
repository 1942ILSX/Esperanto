package research_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/backend/sqlite"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/plugins/research"
)

func TestCardBackupRestoresIndependentHistoryAndLinks(t *testing.T) {
	home := t.TempDir()
	provider := sqlite.WithPlugins(research.New())
	original := cardOpen(t, provider, home, "source", true)
	add := core.Request{Op: core.OpPluginWrite, Actor: "Ada", RequestID: "paper",
		Plugin: cardCall("ref.add", `{"title":"Paper","sources":["paper.md"],"external":"paper.md","body":"# Sample\n\nStored Markdown."}`)}
	cardRun(t, original, add)
	cardRun(t, original, core.Request{Op: core.OpPost, Track: "alpha", Body: "Investigation",
		Plugin: cardCall("ref.cite", `{"cards":["R0001"]}`)})
	cardRun(t, original, core.Request{Op: core.OpPluginWrite, Actor: "Bo",
		Plugin: cardCall("ref.check", `{"id":"R0001","expected_version":1,"external":"paper.md","availability":"unavailable"}`)})
	cardRun(t, original, core.Request{Op: core.OpPost, Track: "beta", Body: "Follow-up",
		Plugin: cardCall("ref.cite", `{"cards":["R0001"]}`)})

	const latest = `{"id":"R0001"}`
	const old = `{"id":"R0001@v1"}`
	before := cardRead[research.CardDetail](t, original, "ref.show", latest)
	first := cardRead[research.CardDetail](t, original, "ref.show", old)
	if before.Card.Availability != "unavailable" || before.Card.CheckedAt == "" || before.Card.Version != 2 ||
		before.Card.Body != "# Sample\n\nStored Markdown." || before.Backlinks.Total != 2 ||
		first.Card.Availability != "unknown" || first.Card.CheckedAt != "" || first.Backlinks.Total != 1 {
		t.Fatalf("source check should preserve the snapshot and historical references: %+v, %+v", before, first)
	}

	// Backing up when the plugin is disabled must retain all plugin data.
	cardRun(t, original, core.Request{Op: core.OpPluginSet, Plugin: cardCall("disable", "")})
	snapshot := filepath.Join(t.TempDir(), "snapshot.db")
	project, err := provider.(backend.BackupProvider).Backup(t.Context(), home, "source", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	restore := provider.(backend.RestoreProvider)
	if err := restore.CheckRestore(t.Context(), home, "copy", snapshot); err != nil {
		t.Fatal(err)
	}
	report, err := restore.Restore(t.Context(), home, "copy", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if report.Project.ID != project.ID || report.Project.Name != "copy" || report.NewGeneration == report.OldGeneration {
		t.Fatalf("unexpected restore identity: %+v", report)
	}

	restored := cardOpen(t, provider, home, "copy", false)
	cardError(t, restored, core.Request{Op: core.OpPluginRead, Plugin: cardCall("ref.show", latest)}, core.ErrUnavailable)
	cardRun(t, restored, core.Request{Op: core.OpPluginSet, Plugin: cardCall("enable", "")})
	for input, want := range map[string]research.CardDetail{latest: before, old: first} {
		got := cardRead[research.CardDetail](t, restored, "ref.show", input)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s changed on restore: got %+v, want %+v", input, got, want)
		}
	}
	if replay := cardRun(t, restored, add); !replay.Replayed || replay.Project != report.Project {
		t.Fatalf("original receipt did not match the restored project: %+v", replay)
	}

	// The two projects keep the same logical ID, but subsequent writes must
	// be local to the chosen project, including its receipts and backlinks.
	cardRun(t, restored, core.Request{Op: core.OpPluginWrite,
		Plugin: cardCall("ref.revise", `{"id":"R0001","expected_version":2,"body":"Copy only"}`)})
	cardRun(t, original, core.Request{Op: core.OpPluginSet, Plugin: cardCall("enable", "")})
	if got := cardRead[research.CardDetail](t, original, "ref.show", latest); !reflect.DeepEqual(got, before) {
		t.Fatalf("editing the restored copy changed the original: %+v", got)
	}
}

func TestCardDataSurvivesHostsWithoutMatchingPlugin(t *testing.T) {
	home := t.TempDir()
	provider := sqlite.WithPlugins(research.New())
	project := cardOpen(t, provider, home, "atlas", true)
	cardRun(t, project, core.Request{Op: core.OpPluginWrite,
		Plugin: cardCall("ref.add", `{"title":"Archived","sources":["paper.md"]}`)})
	cardRun(t, project, core.Request{Op: core.OpPost, Body: "Traced",
		Plugin: cardCall("ref.cite", `{"cards":["R0001"]}`)})

	other := research.New()
	other.Manifest.Version++
	for _, variant := range []backend.Provider{sqlite.New(), sqlite.WithPlugins(other)} {
		host := cardOpen(t, variant, home, "atlas", false)
		list := cardRun(t, host, core.Request{Op: core.OpPlugins})
		if len(list.Plugins) != 1 || !list.Plugins[0].Enabled || list.Plugins[0].Available {
			t.Fatalf("host capabilities = %+v", list.Plugins)
		}
		cardError(t, host, core.Request{Op: core.OpPluginSet, Plugin: cardCall("enable", "")}, core.ErrUnavailable)
		cardError(t, host, core.Request{Op: core.OpPluginRead,
			Plugin: cardCall("ref.show", `{"id":"R0001"}`)}, core.ErrUnavailable)
		if got := cardRun(t, host, core.Request{Op: core.OpShow, Target: "P0001"}); got.Post.Body != "Traced" {
			t.Fatalf("ordinary read lost the post: %+v", got)
		}
		cardRun(t, host, core.Request{Op: core.OpReply, Target: "P0001", Body: "Still available"})
	}
	got := cardRead[research.CardDetail](t, project, "ref.show", `{"id":"R0001"}`)
	if got.Card.Title != "Archived" || got.CurrentVersion != 1 || got.Backlinks.Total != 1 {
		t.Fatalf("ordinary discussion changed the card: %+v", got)
	}
}
