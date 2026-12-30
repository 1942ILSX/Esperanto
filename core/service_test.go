package core

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const testCursorSecret = "synthetic-cursor-secret"

func TestValidateBoundsAndNormalization(t *testing.T) {
	t.Run("preserves body quote anchor verbatim", func(t *testing.T) {
		req := normalizeRequest(Request{
			Op:     "  POST ",
			Actor:  " alice ",
			Track:  " auth ",
			Target: " p0001 ",
			Body:   "  line 1\nline 2  ",
			Quote:  "  quoted  ",
			Anchor: " L10:L12 ",
			Kind:   " Decision ",
			Refs:   []string{" doc.md ", "", "doc.md", "spec.md"},
			Cites:  []string{"p0001", " P0001 ", "p0002"},
		})
		if req.Op != OpPost || req.Actor != "alice" || req.Track != "auth" || req.Target != "P0001" {
			t.Fatalf("unexpected normalization: %+v", req)
		}
		if req.Body != "  line 1\nline 2  " || req.Quote != "  quoted  " || req.Anchor != " L10:L12 " {
			t.Fatalf("body/quote/anchor must be preserved verbatim: body=%q quote=%q anchor=%q", req.Body, req.Quote, req.Anchor)
		}
		if req.Kind != KindDecision {
			t.Fatalf("expected kind %q, got %q", KindDecision, req.Kind)
		}
		if len(req.Refs) != 2 || req.Refs[0] != "doc.md" || req.Refs[1] != "spec.md" {
			t.Fatalf("unexpected refs: %v", req.Refs)
		}
		if len(req.Cites) != 2 || req.Cites[0] != "P0001" || req.Cites[1] != "P0002" {
			t.Fatalf("unexpected cites: %v", req.Cites)
		}
	})

	t.Run("rejects oversized and invalid fields", func(t *testing.T) {
		cases := []struct {
			name string
			req  Request
		}{
			{"body too large", Request{Body: strings.Repeat("a", maxBodyBytes+1)}},
			{"title too long", Request{Title: strings.Repeat("é", maxTitleRunes+1)}},
			{"too many refs", Request{Refs: make([]string, maxRefsCount+1)}},
			{"request id too long", Request{RequestID: strings.Repeat("a", maxRequestIDLen+1)}},
			{"request id space", Request{RequestID: "bad id"}},
			{"request id control", Request{RequestID: "bad\nid"}},
			{"request id non-ascii", Request{RequestID: "bad-é"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := validateBounds(tc.req)
				assertCode(t, err, ErrInvalid)
			})
		}
	})

	t.Run("accepts max boundary request id", func(t *testing.T) {
		if err := validateRequestID(strings.Repeat("x", maxRequestIDLen)); err != nil {
			t.Fatalf("expected valid request_id, got %v", err)
		}
	})

	t.Run("derive title strips headings and truncates by runes", func(t *testing.T) {
		got := deriveTitle("\n\n  ###  Hello Title  \nsecond line")
		if got != "Hello Title" {
			t.Fatalf("got %q, want %q", got, "Hello Title")
		}
		long := strings.Repeat("é", 100)
		got = deriveTitle(long)
		if utf8.RuneCountInString(got) != derivedTitleRunes {
			t.Fatalf("got %d runes, want %d", utf8.RuneCountInString(got), derivedTitleRunes)
		}
	})
}

func TestCursorEncodingAndTampering(t *testing.T) {
	fh := computeFilterHash("auth", "alice")
	if computeFilterHash("a:b", "c") == computeFilterHash("a", "b:c") {
		t.Fatal("filter hash must not collide across field boundaries")
	}

	if _, err := encodeCursor(cursorPayload{
		ProjectID: "proj-1", Generation: "gen-1", Consumer: "alice:alice", FilterHash: fh, Seq: 1,
	}, ""); !hasCode(err, ErrInternal) {
		t.Fatalf("expected ErrInternal on empty secret, got %v", err)
	}

	raw, err := encodeCursor(cursorPayload{
		ProjectID:  "proj-1",
		Generation: "gen-1",
		Consumer:   "alice:alice",
		FilterHash: fh,
		Seq:        7,
	}, testCursorSecret)
	if err != nil {
		t.Fatalf("encodeCursor failed: %v", err)
	}
	cur, cerr := decodeCursor(raw, testCursorSecret)
	if cerr != nil {
		t.Fatalf("decodeCursor failed: %v", cerr)
	}
	if err := verifyCursor(cur, "proj-1", "gen-1", "alice:alice", fh); err != nil {
		t.Fatalf("verifyCursor failed: %v", err)
	}

	assertCode(t, verifyCursor(cur, "proj-2", "gen-1", "alice:alice", fh), ErrConflict)
	assertCode(t, verifyCursor(cur, "proj-1", "gen-2", "alice:alice", fh), ErrConflict)
	assertCode(t, verifyCursor(cur, "proj-1", "gen-1", "bob:bob", fh), ErrConflict)
	assertCode(t, verifyCursor(cur, "proj-1", "gen-1", "alice:alice", computeFilterHash("other", "alice")), ErrConflict)

	parts := strings.Split(raw, ".")
	tamperPayload := func(jsonStr string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(jsonStr)) + "." + parts[1]
	}
	signPayload := func(jsonStr string) string {
		b := []byte(jsonStr)
		return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(signCursorBytes(b, testCursorSecret))
	}

	// Wrong secret rejects valid cursor.
	if _, err := decodeCursor(raw, "wrong-secret"); !hasCode(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for wrong secret, got %v", err)
	}

	badPayloads := []string{
		"",
		"!!!not-base64!!!",
		parts[0],       // unsigned payload
		raw + ".extra", // extra dot segment
		parts[0] + ".", // empty signature
		"." + parts[1], // empty payload
		tamperPayload(`{"v":1,"project_id":"proj-1","generation":"gen-1","consumer":"alice:alice","filter_hash":"` + fh + `","seq":99}`), // tampered seq
		tamperPayload(`{"v":1,"project_id":"proj-1","generation":"gen-1","consumer":"bob:bob","filter_hash":"` + fh + `","seq":7}`),      // tampered consumer
		signPayload(`{"v":1,"project_id":"p","generation":"g","consumer":"c","filter_hash":"f","seq":1,"extra":true}`),                   // unknown field
		signPayload(`{"v":2,"project_id":"p","generation":"g","consumer":"c","filter_hash":"f","seq":1}`),                                // unsupported version
		signPayload(`{"v":1,"project_id":"p","generation":"g","consumer":"c","filter_hash":"f","seq":-1}`),                               // negative seq
		signPayload(`{"v":1,"project_id":"","generation":"g","consumer":"c","filter_hash":"f","seq":1}`),                                 // missing field
		signPayload(`{"v":1,"project_id":"p","generation":"g","consumer":"c","filter_hash":"f","seq":1} {}`),                             // trailing data
	}
	for i, bad := range badPayloads {
		_, err := decodeCursor(bad, testCursorSecret)
		if !hasCode(err, ErrInvalid) {
			t.Fatalf("case %d: expected ErrInvalid, got %v", i, err)
		}
	}
}

func TestReceiptHashing(t *testing.T) {
	base := Request{
		Op:        OpPost,
		RequestID: "req-1",
		Body:      "hello world",
		Track:     "core",
		Refs:      nil,
		Limit:     10,
		Offset:    0,
		MaxBytes:  1024,
		Depth:     1,
		Query:     "foo",
		Filter:    "current",
	}
	sameLogical := base
	sameLogical.RequestID = "req-2"
	sameLogical.Refs = []string{}
	sameLogical.Limit = 99
	sameLogical.Offset = 50
	sameLogical.MaxBytes = 4096
	sameLogical.Depth = 5
	sameLogical.Query = "bar"
	sameLogical.Filter = "open"
	sameLogical.IncludeHistory = true

	h1 := computeRequestHash(base, "alice")
	h2 := computeRequestHash(sameLogical, "alice")
	if h1 != h2 {
		t.Fatalf("expected identical hashes when only excluded fields differ: %s vs %s", h1, h2)
	}

	if computeRequestHash(base, "bob") == h1 {
		t.Fatal("expected different hash when resolved actor differs")
	}

	diffBody := base
	diffBody.Body = "hello world!"
	if computeRequestHash(diffBody, "alice") == h1 {
		t.Fatal("expected different hash when body differs")
	}
}

