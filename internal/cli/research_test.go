package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/backend/sqlite"
	"github.com/1942ILSX/Esperanto/config/fileconfig"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/plugins/research"
)

func newResearchCLI(t *testing.T) *cliEnv {
	t.Helper()
	env := newCLIEnv(t)
	env.env["ESPERANTO_PROJECT"] = "atlas"
	env.connector = &DirectConnector{
		Config:  fileconfig.Provider{Getenv: func(k string) string { return env.env[k] }},
		Backend: sqlite.WithPlugins(research.New()),
	}
	env.mustRunText("post", "--track", "sample X", "Source report")
	if rr := env.run("ref", "list", "--json"); rr.code != 6 || decodeJSONError(t, rr).Code != core.ErrUnavailable {
		t.Fatalf("unexpected availability before plugin enable: %+v", rr)
	}
	env.mustRunText("plugin", "enable", "research")
	return env
}

func researchOutput[T any](env *cliEnv, args ...string) T {
	env.t.Helper()
	res := env.mustRunJSON(append(args, "--json")...)
	var out T
	if err := json.Unmarshal(res.Extensions[research.Name], &out); err != nil {
		env.t.Fatalf("%v: decode result: %v", args, err)
	}
	return out
}

func checkResearchText(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in:\n%s", part, text)
		}
	}
}

func TestResearchCLIHelpAndInvalidArguments(t *testing.T) {
	env := newCLIEnv(t)
	for _, cmd := range []string{"ref", "baseline", "ledger", "profile"} {
		text := env.mustRunText(cmd, "--help")
		checkResearchText(t, text, "plugin enable research", "Usage:", "--expected-version")
		if want := env.mustRunText("help", cmd); want != text {
			t.Fatalf("help %s and %s --help differ", cmd, cmd)
		}
	}
	for _, args := range [][]string{
		{"baseline", "select", "B0001"},
		{"baseline", "select", "B0001", "--release", "--track", "x"},
		{"baseline", "history", "--release", "--default"},
		{"baseline", "show", "B0001", "--track", "x"},
		{"baseline", "show", ""},
		{"baseline", "add", "--track", "x"},
		{"baseline", "clear", "--track", " "},
		{"ledger", "search", "two", "words"},
		{"ledger", "reopen", "L0001", "--verdict", "NULL"},
		{"ledger", "history", "L0001", "--offset", "-1"},
		{"profile", "show"},
		{"profile", "set", "--track", "x", "--card", "R0001", "--clear-cards"},
		{"profile", "set", "--track", "x", "--objective", "\xff"},
		{"ref", "list", "--body", "-"},
	} {
		rr := env.run(append([]string{"-p", "atlas", "--json"}, args...)...)
		if rr.code != 2 || decodeJSONError(t, rr).Code != core.ErrInvalid {
			t.Fatalf("%v accepted invalid flags: %+v", args, rr)
		}
	}
	env.assertHomeUntouched()
}

