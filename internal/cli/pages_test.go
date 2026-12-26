package cli

import (
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/core"
)

func TestListWithoutSearch(t *testing.T) {
	env := newCLIEnv(t)
	env.env["ESPERANTO_PROJECT"] = "atlas"
	for _, args := range [][]string{
		{"--as", "human", "post", "--track", "engine", "--kind", "decision", "First"},
		{"--as", "codex", "post", "--track", "engine", "--kind", "idea", "Second"},
		{"--as", "human", "post", "--track", "engine", "--kind", "decision", "Third"},
		{"--as", "human", "post", "--track", "misc", "--kind", "decision", "Fourth"},
		{"--as", "human", "ask", "P0001", "--to", "codex", "Check one"},
		{"--as", "human", "ask", "P0003", "--to", "codex", "Check two"},
		{"--as", "peer", "ask", "P0004", "--to", "codex", "Check three"},
		{"--as", "reviewer", "claim", "I001", "--expected-version", "1"},
	} {
		env.mustRunText(args...)
	}
	for _, tc := range []struct {
		args  []string
		total int
		more  bool
		id    string
	}{
		{[]string{"posts", "--track", "engine", "--author", "human", "--kind", "decision", "--limit", "1"}, 2, true, "P0003"},
		{[]string{"posts", "--offset", "3"}, 4, false, "P0001"},
		{[]string{"posts", "--kind", "proposal"}, 0, false, ""},
		{[]string{"reviews", "--author", "human", "--to", "codex", "--track", "engine", "--filter", "open", "--limit", "1"}, 2, true, "I001"},
		{[]string{"reviews", "--status", "open", "--post", "p0003"}, 1, false, "I002"},
		{[]string{"reviews", "--status", "claimed", "--to", "codex"}, 1, false, "I001"},
		{[]string{"reviews", "--filter", "unverified", "--offset", "2"}, 3, false, "I003"},
		{[]string{"reviews", "--status", "resolved"}, 0, false, ""},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			r := env.mustRunJSON(append(tc.args, "--json")...)
			if r.Total != tc.total || r.More != tc.more || r.Project.Name != "atlas" || r.Latest != 8 {
				t.Fatalf("page = %+v", r)
			}
			var ids []string
			for _, p := range r.Posts {
				ids = append(ids, p.ID)
			}
			for _, it := range r.Items {
				ids = append(ids, it.ID)
			}
			if strings.Join(ids, ",") != tc.id {
				t.Fatalf("page IDs = %v, want %q", ids, tc.id)
			}
		})
	}
	for _, cmd := range []string{"posts", "reviews"} {
		output := env.mustRunText(cmd, "--offset", "1", "--limit", "1")
		if !strings.Contains(output, "2–2 of ") || !strings.Contains(output, "--offset 2") {
			t.Fatalf("missing page range or next offset: %s", output)
		}
	}
	env.mustRunText("--as", "human", "revise", "P0004", "--expected-version", "1", "New version")
	if got := env.mustRunJSON("posts", "--history", "--json"); got.Total != 5 {
		t.Errorf("history total=%d, want 5", got.Total)
	}
	if got := env.mustRunJSON("posts", "--json"); got.Total != 4 {
		t.Errorf("current total=%d, want 4", got.Total)
	}
	for _, args := range [][]string{{"posts", "extra"}, {"posts", "--limit", "0"}, {"reviews", "--offset", "-1"}, {"reviews", "--status", "unknown"}, {"reviews", "--filter", "unknown"}, {"posts", "--kind", "invalid"}} {
		rr := env.run(append(args, "--json")...)
		if rr.code != 2 || decodeJSONError(t, rr).Code != core.ErrInvalid {
			t.Fatalf("unexpected result for %v: %+v", args, rr)
		}
	}
}