func TestServiceWorkflowAndIdempotency(t *testing.T) {
	store := newMemStore(Project{ID: "proj-test", Name: "Test"}, "gen-1")
	svc := NewService(store)
	tick := 0
	baseTime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc.now = func() time.Time {
		tick++
		return baseTime.Add(time.Duration(tick) * time.Second)
	}

	aliceCtx := WithIdentity(context.Background(), "alice")
	bobCtx := WithIdentity(context.Background(), "bob")

	// Unknown op.
	_, err := svc.Execute(aliceCtx, Request{Op: "nope"})
	assertCode(t, err, ErrInvalid)

	// Set track metadata, then post to it and ensure metadata is preserved.
	if _, err := svc.Execute(aliceCtx, Request{
		Op:       OpSetTrack,
		Track:    "auth",
		Headline: "Auth redesign",
		NextStep: "Review spec",
		State:    "active",
	}); err != nil {
		t.Fatalf("set_track failed: %v", err)
	}

	postRes, err := svc.Execute(aliceCtx, Request{
		Op:        OpPost,
		RequestID: "r1",
		Actor:     "alice-display",
		Track:     "auth",
		Kind:      KindProposal,
		Body:      "# Token Format\nUse opaque tokens.",
		Limit:     5,
	})
	if err != nil {
		t.Fatalf("post failed: %v", err)
	}
	if postRes.SchemaVersion != SchemaVersion || postRes.Project.ID != "proj-test" || postRes.RequestID != "r1" || postRes.Replayed {
		t.Fatalf("unexpected post envelope: %+v", postRes)
	}
	if postRes.Post.Title != "Token Format" || postRes.Post.ID != "P0001" {
		t.Fatalf("unexpected post: %+v", postRes.Post)
	}

	// Preserve existing track metadata.
	tracksRes, err := svc.Execute(aliceCtx, Request{Op: OpListTracks})
	if err != nil {
		t.Fatalf("list_tracks failed: %v", err)
	}
	if len(tracksRes.Tracks) != 1 || tracksRes.Tracks[0].Headline != "Auth redesign" {
		t.Fatalf("track metadata was overwritten: %+v", tracksRes.Tracks)
	}

	// Replay with same identity and different excluded pagination field.
	replayRes, err := svc.Execute(aliceCtx, Request{
		Op:        OpPost,
		RequestID: "r1",
		Actor:     "alice-display",
		Track:     "auth",
		Kind:      KindProposal,
		Body:      "# Token Format\nUse opaque tokens.",
		Limit:     99,
	})
	if err != nil {
		t.Fatalf("replay failed: %v", err)
	}
	if !replayRes.Replayed || replayRes.Post.ID != "P0001" {
		t.Fatalf("expected replayed P0001, got %+v", replayRes)
	}

	// Conflicting payload with same identity + request_id.
	_, err = svc.Execute(aliceCtx, Request{
		Op:        OpPost,
		RequestID: "r1",
		Actor:     "alice-display",
		Track:     "auth",
		Kind:      KindProposal,
		Body:      "Different body",
	})
	assertCode(t, err, ErrConflict)

	// Different authenticated identity with same request_id + same display Actor must NOT replay.
	bobPost, err := svc.Execute(bobCtx, Request{
		Op:        OpPost,
		RequestID: "r1",
		Actor:     "alice-display",
		Track:     "auth",
		Kind:      KindNote,
		Body:      "Bob note",
	})
	if err != nil {
		t.Fatalf("bob post failed: %v", err)
	}
	if bobPost.Replayed || bobPost.Post.ID != "P0002" {
		t.Fatalf("expected separate post P0002 for bob identity, got %+v", bobPost)
	}

	// Revise P0001 -> P0003, then revising P0001 again conflicts with CurrentPost=P0003.
	revRes, err := svc.Execute(aliceCtx, Request{
		Op:     OpRevise,
		Target: "p0001",
		Body:   "Use short-lived opaque tokens.",
	})
	if err != nil {
		t.Fatalf("revise failed: %v", err)
	}
	if revRes.Post.ID != "P0003" || revRes.Post.Version != 2 || revRes.Post.Supersedes != "P0001" {
		t.Fatalf("unexpected revision: %+v", revRes.Post)
	}
	_, err = svc.Execute(aliceCtx, Request{
		Op:     OpRevise,
		Target: "P0001",
		Body:   "Stale edit",
	})
	var ce *Error
	if !errors.As(err, &ce) || ce.Code != ErrConflict || ce.CurrentPost == nil || ce.CurrentPost.ID != "P0003" {
		t.Fatalf("expected conflict pointing to P0003, got %v", err)
	}

	// Item lifecycle separation: ask -> claim -> respond -> implement -> verify -> resolve -> reopen.
	askRes, err := svc.Execute(aliceCtx, Request{
		Op:     OpAsk,
		Target: "P0003",
		Body:   "Check rotation",
		Quote:  "  opaque tokens  ",
		Anchor: "L2",
		To:     "bob",
	})
	if err != nil {
		t.Fatalf("ask failed: %v", err)
	}
	itemID := askRes.Item.ID
	if askRes.Item.Quote != "  opaque tokens  " || askRes.Item.Status != StatusOpen {
		t.Fatalf("unexpected item: %+v", askRes.Item)
	}

	// Claim by bob, conflict if alice tries to self-claim.
	claimRes, err := svc.Execute(bobCtx, Request{Op: OpClaim, Target: itemID})
	if err != nil || claimRes.Item.Status != StatusClaimed {
		t.Fatalf("claim failed: %+v, %v", claimRes.Item, err)
	}
	_, err = svc.Execute(aliceCtx, Request{Op: OpClaim, Target: itemID})
	assertCode(t, err, ErrConflict)

	// Respond does not verify or resolve.
	respRes, err := svc.Execute(bobCtx, Request{Op: OpRespond, Target: itemID, PostID: "P0002", Note: "Addressed"})
	if err != nil {
		t.Fatalf("respond failed: %v", err)
	}
	if respRes.Item.Status != StatusResponded || respRes.Item.Verified {
		t.Fatalf("respond must set RESPONDED without verifying: %+v", respRes.Item)
	}

	// Implement does not verify or resolve.
	impRes, err := svc.Execute(bobCtx, Request{Op: OpImplement, Target: itemID, Evidence: "commit-abc"})
	if err != nil {
		t.Fatalf("implement failed: %v", err)
	}
	if !impRes.Item.Implemented || impRes.Item.Verified || impRes.Item.Status != StatusResponded {
		t.Fatalf("unexpected implement result: %+v", impRes.Item)
	}

	// Verify requires evidence and does not resolve.
	_, err = svc.Execute(aliceCtx, Request{Op: OpVerify, Target: itemID})
	assertCode(t, err, ErrInvalid)
	verRes, err := svc.Execute(aliceCtx, Request{Op: OpVerify, Target: itemID, Evidence: "P0002", Note: "Looks good"})
	if err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if !verRes.Item.Verified || verRes.Item.Status != StatusResponded {
		t.Fatalf("verify must not resolve: %+v", verRes.Item)
	}

	// Resolve sets RESOLVED + Disposition without changing Verified.
	resRes, err := svc.Execute(aliceCtx, Request{Op: OpResolve, Target: itemID, Disposition: "accept", Note: "Ship it"})
	if err != nil {
		t.Fatalf("resolve failed: %v", err)
	}
	if resRes.Item.Status != StatusResolved || resRes.Item.Disposition != DispositionAccept {
		t.Fatalf("unexpected resolve result: %+v", resRes.Item)
	}

	// Reopen (default: regression) preserves response/evidence/implemented and
	// historical verification provenance while clearing active Verified so it
	// counts as unverified and signals re-verification.
	reopenRes, err := svc.Execute(aliceCtx, Request{Op: OpReopen, Target: itemID, Note: "Need another check"})
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	it := reopenRes.Item
	if it.Status != StatusOpen || it.Disposition != "" || !it.Implemented || it.Verified ||
		!it.HasPriorVerification() || it.VerifiedBy != "alice" || it.VerifiedAt == "" ||
		it.EvidenceID != "P0002" || it.VerifiedNote != "Looks good" ||
		len(it.ResponseIDs) != 1 || len(it.EvidenceIDs) != 1 {
		t.Fatalf("reopen did not preserve/clear expected fields: %+v", it)
	}

	// Catchup + ACK monotonicity + MaxBytes trimming keeps cursor aligned to last included event.
	cu, err := svc.Execute(bobCtx, Request{Op: OpCatchup, Track: "auth", Actor: "bob"})
	if err != nil {
		t.Fatalf("catchup failed: %v", err)
	}
	if cu.Cursor == "" || len(cu.Events) == 0 || len(cu.NeedsYou) != 1 {
		t.Fatalf("unexpected catchup: events=%d needsYou=%d cursor=%q", len(cu.Events), len(cu.NeedsYou), cu.Cursor)
	}
	if _, err := svc.Execute(bobCtx, Request{Op: OpAck, Track: "auth", Actor: "bob", Cursor: cu.Cursor}); err != nil {
		t.Fatalf("ack failed: %v", err)
	}
	// Filter mismatch rejected.
	_, err = svc.Execute(bobCtx, Request{Op: OpAck, Track: "other", Actor: "bob", Cursor: cu.Cursor})
	assertCode(t, err, ErrConflict)
	// Behind cursor rejected.
	oldCur, err := encodeCursor(cursorPayload{
		ProjectID:  "proj-test",
		Generation: "gen-1",
		Consumer:   encodeConsumerKey("bob", "bob"),
		FilterHash: computeFilterHash("auth", "bob"),
		Seq:        1,
	}, testCursorSecret)
	if err != nil {
		t.Fatalf("encodeCursor failed: %v", err)
	}
	_, err = svc.Execute(bobCtx, Request{Op: OpAck, Track: "auth", Actor: "bob", Cursor: oldCur})
	assertCode(t, err, ErrConflict)
	// After ACK, catchup has 0 new events (no ack loop) and STILL shows unresolved work.
	cu2, err := svc.Execute(bobCtx, Request{Op: OpCatchup, Track: "auth", Actor: "bob"})
	if err != nil {
		t.Fatalf("second catchup failed: %v", err)
	}
	if len(cu2.Events) != 0 || len(cu2.NeedsYou) != 1 {
		t.Fatalf("expected 0 events and 1 unresolved item after ack, got events=%d needsYou=%d", len(cu2.Events), len(cu2.NeedsYou))
	}
	if cu2.Items != nil {
		t.Fatalf("expected catchup to omit duplicate Items, got %+v", cu2.Items)
	}

	// MaxBytes trimming aligns cursor with last included event and updates Total.
	cuTrim, err := svc.Execute(aliceCtx, Request{Op: OpCatchup, MaxBytes: 900})
	if err != nil {
		t.Fatalf("trimmed catchup failed: %v", err)
	}
	if !cuTrim.Truncated {
		t.Fatalf("expected truncated catchup")
	}
	if cuTrim.Total != len(cuTrim.Events) {
		t.Fatalf("expected Total (%d) == len(Events) (%d)", cuTrim.Total, len(cuTrim.Events))
	}
	if cuTrim.Items != nil {
		t.Fatalf("expected trimmed catchup to omit duplicate Items, got %+v", cuTrim.Items)
	}
	parsed, cerr := decodeCursor(cuTrim.Cursor, testCursorSecret)
	if cerr != nil {
		t.Fatalf("decode trimmed cursor failed: %v", cerr)
	}
	var wantSeq int64
	if len(cuTrim.Events) > 0 {
		wantSeq = cuTrim.Events[len(cuTrim.Events)-1].Seq
	}
	if parsed.Seq != wantSeq {
		t.Fatalf("cursor seq %d does not match last included event seq %d", parsed.Seq, wantSeq)
	}

	// Show + Thread + Brief.
	showRes, err := svc.Execute(aliceCtx, Request{Op: OpShow, Target: "P0003"})
	if err != nil || showRes.Post == nil || len(showRes.Items) != 1 {
		t.Fatalf("show P0003 failed: %+v, %v", showRes, err)
	}
	threadRes, err := svc.Execute(aliceCtx, Request{Op: OpThread, Target: "P0003", Depth: 1, Limit: 10})
	if err != nil || threadRes.Post == nil || len(threadRes.Posts) == 0 {
		t.Fatalf("thread P0003 failed: %+v, %v", threadRes, err)
	}
	briefRes, err := svc.Execute(aliceCtx, Request{Op: OpBrief, Actor: "alice"})
	if err != nil || len(briefRes.Waiting) != 1 {
		t.Fatalf("brief failed: waiting=%d err=%v", len(briefRes.Waiting), err)
	}
}

func TestWriteRollbackOnError(t *testing.T) {
	store := newMemStore(Project{ID: "proj-rb", Name: "Rollback"}, "gen-1")
	svc := NewService(store)
	ctx := WithIdentity(context.Background(), "alice")

	// Reply to missing post with a request_id must NOT save receipt or event.
	_, err := svc.Execute(ctx, Request{
		Op:        OpReply,
		RequestID: "rb-1",
		Target:    "P9999",
		Body:      "orphan reply",
	})
	assertCode(t, err, ErrNotFound)

	if len(store.state.receipts) != 0 || len(store.state.events) != 0 || len(store.state.posts) != 0 {
		t.Fatalf("expected clean rollback, got receipts=%d events=%d posts=%d",
			len(store.state.receipts), len(store.state.events), len(store.state.posts))
	}
}

