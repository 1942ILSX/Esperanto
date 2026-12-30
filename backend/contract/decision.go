package contract

import (
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func testDecisionRevisionPreview(t *testing.T, factory Factory) {
	exec := factory(t, "decisions")
	run := func(req core.Request) core.Result {
		t.Helper()
		return mustExec(t, exec, t.Context(), req)
	}
	first := requirePost(t, run(core.Request{
		Op: core.OpPost, Kind: core.KindDecision, Title: "Start", Summary: "Proceed", Body: "Start",
	}))
	revised := requirePost(t, run(core.Request{
		Op: core.OpRevise, Target: first.ID, ExpectedVersion: 1, Body: "Pause\n\nGet approval",
	}))
	if revised.Title != "Pause" || revised.Summary != "" || revised.Supersedes != first.ID {
		t.Fatalf("revision inherited obsolete metadata: %+v", revised)
	}
	long := strings.Repeat("界", 279) + "😀"
	body := long + " read the details"
	last := requirePost(t, run(core.Request{
		Op: core.OpRevise, Target: revised.ID, Title: "New title", Body: body,
	}))
	for _, compact := range []bool{true, false} {
		brief := run(core.Request{Op: core.OpBrief, Compact: compact})
		for _, posts := range [][]core.Post{brief.Posts, brief.RecentDecisions} {
			if len(posts) != 1 {
				t.Fatalf("brief returned %d posts, want one current decision", len(posts))
			}
			p := posts[0]
			if p.ID != last.ID || p.Title != "New title" || p.Supersedes != revised.ID ||
				p.RootID != first.ID || p.Version != 3 || p.Summary != "" {
				t.Errorf("incorrect decision metadata: %+v", p)
			}
			if compact {
				if p.Body != "" || !p.Truncated || p.Preview != long+"…" {
					t.Errorf("invalid compact preview: %+v", p)
				}
			} else if p.Body != body || p.Truncated || p.Preview != "" {
				t.Errorf("preview altered the full post: %+v", p)
			}
		}
	}
	proposal := requirePost(t, run(core.Request{
		Op: core.OpRevise, Target: last.ID, Kind: core.KindProposal, Summary: "Review first", Body: "Hold",
	}))
	if proposal.Title != "Hold" {
		t.Errorf("proposal title = %q, want Hold", proposal.Title)
	}
	rows := run(core.Request{Op: core.OpBrief, Compact: true}).RecentDecisions
	if len(rows) != 1 || rows[0].Summary != "Review first" || rows[0].Preview != "" {
		t.Fatalf("explicit summary lost: %+v", rows)
	}
}