func TestResearchCLIBaselineSelection(t *testing.T) {
	env := newResearchCLI(t)
	first := researchOutput[research.Baseline](env, "baseline", "add", "--title", "Official A", "--revision", "v1", "--digest", "sha256:a", "--dataset", "Panel X", "--result", "60%", "--protocol", "trial 1", "--post", "P0001")
	if first.ID != "B0001" || first.PostID != "P0001" || first.Dataset != "Panel X" || first.Result != "60%" || first.Protocol != "trial 1" || first.ArtifactRevision != "v1" || first.Digest != "sha256:a" {
		t.Fatalf("incomplete baseline: %+v", first)
	}
	env.mustRunText("baseline", "add", "--title", "Candidate B", "--dataset", "Panel Y", "--result", "65%")
	env.mustRunText("baseline", "select", "B0001", "--release", "--expected-version", "1", "--reason", "published")
	env.mustRunText("baseline", "select", "B0002", "--default", "--expected-version", "1", "--reason", "new panel")
	show := env.mustRunText("baseline", "show", "--track", "sample X")
	checkResearchText(t, show, "Official release", "B0001", "Panel X", "60%", "Research baseline [sample X]", "inherited from default", "B0002", "Panel Y", "65%", "selection v2", "new panel")
	if strings.Contains(show, "+5") {
		t.Fatalf("cross-panel score comparison: %s", show)
	}
	rr := env.run("baseline", "select", "B0001", "--track", "sample X", "--expected-version", "1", "--reason", "stale", "--json")
	if rr.code != 4 || decodeJSONError(t, rr).CurrentVersion != 2 {
		t.Fatalf("obsolete inherited version: %+v", rr)
	}
	env.mustRunText("baseline", "select", "B0001", "--track", "sample X", "--expected-version", "2", "--reason", "repeat")
	env.mustRunText("baseline", "clear", "--track", "sample X", "--expected-version", "3", "--reason", "resume")
	history := researchOutput[research.Page[research.BaselineChange]](env, "baseline", "history", "--track", "sample X", "--limit", "1")
	if history.Total != 2 || !history.More || len(history.Entries) != 1 || history.Entries[0].NewID != "B0002" || history.Entries[0].OldID != "B0001" {
		t.Fatalf("selection history: %+v", history)
	}
	checkResearchText(t, env.mustRunText("brief", "--track", "sample X"), "B0001", "B0002", "inherited from default")
	page := researchOutput[research.Page[research.Baseline]](env, "baseline", "list", "--query", "Candidate")
	if page.Total != 1 || page.Entries[0].ID != "B0002" {
		t.Fatalf("catalog query: %+v", page)
	}
}

func TestResearchCLICardsAndProfiles(t *testing.T) {
	env := newResearchCLI(t)
	path := filepath.Join(t.TempDir(), "sample.md")
	const original = "# Reference\nOnly on sample X\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	card := researchOutput[research.Card](env, "ref", "import", path, "--topic", "research")
	if card.Body != original || card.Title != "sample.md" || !slices.Equal(card.Sources, []string{"sample.md"}) {
		t.Fatalf("import lost source or leaked local path: %+v", card)
	}
	env.mustRunText("ref", "add", "--source", "paper", "--title", "Another", "--external", "unavailable.md")
	missing := researchOutput[research.Card](env, "ref", "check", "R0002", filepath.Join(t.TempDir(), "unavailable.md"), "--expected-version", "1")
	if missing.Availability != "unavailable" {
		t.Fatalf("external file: %+v", missing)
	}
	env.mustRunText("post", "--card", "R0001", "--track", "sample X", "Uses card")
	profile := researchOutput[research.Profile](env, "profile", "set", "--track", "sample X", "--objective", "measure", "--hypothesis", "A", "--protocol", "v1", "--card", "R0001", "--card", "R0002", "--expected-version", "0")
	if !slices.Equal(profile.Cards, []string{"R0001@v1", "R0002@v2"}) || profile.Version != 1 {
		t.Fatalf("first profile: %+v", profile)
	}
	env.mustRunTextStdin("New details", "ref", "revise", "R0001", "--expected-version", "1", "--title", "Changed", "--body", "-")
	checkResearchText(t, env.mustRunText("show", "P0002"), "R0001@v1", "sample.md", "updated: v2")
	checkResearchText(t, env.mustRunText("ref", "show", "R0001@v1"), original, "updated: v2", "P0002")
	patched := researchOutput[research.Profile](env, "profile", "set", "--track", "sample X", "--objective", "measure again", "--expected-version", "1")
	if !slices.Equal(profile.Cards, patched.Cards) || patched.Version != 2 {
		t.Fatalf("unchanged pins: %+v", patched)
	}
	checkResearchText(t, env.mustRunText("brief", "--track", "sample X"), "R0001@v1", "R0002@v2", "measure again")
	cleared := researchOutput[research.Profile](env, "profile", "set", "--track", "sample X", "--clear-cards", "--expected-version", "2")
	if len(cleared.Cards) != 0 || cleared.Objective != "measure again" {
		t.Fatalf("cleared profile: %+v", cleared)
	}
	checkResearchText(t, env.mustRunText("profile", "history", "--track", "sample X", "--limit", "2"), "R0001@v1", "--offset 2")
	env.mustRunText("plugin", "disable", "research")
	if got := env.mustRunJSON("brief", "--track", "sample X", "--json"); got.Extensions["research"] != nil {
		t.Fatalf("disabled plugin still contributed to brief: %+v", got.Extensions)
	}
	env.mustRunText("plugin", "enable", "research")
	checkResearchText(t, env.mustRunText("ref", "show", "R0001@v1"), original, "updated: v2", "P0002")
}

