package core

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// A project-wide page of older work can contain nothing for this reader.
func TestPersonalQueuesBeyondFirstPage(t *testing.T) {
	store := newMemStore(Project{ID: "project", Name: "Atlas"}, "g1")
	add := func(author, to string, count int) {
		for range count {
			id := fmt.Sprintf("I%03d", len(store.state.itemOrder)+1)
			store.state.itemOrder = append(store.state.itemOrder, id)
			store.state.items[id] = Item{
				ID: id, Status: StatusOpen, Author: author, Recipient: to,
				Track: "engine", Body: strings.Repeat("好", 400), Quote: "quoted text",
			}
		}
	}
	add("Mira", "Zoe", 201)
	add("Mira", "Iris", 207)
	add("Iris", "Mira", 1)
	service := NewService(store)
	ctx := WithIdentity(t.Context(), "Iris")
	read := func(req Request) Result {
		t.Helper()
		result, err := service.Execute(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	for _, op := range []string{OpBrief, OpCatchup} {
		got := read(Request{Op: op, Compact: true})
		if got.Pending != 409 || got.NeedsYouTotal != 207 || got.WaitingTotal != 1 || len(got.NeedsYou) != 200 || len(got.Waiting) != 1 {
			t.Fatalf("%s pending=%d, needs=%d/%d waiting=%d/%d", op, got.Pending, len(got.NeedsYou), got.NeedsYouTotal, len(got.Waiting), got.WaitingTotal)
		}
		item := got.NeedsYou[0]
		if item.ID != "I202" || !item.Truncated || item.Quote != "" || !utf8.ValidString(item.Body) || utf8.RuneCountInString(item.Body) != 280 {
			t.Fatalf("incorrect preview: %+v", item)
		}
	}
	tail := read(Request{Op: OpListItems, Filter: "needs-you", Offset: 200, Track: "engine", Author: "Mira"})
	if len(tail.Items) != 7 || tail.Total != 207 || tail.More || tail.Offset != 200 || tail.Items[6].ID != "I408" || tail.Items[6].Quote == "" || tail.Items[6].Truncated {
		t.Fatalf("wrong final page: %d rows, %d total", len(tail.Items), tail.Total)
	}
	middle := read(Request{Op: OpListItems, Filter: "needs-you", Offset: 198, Limit: 3})
	if !middle.More || len(middle.Items) != 3 || middle.Items[0].ID != "I400" || middle.Items[2].ID != "I402" {
		t.Fatalf("wrong page across a storage boundary: %+v", middle)
	}
	waiting := read(Request{Op: OpListItems, Filter: "waiting", Compact: true})
	if waiting.Total != 1 || len(waiting.Items) != 1 || waiting.Items[0].ID != "I409" || !waiting.Items[0].Truncated {
		t.Fatalf("wrong waiting queue: %+v", waiting)
	}
	none := read(Request{Op: OpListItems, Filter: "waiting", Track: "other"})
	if none.Total != 0 || none.More {
		t.Fatalf("unrelated track: %+v", none)
	}
}

func TestCompactCatchupKeepsCursorAndItemDetail(t *testing.T) {
	svc, _ := newEdgeTestService(t, "queues", "g1")
	ctx := WithIdentity(t.Context(), "Mira")
	run := func(req Request) Result {
		t.Helper()
		got, err := svc.Execute(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	post := run(Request{Op: OpPost, Body: "Some text", Kind: KindProposal}).Post
	item := run(Request{Op: OpAsk, Target: post.ID, Body: "Check this", Quote: "Some text"}).Item
	full := run(Request{Op: OpCatchup})
	brief := run(Request{Op: OpCatchup, Compact: true})
	if full.Cursor != brief.Cursor || full.Total != brief.Total || len(brief.Posts) != 1 || !brief.Posts[0].Truncated || brief.Posts[0].Body != "" ||
		len(brief.NeedsYou) != 1 || !brief.NeedsYou[0].Truncated || brief.NeedsYou[0].Quote != "" || brief.Truncated {
		t.Fatalf("invalid compact catchup: %+v", brief)
	}
	run(Request{Op: OpAck, Cursor: brief.Cursor})
	next := run(Request{Op: OpCatchup, Compact: true})
	if next.Total != 0 || len(next.NeedsYou) != 1 || !next.NeedsYou[0].Truncated {
		t.Fatalf("ACK lost open review: %+v", next)
	}
	detail := run(Request{Op: OpShow, Target: item.ID, Compact: true})
	if detail.Item == nil || detail.Item.Quote != item.Quote || detail.Item.Truncated {
		t.Fatalf("missing full item: %+v", detail)
	}
}

func TestAttachedReviewPreviews(t *testing.T) {
	svc, _ := newEdgeTestService(t, "attached", "g1")
	ctx := WithIdentity(t.Context(), "Mira")
	run := func(req Request) Result {
		t.Helper()
		got, err := svc.Execute(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	post := run(Request{Op: OpPost, Body: "Source"}).Post
	var ids []string
	for i := range 6 {
		item := run(Request{Op: OpAsk, Target: post.ID, Body: fmt.Sprintf("Review %d", i), Quote: "Source"}).Item
		ids = append(ids, item.ID)
	}

	for _, op := range []string{OpShow, OpThread} {
		preview := run(Request{Op: op, Target: post.ID, Compact: true})
		if preview.ItemTotal != len(ids) || len(preview.Items) != 4 {
			t.Fatalf("%s returned %d of %d", op, len(preview.Items), preview.ItemTotal)
		}
		for i, item := range preview.Items {
			if item.ID != ids[i+2] || !item.Truncated || item.Quote != "" {
				t.Fatalf("%s preview %d: %+v", op, i, item)
			}
		}
		full := run(Request{Op: op, Target: post.ID})
		if len(full.Items) != len(ids) || full.Items[0].Truncated || full.Items[0].Quote != "Source" {
			t.Fatalf("%s lost full reviews: %+v", op, full.Items)
		}
	}
	page := run(Request{Op: OpListItems, PostID: post.ID, Limit: 2, Offset: 1, Compact: true})
	if len(page.Items) != 2 || page.Items[0].ID != ids[1] || !page.More || page.Total != len(ids) {
		t.Fatalf("cannot read earlier reviews: %+v", page)
	}
	detail := run(Request{Op: OpShow, Target: ids[5], Compact: true})
	if detail.Item == nil || detail.Item.Truncated || detail.Item.Quote != "Source" {
		t.Fatalf("lost full review: %+v", detail.Item)
	}
}
