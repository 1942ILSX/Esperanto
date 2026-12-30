package contract

import (
	"fmt"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func testFoldByTrack(t *testing.T, factory Factory) {
	exec := factory(t, "atlas")
	run := func(req core.Request) core.Result {
		t.Helper()
		return mustExec(t, exec, t.Context(), req)
	}
	run(core.Request{Op: core.OpPost, Track: "quiet", Body: "Awaiting review"})
	for n := 1; n <= 11; n++ {
		run(core.Request{Op: core.OpPost, Track: "busy", Body: fmt.Sprintf("Progress %d", n)})
	}
	run(core.Request{Op: core.OpSetTrack, Track: "empty", Headline: "Planning"})
	run(core.Request{Op: core.OpAsk, Target: "P0002", To: "Mira", Body: "Please check."})
	chronological := run(core.Request{Op: core.OpBrief})
	if len(chronological.Posts) != 10 || chronological.Posts[0].ID != "P0012" ||
		chronological.Posts[9].ID != "P0003" || chronological.Total != 12 {
		t.Fatalf("default chronology changed: %+v", chronological)
	}
	scoped := run(core.Request{Op: core.OpBrief, Track: "quiet", Actor: "Mira"})
	if len(scoped.Tracks) != 1 || scoped.Tracks[0].Name != "quiet" || scoped.Pending != 0 ||
		scoped.NeedsYouTotal != 0 || len(scoped.Posts) != 1 || scoped.Posts[0].Track != "quiet" {
		t.Fatalf("unexpected track scope: %+v", scoped)
	}
	fold := core.Request{Op: core.OpBrief, FoldByTrack: true}
	page := run(fold)
	if page.Total != 2 || page.More || len(page.Tracks) != 2 || len(page.Posts) != 2 ||
		page.Tracks[0].Name != "busy" || page.Tracks[0].Count != 11 || page.Posts[0].Body != "Progress 11" ||
		page.Tracks[1].Name != "quiet" || page.Tracks[1].Count != 1 || page.Posts[1].Body != "Awaiting review" {
		t.Fatalf("wrong per-track heads: %+v", page)
	}
	catchup := core.Request{Op: core.OpCatchup, Consumer: "reader", Actor: "Mira"}
	cursor := run(catchup).Cursor
	ack := run(core.Request{Op: core.OpAck, Cursor: cursor, Consumer: "reader", Actor: "Mira"})
	fold.Limit = 1
	if first := run(fold); !first.More || len(first.Posts) != 1 || first.Posts[0].Track != "busy" {
		t.Fatalf("wrong first page: %+v", first)
	}
	// A later revision on a less active track must stay on its page.
	revision := run(core.Request{Op: core.OpRevise, Target: "P0001", ExpectedVersion: 1, Body: "Ready"})
	fold.Offset = 1
	second := run(fold)
	if second.Total != 2 || second.Offset != 1 || second.More || len(second.Tracks) != 1 ||
		second.Tracks[0].Count != 1 || len(second.Posts) != 1 || second.Posts[0].ID != revision.Post.ID {
		t.Fatalf("wrong second page after revision: %+v", second)
	}
	expanded := run(core.Request{Op: core.OpListPosts, Track: "busy", Offset: 10, Limit: 1})
	if expanded.Total != 11 || len(expanded.Posts) != 1 || expanded.Posts[0].ID != "P0002" {
		t.Fatalf("missing earlier post: %+v", expanded)
	}
	if after := run(catchup); after.AckedSeq != ack.AckedSeq || after.Latest != revision.Latest || len(after.Events) != 1 {
		t.Fatalf("fold changed reader state: %+v", after)
	}
	if item := run(core.Request{Op: core.OpShow, Target: "I001"}).Item; item.Version != 1 || item.Status != core.StatusOpen {
		t.Fatalf("fold changed review: %+v", item)
	}
}