func TestReviewRegressions(t *testing.T) {
	t.Run("search defaults to excluding history", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-s", Name: "Search"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")

		p1, err := svc.Execute(ctx, Request{Op: OpPost, Track: "core", Body: "uniquealpha v1"})
		if err != nil {
			t.Fatalf("post failed: %v", err)
		}
		if _, err := svc.Execute(ctx, Request{Op: OpRevise, Target: p1.Post.ID, Body: "uniquealpha v2"}); err != nil {
			t.Fatalf("revise failed: %v", err)
		}

		res, err := svc.Execute(ctx, Request{Op: OpSearch, Query: "uniquealpha"})
		if err != nil {
			t.Fatalf("search failed: %v", err)
		}
		if res.Total != 1 || len(res.Posts) != 1 || res.Posts[0].Body != "uniquealpha v2" {
			t.Fatalf("expected only current revision by default, got total=%d posts=%+v", res.Total, res.Posts)
		}

		for _, tc := range []Request{
			{Op: OpSearch, Query: "uniquealpha", Filter: "history"},
			{Op: OpSearch, Query: "uniquealpha", Filter: "all"},
			{Op: OpSearch, Query: "uniquealpha", IncludeHistory: true},
		} {
			hres, err := svc.Execute(ctx, tc)
			if err != nil {
				t.Fatalf("history search failed (%+v): %v", tc, err)
			}
			if hres.Total != 2 {
				t.Fatalf("expected 2 posts with %+v, got %d", tc, hres.Total)
			}
		}
	})

	t.Run("ack receipt hash distinguishes Author vs Actor", func(t *testing.T) {
		reqAuthor := Request{Op: OpAck, Author: "alice", Cursor: "cur"}
		reqActor := Request{Op: OpAck, Actor: "alice", Cursor: "cur"}
		if computeRequestHash(reqAuthor, "alice") == computeRequestHash(reqActor, "alice") {
			t.Fatal("expected distinct request hashes for Author vs Actor")
		}
	})

	t.Run("different identities with same Consumer do not share ACK state", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-ack", Name: "Ack"}, "gen-1")
		svc := NewService(store)
		aliceCtx := WithIdentity(context.Background(), "alice")
		bobCtx := WithIdentity(context.Background(), "bob")

		if _, err := svc.Execute(aliceCtx, Request{Op: OpPost, Track: "alpha", Body: "msg 1"}); err != nil {
			t.Fatalf("post alpha failed: %v", err)
		}
		if _, err := svc.Execute(aliceCtx, Request{Op: OpPost, Track: "beta", Body: "msg 2"}); err != nil {
			t.Fatalf("post beta failed: %v", err)
		}

		// Track filter excludes beta events while advancing cursor past them.
		aliceCU, err := svc.Execute(aliceCtx, Request{Op: OpCatchup, Track: "alpha", Consumer: "shared"})
		if err != nil {
			t.Fatalf("alice catchup failed: %v", err)
		}
		if len(aliceCU.Events) != 1 || aliceCU.Total != 1 || aliceCU.Items != nil {
			t.Fatalf("expected 1 filtered event and nil Items, got total=%d events=%d items=%+v", aliceCU.Total, len(aliceCU.Events), aliceCU.Items)
		}
		if _, err := svc.Execute(aliceCtx, Request{Op: OpAck, Track: "alpha", Consumer: "shared", Cursor: aliceCU.Cursor}); err != nil {
			t.Fatalf("alice ack failed: %v", err)
		}

		// Bob cannot ACK Alice's cursor even with identical Consumer/Track.
		_, err = svc.Execute(bobCtx, Request{Op: OpAck, Track: "alpha", Consumer: "shared", Cursor: aliceCU.Cursor})
		assertCode(t, err, ErrConflict)

		// Bob's catchup still starts at seq 0.
		bobCU, err := svc.Execute(bobCtx, Request{Op: OpCatchup, Track: "alpha", Consumer: "shared"})
		if err != nil {
			t.Fatalf("bob catchup failed: %v", err)
		}
		if bobCU.AckedSeq != 0 || len(bobCU.Events) != 1 {
			t.Fatalf("expected bob unacked with 1 alpha event, got acked=%d events=%d", bobCU.AckedSeq, len(bobCU.Events))
		}
	})

	t.Run("consumerKey avoids delimiter collisions across identity and consumer", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-ck", Name: "ConsumerKey"}, "gen-1")
		svc := NewService(store)
		ctxA := WithIdentity(context.Background(), "alice")
		ctxAB := WithIdentity(context.Background(), "alice:bob")

		if encodeConsumerKey("alice", "bob:s1") == encodeConsumerKey("alice:bob", "s1") {
			t.Fatal("encodeConsumerKey collided across identity/consumer boundary")
		}

		if _, err := svc.Execute(ctxA, Request{Op: OpPost, Track: "alpha", Body: "msg 1"}); err != nil {
			t.Fatalf("post failed: %v", err)
		}

		// Use the same display Actor so filterHash is identical and only consumerKey isolates state.
		cuA, err := svc.Execute(ctxA, Request{Op: OpCatchup, Track: "alpha", Actor: "shared", Consumer: "bob:s1"})
		if err != nil {
			t.Fatalf("alice catchup failed: %v", err)
		}
		if len(cuA.Events) != 1 {
			t.Fatalf("expected 1 event for alice, got %d", len(cuA.Events))
		}
		if _, err := svc.Execute(ctxA, Request{Op: OpAck, Track: "alpha", Actor: "shared", Consumer: "bob:s1", Cursor: cuA.Cursor}); err != nil {
			t.Fatalf("alice ack failed: %v", err)
		}

		// (identity="alice:bob", consumer="s1") must not be able to ACK alice's cursor.
		_, err = svc.Execute(ctxAB, Request{Op: OpAck, Track: "alpha", Actor: "shared", Consumer: "s1", Cursor: cuA.Cursor})
		assertCode(t, err, ErrConflict)

		// (identity="alice:bob", consumer="s1") must still start unacked at seq 0.
		cuAB, err := svc.Execute(ctxAB, Request{Op: OpCatchup, Track: "alpha", Actor: "shared", Consumer: "s1"})
		if err != nil {
			t.Fatalf("alice:bob catchup failed: %v", err)
		}
		if cuAB.AckedSeq != 0 || len(cuAB.Events) != 1 {
			t.Fatalf("expected alice:bob unacked with 1 event, got acked=%d events=%d", cuAB.AckedSeq, len(cuAB.Events))
		}
	})

	t.Run("post and reply reject supersedes relation", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-rel", Name: "Rel"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")

		p1, err := svc.Execute(ctx, Request{Op: OpPost, Body: "base"})
		if err != nil {
			t.Fatalf("base post failed: %v", err)
		}
		_, err = svc.Execute(ctx, Request{Op: OpPost, Target: p1.Post.ID, Relation: RelSupersedes, Body: "bad"})
		assertCode(t, err, ErrInvalid)
		_, err = svc.Execute(ctx, Request{Op: OpReply, Target: p1.Post.ID, Relation: RelSupersedes, Body: "bad"})
		assertCode(t, err, ErrInvalid)
	})

	t.Run("oversized and null-byte inputs rejected", func(t *testing.T) {
		cases := []struct {
			name string
			req  Request
		}{
			{"query too large", Request{Query: strings.Repeat("q", maxQueryBytes+1)}},
			{"query null byte", Request{Query: "abc\x00def"}},
			{"cursor too large", Request{Cursor: strings.Repeat("c", maxCursorBytes+1)}},
			{"cursor null byte", Request{Cursor: "abc\x00def"}},
			{"author too long", Request{Author: strings.Repeat("a", maxShortFieldLen+1)}},
			{"evidence too long", Request{Evidence: strings.Repeat("e", maxEvidenceRunes+1)}},
			{"target too large", Request{Target: strings.Repeat("P", maxIDBytes+1)}},
			{"target null byte", Request{Target: "P00\x001"}},
			{"post_id too large", Request{PostID: strings.Repeat("P", maxIDBytes+1)}},
			{"post_id null byte", Request{PostID: "P00\x001"}},
			{"ref too large", Request{Refs: []string{strings.Repeat("r", maxRefItemBytes+1)}}},
			{"ref null byte", Request{Refs: []string{"ok", "bad\x00ref"}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assertCode(t, validateBounds(tc.req), ErrInvalid)
			})
		}
	})

	t.Run("resolve without note preserves prior note", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-n", Name: "Note"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")

		p, err := svc.Execute(ctx, Request{Op: OpPost, Body: "source"})
		if err != nil {
			t.Fatalf("post failed: %v", err)
		}
		ask, err := svc.Execute(ctx, Request{Op: OpAsk, Target: p.Post.ID, Body: "check"})
		if err != nil {
			t.Fatalf("ask failed: %v", err)
		}
		if _, err := svc.Execute(ctx, Request{Op: OpRespond, Target: ask.Item.ID, Note: "prior note"}); err != nil {
			t.Fatalf("respond failed: %v", err)
		}
		res, err := svc.Execute(ctx, Request{Op: OpResolve, Target: ask.Item.ID, Disposition: DispositionAccept})
		if err != nil {
			t.Fatalf("resolve failed: %v", err)
		}
		if res.Item.Note != "prior note" {
			t.Fatalf("expected prior note preserved, got %q", res.Item.Note)
		}
	})

	t.Run("implement persists note", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-impl", Name: "Impl"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "codex")

		p, err := svc.Execute(ctx, Request{Op: OpPost, Body: "source"})
		if err != nil {
			t.Fatalf("post failed: %v", err)
		}
		ask, err := svc.Execute(ctx, Request{Op: OpAsk, Target: p.Post.ID, Body: "fix"})
		if err != nil {
			t.Fatalf("ask failed: %v", err)
		}
		res, err := svc.Execute(ctx, Request{Op: OpImplement, Target: ask.Item.ID, Note: "implemented fix"})
		if err != nil {
			t.Fatalf("implement failed: %v", err)
		}
		if !res.Item.Implemented || res.Item.Note != "implemented fix" {
			t.Fatalf("expected implemented note persisted, got %+v", res.Item)
		}
	})
}