func TestResearchCLILedger(t *testing.T) {
	env := newResearchCLI(t)
	args := []string{"ledger", "add", "--from", "P0001", "--hypothesis", "A improves coverage", "--topic", "coverage", "--conditions", "v1 sample X", "--verdict", "NULL", "--reason", "No signal", "--retry-when", "rules change", "--request-id", "test-add", "--json"}
	if env.mustRunJSON(args...).Replayed || !env.mustRunJSON(args...).Replayed {
		t.Fatal("retry did not replay ledger write")
	}
	search := researchOutput[research.Page[research.LedgerEntry]](env, "ledger", "search", "coverage", "--track", "sample X", "--topic", "coverage", "--verdict", "NULL")
	if search.Total != 1 || search.Entries[0].From != "P0001" || search.Entries[0].Conditions != "v1 sample X" || search.Entries[0].RetryWhen != "rules change" {
		t.Fatalf("ledger query: %+v", search)
	}
	reopened := env.mustRunText("ledger", "reopen", "L0001", "--expected-version", "1", "--change-reason", "Rules changed in v2", "--evidence", "report.md")
	checkResearchText(t, reopened, "REOPENED", "previous verdict NULL", "Rules changed in v2")
	checkResearchText(t, env.mustRunText("brief", "--track", "sample X"), "L0001", "ledger list --track 'sample X'", "v1 sample X", "rules change", "REOPENED")
	env.mustRunText("ledger", "revise", "L0001", "--expected-version", "2", "--change-reason", "Concluded v2", "--conditions", "v2 sample Y", "--verdict", "CLOSED")
	checkResearchText(t, env.mustRunText("ledger", "show", "L0001@v1"), "[NULL]", "v1 sample X")
	checkResearchText(t, env.mustRunText("ledger", "history", "L0001", "--limit", "1"), "[CLOSED]", "v2 sample Y", "--offset 1")
	page := researchOutput[research.Page[research.LedgerEntry]](env, "ledger", "list", "--state", "REOPENED")
	if page.Total != 0 {
		t.Fatalf("old reopened entry still counted: %+v", page)
	}
}

func TestResearchCLIMissingPluginResult(t *testing.T) {
	req := core.Request{Op: core.OpPluginWrite, RequestID: "r123", Plugin: pluginCall("research", "ref.add", nil)}
	for _, mode := range []bool{true, false} {
		var b bytes.Buffer
		err := formatResult(&b, renderContext{op: req.Op, req: req}, core.Result{}, mode)
		var ce *core.Error
		if !errors.As(err, &ce) || ce.Code != core.ErrUnavailable || ce.RequestID != req.RequestID || b.Len() != 0 {
			t.Fatalf("mode=%v output=%q missing action error: %v", mode, b.String(), err)
		}
	}
}

// A client can receive exact CAS versions larger than a JSON float can
// represent. The version a person copies must survive text rendering, too.
func TestResearchCLISelectionAndPreviewHints(t *testing.T) {
	data := json.RawMessage(`{
		"baselines": {
			"release": {"scope":"release","source":"unknown","version":1},
			"research": {
				"scope":"track","source":"track","track":"trial","version":9007199254740993,
				"baseline":{"id":"B0001","version":1,"title":"trial…"},"truncated":true
			}
		},
		"ledger": {
			"action":"ledger.list","track":"trial","total":2,"offset":0,"more":true,
			"entries":[{"id":"L0001","version":2,"verdict":"NULL","truncated":true}]
		}
	}`)
	var b bytes.Buffer
	if err := formatExtension(&b, "research", data); err != nil {
		t.Fatal(err)
	}
	checkResearchText(t, b.String(), "selection v9007199254740993", "baseline show B0001", "ledger show L0001@v2", "ledger list --track trial")
}
