package cli

import (
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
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
		{[]string{"--as", "codex", "reviews", "--filter", "needs-you", "--compact", "--limit", "1"}, 2, true, "I002"},
		{[]string{"--as", "codex", "reviews", "--filter", "waiting"}, 1, false, "I001"},
		{[]string{"--as", "reviewer", "reviews", "--filter", "needs-you", "--to", "codex"}, 1, false, "I001"},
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

func TestCompactReadsAndThreadPages(t *testing.T) {
	env := newCLIEnv(t)
	env.env["ESPERANTO_PROJECT"] = "atlas"
	env.mustRunText("post", "--kind", "decision", "Root body")
	env.mustRunText("reply", "P0001", "First answer")
	env.mustRunText("reply", "P0001", "Second answer")
	env.mustRunText("post", "--cites", "P0001", "Source text")

	for _, args := range [][]string{{"posts"}, {"brief"}, {"search", "answer"}} {
		short := env.mustRunJSON(append(args, "--compact", "--json")...)
		if len(short.Posts) == 0 {
			t.Fatalf("empty result for %v", args)
		}
		for _, p := range append(short.Posts, short.RecentDecisions...) {
			if !p.Truncated || p.Body != "" || p.Title == "" {
				t.Fatalf("bad compact record for %v: %+v", args, p)
			}
		}
	}
	first := env.mustRunText("thread", "P0001", "--limit", "1")
	if !strings.Contains(first, "Root body") || !strings.Contains(first, "--offset 1") {
		t.Fatalf("missing page guidance: %s", first)
	}
	page := env.mustRunJSON("thread", "P0001", "--offset", "1", "--limit", "1", "--compact", "--json")
	if page.Total != 3 || page.Offset != 1 || page.Omitted != 1 || !page.More ||
		len(page.Posts) != 1 || page.Posts[0].ID != "P0003" || !page.Posts[0].Truncated ||
		page.Post == nil || page.Post.Body != "Root body" || page.Post.Truncated {
		t.Fatalf("second page: %+v", page)
	}
	short := env.mustRunJSON("show", "P0001", "--compact", "--json")
	full := env.mustRunJSON("show", "P0001", "--json")
	if len(short.Backlinks) != 1 || !short.Backlinks[0].Truncated || short.Backlinks[0].Body != "" ||
		short.Post == nil || short.Post.Body != "Root body" ||
		len(full.Backlinks) != 1 || full.Backlinks[0].Body != "Source text" {
		t.Fatalf("compact and full backlinks: %+v and %+v", short.Backlinks, full.Backlinks)
	}
	for _, args := range [][]string{
		{"thread", "P0001", "--depth", "2", "--offset", "1"},
		{"thread", "P0001", "--offset", "-1"},
		{"reply", "P0001", "--compact", "unexpected"},
	} {
		if rr := env.run(append(args, "--json")...); rr.code != 2 || decodeJSONError(t, rr).Code != core.ErrInvalid {
			t.Fatalf("expected invalid for %v: %+v", args, rr)
		}
	}
}