func TestMilestone5Phase2And3(t *testing.T) {
	t.Run("set_track preserves omitted fields", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-tr", Name: "Track"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")

		if _, err := svc.Execute(ctx, Request{
			Op:       OpSetTrack,
			Track:    "auth",
			Headline: "Initial headline",
			NextStep: "Initial next step",
			State:    "active",
		}); err != nil {
			t.Fatalf("initial set_track failed: %v", err)
		}

		res, err := svc.Execute(ctx, Request{
			Op:       OpSetTrack,
			Track:    "auth",
			NextStep: "Updated next step",
		})
		if err != nil {
			t.Fatalf("partial set_track failed: %v", err)
		}
		if len(res.Tracks) != 1 {
			t.Fatalf("expected 1 track, got %d", len(res.Tracks))
		}
		tr := res.Tracks[0]
		if tr.Headline != "Initial headline" || tr.NextStep != "Updated next step" || tr.State != "active" {
			t.Fatalf("expected omitted track fields preserved, got %+v", tr)
		}
	})

	t.Run("partitionItems puts claimed item in claimant NeedsYou even if Recipient differs", func(t *testing.T) {
		items := []Item{
			{ID: "I001", Author: "alice", Recipient: "bob", Claimant: "carol", Status: StatusClaimed},
			{ID: "I002", Author: "alice", Recipient: "bob", Claimant: "", Status: StatusOpen},
			{ID: "I003", Author: "alice", Recipient: "bob", Claimant: "carol", Status: StatusResolved},
		}
		carolNeeds, carolWaiting := partitionItems(items, "carol")
		if len(carolNeeds) != 1 || carolNeeds[0].ID != "I001" || len(carolWaiting) != 0 {
			t.Fatalf("expected I001 in carol NeedsYou, got needs=%+v waiting=%+v", carolNeeds, carolWaiting)
		}
	})

	t.Run("catchup MaxBytes trimming ACK pagination delivers all events with zero loss", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-cu", Name: "Catchup"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")

		const totalPosts = 12
		for i := 1; i <= totalPosts; i++ {
			if _, err := svc.Execute(ctx, Request{
				Op:   OpPost,
				Body: fmt.Sprintf("Event payload %02d: %s", i, strings.Repeat("x", 120)),
			}); err != nil {
				t.Fatalf("post %d failed: %v", i, err)
			}
		}

		// Collect every event across bounded catchup + ACK pages.
		var gotSeqs []int64
		for page := 0; page < 20; page++ {
			res, err := svc.Execute(ctx, Request{Op: OpCatchup, Consumer: "pager", MaxBytes: 1200})
			if err != nil {
				t.Fatalf("catchup page %d failed: %v", page, err)
			}
			if res.Total != len(res.Events) {
				t.Fatalf("page %d: Total=%d != len(Events)=%d", page, res.Total, len(res.Events))
			}
			if len(res.Events) == 0 && !res.More {
				break
			}
			if len(res.Events) == 0 {
				t.Fatalf("page %d: stalled with 0 events and More=true at MaxBytes=1200", page)
			}
			for _, ev := range res.Events {
				gotSeqs = append(gotSeqs, ev.Seq)
			}
			if _, err := svc.Execute(ctx, Request{Op: OpAck, Consumer: "pager", Cursor: res.Cursor}); err != nil {
				t.Fatalf("ack page %d failed: %v", page, err)
			}
		}
		if len(gotSeqs) != totalPosts {
			t.Fatalf("expected %d total events with zero loss, got %d (%v)", totalPosts, len(gotSeqs), gotSeqs)
		}
		for i, seq := range gotSeqs {
			if seq != int64(i+1) {
				t.Fatalf("expected seq %d at index %d, got %d (%v)", i+1, i, seq, gotSeqs)
			}
		}

		// Ultra-tiny MaxBytes terminates cleanly with 0 events and a valid signed cursor at ackedSeq.
		if _, err := svc.Execute(ctx, Request{Op: OpPost, Body: strings.Repeat("z", 500)}); err != nil {
			t.Fatalf("extra post failed: %v", err)
		}
		tiny, err := svc.Execute(ctx, Request{Op: OpCatchup, Consumer: "pager", MaxBytes: 1})
		if err != nil {
			t.Fatalf("tiny catchup failed: %v", err)
		}
		if !tiny.Truncated || len(tiny.Events) != 0 || tiny.Total != 0 || !tiny.More {
			t.Fatalf("unexpected tiny catchup: truncated=%v events=%d total=%d more=%v", tiny.Truncated, len(tiny.Events), tiny.Total, tiny.More)
		}
		cur, cerr := decodeCursor(tiny.Cursor, testCursorSecret)
		if cerr != nil {
			t.Fatalf("expected valid signed cursor on tiny catchup, got %v", cerr)
		}
		if cur.Seq != int64(totalPosts) {
			t.Fatalf("expected cursor to stay at ackedSeq=%d, got %d", totalPosts, cur.Seq)
		}
	})

	t.Run("list_items supports unverified filter", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-uv", Name: "Unverified"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")

		p, err := svc.Execute(ctx, Request{Op: OpPost, Body: "base post"})
		if err != nil {
			t.Fatalf("post failed: %v", err)
		}
		i1, err := svc.Execute(ctx, Request{Op: OpAsk, Target: p.Post.ID, Body: "needs check"})
		if err != nil {
			t.Fatalf("ask 1 failed: %v", err)
		}
		i2, err := svc.Execute(ctx, Request{Op: OpAsk, Target: p.Post.ID, Body: "verified check"})
		if err != nil {
			t.Fatalf("ask 2 failed: %v", err)
		}
		if _, err := svc.Execute(ctx, Request{Op: OpVerify, Target: i2.Item.ID, Evidence: "check-ok"}); err != nil {
			t.Fatalf("verify failed: %v", err)
		}

		res, err := svc.Execute(ctx, Request{Op: OpListItems, Filter: "unverified"})
		if err != nil {
			t.Fatalf("list_items unverified failed: %v", err)
		}
		if res.Total != 1 || len(res.Items) != 1 || res.Items[0].ID != i1.Item.ID {
			t.Fatalf("expected only %s unverified, got total=%d items=%+v", i1.Item.ID, res.Total, res.Items)
		}
	})

	t.Run("thread history filtering, scoping, and backlinks", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-th", Name: "Thread"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")

		p1, _ := svc.Execute(ctx, Request{Op: OpPost, Body: "root v1"})
		p2, _ := svc.Execute(ctx, Request{Op: OpRevise, Target: p1.Post.ID, Body: "root v2"})
		rOld, _ := svc.Execute(ctx, Request{Op: OpReply, Target: p2.Post.ID, Body: "reply v1"})
		rNew, _ := svc.Execute(ctx, Request{Op: OpRevise, Target: rOld.Post.ID, Body: "reply v2"})
		// Incoming non-reply citation to root v2.
		citer, _ := svc.Execute(ctx, Request{Op: OpPost, Target: p2.Post.ID, Relation: RelCites, Body: "citing post"})
		// Extra deep post referenced by rNew (depth 2 from p2) to verify scoping.
		deep, _ := svc.Execute(ctx, Request{Op: OpReply, Target: rNew.Post.ID, Body: "deep reply"})
		if _, err := svc.Execute(ctx, Request{Op: OpAsk, Target: deep.Post.ID, Body: "deep item"}); err != nil {
			t.Fatalf("ask deep failed: %v", err)
		}

		// Depth=1, IncludeHistory=false: skips superseded reply rOld, keeps p1 (Supersedes of p2),
		// scopes out deep item & deep relation, populates Backlinks with citer (not rNew reply).
		th, err := svc.Execute(ctx, Request{Op: OpThread, Target: p2.Post.ID, Depth: 1, Limit: 20})
		if err != nil {
			t.Fatalf("thread failed: %v", err)
		}
		found := map[string]bool{}
		for _, p := range th.Posts {
			found[p.ID] = true
		}
		if !found[p1.Post.ID] || !found[rNew.Post.ID] || !found[citer.Post.ID] {
			t.Fatalf("expected p1/rNew/citer in thread, got %v", found)
		}
		if found[rOld.Post.ID] || found[deep.Post.ID] {
			t.Fatalf("expected rOld and deep excluded, got %v", found)
		}
		if len(th.Items) != 0 {
			t.Fatalf("expected deep item scoped out, got %+v", th.Items)
		}
		for _, rel := range th.Relations {
			if rel.FromID == deep.Post.ID || rel.ToID == deep.Post.ID || rel.FromID == rOld.Post.ID || rel.ToID == rOld.Post.ID {
				t.Fatalf("expected relation %+v scoped out", rel)
			}
		}
		if len(th.Backlinks) != 1 || th.Backlinks[0].ID != citer.Post.ID {
			t.Fatalf("expected backlink [%s], got %+v", citer.Post.ID, th.Backlinks)
		}

		// With IncludeHistory=true, superseded reply rOld IS included.
		thHist, err := svc.Execute(ctx, Request{Op: OpThread, Target: p2.Post.ID, Depth: 1, Limit: 20, IncludeHistory: true})
		if err != nil {
			t.Fatalf("thread history failed: %v", err)
		}
		histFound := map[string]bool{}
		for _, p := range thHist.Posts {
			histFound[p.ID] = true
		}
		if !histFound[rOld.Post.ID] {
			t.Fatalf("expected superseded reply %s in history thread, got %v", rOld.Post.ID, histFound)
		}
	})
}

func TestM5ReviewFixes(t *testing.T) {
	t.Run("partitionItems handoff and bystander isolation", func(t *testing.T) {
		items := []Item{
			{ID: "I001", Author: "owner", Recipient: "codex", Claimant: "gemini", Status: StatusClaimed},
			{ID: "I002", Author: "alice", Recipient: "", Claimant: "bob", Status: StatusClaimed},
		}

		gemNeeds, gemWait := partitionItems(items, "gemini")
		if len(gemNeeds) != 1 || gemNeeds[0].ID != "I001" || len(gemWait) != 0 {
			t.Fatalf("gemini: expected I001 in NeedsYou, got needs=%+v wait=%+v", gemNeeds, gemWait)
		}
		codexNeeds, codexWait := partitionItems(items, "codex")
		if len(codexNeeds) != 0 || len(codexWait) != 1 || codexWait[0].ID != "I001" {
			t.Fatalf("codex: expected I001 in Waiting, got needs=%+v wait=%+v", codexNeeds, codexWait)
		}
		aliceNeeds, aliceWait := partitionItems(items, "alice")
		for _, it := range append(aliceNeeds, aliceWait...) {
			if it.ID == "I001" {
				t.Fatalf("alice bystander must not see handed-off I001: needs=%+v wait=%+v", aliceNeeds, aliceWait)
			}
		}
		charlieNeeds, charlieWait := partitionItems(items, "charlie")
		if len(charlieNeeds) != 0 || len(charlieWait) != 0 {
			t.Fatalf("charlie bystander must see neither item, got needs=%+v wait=%+v", charlieNeeds, charlieWait)
		}
	})

	t.Run("catchup with huge open items still returns events and advances cursor", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-starve", Name: "Starve"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")

		p, err := svc.Execute(ctx, Request{Op: OpPost, Body: "base post"})
		if err != nil {
			t.Fatalf("post failed: %v", err)
		}
		// Add enough bulky open items that Waiting/NeedsYou alone exceed MaxBytes.
		for i := 0; i < 6; i++ {
			if _, err := svc.Execute(ctx, Request{
				Op:     OpAsk,
				Target: p.Post.ID,
				Body:   fmt.Sprintf("item %d: %s", i, strings.Repeat("x", 300)),
				To:     "bob",
			}); err != nil {
				t.Fatalf("ask %d failed: %v", i, err)
			}
		}

		res, err := svc.Execute(ctx, Request{Op: OpCatchup, Consumer: "reader", MaxBytes: 1200})
		if err != nil {
			t.Fatalf("catchup failed: %v", err)
		}
		if len(res.Events) == 0 {
			t.Fatalf("expected forward progress with events > 0 even when open items exceed MaxBytes, got res=%+v", res)
		}
		if !res.Truncated || res.Total != len(res.Events) {
			t.Fatalf("expected truncated=true and Total==len(Events), got truncated=%v total=%d events=%d", res.Truncated, res.Total, len(res.Events))
		}
		cur, cerr := decodeCursor(res.Cursor, testCursorSecret)
		if cerr != nil {
			t.Fatalf("expected valid signed cursor, got %v", cerr)
		}
		if cur.Seq <= 0 || cur.Seq != res.Events[len(res.Events)-1].Seq {
			t.Fatalf("expected cursor to advance to last included event seq, got cur=%d last=%d", cur.Seq, res.Events[len(res.Events)-1].Seq)
		}
	})

	t.Run("thread omitted count accurately reflects all omitted direct replies", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-om", Name: "Omit"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")

		root, err := svc.Execute(ctx, Request{Op: OpPost, Body: "root"})
		if err != nil {
			t.Fatalf("root post failed: %v", err)
		}
		for i := 1; i <= 6; i++ {
			if _, err := svc.Execute(ctx, Request{
				Op:     OpReply,
				Target: root.Post.ID,
				Body:   fmt.Sprintf("reply %d", i),
			}); err != nil {
				t.Fatalf("reply %d failed: %v", i, err)
			}
		}

		th, err := svc.Execute(ctx, Request{Op: OpThread, Target: root.Post.ID, Depth: 1, Limit: 2})
		if err != nil {
			t.Fatalf("thread failed: %v", err)
		}
		if len(th.Posts) != 2 || th.Omitted != 4 || th.Total != 6 || !th.More {
			t.Fatalf("expected len=2 omitted=4 total=6 more=true, got len=%d omitted=%d total=%d more=%v", len(th.Posts), th.Omitted, th.Total, th.More)
		}

		// Show excludes RelReply from Backlinks.
		show, err := svc.Execute(ctx, Request{Op: OpShow, Target: root.Post.ID})
		if err != nil {
			t.Fatalf("show failed: %v", err)
		}
		if len(show.Backlinks) != 0 {
			t.Fatalf("expected 0 non-reply backlinks in show, got %+v", show.Backlinks)
		}
	})

	t.Run("list_items rejects unknown filter", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-f", Name: "Filter"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")

		_, err := svc.Execute(ctx, Request{Op: OpListItems, Filter: "unverifed"})
		assertCode(t, err, ErrInvalid)
	})

	t.Run("decodeCursor rejects newlines and non-canonical pad bits", func(t *testing.T) {
		fh := computeFilterHash("auth", "alice")
		valid, err := encodeCursor(cursorPayload{
			ProjectID:  "proj-1",
			Generation: "gen-1",
			Consumer:   "alice:alice",
			FilterHash: fh,
			Seq:        1,
		}, testCursorSecret)
		if err != nil {
			t.Fatalf("encodeCursor failed: %v", err)
		}
		if _, cerr := decodeCursor(valid+"\n", testCursorSecret); !hasCode(cerr, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for trailing newline, got %v", cerr)
		}
		parts := strings.Split(valid, ".")
		if _, cerr := decodeCursor(parts[0]+"\n."+parts[1], testCursorSecret); !hasCode(cerr, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for embedded newline, got %v", cerr)
		}

		// Flip a non-canonical trailing pad bit in the signature segment.
		// HMAC-SHA256 is 32 bytes -> 43 base64url chars (32*8 = 256 bits, 43*6 = 258 bits -> 2 unused trailing bits).
		const b64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
		sig := parts[1]
		idx := strings.IndexByte(b64Alphabet, sig[len(sig)-1])
		mutated := sig[:len(sig)-1] + string(b64Alphabet[idx^1])
		if _, cerr := decodeCursor(parts[0]+"."+mutated, testCursorSecret); !hasCode(cerr, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for non-zero trailing pad bits, got %v", cerr)
		}
	})
}

