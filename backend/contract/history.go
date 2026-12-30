package contract

import (
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func testReviewAndTrackHistory(t *testing.T, factory Factory) {
	exec := factory(t, "atlas")
	ctx := t.Context()
	run := func(req core.Request) core.Result {
		t.Helper()
		return mustExec(t, exec, ctx, req)
	}
	run(core.Request{Op: core.OpPost, Actor: "Mira", Body: "Check search."})
	const id = "I001"
	run(core.Request{Op: core.OpAsk, Actor: "Mira", Target: "P0001", Body: "Repro?"})
	claim := core.Request{Op: core.OpClaim, Actor: "Delta", Target: id}
	run(claim)
	run(claim) // No change.
	response := core.Request{Op: core.OpRespond, Actor: "Delta", Target: id, Body: "First\nanswer", RequestID: "answer-1"}
	run(response)
	run(core.Request{Op: core.OpRespond, Actor: "Mira", Target: id, PostID: "P0001"})
	run(core.Request{Op: core.OpSetTrack, Actor: "Mira", Track: id, Headline: "Start", NextStep: "Inspect", State: "active"})
	run(core.Request{Op: core.OpSetTrack, Actor: "Delta", Track: id, NextStep: "Ship"})
	run(core.Request{Op: core.OpImplement, Actor: "Delta", Target: id, Evidence: "build-a", Note: "Patch A"})
	run(core.Request{Op: core.OpVerify, Actor: "Mira", Target: id, Evidence: "test-a", Note: "Check A"})
	run(core.Request{Op: core.OpResolve, Actor: "Mira", Target: id, Disposition: core.DispositionDefer, Note: "Later"})
	run(core.Request{Op: core.OpReopen, Actor: "Delta", Target: id, Note: "Reproduced"})
	run(core.Request{Op: core.OpImplement, Actor: "Mira", Target: id, Evidence: "build-b", Note: "Patch B"})
	long := strings.Repeat("界", 320)
	run(core.Request{Op: core.OpVerify, Actor: "Delta", Target: id, Evidence: "test-b", Note: long})
	if !run(response).Replayed {
		t.Fatal("response retry was not replayed")
	}
	mustErrCode(t, exec, ctx, core.Request{Op: core.OpResolve, Actor: "Delta", Target: id,
		Disposition: core.DispositionDefer, ExpectedVersion: 1}, core.ErrConflict)

	catchup := run(core.Request{Op: core.OpCatchup, Actor: "Mira", Consumer: "all", Limit: 100})
	if len(catchup.Events) != 13 || catchup.Events[3].Change == nil || catchup.Events[3].Change.Note != response.Body {
		t.Fatalf("unexpected catchup events: %+v", catchup.Events)
	}
	run(core.Request{Op: core.OpAck, Actor: "Mira", Consumer: "all", Cursor: catchup.Cursor})
	show := run(core.Request{Op: core.OpShow, Target: id})
	it := requireItem(t, show)
	if !it.Verified || it.VerifiedNote != long || it.Note != "Patch B" || it.Version != 10 ||
		show.Total != 10 || len(show.Events) != 6 || !show.More {
		t.Fatalf("unexpected current state or preview: %+v", show)
	}
	thread := run(core.Request{Op: core.OpThread, Target: "P0001", IncludeHistory: true})
	if !thread.Truncated || len(thread.Events) != 6 || thread.Events[1].Change == nil ||
		thread.Events[1].Change.Note != response.Body || thread.Total != 0 || thread.More {
		t.Fatalf("unexpected thread preview: %+v", thread)
	}
	preview := run(core.Request{Op: core.OpHistory, Target: id, Offset: 9, Compact: true})
	if len(preview.Events) != 1 || preview.Events[0].Change == nil || !preview.Events[0].Change.Truncated ||
		preview.Events[0].Change.Note != strings.Repeat("界", 280) {
		t.Fatalf("unexpected compact note: %+v", preview.Events)
	}
	page := run(core.Request{Op: core.OpHistory, Target: id, Offset: 6})
	if len(page.Events) != 4 || page.More || page.Offset != 6 || page.Total != 10 {
		t.Fatalf("unexpected second page: %+v", page)
	}
	events := append(show.Events, page.Events...)
	want := []core.Change{
		{Claimant: "Delta"}, {Note: response.Body}, {PostID: "P0001"},
		{Evidence: "build-a", Note: "Patch A"}, {Evidence: "test-a", Note: "Check A"},
		{Disposition: core.DispositionDefer, Note: "Later"}, {Reason: core.ReopenRegression, Note: "Reproduced"},
		{Evidence: "build-b", Note: "Patch B"}, {Evidence: "test-b", Note: long},
	}
	for i, ev := range events[1:] {
		if ev.TargetVersion != i+2 || ev.Seq <= events[i].Seq || ev.Change == nil || *ev.Change != want[i] {
			t.Errorf("event %+v has change %+v, want %+v", ev, ev.Change, want[i])
		}
	}
	if events[5].Actor != "Mira" || events[9].Actor != "Delta" {
		t.Error("prior and current verifier must remain distinct")
	}
	tracks := run(core.Request{Op: core.OpHistory, Track: id})
	if len(tracks.Events) != 2 || tracks.Events[0].Change == nil || tracks.Events[0].Change.NextStep != "Inspect" ||
		tracks.Events[1].Change == nil || tracks.Events[1].Change.NextStep != "Ship" || tracks.Events[1].Change.Headline != "Start" {
		t.Fatalf("track history collided with item: %+v", tracks)
	}
	for _, req := range []core.Request{
		{Op: core.OpHistory}, {Op: core.OpHistory, Target: "P0001"},
		{Op: core.OpHistory, Target: id, Track: id}, {Op: core.OpHistory, Target: id, Offset: -1},
	} {
		mustErrCode(t, exec, ctx, req, core.ErrInvalid)
	}
}
