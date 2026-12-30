package cli

import (
	"strings"
	"testing"
)

func TestReviewNotesSurviveResolution(t *testing.T) {
	env := newCLIEnv(t)
	env.env["ESPERANTO_PROJECT"] = "atlas"
	env.mustRunText("post", "Search results")
	env.mustRunText("ask", "P0001", "What is still unknown?")
	env.mustRunText("--as", "Delta", "respond", "I001", "--note", "Not tested yet.")
	env.mustRunText("--as", "Mira", "resolve", "I001", "--disposition", "DEFER", "--note", "Try tomorrow.")
	for _, args := range [][]string{{"show", "I001"}, {"catchup"}, {"history", "I001"}, {"thread", "P0001", "--history"}} {
		out := env.mustRunText(args...)
		for _, want := range []string{"Not tested yet.", "Try tomorrow.", "Delta", "Mira"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v output missing %q:\n%s", args, want, out)
			}
		}
	}
}

func TestHistoryOptions(t *testing.T) {
	env := newCLIEnv(t)
	env.env["ESPERANTO_PROJECT"] = "atlas"
	env.mustRunText("post", "Search")
	env.mustRunText("ask", "P0001", "How?")
	env.mustRunText("respond", "I001", "--note", strings.Repeat("a", 300))
	env.mustRunText("track", "set", "I001", "--headline", "Search", "--next", "Test")
	if track := env.mustRunText("history", "--track", "I001"); !strings.Contains(track, "Test") || strings.Contains(track, "respond") {
		t.Errorf("bad track: %q", track)
	}
	if first := env.mustRunText("history", "I001", "--limit", "1"); !strings.Contains(first, "history I001 --offset 1") {
		t.Errorf("bad continuation: %q", first)
	}
	page := env.mustRunJSON("--json", "history", "i001", "--offset", "1", "--compact")
	if page.Total != 2 || page.More || len(page.Events) != 1 || page.Events[0].Change == nil || !page.Events[0].Change.Truncated {
		t.Errorf("bad compact page: %+v", page)
	}
	for _, args := range [][]string{{"history"}, {"history", "I001", "--track", "main"}, {"history", "P0001"}} {
		if result := env.run(args...); result.code == 0 {
			t.Errorf("%v succeeded unexpectedly", args)
		}
	}
}