func TestInvalidUTF8AndValidation(t *testing.T) {
	const bad = "ok\xffbad"

	t.Run("rejects invalid UTF-8 fields", func(t *testing.T) {
		cases := []struct {
			name string
			req  Request
		}{
			{"actor", Request{Op: OpPost, Actor: bad, Body: "b"}},
			{"author", Request{Op: OpPost, Author: bad, Body: "b"}},
			{"consumer", Request{Op: OpCatchup, Consumer: bad}},
			{"track", Request{Op: OpPost, Track: bad, Body: "b"}},
			{"to", Request{Op: OpClaim, To: bad, Target: "I001"}},
			{"target", Request{Op: OpShow, Target: bad}},
			{"post_id", Request{Op: OpRespond, PostID: bad, Target: "I001"}},
			{"query", Request{Op: OpSearch, Query: bad}},
			{"cursor", Request{Op: OpAck, Cursor: bad}},
			{"evidence", Request{Op: OpVerify, Target: "I001", Evidence: bad}},
			{"refs", Request{Op: OpPost, Body: "b", Refs: []string{"ok", bad}}},
			{"body", Request{Op: OpPost, Body: bad}},
			{"note", Request{Op: OpRespond, Target: "I001", Note: bad}},
			{"quote", Request{Op: OpAsk, Target: "P0001", Body: "b", Quote: bad}},
			{"title", Request{Op: OpPost, Body: "b", Title: bad}},
			{"summary", Request{Op: OpPost, Body: "b", Summary: bad}},
			{"anchor", Request{Op: OpAsk, Target: "P0001", Body: "b", Anchor: bad}},
			{"headline", Request{Op: OpSetTrack, Track: "t", Headline: bad}},
			{"next_step", Request{Op: OpSetTrack, Track: "t", NextStep: bad}},
			{"state", Request{Op: OpSetTrack, Track: "t", State: bad}},
			{"cites", Request{Op: OpPost, Body: "b", Cites: []string{bad}}},
			{"supports", Request{Op: OpPost, Body: "b", Supports: []string{bad}}},
			{"challenges", Request{Op: OpPost, Body: "b", Challenges: []string{bad}}},
		}
		store := newMemStore(Project{ID: "proj-utf8", Name: "UTF8"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), "alice")
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := svc.Execute(ctx, tc.req)
				assertCode(t, err, ErrInvalid)
			})
		}
	})

	t.Run("rejects invalid UTF-8 identity", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-utf8", Name: "UTF8"}, "gen-1")
		svc := NewService(store)
		ctx := WithIdentity(context.Background(), bad)
		for _, req := range []Request{{Op: OpBrief}, {Op: OpPost, Body: "hello"}} {
			_, err := svc.Execute(ctx, req)
			assertCode(t, err, ErrInvalid)
		}
	})

	t.Run("validateBounds rejects remaining limits and null bytes", func(t *testing.T) {
		cases := []struct {
			name string
			req  Request
		}{
			{"note too large", Request{Note: strings.Repeat("a", maxNoteBytes+1)}},
			{"quote too large", Request{Quote: strings.Repeat("a", maxQuoteBytes+1)}},
			{"summary too long", Request{Summary: strings.Repeat("a", maxSummaryRunes+1)}},
			{"anchor too long", Request{Anchor: strings.Repeat("a", maxAnchorRunes+1)}},
			{"headline too long", Request{Headline: strings.Repeat("a", maxHeadlineRunes+1)}},
			{"next_step too long", Request{NextStep: strings.Repeat("a", maxNextStepRunes+1)}},
			{"actor too long", Request{Actor: strings.Repeat("a", maxShortFieldLen+1)}},
			{"author too long", Request{Author: strings.Repeat("a", maxShortFieldLen+1)}},
			{"evidence too long", Request{Evidence: strings.Repeat("a", maxEvidenceRunes+1)}},
			{"query too large", Request{Query: strings.Repeat("a", maxQueryBytes+1)}},
			{"query null byte", Request{Query: "a\x00b"}},
			{"cursor too large", Request{Cursor: strings.Repeat("a", maxCursorBytes+1)}},
			{"cursor null byte", Request{Cursor: "a\x00b"}},
			{"target too large", Request{Target: strings.Repeat("a", maxIDBytes+1)}},
			{"target null byte", Request{Target: "P\x001"}},
			{"post_id too large", Request{PostID: strings.Repeat("a", maxIDBytes+1)}},
			{"post_id null byte", Request{PostID: "P\x001"}},
			{"track too long", Request{Track: strings.Repeat("a", maxShortFieldLen+1)}},
			{"to too long", Request{To: strings.Repeat("a", maxShortFieldLen+1)}},
			{"consumer too long", Request{Consumer: strings.Repeat("a", maxShortFieldLen+1)}},
			{"state too long", Request{State: strings.Repeat("a", maxShortFieldLen+1)}},
			{"ref too large", Request{Refs: []string{strings.Repeat("a", maxRefItemBytes+1)}}},
			{"ref null byte", Request{Refs: []string{"a\x00b"}}},
			{"too many cites", Request{Cites: make([]string, maxEdgeIDsCount+1)}},
			{"too many supports", Request{Supports: make([]string, maxEdgeIDsCount+1)}},
			{"too many challenges", Request{Challenges: make([]string, maxEdgeIDsCount+1)}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assertCode(t, validateBounds(tc.req), ErrInvalid)
			})
		}
	})

	t.Run("helpers and close", func(t *testing.T) {
		var nilSvc *Service
		if err := nilSvc.Close(); err != nil {
			t.Fatalf("nil Close returned error: %v", err)
		}
		svc := NewService(newMemStore(Project{ID: "p", Name: "P"}, "g"))
		if err := svc.Close(); err != nil {
			t.Fatalf("Close returned error: %v", err)
		}
		errMsg := (&Error{Code: ErrInvalid, Message: "boom"}).Error()
		if errMsg != "boom" {
			t.Fatalf("Error()=%q, want %q", errMsg, "boom")
		}
		if got := IdentityFromContext(nil); got != "local" {
			t.Fatalf("IdentityFromContext(nil)=%q, want local", got)
		}
		if got := IdentityFromContext(WithIdentity(nil, "eve")); got != "eve" {
			t.Fatalf("IdentityFromContext=%q, want eve", got)
		}
		if got := appendUnique([]string{"a"}, ""); len(got) != 1 {
			t.Fatalf("appendUnique empty changed slice: %v", got)
		}
		if got := appendUnique([]string{"a"}, "a"); len(got) != 1 {
			t.Fatalf("appendUnique dup changed slice: %v", got)
		}
		if got := clampDepth(0, 1, 5); got != 1 {
			t.Fatalf("clampDepth(0)=%d, want 1", got)
		}
		if got := clampDepth(99, 1, 5); got != 5 {
			t.Fatalf("clampDepth(99)=%d, want 5", got)
		}
		if got := clampLimit(999, 10, 50); got != 50 {
			t.Fatalf("clampLimit(999)=%d, want 50", got)
		}
		if got := clampOffset(-3); got != 0 {
			t.Fatalf("clampOffset(-3)=%d, want 0", got)
		}
	})
}

func TestWriteOpEdgeCases(t *testing.T) {
	store := newMemStore(Project{ID: "proj-edge", Name: "Edge"}, "gen-1")
	svc := NewService(store)
	alice := WithIdentity(context.Background(), "alice")
	bob := WithIdentity(context.Background(), "bob")

	mustExec := func(ctx context.Context, req Request) Result {
		t.Helper()
		res, err := svc.Execute(ctx, req)
		if err != nil {
			t.Fatalf("op %s failed unexpectedly: %v", req.Op, err)
		}
		return res
	}

	p1 := mustExec(alice, Request{Op: OpPost, Track: "core", Body: "first post"}).Post.ID
	p2 := mustExec(alice, Request{
		Op:         OpPost,
		Track:      "core",
		Target:     p1,
		Relation:   RelCites,
		Supports:   []string{p1},
		Challenges: []string{p1},
		Body:       "linked post",
	}).Post.ID

	invalidCases := []struct {
		name string
		req  Request
		code string
	}{
		{"post empty body", Request{Op: OpPost, Body: " "}, ErrInvalid},
		{"post invalid kind", Request{Op: OpPost, Body: "x", Kind: "bogus"}, ErrInvalid},
		{"post missing target", Request{Op: OpPost, Body: "x", Target: "P9999"}, ErrNotFound},
		{"post invalid relation", Request{Op: OpPost, Body: "x", Target: p1, Relation: "bogus"}, ErrInvalid},
		{"post supersedes relation", Request{Op: OpPost, Body: "x", Target: p1, Relation: RelSupersedes}, ErrInvalid},
		{"post missing supports", Request{Op: OpPost, Body: "x", Supports: []string{"P9999"}}, ErrNotFound},
		{"post missing challenges", Request{Op: OpPost, Body: "x", Challenges: []string{"P9999"}}, ErrNotFound},
		{"post missing cites", Request{Op: OpPost, Body: "x", Cites: []string{"P9999"}}, ErrNotFound},
		{"reply missing target", Request{Op: OpReply, Body: "x"}, ErrInvalid},
		{"reply empty body", Request{Op: OpReply, Target: p1, Body: " "}, ErrInvalid},
		{"reply invalid relation", Request{Op: OpReply, Target: p1, Body: "x", Relation: "bogus"}, ErrInvalid},
		{"reply supersedes", Request{Op: OpReply, Target: p1, Body: "x", Relation: RelSupersedes}, ErrInvalid},
		{"reply invalid kind", Request{Op: OpReply, Target: p1, Body: "x", Kind: "bogus"}, ErrInvalid},
		{"revise missing target", Request{Op: OpRevise, Body: "x"}, ErrInvalid},
		{"revise empty body", Request{Op: OpRevise, Target: p1, Body: ""}, ErrInvalid},
		{"revise invalid kind", Request{Op: OpRevise, Target: p1, Body: "x", Kind: "bogus"}, ErrInvalid},
		{"ask missing target", Request{Op: OpAsk, Body: "q"}, ErrInvalid},
		{"ask empty body", Request{Op: OpAsk, Target: p1, Body: ""}, ErrInvalid},
		{"ask invalid kind", Request{Op: OpAsk, Target: p1, Body: "q", Kind: "bogus"}, ErrInvalid},
		{"claim missing target", Request{Op: OpClaim}, ErrInvalid},
		{"claim not found", Request{Op: OpClaim, Target: "I9999"}, ErrNotFound},
		{"respond missing target", Request{Op: OpRespond, Note: "n"}, ErrInvalid},
		{"respond empty payload", Request{Op: OpRespond, Target: "I001"}, ErrInvalid},
		{"implement missing target", Request{Op: OpImplement}, ErrInvalid},
		{"verify missing target", Request{Op: OpVerify, Evidence: "ok"}, ErrInvalid},
		{"verify missing evidence", Request{Op: OpVerify, Target: "I001"}, ErrInvalid},
		{"resolve missing target", Request{Op: OpResolve, Disposition: DispositionAccept}, ErrInvalid},
		{"resolve invalid disposition", Request{Op: OpResolve, Target: "I001", Disposition: "NOPE"}, ErrInvalid},
		{"reopen missing target", Request{Op: OpReopen}, ErrInvalid},
		{"ack missing cursor", Request{Op: OpAck}, ErrInvalid},
		{"set_track missing track", Request{Op: OpSetTrack}, ErrInvalid},
		{"show missing target", Request{Op: OpShow}, ErrInvalid},
		{"thread missing target", Request{Op: OpThread}, ErrInvalid},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Execute(alice, tc.req)
			assertCode(t, err, tc.code)
		})
	}

	t.Run("claim transitions", func(t *testing.T) {
		it := mustExec(alice, Request{Op: OpAsk, Target: p1, Kind: ItemAction, Body: "do it"}).Item
		// Release while open -> conflict.
		_, err := svc.Execute(alice, Request{Op: OpClaim, Target: it.ID, Release: true})
		assertCode(t, err, ErrConflict)
		// Claim by alice -> v2.
		it = mustExec(alice, Request{Op: OpClaim, Target: it.ID}).Item
		if it.Status != StatusClaimed || it.Claimant != "alice" {
			t.Fatalf("unexpected claimed state: %+v", it)
		}
		// Claim again by alice -> idempotent (no version bump).
		same := mustExec(alice, Request{Op: OpClaim, Target: it.ID}).Item
		if same.Version != it.Version {
			t.Fatalf("already_claimed should not bump version: got %d want %d", same.Version, it.Version)
		}
		// Claim by bob -> conflict.
		_, err = svc.Execute(bob, Request{Op: OpClaim, Target: it.ID})
		assertCode(t, err, ErrConflict)
		// Release by bob -> conflict.
		_, err = svc.Execute(bob, Request{Op: OpClaim, Target: it.ID, Release: true})
		assertCode(t, err, ErrConflict)
		// Expected version mismatch -> conflict.
		_, err = svc.Execute(alice, Request{Op: OpClaim, Target: it.ID, ExpectedVersion: 99})
		assertCode(t, err, ErrConflict)
		// Release by alice -> open.
		it = mustExec(alice, Request{Op: OpClaim, Target: it.ID, Release: true}).Item
		if it.Status != StatusOpen || it.Claimant != "" {
			t.Fatalf("unexpected released state: %+v", it)
		}
		// Assign via To -> claimed by bob.
		it = mustExec(alice, Request{Op: OpClaim, Target: it.ID, To: "bob"}).Item
		if it.Status != StatusClaimed || it.Claimant != "bob" {
			t.Fatalf("unexpected assigned state: %+v", it)
		}
		// Respond on item -> responded.
		it = mustExec(bob, Request{Op: OpRespond, Target: it.ID, PostID: p2, Note: "done"}).Item
		// Claim responded item by bob -> idempotent; by alice -> conflict.
		same = mustExec(bob, Request{Op: OpClaim, Target: it.ID}).Item
		if same.Version != it.Version {
			t.Fatalf("already_claimed on responded bumped version: %d vs %d", same.Version, it.Version)
		}
		_, err = svc.Execute(alice, Request{Op: OpClaim, Target: it.ID})
		assertCode(t, err, ErrConflict)

		// Unclaimed responded item can be claimed.
		it2 := mustExec(alice, Request{Op: OpAsk, Target: p1, Body: "q2"}).Item
		it2 = mustExec(alice, Request{Op: OpRespond, Target: it2.ID, Body: "ans"}).Item
		it2 = mustExec(bob, Request{Op: OpClaim, Target: it2.ID}).Item
		if it2.Claimant != "bob" {
			t.Fatalf("expected bob claimant on responded item, got %q", it2.Claimant)
		}

		// Reopen on non-resolved item -> conflict.
		_, err = svc.Execute(alice, Request{Op: OpReopen, Target: it2.ID})
		assertCode(t, err, ErrConflict)

		// Implement and verify edge cases.
		_, err = svc.Execute(alice, Request{Op: OpImplement, Target: it2.ID, Evidence: "P9999"})
		assertCode(t, err, ErrNotFound)
		it2 = mustExec(alice, Request{Op: OpImplement, Target: it2.ID, Note: "implemented note"}).Item
		if !it2.Implemented {
			t.Fatalf("expected Implemented=true")
		}
		_, err = svc.Execute(alice, Request{Op: OpVerify, Target: it2.ID, Evidence: "P9999"})
		assertCode(t, err, ErrNotFound)
		it2 = mustExec(alice, Request{Op: OpVerify, Target: it2.ID, Evidence: p2, Note: "ok"}).Item
		if !it2.Verified || it2.EvidenceID != p2 {
			t.Fatalf("unexpected verify state: %+v", it2)
		}

		// Resolve, double-resolve, claim/assign/respond on resolved -> conflict.
		it2 = mustExec(alice, Request{Op: OpResolve, Target: it2.ID, Disposition: DispositionAccept, Note: "lgtm"}).Item
		_, err = svc.Execute(alice, Request{Op: OpResolve, Target: it2.ID, Disposition: DispositionAccept})
		assertCode(t, err, ErrConflict)
		_, err = svc.Execute(alice, Request{Op: OpClaim, Target: it2.ID})
		assertCode(t, err, ErrConflict)
		_, err = svc.Execute(alice, Request{Op: OpClaim, Target: it2.ID, To: "bob"})
		assertCode(t, err, ErrConflict)
		_, err = svc.Execute(alice, Request{Op: OpRespond, Target: it2.ID, Note: "late"})
		assertCode(t, err, ErrConflict)
		// Reopen resolved item works.
		it2 = mustExec(alice, Request{Op: OpReopen, Target: it2.ID, Note: "revisit"}).Item
		if it2.Status != StatusOpen {
			t.Fatalf("expected OPEN after reopen, got %s", it2.Status)
		}
		// Respond with missing PostID -> not found.
		_, err = svc.Execute(alice, Request{Op: OpRespond, Target: it2.ID, PostID: "P9999"})
		assertCode(t, err, ErrNotFound)
	})

	t.Run("set_track merges existing metadata", func(t *testing.T) {
		mustExec(alice, Request{Op: OpSetTrack, Track: "core", Headline: "H1", NextStep: "N1", State: "active"})
		res := mustExec(alice, Request{Op: OpSetTrack, Track: "core", NextStep: "N2"})
		var found Track
		for _, tr := range res.Tracks {
			if tr.Name == "core" {
				found = tr
			}
		}
		if found.Headline != "H1" || found.NextStep != "N2" || found.State != "active" {
			t.Fatalf("unexpected merged track: %+v", found)
		}
	})
}

