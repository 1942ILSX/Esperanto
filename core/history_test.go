package core

import (
	"strings"
	"testing"
)

func TestHistoryWithUnindexedStore(t *testing.T) {
	svc, _ := newEdgeTestService(t, "atlas", "generation")
	run := func(req Request) Result {
		t.Helper()
		res, err := svc.Execute(t.Context(), req)
		if err != nil {
			t.Fatalf("%s: %v", req.Op, err)
		}
		return res
	}
	run(Request{Op: OpPost, Body: "Search"})
	run(Request{Op: OpAsk, Target: "P0001", Body: "Did it work?"})
	run(Request{Op: OpClaim, Target: "I001", Actor: "Mira", To: "Delta"})
	run(Request{Op: OpClaim, Target: "I001", Actor: "Delta", Release: true})
	run(Request{Op: OpSetTrack, Track: "I001", Headline: "Other work"})
	run(Request{Op: OpAck, Cursor: run(Request{Op: OpCatchup}).Cursor})
	note := strings.Repeat("内容", 2000)
	run(Request{Op: OpRespond, Target: "I001", Note: note, PostID: "P0001"})
	page := run(Request{Op: OpCatchup, MaxBytes: 3000})
	if len(page.Events) != 1 || page.Events[0].Change == nil || !page.Events[0].Change.Truncated ||
		!page.Truncated || marshalSize(t, page) > 3000 {
		t.Fatalf("long note prevented progress: %d events, %d bytes", len(page.Events), marshalSize(t, page))
	}
	run(Request{Op: OpAck, Cursor: page.Cursor})
	if len(run(Request{Op: OpCatchup}).Events) != 0 {
		t.Fatal("ACK failed to advance past the preview")
	}
	req := Request{Op: OpHistory, Target: "I001", Offset: 1}
	res := run(req)
	if res.Total != 4 || len(res.Events) != 3 || res.Events[0].Change.Claimant != "Delta" ||
		res.Events[1].Detail != "released" || res.Events[2].Change.Note != note || res.Events[2].Change.PostID != "P0001" {
		t.Fatal("history lost an action, mixed in a track or returned a preview")
	}
	res.Events[2].Change.Note = "mutated"
	if run(req).Events[2].Change.Note != note {
		t.Fatal("changing a result rewrote stored history")
	}
}