func TestM10HardeningRegressions(t *testing.T) {
	t.Run("reopen clears claimant and allows clean reclaim and release", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-reopen", Name: "Reopen"}, "gen-1")
		svc := NewService(store)
		alice := WithIdentity(context.Background(), "alice")
		bob := WithIdentity(context.Background(), "bob")

		p, err := svc.Execute(alice, Request{Op: OpPost, Body: "base"})
		if err != nil {
			t.Fatalf("post failed: %v", err)
		}
		ask, err := svc.Execute(alice, Request{Op: OpAsk, Target: p.Post.ID, Body: "check"})
		if err != nil {
			t.Fatalf("ask failed: %v", err)
		}
		claimed, err := svc.Execute(alice, Request{Op: OpClaim, Target: ask.Item.ID})
		if err != nil || claimed.Item.Claimant != "alice" {
			t.Fatalf("claim failed: res=%+v err=%v", claimed.Item, err)
		}
		if _, err := svc.Execute(alice, Request{Op: OpResolve, Target: ask.Item.ID, Disposition: DispositionAccept}); err != nil {
			t.Fatalf("resolve failed: %v", err)
		}
		reopened, err := svc.Execute(alice, Request{Op: OpReopen, Target: ask.Item.ID, Note: "retry"})
		if err != nil {
			t.Fatalf("reopen failed: %v", err)
		}
		if reopened.Item.Status != StatusOpen || reopened.Item.Claimant != "" {
			t.Fatalf("expected OPEN with cleared Claimant after reopen, got status=%q claimant=%q",
				reopened.Item.Status, reopened.Item.Claimant)
		}

		// A different actor can claim and release cleanly without conflict.
		reclaimed, err := svc.Execute(bob, Request{Op: OpClaim, Target: ask.Item.ID})
		if err != nil || reclaimed.Item.Status != StatusClaimed || reclaimed.Item.Claimant != "bob" {
			t.Fatalf("reclaim by bob failed: res=%+v err=%v", reclaimed.Item, err)
		}
		released, err := svc.Execute(bob, Request{Op: OpClaim, Target: ask.Item.ID, Release: true})
		if err != nil || released.Item.Status != StatusOpen || released.Item.Claimant != "" {
			t.Fatalf("release by bob failed: res=%+v err=%v", released.Item, err)
		}
	})

	t.Run("reopen reason regression vs followup semantics and receipt hashing", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-reopen-reason", Name: "ReopenReason"}, "gen-1")
		svc := NewService(store)
		alice := WithIdentity(context.Background(), "alice")
		bob := WithIdentity(context.Background(), "bob")

		must := func(ctx context.Context, req Request) Result {
			t.Helper()
			res, err := svc.Execute(ctx, req)
			if err != nil {
				t.Fatalf("Execute(%+v) failed: %v", req, err)
			}
			return res
		}

		p1 := must(alice, Request{Op: OpPost, Body: "base"}).Post
		pEv1 := must(bob, Request{Op: OpPost, Kind: KindEvidence, Body: "ev1"}).Post
		pEv2 := must(bob, Request{Op: OpPost, Kind: KindEvidence, Body: "ev2"}).Post
		item := must(alice, Request{Op: OpAsk, Target: p1.ID, Body: "check"}).Item

		// Reopening a never-verified item keeps Verified=false and HasPriorVerification=false.
		must(alice, Request{Op: OpResolve, Target: item.ID, Disposition: DispositionDefer})
		neverReg := must(alice, Request{Op: OpReopen, Target: item.ID, Reason: " REGRESSION "}).Item
		if neverReg.Verified || neverReg.HasPriorVerification() {
			t.Fatalf("never-verified regression reopen unexpected: %+v", neverReg)
		}
		must(alice, Request{Op: OpResolve, Target: item.ID, Disposition: DispositionDefer})
		neverFollow := must(alice, Request{Op: OpReopen, Target: item.ID, Reason: ReopenFollowup}).Item
		if neverFollow.Verified || neverFollow.HasPriorVerification() {
			t.Fatalf("never-verified followup reopen unexpected: %+v", neverFollow)
		}

		// Verify, resolve, then test invalid reasons.
		ver1 := must(alice, Request{Op: OpVerify, Target: item.ID, Evidence: pEv1.ID, Note: "initial check"}).Item
		if !ver1.Verified || ver1.VerifiedBy != "alice" || ver1.VerifiedAt == "" {
			t.Fatalf("verify 1 unexpected: %+v", ver1)
		}
		must(alice, Request{Op: OpResolve, Target: item.ID, Disposition: DispositionAccept})

		for _, bad := range []string{"typo", strings.Repeat("r", maxShortFieldLen+1), "bad\x00reason", "bad\xffutf8"} {
			_, err := svc.Execute(alice, Request{Op: OpReopen, Target: item.ID, Reason: bad})
			assertCode(t, err, ErrInvalid)
		}

		// Default / regression reopen clears Verified while keeping provenance and surfaces in unverified filter.
		regRes := must(alice, Request{Op: OpReopen, Target: item.ID, RequestID: "reopen-req-1", Reason: " REGRESSION ", Note: "found bug"})
		reg := regRes.Item
		if reg.Status != StatusOpen || reg.Verified || !reg.HasPriorVerification() ||
			reg.VerifiedBy != "alice" || reg.VerifiedAt != ver1.VerifiedAt ||
			reg.EvidenceID != pEv1.ID || len(reg.EvidenceIDs) != 1 || reg.EvidenceIDs[0] != pEv1.ID ||
			reg.VerifiedNote != "initial check" {
			t.Fatalf("regression reopen unexpected: %+v", reg)
		}
		// Idempotent replay with normalized or omitted default reason succeeds.
		replay := must(alice, Request{Op: OpReopen, Target: item.ID, RequestID: "reopen-req-1", Reason: ReopenRegression, Note: "found bug"})
		if !replay.Replayed {
			t.Fatalf("expected replayed=true for same normalized reason")
		}
		replayOmitted := must(alice, Request{Op: OpReopen, Target: item.ID, RequestID: "reopen-req-1", Reason: "", Note: "found bug"})
		if !replayOmitted.Replayed {
			t.Fatalf("expected replayed=true when omitted reason defaults to regression")
		}
		// Reusing request_id with different reason returns ErrConflict.
		_, err := svc.Execute(alice, Request{Op: OpReopen, Target: item.ID, RequestID: "reopen-req-1", Reason: ReopenFollowup, Note: "found bug"})
		assertCode(t, err, ErrConflict)

		// Event detail records reason + note.
		cu := must(bob, Request{Op: OpCatchup, Consumer: "evcheck"})
		lastEv := cu.Events[len(cu.Events)-1]
		if lastEv.Op != OpReopen || lastEv.Detail != "regression: found bug" {
			t.Fatalf("unexpected regression reopen event: %+v", lastEv)
		}

		unv := must(alice, Request{Op: OpListItems, Filter: "unverified"})
		if unv.Total != 1 || len(unv.Items) != 1 || unv.Items[0].ID != item.ID {
			t.Fatalf("expected regression-reopened item in unverified filter, got %+v", unv)
		}

		// Re-verify restores Verified=true, appends evidence, and leaves unverified filter.
		ver2 := must(bob, Request{Op: OpVerify, Target: item.ID, Evidence: pEv2.ID, Note: "re-verified"}).Item
		if !ver2.Verified || ver2.VerifiedBy != "bob" || ver2.EvidenceID != pEv2.ID ||
			len(ver2.EvidenceIDs) != 2 || ver2.VerifiedNote != "re-verified" {
			t.Fatalf("re-verify unexpected: %+v", ver2)
		}
		unvAfter := must(alice, Request{Op: OpListItems, Filter: "unverified"})
		if unvAfter.Total != 0 {
			t.Fatalf("expected 0 unverified items after re-verify, got %+v", unvAfter)
		}

		// Follow-up reopen preserves Verified=true and omits item from unverified filter.
		must(alice, Request{Op: OpResolve, Target: item.ID, Disposition: DispositionAccept})
		follow := must(alice, Request{Op: OpReopen, Target: item.ID, Reason: ReopenFollowup}).Item
		if follow.Status != StatusOpen || !follow.Verified {
			t.Fatalf("followup reopen unexpected: %+v", follow)
		}
		cu2 := must(bob, Request{Op: OpCatchup, Consumer: "evcheck2"})
		lastEv2 := cu2.Events[len(cu2.Events)-1]
		if lastEv2.Op != OpReopen || lastEv2.Detail != "followup" {
			t.Fatalf("unexpected followup reopen event: %+v", lastEv2)
		}
		unvFollow := must(alice, Request{Op: OpListItems, Filter: "unverified"})
		if unvFollow.Total != 0 {
			t.Fatalf("expected 0 unverified items after followup reopen, got %+v", unvFollow)
		}
	})

	t.Run("idempotent claim skips event append and returns non-zero latest seq", func(t *testing.T) {
		store := newMemStore(Project{ID: "proj-idem", Name: "Idem"}, "gen-1")
		svc := NewService(store)
		alice := WithIdentity(context.Background(), "alice")

		p, err := svc.Execute(alice, Request{Op: OpPost, Body: "base"})
		if err != nil {
			t.Fatalf("post failed: %v", err)
		}
		ask, err := svc.Execute(alice, Request{Op: OpAsk, Target: p.Post.ID, Body: "check"})
		if err != nil {
			t.Fatalf("ask failed: %v", err)
		}
		first, err := svc.Execute(alice, Request{Op: OpClaim, Target: ask.Item.ID})
		if err != nil {
			t.Fatalf("first claim failed: %v", err)
		}
		eventsBefore := len(store.state.events)
		latestBefore := first.Latest
		if latestBefore <= 0 || eventsBefore != int(latestBefore) {
			t.Fatalf("unexpected baseline: latest=%d events=%d", latestBefore, eventsBefore)
		}

		// Idempotent claim on StatusClaimed.
		again, err := svc.Execute(alice, Request{Op: OpClaim, Target: ask.Item.ID})
		if err != nil {
			t.Fatalf("idempotent claim failed: %v", err)
		}
		if again.Latest != latestBefore || again.Latest == 0 {
			t.Fatalf("idempotent claim Latest=%d, want non-zero %d", again.Latest, latestBefore)
		}
		if len(store.state.events) != eventsBefore {
			t.Fatalf("idempotent claim appended spurious event: got %d events, want %d", len(store.state.events), eventsBefore)
		}
		if again.Item.Version != first.Item.Version {
			t.Fatalf("idempotent claim bumped version: got %d, want %d", again.Item.Version, first.Item.Version)
		}

		// Idempotent claim on StatusResponded.
		resp, err := svc.Execute(alice, Request{Op: OpRespond, Target: ask.Item.ID, Note: "done"})
		if err != nil {
			t.Fatalf("respond failed: %v", err)
		}
		eventsBefore = len(store.state.events)
		latestBefore = resp.Latest
		againResp, err := svc.Execute(alice, Request{Op: OpClaim, Target: ask.Item.ID})
		if err != nil {
			t.Fatalf("idempotent claim on responded failed: %v", err)
		}
		if againResp.Latest != latestBefore || againResp.Latest == 0 {
			t.Fatalf("idempotent responded claim Latest=%d, want non-zero %d", againResp.Latest, latestBefore)
		}
		if len(store.state.events) != eventsBefore {
			t.Fatalf("idempotent responded claim appended spurious event: got %d events, want %d", len(store.state.events), eventsBefore)
		}
	})

	t.Run("validateBounds rejects oversized and null-byte edge IDs", func(t *testing.T) {
		over := strings.Repeat("P", maxIDBytes+1)
		nul := "P00\x001"
		cases := []struct {
			name string
			req  Request
		}{
			{"cites too large", Request{Cites: []string{over}}},
			{"cites null byte", Request{Cites: []string{nul}}},
			{"supports too large", Request{Supports: []string{over}}},
			{"supports null byte", Request{Supports: []string{nul}}},
			{"challenges too large", Request{Challenges: []string{over}}},
			{"challenges null byte", Request{Challenges: []string{nul}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assertCode(t, validateBounds(tc.req), ErrInvalid)
			})
		}
	})
}

func TestReadOpEdgeCases(t *testing.T) {
	store := newMemStore(Project{ID: "proj-read", Name: "Read"}, "gen-1")
	svc := NewService(store)
	alice := WithIdentity(context.Background(), "alice")

	postRes, err := svc.Execute(alice, Request{Op: OpPost, Track: "t1", Kind: KindDecision, Body: "decision 1"})
	if err != nil {
		t.Fatalf("post failed: %v", err)
	}
	postID := postRes.Post.ID
	itemRes, err := svc.Execute(alice, Request{Op: OpAsk, Target: postID, Track: "t1", Body: "review me"})
	if err != nil {
		t.Fatalf("ask failed: %v", err)
	}
	itemID := itemRes.Item.ID
	if _, err := svc.Execute(alice, Request{Op: OpSetTrack, Track: "t1", Headline: "Track 1"}); err != nil {
		t.Fatalf("set_track failed: %v", err)
	}

	// Create enough decisions/proposals to exercise listRecentDecisions limit truncation.
	for i := range 12 {
		if _, err := svc.Execute(alice, Request{
			Op:    OpPost,
			Track: "t1",
			Kind:  KindProposal,
			Body:  fmt.Sprintf("proposal %d", i),
		}); err != nil {
			t.Fatalf("proposal %d failed: %v", i, err)
		}
	}

	// Show item ID (found + missing) and missing post ID.
	shownItem, err := svc.Execute(alice, Request{Op: OpShow, Target: itemID})
	if err != nil || shownItem.Item == nil || shownItem.Post == nil || shownItem.Post.ID != postID {
		t.Fatalf("show item unexpected: res=%+v err=%v", shownItem, err)
	}
	_, err = svc.Execute(alice, Request{Op: OpShow, Target: "I9999"})
	assertCode(t, err, ErrNotFound)
	_, err = svc.Execute(alice, Request{Op: OpShow, Target: "P9999"})
	assertCode(t, err, ErrNotFound)

	// List posts (valid + invalid kind).
	lp, err := svc.Execute(alice, Request{Op: OpListPosts, Track: "t1", Kind: KindDecision})
	if err != nil || lp.Total != 1 {
		t.Fatalf("list_posts unexpected: total=%d err=%v", lp.Total, err)
	}
	_, err = svc.Execute(alice, Request{Op: OpListPosts, Kind: "bogus"})
	assertCode(t, err, ErrInvalid)

	// List items (valid + invalid status).
	li, err := svc.Execute(alice, Request{Op: OpListItems, Track: "t1", Status: StatusOpen})
	if err != nil || li.Total != 1 {
		t.Fatalf("list_items unexpected: total=%d err=%v", li.Total, err)
	}
	_, err = svc.Execute(alice, Request{Op: OpListItems, Status: "BOGUS"})
	assertCode(t, err, ErrInvalid)

	// List tracks.
	lt, err := svc.Execute(alice, Request{Op: OpListTracks})
	if err != nil || lt.Total == 0 {
		t.Fatalf("list_tracks unexpected: total=%d err=%v", lt.Total, err)
	}

	// Brief truncates recent decisions to 10.
	br, err := svc.Execute(alice, Request{Op: OpBrief, Track: "t1"})
	if err != nil || len(br.RecentDecisions) != 10 {
		t.Fatalf("brief recent decisions unexpected: len=%d err=%v", len(br.RecentDecisions), err)
	}

	// Catchup with track filter matches OpSetTrack and item events.
	cu, err := svc.Execute(alice, Request{Op: OpCatchup, Track: "t1", Limit: 50})
	if err != nil {
		t.Fatalf("catchup failed: %v", err)
	}
	var sawItem, sawTrack bool
	for _, ev := range cu.Events {
		if ev.Op == OpAsk && ev.Target == itemID {
			sawItem = true
		}
		if ev.Op == OpSetTrack && ev.Target == "t1" {
			sawTrack = true
		}
	}
	if !sawItem || !sawTrack {
		t.Fatalf("expected item and set_track events in track catchup: sawItem=%v sawTrack=%v", sawItem, sawTrack)
	}
}

func TestClaimToSameActorIsNoOp(t *testing.T) {
	store := newMemStore(Project{ID: "proj-claim", Name: "ClaimNoOp"}, "gen-1")
	svc := NewService(store)
	alice := WithIdentity(context.Background(), "alice")

	postRes, err := svc.Execute(alice, Request{Op: OpPost, Track: "core", Body: "source post"})
	if err != nil {
		t.Fatalf("post failed: %v", err)
	}
	askRes, err := svc.Execute(alice, Request{Op: OpAsk, Target: postRes.Post.ID, Body: "review please"})
	if err != nil {
		t.Fatalf("ask failed: %v", err)
	}
	itemID := askRes.Item.ID
	if askRes.Item.Status != StatusOpen || askRes.Item.Version != 1 {
		t.Fatalf("unexpected initial item: %+v", askRes.Item)
	}

	// Open -> Claimed transitions normally and records an event.
	claim1, err := svc.Execute(alice, Request{Op: OpClaim, Target: itemID, To: "bob"})
	if err != nil {
		t.Fatalf("initial claim --to failed: %v", err)
	}
	if claim1.Item.Status != StatusClaimed || claim1.Item.Claimant != "bob" || claim1.Item.Version != 2 {
		t.Fatalf("expected OPEN->CLAIMED bob v2, got %+v", claim1.Item)
	}
	seqAfterClaim := claim1.Latest
	if seqAfterClaim == 0 {
		t.Fatal("expected non-zero Latest seq after claim")
	}
	eventsAfterClaim := len(store.state.events)

	// Claiming --to same actor on StatusClaimed is a true no-op.
	claimNoOp, err := svc.Execute(alice, Request{Op: OpClaim, Target: itemID, To: "bob"})
	if err != nil {
		t.Fatalf("idempotent claim --to on claimed failed: %v", err)
	}
	if claimNoOp.Item.Status != StatusClaimed || claimNoOp.Item.Claimant != "bob" || claimNoOp.Item.Version != 2 {
		t.Fatalf("expected unchanged CLAIMED bob v2, got %+v", claimNoOp.Item)
	}
	if len(store.state.events) != eventsAfterClaim {
		t.Fatalf("expected no event appended on no-op claim, got %d (want %d)", len(store.state.events), eventsAfterClaim)
	}
	if claimNoOp.Latest != seqAfterClaim {
		t.Fatalf("expected Latest=%d on no-op claim, got %d", seqAfterClaim, claimNoOp.Latest)
	}

	// Transition to StatusResponded.
	respRes, err := svc.Execute(alice, Request{Op: OpRespond, Target: itemID, Note: "responded"})
	if err != nil {
		t.Fatalf("respond failed: %v", err)
	}
	if respRes.Item.Status != StatusResponded || respRes.Item.Claimant != "bob" || respRes.Item.Version != 3 {
		t.Fatalf("unexpected responded item: %+v", respRes.Item)
	}
	seqAfterRespond := respRes.Latest
	eventsAfterRespond := len(store.state.events)

	// Claiming --to same actor on StatusResponded is also a true no-op.
	respNoOp, err := svc.Execute(alice, Request{Op: OpClaim, Target: itemID, To: "bob"})
	if err != nil {
		t.Fatalf("idempotent claim --to on responded failed: %v", err)
	}
	if respNoOp.Item.Status != StatusResponded || respNoOp.Item.Claimant != "bob" || respNoOp.Item.Version != 3 {
		t.Fatalf("expected unchanged RESPONDED bob v3, got %+v", respNoOp.Item)
	}
	if len(store.state.events) != eventsAfterRespond {
		t.Fatalf("expected no event appended on responded no-op claim, got %d (want %d)", len(store.state.events), eventsAfterRespond)
	}
	if respNoOp.Latest != seqAfterRespond {
		t.Fatalf("expected Latest=%d on responded no-op claim, got %d", seqAfterRespond, respNoOp.Latest)
	}
}

func hasCode(err error, code string) bool {
	var ce *Error
	return errors.As(err, &ce) && ce.Code == code
}

func assertCode(t *testing.T, err error, code string) {
	t.Helper()
	if !hasCode(err, code) {
		t.Fatalf("expected error code %q, got %v", code, err)
	}
}

// --- minimal in-memory Store mock for core unit tests ---

type memState struct {
	meta      Meta
	posts     map[string]Post
	postOrder []string
	items     map[string]Item
	itemOrder []string
	relations []Relation
	tracks    map[string]Track
	events    []Event
	receipts  map[string]Receipt
	acks      map[string]ConsumerState
}

func (m memState) clone() memState {
	c := memState{
		meta:      m.meta,
		posts:     make(map[string]Post, len(m.posts)),
		postOrder: append([]string(nil), m.postOrder...),
		items:     make(map[string]Item, len(m.items)),
		itemOrder: append([]string(nil), m.itemOrder...),
		relations: append([]Relation(nil), m.relations...),
		tracks:    make(map[string]Track, len(m.tracks)),
		events:    append([]Event(nil), m.events...),
		receipts:  make(map[string]Receipt, len(m.receipts)),
		acks:      make(map[string]ConsumerState, len(m.acks)),
	}
	for k, v := range m.posts {
		c.posts[k] = v
	}
	for k, v := range m.items {
		it := v
		it.ResponseIDs = append([]string(nil), v.ResponseIDs...)
		it.EvidenceIDs = append([]string(nil), v.EvidenceIDs...)
		c.items[k] = it
	}
	for k, v := range m.tracks {
		c.tracks[k] = v
	}
	for k, v := range m.receipts {
		r := v
		r.ResultJSON = append([]byte(nil), v.ResultJSON...)
		c.receipts[k] = r
	}
	for k, v := range m.acks {
		c.acks[k] = v
	}
	return c
}

type memStore struct {
	state memState
}

func newMemStore(project Project, gen string) *memStore {
	return &memStore{
		state: memState{
			meta:     Meta{Project: project, Generation: gen, CursorSecret: testCursorSecret, NextPostSeq: 1, NextItemSeq: 1},
			posts:    make(map[string]Post),
			items:    make(map[string]Item),
			tracks:   make(map[string]Track),
			receipts: make(map[string]Receipt),
			acks:     make(map[string]ConsumerState),
		},
	}
}

func (s *memStore) Project() Project { return s.state.meta.Project }
func (s *memStore) Close() error     { return nil }

func (s *memStore) Read(_ context.Context, fn func(ReadTx) error) error {
	cp := s.state.clone()
	return fn(&memTx{s: &cp})
}

func (s *memStore) Write(_ context.Context, fn func(WriteTx) error) error {
	cp := s.state.clone()
	if err := fn(&memTx{s: &cp}); err != nil {
		return err
	}
	s.state = cp
	return nil
}

type memTx struct {
	s *memState
}

func (t *memTx) Meta() (Meta, error) { return t.s.meta, nil }

func (t *memTx) GetPost(id string) (Post, bool, error) {
	p, ok := t.s.posts[id]
	return p, ok, nil
}

func (t *memTx) ListPosts(q PostQuery) ([]Post, int, error) {
	var all []Post
	for _, id := range t.s.postOrder {
		p := t.s.posts[id]
		if !q.IncludeHistory && p.SupersededBy != "" {
			continue
		}
		if q.Track != "" && p.Track != q.Track {
			continue
		}
		if q.Kind != "" && p.Kind != q.Kind {
			continue
		}
		if q.Author != "" && p.Author != q.Author {
			continue
		}
		all = append(all, p)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].CreatedAt > all[j].CreatedAt })
	total := len(all)
	if q.Offset >= total {
		return nil, total, nil
	}
	end := q.Offset + q.Limit
	if q.Limit <= 0 || end > total {
		end = total
	}
	return all[q.Offset:end], total, nil
}

func (t *memTx) SearchPosts(query, track string, includeHistory bool, limit, offset int) ([]Post, int, error) {
	posts, _, _ := t.ListPosts(PostQuery{Track: track, IncludeHistory: includeHistory})
	ql := strings.ToLower(query)
	var matched []Post
	for _, p := range posts {
		if ql == "" || strings.Contains(strings.ToLower(p.Title+"\n"+p.Body), ql) {
			matched = append(matched, p)
		}
	}
	total := len(matched)
	if offset >= total {
		return nil, total, nil
	}
	end := offset + limit
	if limit <= 0 || end > total {
		end = total
	}
	return matched[offset:end], total, nil
}

func (t *memTx) ReplyCount(postID string) (int, error) {
	n := 0
	for _, p := range t.s.posts {
		if p.ParentID == postID {
			n++
		}
	}
	return n, nil
}

func (t *memTx) ListReplies(parentID string, includeHistory bool, limit int) ([]Post, error) {
	var out []Post
	for _, id := range t.s.postOrder {
		p := t.s.posts[id]
		if !includeHistory && p.SupersededBy != "" {
			continue
		}
		if p.ParentID == parentID {
			out = append(out, p)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (t *memTx) ListLineage(rootID string) ([]Post, error) {
	var out []Post
	for _, id := range t.s.postOrder {
		p := t.s.posts[id]
		if p.RootID == rootID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (t *memTx) ListRelations(postID string) ([]Relation, error) {
	var out []Relation
	for _, r := range t.s.relations {
		if r.FromID == postID || r.ToID == postID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (t *memTx) GetItem(id string) (Item, bool, error) {
	it, ok := t.s.items[id]
	return it, ok, nil
}

func (t *memTx) ListItems(q ItemQuery) ([]Item, int, error) {
	var all []Item
	for _, id := range t.s.itemOrder {
		it := t.s.items[id]
		if q.OpenOnly && it.Status == StatusResolved {
			continue
		}
		if q.UnverifiedOnly && it.Verified {
			continue
		}
		if q.PostID != "" && it.PostID != q.PostID {
			continue
		}
		if q.Track != "" && it.Track != q.Track {
			continue
		}
		if q.Status != "" && it.Status != q.Status {
			continue
		}
		if q.Recipient != "" && it.Recipient != q.Recipient {
			continue
		}
		if q.Author != "" && it.Author != q.Author {
			continue
		}
		all = append(all, it)
	}
	total := len(all)
	if q.Offset >= total {
		return nil, total, nil
	}
	end := q.Offset + q.Limit
	if q.Limit <= 0 || end > total {
		end = total
	}
	return all[q.Offset:end], total, nil
}

func (t *memTx) ListTracks() ([]Track, error) {
	counts := make(map[string]int)
	for _, p := range t.s.posts {
		if p.SupersededBy == "" {
			counts[p.Track]++
		}
	}
	var out []Track
	for _, tr := range t.s.tracks {
		tr.Count = counts[tr.Name]
		out = append(out, tr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (t *memTx) ListEventsSince(afterSeq int64, limit int) ([]Event, int64, error) {
	var out []Event
	for _, ev := range t.s.events {
		if ev.Seq > afterSeq {
			out = append(out, ev)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	latest, _ := t.LatestEventSeq()
	return out, latest, nil
}

func (t *memTx) LatestEventSeq() (int64, error) {
	if len(t.s.events) == 0 {
		return 0, nil
	}
	return t.s.events[len(t.s.events)-1].Seq, nil
}

func (t *memTx) GetConsumerAck(consumerKey, filterHash string) (ConsumerState, bool, error) {
	st, ok := t.s.acks[consumerKey+"\x00"+filterHash]
	return st, ok, nil
}

func (t *memTx) NextPostID() (string, int64, error) {
	seq := t.s.meta.NextPostSeq
	t.s.meta.NextPostSeq++
	return fmt.Sprintf("P%04d", seq), seq, nil
}

func (t *memTx) NextItemID() (string, int64, error) {
	seq := t.s.meta.NextItemSeq
	t.s.meta.NextItemSeq++
	return fmt.Sprintf("I%03d", seq), seq, nil
}

func (t *memTx) GetReceipt(projectID, identity, requestID string) (Receipt, bool, error) {
	r, ok := t.s.receipts[projectID+"\x00"+identity+"\x00"+requestID]
	return r, ok, nil
}

func (t *memTx) SaveReceipt(r Receipt) error {
	t.s.receipts[r.ProjectID+"\x00"+r.Identity+"\x00"+r.RequestID] = r
	return nil
}

func (t *memTx) InsertPost(p Post) error {
	t.s.posts[p.ID] = p
	t.s.postOrder = append(t.s.postOrder, p.ID)
	return nil
}

func (t *memTx) UpdatePostSupersede(targetID, rootID, newID string) error {
	target := t.s.posts[targetID]
	target.SupersededBy = newID
	t.s.posts[targetID] = target
	for id, p := range t.s.posts {
		if p.RootID == rootID {
			p.CurrentID = newID
			t.s.posts[id] = p
		}
	}
	return nil
}

func (t *memTx) InsertRelation(rel Relation) error {
	t.s.relations = append(t.s.relations, rel)
	return nil
}

func (t *memTx) InsertItem(item Item) error {
	t.s.items[item.ID] = item
	t.s.itemOrder = append(t.s.itemOrder, item.ID)
	return nil
}

func (t *memTx) UpdateItem(item Item) error {
	t.s.items[item.ID] = item
	return nil
}

func (t *memTx) EnsureTrack(name string) error {
	if _, ok := t.s.tracks[name]; !ok {
		t.s.tracks[name] = Track{Name: name}
	}
	return nil
}

func (t *memTx) UpsertTrack(tr Track) error {
	t.s.tracks[tr.Name] = tr
	return nil
}

func (t *memTx) AppendEvent(ev Event) (int64, error) {
	ev.Seq = int64(len(t.s.events) + 1)
	t.s.events = append(t.s.events, ev)
	return ev.Seq, nil
}

func (t *memTx) SaveConsumerAck(state ConsumerState) error {
	t.s.acks[state.ConsumerKey+"\x00"+state.FilterHash] = state
	return nil
}

func TestMetaRedactsCursorSecret(t *testing.T) {
	meta := Meta{
		Project:      Project{ID: "proj-test", Name: "Test"},
		Generation:   "gen-1",
		CursorSecret: testCursorSecret,
		NextPostSeq:  4,
		NextItemSeq:  2,
	}

	for _, tc := range []struct {
		verb string
		got  string
	}{
		{"%v", fmt.Sprintf("%v", meta)},
		{"%+v", fmt.Sprintf("%+v", meta)},
		{"%#v", fmt.Sprintf("%#v", meta)},
	} {
		if strings.Contains(tc.got, meta.CursorSecret) {
			t.Errorf("%s leaked CursorSecret: %q", tc.verb, tc.got)
		}
		if !strings.Contains(tc.got, "HasCursorSecret:true") {
			t.Errorf("%s = %q, want HasCursorSecret:true", tc.verb, tc.got)
		}
	}

	empty := Meta{}
	if got := fmt.Sprintf("%v", empty); !strings.Contains(got, "HasCursorSecret:false") {
		t.Errorf("empty Meta %%v = %q, want HasCursorSecret:false", got)
	}
}
