package core

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func newEdgeTestService(t *testing.T, projectID, gen string) (*Service, *memStore) {
	t.Helper()
	store := newMemStore(Project{ID: projectID, Name: "Edge Test"}, gen)
	svc := NewService(store)
	tick := 0
	base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	svc.now = func() time.Time {
		tick++
		return base.Add(time.Duration(tick) * time.Second)
	}
	return svc, store
}

func marshalSize(t *testing.T, res Result) int {
	t.Helper()
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal(Result) failed: %v", err)
	}
	return len(b)
}

func TestCatchupMaxBytesTrimmingAndStarvationBreaker(t *testing.T) {
	svc, _ := newEdgeTestService(t, "proj-trim", "gen-1")
	alice := WithIdentity(context.Background(), "alice")

	// Seed multiple decisions/proposals so RecentDecisions is populated (ackedSeq == 0).
	var postIDs []string
	for i, kind := range []string{KindDecision, KindProposal, KindDecision, KindNote, KindNote} {
		res, err := svc.Execute(alice, Request{
			Op:    OpPost,
			Track: "main",
			Kind:  kind,
			Title: "Post " + string(rune('A'+i)),
			Body:  strings.Repeat("body-text-", 25),
		})
		if err != nil {
			t.Fatalf("seed post %d failed: %v", i, err)
		}
		postIDs = append(postIDs, res.Post.ID)
	}

	// Seed NeedsYou (to: alice) and Waiting (to: bob, authored by alice) with sizable bodies
	// so they can squeeze out all events unless the starvation breaker drops them.
	for i := range 2 {
		if _, err := svc.Execute(alice, Request{
			Op:     OpAsk,
			Target: postIDs[i],
			To:     "alice",
			Body:   strings.Repeat("needs-you-", 50),
		}); err != nil {
			t.Fatalf("seed needs-you item %d failed: %v", i, err)
		}
		if _, err := svc.Execute(alice, Request{
			Op:     OpAsk,
			Target: postIDs[i],
			To:     "bob",
			Body:   strings.Repeat("waiting-", 50),
		}); err != nil {
			t.Fatalf("seed waiting item %d failed: %v", i, err)
		}
	}

	full, err := svc.Execute(alice, Request{Op: OpCatchup})
	if err != nil {
		t.Fatalf("full catchup failed: %v", err)
	}
	if full.Truncated || full.Omitted != 0 {
		t.Fatalf("expected untruncated full catchup, got truncated=%v omitted=%d", full.Truncated, full.Omitted)
	}
	if len(full.RecentDecisions) < 2 || len(full.Posts) < 4 || len(full.Events) < 9 || len(full.NeedsYou) != 2 || len(full.Waiting) != 2 {
		t.Fatalf("unexpected full catchup counts: decisions=%d posts=%d events=%d needsYou=%d waiting=%d",
			len(full.RecentDecisions), len(full.Posts), len(full.Events), len(full.NeedsYou), len(full.Waiting))
	}
	fullSize := marshalSize(t, full)

	t.Run("full budget does not truncate", func(t *testing.T) {
		res, err := svc.Execute(alice, Request{Op: OpCatchup, MaxBytes: fullSize + 128})
		if err != nil {
			t.Fatalf("catchup failed: %v", err)
		}
		if res.Truncated || res.Omitted != 0 {
			t.Fatalf("expected no truncation, got truncated=%v omitted=%d", res.Truncated, res.Omitted)
		}
		if marshalSize(t, res) > fullSize+128 {
			t.Fatalf("result exceeds budget: %d > %d", marshalSize(t, res), fullSize+128)
		}
	})

	t.Run("drops recent decisions before posts and events", func(t *testing.T) {
		// Compute size with all RecentDecisions dropped while Posts/Events/Items remain intact.
		probe := full
		probe.RecentDecisions = nil
		probe.Truncated = true
		probe.Omitted = len(full.RecentDecisions)
		budget := marshalSize(t, probe)
		if budget >= fullSize {
			t.Fatalf("expected probe budget %d < fullSize %d", budget, fullSize)
		}

		res, err := svc.Execute(alice, Request{Op: OpCatchup, MaxBytes: budget})
		if err != nil {
			t.Fatalf("catchup failed: %v", err)
		}
		if !res.Truncated || res.Omitted == 0 {
			t.Fatalf("expected truncation, got truncated=%v omitted=%d", res.Truncated, res.Omitted)
		}
		if len(res.RecentDecisions) >= len(full.RecentDecisions) {
			t.Fatalf("expected RecentDecisions to be dropped, got %d (full %d)", len(res.RecentDecisions), len(full.RecentDecisions))
		}
		if len(res.Posts) != len(full.Posts) || len(res.Events) != len(full.Events) {
			t.Fatalf("expected Posts and Events preserved: posts=%d/%d events=%d/%d",
				len(res.Posts), len(full.Posts), len(res.Events), len(full.Events))
		}
		if got := marshalSize(t, res); got > budget {
			t.Fatalf("serialized size %d exceeds MaxBytes %d", got, budget)
		}
	})

	t.Run("drops posts before events", func(t *testing.T) {
		probe := full
		probe.RecentDecisions = nil
		probe.Posts = nil
		probe.Truncated = true
		probe.Omitted = len(full.RecentDecisions) + len(full.Posts)
		budget := marshalSize(t, probe)

		res, err := svc.Execute(alice, Request{Op: OpCatchup, MaxBytes: budget})
		if err != nil {
			t.Fatalf("catchup failed: %v", err)
		}
		if !res.Truncated || res.Omitted == 0 {
			t.Fatalf("expected truncation, got truncated=%v omitted=%d", res.Truncated, res.Omitted)
		}
		if len(res.RecentDecisions) != 0 {
			t.Fatalf("expected all RecentDecisions dropped, got %d", len(res.RecentDecisions))
		}
		if len(res.Posts) >= len(full.Posts) {
			t.Fatalf("expected Posts to be dropped, got %d (full %d)", len(res.Posts), len(full.Posts))
		}
		if len(res.Events) != len(full.Events) {
			t.Fatalf("expected all Events preserved, got %d (full %d)", len(res.Events), len(full.Events))
		}
		if got := marshalSize(t, res); got > budget {
			t.Fatalf("serialized size %d exceeds MaxBytes %d", got, budget)
		}
	})

	t.Run("starvation breaker drops waiting and needs_you to keep at least one event", func(t *testing.T) {
		// Fit with no decisions/posts/waiting/needs_you and 1 event, plus small headroom.
		// All Waiting+NeedsYou together exceed this budget even with 0 events, forcing best == 0.
		minOneEvent := full
		minOneEvent.RecentDecisions = nil
		minOneEvent.Posts = nil
		minOneEvent.Waiting = nil
		minOneEvent.NeedsYou = nil
		minOneEvent.Events = full.Events[:1]
		minOneEvent.Total = 1
		minOneEvent.More = true
		minOneEvent.Truncated = true
		minOneEvent.Omitted = len(full.RecentDecisions) + len(full.Posts) + len(full.Waiting) + len(full.NeedsYou) + len(full.Events) - 1
		budget := marshalSize(t, minOneEvent) + 20

		// Sanity-check that Waiting+NeedsYou alone exceed budget with zero events.
		squeezed := full
		squeezed.RecentDecisions = nil
		squeezed.Posts = nil
		squeezed.Events = nil
		squeezed.Total = 0
		squeezed.More = true
		squeezed.Truncated = true
		squeezed.Omitted = 1
		if marshalSize(t, squeezed) <= budget {
			t.Fatalf("test setup error: squeezed size %d should exceed budget %d", marshalSize(t, squeezed), budget)
		}

		res, err := svc.Execute(alice, Request{Op: OpCatchup, MaxBytes: budget})
		if err != nil {
			t.Fatalf("catchup failed: %v", err)
		}
		if !res.Truncated || res.Omitted == 0 {
			t.Fatalf("expected truncation, got truncated=%v omitted=%d", res.Truncated, res.Omitted)
		}
		if len(res.Events) < 1 {
			t.Fatalf("starvation breaker failed: expected >= 1 event, got 0 (omitted=%d)", res.Omitted)
		}
		if len(res.Waiting) == len(full.Waiting) && len(res.NeedsYou) == len(full.NeedsYou) {
			t.Fatalf("expected Waiting or NeedsYou to be dropped by starvation breaker")
		}
		if got := marshalSize(t, res); got > budget {
			t.Fatalf("serialized size %d exceeds MaxBytes %d", got, budget)
		}

		cur, cerr := decodeCursor(res.Cursor, testCursorSecret)
		if cerr != nil {
			t.Fatalf("returned cursor invalid: %v", cerr)
		}
		if cur.Seq <= res.AckedSeq {
			t.Fatalf("expected cursor seq %d > ackedSeq %d", cur.Seq, res.AckedSeq)
		}
		ackRes, err := svc.Execute(alice, Request{Op: OpAck, Cursor: res.Cursor})
		if err != nil {
			t.Fatalf("ack with trimmed cursor failed: %v", err)
		}
		if ackRes.AckedSeq != cur.Seq {
			t.Fatalf("got ackedSeq %d, want %d", ackRes.AckedSeq, cur.Seq)
		}
	})

	t.Run("ultra-tiny budget drops all waiting and needs_you without panic", func(t *testing.T) {
		res, err := svc.Execute(alice, Request{Op: OpCatchup, MaxBytes: 1})
		if err != nil {
			t.Fatalf("catchup with MaxBytes=1 failed: %v", err)
		}
		if !res.Truncated || res.Omitted == 0 {
			t.Fatalf("expected truncation, got truncated=%v omitted=%d", res.Truncated, res.Omitted)
		}
		if len(res.RecentDecisions) != 0 || len(res.Posts) != 0 || len(res.Events) != 0 || len(res.Waiting) != 0 || len(res.NeedsYou) != 0 {
			t.Fatalf("expected all sections emptied, got decisions=%d posts=%d events=%d waiting=%d needsYou=%d",
				len(res.RecentDecisions), len(res.Posts), len(res.Events), len(res.Waiting), len(res.NeedsYou))
		}
		cur, cerr := decodeCursor(res.Cursor, testCursorSecret)
		if cerr != nil {
			t.Fatalf("expected valid signed cursor even at MaxBytes=1, got %v", cerr)
		}
		if cur.Seq != res.AckedSeq {
			t.Fatalf("expected cursor seq %d == ackedSeq %d, got mismatch", cur.Seq, res.AckedSeq)
		}
	})

	t.Run("zero new events trims waiting then needs_you without panic", func(t *testing.T) {
		if _, err := svc.Execute(alice, Request{Op: OpAck, Cursor: full.Cursor}); err != nil {
			t.Fatalf("ack full cursor failed: %v", err)
		}
		ackedFull, err := svc.Execute(alice, Request{Op: OpCatchup})
		if err != nil {
			t.Fatalf("catchup after ack failed: %v", err)
		}
		if len(ackedFull.Events) != 0 || len(ackedFull.Posts) != 0 || len(ackedFull.RecentDecisions) != 0 {
			t.Fatalf("expected 0 events/posts/decisions after full ack, got events=%d posts=%d decisions=%d",
				len(ackedFull.Events), len(ackedFull.Posts), len(ackedFull.RecentDecisions))
		}
		if len(ackedFull.Waiting) != 2 || len(ackedFull.NeedsYou) != 2 {
			t.Fatalf("expected 2 waiting and 2 needs_you items, got waiting=%d needsYou=%d",
				len(ackedFull.Waiting), len(ackedFull.NeedsYou))
		}

		// Budget fits 1 NeedsYou item with all Waiting items dropped.
		probe := ackedFull
		probe.Waiting = nil
		probe.NeedsYou = ackedFull.NeedsYou[:1]
		probe.Truncated = true
		probe.Omitted = len(ackedFull.Waiting) + 1
		budget := marshalSize(t, probe)
		if budget >= marshalSize(t, ackedFull) {
			t.Fatalf("test setup error: probe budget %d should be < full size %d", budget, marshalSize(t, ackedFull))
		}

		trimmed, err := svc.Execute(alice, Request{Op: OpCatchup, MaxBytes: budget})
		if err != nil {
			t.Fatalf("catchup trim with zero events failed: %v", err)
		}
		if !trimmed.Truncated || trimmed.Omitted != len(ackedFull.Waiting)+1 {
			t.Fatalf("expected truncated=true omitted=%d, got truncated=%v omitted=%d",
				len(ackedFull.Waiting)+1, trimmed.Truncated, trimmed.Omitted)
		}
		if len(trimmed.Waiting) != 0 || len(trimmed.NeedsYou) != 1 || len(trimmed.Events) != 0 {
			t.Fatalf("expected waiting=0 needsYou=1 events=0, got waiting=%d needsYou=%d events=%d",
				len(trimmed.Waiting), len(trimmed.NeedsYou), len(trimmed.Events))
		}
		if got := marshalSize(t, trimmed); got > budget {
			t.Fatalf("serialized size %d exceeds MaxBytes %d", got, budget)
		}

		// Tiny budget drops all Waiting and NeedsYou without panicking.
		emptied, err := svc.Execute(alice, Request{Op: OpCatchup, MaxBytes: 1})
		if err != nil {
			t.Fatalf("catchup with zero events and MaxBytes=1 failed: %v", err)
		}
		if !emptied.Truncated || emptied.Omitted != len(ackedFull.Waiting)+len(ackedFull.NeedsYou) {
			t.Fatalf("expected truncated=true omitted=%d, got truncated=%v omitted=%d",
				len(ackedFull.Waiting)+len(ackedFull.NeedsYou), emptied.Truncated, emptied.Omitted)
		}
		if len(emptied.Waiting) != 0 || len(emptied.NeedsYou) != 0 || len(emptied.Events) != 0 {
			t.Fatalf("expected waiting=0 needsYou=0 events=0, got waiting=%d needsYou=%d events=%d",
				len(emptied.Waiting), len(emptied.NeedsYou), len(emptied.Events))
		}
	})
}

func TestAckCursorSecurityAndBoundaryRejections(t *testing.T) {
	svc, store := newEdgeTestService(t, "proj-ack", "gen-1")
	alice := WithIdentity(context.Background(), "alice")
	bob := WithIdentity(context.Background(), "bob")

	if _, err := svc.Execute(alice, Request{Op: OpPost, Track: "alpha", Body: "first post"}); err != nil {
		t.Fatalf("first post failed: %v", err)
	}
	catch1, err := svc.Execute(alice, Request{Op: OpCatchup, Track: "alpha"})
	if err != nil {
		t.Fatalf("catchup 1 failed: %v", err)
	}

	if _, err := svc.Execute(alice, Request{Op: OpPost, Track: "alpha", Body: "second post"}); err != nil {
		t.Fatalf("second post failed: %v", err)
	}
	catch2, err := svc.Execute(alice, Request{Op: OpCatchup, Track: "alpha"})
	if err != nil {
		t.Fatalf("catchup 2 failed: %v", err)
	}

	t.Run("empty cursor rejected as invalid", func(t *testing.T) {
		_, err := svc.Execute(alice, Request{Op: OpAck, Track: "alpha", Cursor: ""})
		assertCode(t, err, ErrInvalid)
	})

	t.Run("tampered HMAC cursor rejected as invalid", func(t *testing.T) {
		parts := strings.Split(catch1.Cursor, ".")
		if len(parts) != 2 {
			t.Fatalf("unexpected cursor format: %q", catch1.Cursor)
		}
		sig := []byte(parts[1])
		if sig[0] == 'A' {
			sig[0] = 'B'
		} else {
			sig[0] = 'A'
		}
		tampered := parts[0] + "." + string(sig)
		_, err := svc.Execute(alice, Request{Op: OpAck, Track: "alpha", Cursor: tampered})
		assertCode(t, err, ErrInvalid)
	})

	t.Run("fast-reject malformed cursor boundaries", func(t *testing.T) {
		payloadPart, sigPart, ok := strings.Cut(catch1.Cursor, ".")
		if !ok {
			t.Fatalf("unexpected cursor format: %q", catch1.Cursor)
		}
		oversized := strings.Repeat("a", maxCursorBytes-len(sigPart)) + "." + sigPart
		if len(oversized) <= maxCursorBytes {
			t.Fatalf("test setup error: oversized cursor len=%d <= %d", len(oversized), maxCursorBytes)
		}
		cases := []struct {
			name   string
			cursor string
		}{
			{name: "oversized cursor", cursor: oversized},
			{name: "extra dot in same-length signature", cursor: payloadPart + "." + sigPart[:len(sigPart)-1] + "."},
			{name: "extra dot appended", cursor: catch1.Cursor + ".extra"},
			{name: "short signature", cursor: payloadPart + "." + sigPart[:len(sigPart)-1]},
			{name: "long signature", cursor: payloadPart + "." + sigPart + "A"},
			{name: "empty signature", cursor: payloadPart + "."},
			{name: "embedded LF", cursor: payloadPart + "\n." + sigPart},
			{name: "embedded CR", cursor: payloadPart + "\r." + sigPart},
			{name: "leading dot", cursor: "." + sigPart},
			{name: "no dot", cursor: "nodothere"},
		}
		for _, tc := range cases {
			if _, cerr := decodeCursor(tc.cursor, testCursorSecret); !hasCode(cerr, ErrInvalid) {
				t.Errorf("%s: decodeCursor returned %v, want ErrInvalid", tc.name, cerr)
			}
			_, err := svc.Execute(alice, Request{Op: OpAck, Track: "alpha", Cursor: tc.cursor})
			assertCode(t, err, ErrInvalid)
		}
	})

	t.Run("wrong project id cursor rejected as conflict", func(t *testing.T) {
		_, consumerKey, filterHash := catchupScope(Request{Op: OpCatchup, Track: "alpha"}, "alice")
		forged, err := encodeCursor(cursorPayload{
			ProjectID:  "other-project",
			Generation: "gen-1",
			Consumer:   consumerKey,
			FilterHash: filterHash,
			Seq:        catch1.Latest,
		}, testCursorSecret)
		if err != nil {
			t.Fatalf("encodeCursor failed: %v", err)
		}
		_, err = svc.Execute(alice, Request{Op: OpAck, Track: "alpha", Cursor: forged})
		assertCode(t, err, ErrConflict)
	})

	t.Run("wrong consumer cursor rejected as conflict", func(t *testing.T) {
		_, err := svc.Execute(bob, Request{Op: OpAck, Track: "alpha", Cursor: catch1.Cursor})
		assertCode(t, err, ErrConflict)
	})

	t.Run("wrong track filterHash cursor rejected as conflict", func(t *testing.T) {
		_, err := svc.Execute(alice, Request{Op: OpAck, Track: "beta", Cursor: catch1.Cursor})
		assertCode(t, err, ErrConflict)
	})

	t.Run("future seq forged with valid secret rejected as conflict", func(t *testing.T) {
		_, consumerKey, filterHash := catchupScope(Request{Op: OpCatchup, Track: "alpha"}, "alice")
		forged, err := encodeCursor(cursorPayload{
			ProjectID:  "proj-ack",
			Generation: "gen-1",
			Consumer:   consumerKey,
			FilterHash: filterHash,
			Seq:        catch2.Latest + 1,
		}, testCursorSecret)
		if err != nil {
			t.Fatalf("encodeCursor failed: %v", err)
		}
		_, err = svc.Execute(alice, Request{Op: OpAck, Track: "alpha", Cursor: forged})
		assertCode(t, err, ErrConflict)
	})

	t.Run("regressing cursor seq rejected as conflict", func(t *testing.T) {
		ackRes, err := svc.Execute(alice, Request{Op: OpAck, Track: "alpha", Cursor: catch2.Cursor})
		if err != nil {
			t.Fatalf("ack catch2 failed: %v", err)
		}
		if ackRes.AckedSeq != catch2.Latest {
			t.Fatalf("got ackedSeq %d, want %d", ackRes.AckedSeq, catch2.Latest)
		}
		_, err = svc.Execute(alice, Request{Op: OpAck, Track: "alpha", Cursor: catch1.Cursor})
		assertCode(t, err, ErrConflict)
	})

	t.Run("generation rotation rejects old cursor and resets catchup ackedSeq", func(t *testing.T) {
		store.state.meta.Generation = "gen-2"

		_, err := svc.Execute(alice, Request{Op: OpAck, Track: "alpha", Cursor: catch2.Cursor})
		assertCode(t, err, ErrConflict)

		rotated, err := svc.Execute(alice, Request{Op: OpCatchup, Track: "alpha"})
		if err != nil {
			t.Fatalf("catchup after generation rotation failed: %v", err)
		}
		if rotated.Generation != "gen-2" || rotated.AckedSeq != 0 {
			t.Fatalf("expected generation=gen-2 ackedSeq=0, got generation=%q ackedSeq=%d", rotated.Generation, rotated.AckedSeq)
		}
		if _, err := svc.Execute(alice, Request{Op: OpAck, Track: "alpha", Cursor: rotated.Cursor}); err != nil {
			t.Fatalf("ack with new-generation cursor failed: %v", err)
		}
	})
}

func TestCatchupTrackFilteringAndSetTrackPartialMerge(t *testing.T) {
	svc, store := newEdgeTestService(t, "proj-tracks", "gen-1")
	alice := WithIdentity(context.Background(), "alice")

	// Seed two tracks with metadata, posts, and review items.
	if _, err := svc.Execute(alice, Request{
		Op:       OpSetTrack,
		Track:    "alpha",
		Headline: "Alpha headline",
		NextStep: "Alpha next",
		State:    "active",
	}); err != nil {
		t.Fatalf("set_track alpha failed: %v", err)
	}
	if _, err := svc.Execute(alice, Request{
		Op:       OpSetTrack,
		Track:    "beta",
		Headline: "Beta headline",
		NextStep: "Beta next",
		State:    "active",
	}); err != nil {
		t.Fatalf("set_track beta failed: %v", err)
	}

	alphaPost, err := svc.Execute(alice, Request{Op: OpPost, Track: "alpha", Body: "Alpha post body"})
	if err != nil {
		t.Fatalf("alpha post failed: %v", err)
	}
	betaPost, err := svc.Execute(alice, Request{Op: OpPost, Track: "beta", Body: "Beta post body"})
	if err != nil {
		t.Fatalf("beta post failed: %v", err)
	}

	alphaItem, err := svc.Execute(alice, Request{Op: OpAsk, Target: alphaPost.Post.ID, To: "alice", Body: "Review alpha"})
	if err != nil {
		t.Fatalf("alpha ask failed: %v", err)
	}
	betaItem, err := svc.Execute(alice, Request{Op: OpAsk, Target: betaPost.Post.ID, To: "alice", Body: "Review beta"})
	if err != nil {
		t.Fatalf("beta ask failed: %v", err)
	}

	t.Run("catchup filters events posts and items strictly by track", func(t *testing.T) {
		res, err := svc.Execute(alice, Request{Op: OpCatchup, Track: "alpha"})
		if err != nil {
			t.Fatalf("catchup alpha failed: %v", err)
		}

		var sawSetTrack, sawPost, sawItem bool
		for _, ev := range res.Events {
			switch {
			case ev.Op == OpSetTrack && ev.Target == "alpha":
				sawSetTrack = true
			case ev.Op == OpPost && ev.Target == alphaPost.Post.ID:
				sawPost = true
			case ev.Op == OpAsk && ev.Target == alphaItem.Item.ID:
				sawItem = true
			}
			if ev.Target == "beta" || ev.Target == betaPost.Post.ID || ev.Target == betaItem.Item.ID {
				t.Fatalf("unexpected beta event leaked into alpha catchup: %+v", ev)
			}
		}
		if !sawSetTrack || !sawPost || !sawItem {
			t.Fatalf("missing expected alpha events: setTrack=%v post=%v item=%v (events=%+v)",
				sawSetTrack, sawPost, sawItem, res.Events)
		}
		for _, p := range res.Posts {
			if p.Track != "alpha" {
				t.Fatalf("unexpected non-alpha post in catchup: %+v", p)
			}
		}
		for _, it := range append(append([]Item(nil), res.NeedsYou...), res.Waiting...) {
			if it.Track != "alpha" {
				t.Fatalf("unexpected non-alpha item in catchup: %+v", it)
			}
		}
	})

	t.Run("catchup skips orphan post and unknown target events", func(t *testing.T) {
		before, err := svc.Execute(alice, Request{Op: OpCatchup, Track: "alpha"})
		if err != nil {
			t.Fatalf("catchup alpha before orphan events failed: %v", err)
		}

		if err := store.Write(alice, func(tx WriteTx) error {
			if _, err := tx.AppendEvent(Event{
				Op:        OpPost,
				Actor:     "alice",
				Target:    "P9999",
				CreatedAt: "2026-02-03T04:05:06Z",
			}); err != nil {
				return err
			}
			_, err := tx.AppendEvent(Event{
				Op:        OpPost,
				Actor:     "alice",
				Target:    "unknown-target",
				CreatedAt: "2026-02-03T04:05:06Z",
			})
			return err
		}); err != nil {
			t.Fatalf("append orphan/unknown events failed: %v", err)
		}

		after, err := svc.Execute(alice, Request{Op: OpCatchup, Track: "alpha"})
		if err != nil {
			t.Fatalf("catchup alpha after orphan events failed: %v", err)
		}
		if after.Latest != before.Latest+2 {
			t.Fatalf("expected latest=%d, got %d", before.Latest+2, after.Latest)
		}
		if len(after.Events) != len(before.Events) {
			t.Fatalf("expected orphan and unknown-target events skipped: got %d events, want %d",
				len(after.Events), len(before.Events))
		}
		for _, ev := range after.Events {
			if ev.Target == "P9999" || ev.Target == "unknown-target" {
				t.Fatalf("unexpected skipped target leaked into alpha catchup: %+v", ev)
			}
		}
	})

	t.Run("set_track partial update preserves headline and next_step", func(t *testing.T) {
		if _, err := svc.Execute(alice, Request{
			Op:    OpSetTrack,
			Track: "alpha",
			State: "paused",
		}); err != nil {
			t.Fatalf("partial set_track alpha failed: %v", err)
		}

		listRes, err := svc.Execute(alice, Request{Op: OpListTracks})
		if err != nil {
			t.Fatalf("list_tracks failed: %v", err)
		}
		if listRes.Total != 2 || len(listRes.Tracks) != 2 {
			t.Fatalf("expected 2 tracks, got total=%d len=%d", listRes.Total, len(listRes.Tracks))
		}
		byName := make(map[string]Track, len(listRes.Tracks))
		for _, tr := range listRes.Tracks {
			byName[tr.Name] = tr
		}
		alpha := byName["alpha"]
		if alpha.Headline != "Alpha headline" || alpha.NextStep != "Alpha next" || alpha.State != "paused" {
			t.Fatalf("unexpected merged alpha track: %+v", alpha)
		}
		beta := byName["beta"]
		if beta.Headline != "Beta headline" || beta.NextStep != "Beta next" || beta.State != "active" {
			t.Fatalf("unexpected beta track: %+v", beta)
		}
	})

	t.Run("show item includes existing post and handles orphan post_id", func(t *testing.T) {
		showWithPost, err := svc.Execute(alice, Request{Op: OpShow, Target: alphaItem.Item.ID})
		if err != nil {
			t.Fatalf("show item with post failed: %v", err)
		}
		if showWithPost.Item == nil || showWithPost.Item.ID != alphaItem.Item.ID {
			t.Fatalf("unexpected item: %+v", showWithPost.Item)
		}
		if showWithPost.Post == nil || showWithPost.Post.ID != alphaPost.Post.ID {
			t.Fatalf("expected Post %s, got %+v", alphaPost.Post.ID, showWithPost.Post)
		}

		orphanID := "I999"
		store.state.items[orphanID] = Item{
			ID:        orphanID,
			PostID:    "P9999",
			Author:    "alice",
			Track:     "alpha",
			Kind:      ItemReview,
			Body:      "Orphan review item",
			Status:    StatusOpen,
			Version:   1,
			CreatedAt: "2026-02-03T04:05:06Z",
			UpdatedAt: "2026-02-03T04:05:06Z",
		}
		store.state.itemOrder = append(store.state.itemOrder, orphanID)

		showOrphan, err := svc.Execute(alice, Request{Op: OpShow, Target: orphanID})
		if err != nil {
			t.Fatalf("show orphan item failed: %v", err)
		}
		if showOrphan.Item == nil || showOrphan.Item.ID != orphanID {
			t.Fatalf("unexpected orphan item: %+v", showOrphan.Item)
		}
		if showOrphan.Post != nil {
			t.Fatalf("expected nil Post for orphan PostID, got %+v", showOrphan.Post)
		}
	})
}

func TestIdentityFromContextEdgeCases(t *testing.T) {
	// Note: IdentityFromContext only falls back to "local" when ctx is nil,
	// missing the key, or holds ""; it does not trim whitespace.
	cases := []struct {
		name string
		ctx  context.Context
		want string
	}{
		{name: "nil context", ctx: nil, want: "local"},
		{name: "missing identity", ctx: context.Background(), want: "local"},
		{name: "empty identity", ctx: WithIdentity(context.Background(), ""), want: "local"},
		{name: "whitespace-only preserved verbatim", ctx: WithIdentity(context.Background(), "   "), want: "   "},
		{name: "padded non-empty preserved verbatim", ctx: WithIdentity(context.Background(), "  alice  "), want: "  alice  "},
		{name: "non-empty identity", ctx: WithIdentity(context.Background(), "alice"), want: "alice"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IdentityFromContext(tc.ctx); got != tc.want {
				t.Fatalf("IdentityFromContext() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestShowItemErrorsAndBacklinkDeduplication(t *testing.T) {
	svc, _ := newEdgeTestService(t, "proj-show", "gen-1")
	alice := WithIdentity(context.Background(), "alice")

	t.Run("missing target returns invalid", func(t *testing.T) {
		_, err := svc.Execute(alice, Request{Op: OpShow, Target: ""})
		assertCode(t, err, ErrInvalid)
	})

	t.Run("unknown item returns not_found", func(t *testing.T) {
		_, err := svc.Execute(alice, Request{Op: OpShow, Target: "I9999"})
		assertCode(t, err, ErrNotFound)
	})

	targetRes, err := svc.Execute(alice, Request{
		Op:    OpPost,
		Track: "alpha",
		Title: "Target post",
		Body:  "Base content",
	})
	if err != nil {
		t.Fatalf("seed target post failed: %v", err)
	}
	targetID := targetRes.Post.ID

	itemRes, err := svc.Execute(alice, Request{
		Op:     OpAsk,
		Target: targetID,
		To:     "bob",
		Body:   "Please review",
	})
	if err != nil {
		t.Fatalf("seed item failed: %v", err)
	}

	t.Run("show item returns item and linked post", func(t *testing.T) {
		res, err := svc.Execute(alice, Request{Op: OpShow, Target: itemRes.Item.ID})
		if err != nil {
			t.Fatalf("show item failed: %v", err)
		}
		if res.Item == nil || res.Item.ID != itemRes.Item.ID {
			t.Fatalf("got item %+v, want ID %s", res.Item, itemRes.Item.ID)
		}
		if res.Post == nil || res.Post.ID != targetID {
			t.Fatalf("got linked post %+v, want ID %s", res.Post, targetID)
		}
	})

	t.Run("backlinks surface cites supports challenges once and exclude replies", func(t *testing.T) {
		// Cite only.
		citePost, err := svc.Execute(alice, Request{
			Op:    OpPost,
			Track: "alpha",
			Body:  "Cites target",
			Cites: []string{targetID},
		})
		if err != nil {
			t.Fatalf("cite post failed: %v", err)
		}
		// Support only.
		supportPost, err := svc.Execute(alice, Request{
			Op:       OpPost,
			Track:    "alpha",
			Body:     "Supports target",
			Supports: []string{targetID},
		})
		if err != nil {
			t.Fatalf("support post failed: %v", err)
		}
		// Challenge only.
		challengePost, err := svc.Execute(alice, Request{
			Op:         OpPost,
			Track:      "alpha",
			Body:       "Challenges target",
			Challenges: []string{targetID},
		})
		if err != nil {
			t.Fatalf("challenge post failed: %v", err)
		}
		// Both cites AND supports the target: must appear only once in Backlinks.
		bothPost, err := svc.Execute(alice, Request{
			Op:       OpPost,
			Track:    "alpha",
			Body:     "Cites and supports target",
			Cites:    []string{targetID},
			Supports: []string{targetID},
		})
		if err != nil {
			t.Fatalf("cite+support post failed: %v", err)
		}
		// Plain reply (RelReply): must be excluded from Backlinks.
		replyPost, err := svc.Execute(alice, Request{
			Op:     OpReply,
			Target: targetID,
			Body:   "Direct reply",
		})
		if err != nil {
			t.Fatalf("reply post failed: %v", err)
		}

		res, err := svc.Execute(alice, Request{Op: OpShow, Target: targetID})
		if err != nil {
			t.Fatalf("show target failed: %v", err)
		}
		if res.Total != 1 {
			t.Fatalf("got Total=%d, want 1", res.Total)
		}
		if res.Post == nil || res.Post.Replies != 1 {
			t.Fatalf("expected Replies=1, got %+v", res.Post)
		}

		counts := make(map[string]int, len(res.Backlinks))
		for _, bp := range res.Backlinks {
			counts[bp.ID]++
		}
		wantIDs := []string{citePost.Post.ID, supportPost.Post.ID, challengePost.Post.ID, bothPost.Post.ID}
		if len(res.Backlinks) != len(wantIDs) {
			t.Fatalf("got %d backlinks (%v), want %d (%v)", len(res.Backlinks), counts, len(wantIDs), wantIDs)
		}
		for _, id := range wantIDs {
			if counts[id] != 1 {
				t.Errorf("backlink %s count = %d, want 1", id, counts[id])
			}
		}
		if counts[replyPost.Post.ID] != 0 {
			t.Errorf("reply post %s unexpectedly included in Backlinks", replyPost.Post.ID)
		}
	})
}

func TestBriefFilteringPartitioningAndMore(t *testing.T) {
	svc, _ := newEdgeTestService(t, "proj-brief", "gen-1")
	alice := WithIdentity(context.Background(), "alice")
	bob := WithIdentity(context.Background(), "bob")
	carol := WithIdentity(context.Background(), "carol")
	dave := WithIdentity(context.Background(), "dave")

	// Seed 12 posts in alpha (>10 triggers More: true), including decisions & proposals.
	var alphaDecisionID, alphaProposalID, alphaFirstID string
	for i := range 12 {
		kind := KindNote
		switch i {
		case 1:
			kind = KindProposal
		case 2:
			kind = KindDecision
		}
		res, err := svc.Execute(alice, Request{
			Op:    OpPost,
			Track: "alpha",
			Kind:  kind,
			Title: "Alpha " + strconv.Itoa(i),
			Body:  "Alpha body " + strconv.Itoa(i),
		})
		if err != nil {
			t.Fatalf("seed alpha post %d failed: %v", i, err)
		}
		switch i {
		case 0:
			alphaFirstID = res.Post.ID
		case 1:
			alphaProposalID = res.Post.ID
		case 2:
			alphaDecisionID = res.Post.ID
		}
	}

	// Seed a decision and an item in beta (must be excluded when filtering by alpha).
	betaDec, err := svc.Execute(alice, Request{
		Op:    OpPost,
		Track: "beta",
		Kind:  KindDecision,
		Title: "Beta decision",
		Body:  "Beta body",
	})
	if err != nil {
		t.Fatalf("seed beta decision failed: %v", err)
	}
	if _, err := svc.Execute(alice, Request{
		Op:     OpAsk,
		Target: betaDec.Post.ID,
		To:     "bob",
		Body:   "Beta review for bob",
	}); err != nil {
		t.Fatalf("seed beta item failed: %v", err)
	}

	// Partitioning cases evaluated from explicit actor "bob" (while context identity is "alice"):
	// 1. Claimed by bob -> NeedsYou.
	claimedBySelf, err := svc.Execute(alice, Request{Op: OpAsk, Target: alphaFirstID, To: "carol", Body: "claimed by bob"})
	if err != nil {
		t.Fatalf("ask claimedBySelf failed: %v", err)
	}
	if _, err := svc.Execute(bob, Request{Op: OpClaim, Target: claimedBySelf.Item.ID}); err != nil {
		t.Fatalf("claim by bob failed: %v", err)
	}

	// 2. Claimed by carol, authored by bob -> Waiting.
	claimedOtherBobAuthor, err := svc.Execute(bob, Request{Op: OpAsk, Target: alphaFirstID, To: "dave", Body: "bob authored, carol claimed"})
	if err != nil {
		t.Fatalf("ask claimedOtherBobAuthor failed: %v", err)
	}
	if _, err := svc.Execute(carol, Request{Op: OpClaim, Target: claimedOtherBobAuthor.Item.ID}); err != nil {
		t.Fatalf("claim by carol failed: %v", err)
	}

	// 3. Claimed by carol, addressed to bob -> Waiting.
	claimedOtherBobRecipient, err := svc.Execute(alice, Request{Op: OpAsk, Target: alphaFirstID, To: "bob", Body: "to bob, carol claimed"})
	if err != nil {
		t.Fatalf("ask claimedOtherBobRecipient failed: %v", err)
	}
	if _, err := svc.Execute(carol, Request{Op: OpClaim, Target: claimedOtherBobRecipient.Item.ID}); err != nil {
		t.Fatalf("claim by carol failed: %v", err)
	}

	// 4. Claimed by carol, neither authored by nor addressed to bob -> neither.
	claimedOtherUnrelated, err := svc.Execute(dave, Request{Op: OpAsk, Target: alphaFirstID, To: "alice", Body: "unrelated claimed"})
	if err != nil {
		t.Fatalf("ask claimedOtherUnrelated failed: %v", err)
	}
	if _, err := svc.Execute(carol, Request{Op: OpClaim, Target: claimedOtherUnrelated.Item.ID}); err != nil {
		t.Fatalf("claim by carol failed: %v", err)
	}

	// 5. Unclaimed addressed to bob -> NeedsYou.
	unclaimedToSelf, err := svc.Execute(alice, Request{Op: OpAsk, Target: alphaFirstID, To: "bob", Body: "unclaimed to bob"})
	if err != nil {
		t.Fatalf("ask unclaimedToSelf failed: %v", err)
	}

	// 6. Broadcast unclaimed (To: "") -> NeedsYou.
	broadcastUnclaimed, err := svc.Execute(alice, Request{Op: OpAsk, Target: alphaFirstID, To: "", Body: "broadcast unclaimed"})
	if err != nil {
		t.Fatalf("ask broadcastUnclaimed failed: %v", err)
	}

	// 7. Unclaimed addressed to someone else, authored by bob -> Waiting.
	unclaimedToOtherBobAuthor, err := svc.Execute(bob, Request{Op: OpAsk, Target: alphaFirstID, To: "carol", Body: "bob waits on carol"})
	if err != nil {
		t.Fatalf("ask unclaimedToOtherBobAuthor failed: %v", err)
	}

	// 8. Unclaimed addressed to someone else, authored by dave -> neither.
	unclaimedToOtherUnrelated, err := svc.Execute(dave, Request{Op: OpAsk, Target: alphaFirstID, To: "carol", Body: "unrelated unclaimed"})
	if err != nil {
		t.Fatalf("ask unclaimedToOtherUnrelated failed: %v", err)
	}

	res, err := svc.Execute(alice, Request{
		Op:    OpBrief,
		Track: "alpha",
		Actor: "bob",
	})
	if err != nil {
		t.Fatalf("brief alpha as bob failed: %v", err)
	}

	if !res.More || res.Total != 12 || len(res.Posts) != 10 {
		t.Fatalf("unexpected brief pagination: more=%v total=%d len(posts)=%d, want true/12/10",
			res.More, res.Total, len(res.Posts))
	}
	for _, p := range res.Posts {
		if p.Track != "alpha" {
			t.Fatalf("non-alpha post leaked into brief: %+v", p)
		}
	}

	if len(res.RecentDecisions) != 2 || res.RecentDecisions[0].ID != alphaDecisionID || res.RecentDecisions[1].ID != alphaProposalID {
		t.Fatalf("unexpected RecentDecisions: %+v (want [%s %s])",
			res.RecentDecisions, alphaDecisionID, alphaProposalID)
	}

	needsSet := make(map[string]bool, len(res.NeedsYou))
	for _, it := range res.NeedsYou {
		if it.Track != "alpha" {
			t.Fatalf("non-alpha item leaked into NeedsYou: %+v", it)
		}
		needsSet[it.ID] = true
	}
	waitingSet := make(map[string]bool, len(res.Waiting))
	for _, it := range res.Waiting {
		if it.Track != "alpha" {
			t.Fatalf("non-alpha item leaked into Waiting: %+v", it)
		}
		waitingSet[it.ID] = true
	}

	wantNeeds := []string{claimedBySelf.Item.ID, unclaimedToSelf.Item.ID, broadcastUnclaimed.Item.ID}
	wantWaiting := []string{claimedOtherBobAuthor.Item.ID, claimedOtherBobRecipient.Item.ID, unclaimedToOtherBobAuthor.Item.ID}
	wantExcluded := []string{claimedOtherUnrelated.Item.ID, unclaimedToOtherUnrelated.Item.ID}

	if len(needsSet) != len(wantNeeds) {
		t.Fatalf("NeedsYou IDs = %v, want %v", needsSet, wantNeeds)
	}
	for _, id := range wantNeeds {
		if !needsSet[id] {
			t.Errorf("missing %s in NeedsYou", id)
		}
	}
	if len(waitingSet) != len(wantWaiting) {
		t.Fatalf("Waiting IDs = %v, want %v", waitingSet, wantWaiting)
	}
	for _, id := range wantWaiting {
		if !waitingSet[id] {
			t.Errorf("missing %s in Waiting", id)
		}
	}
	for _, id := range wantExcluded {
		if needsSet[id] || waitingSet[id] {
			t.Errorf("unexpected unrelated item %s in brief results", id)
		}
	}
}

func TestListTracksReturnsTracksAndTotal(t *testing.T) {
	svc, _ := newEdgeTestService(t, "proj-list-tracks", "gen-1")
	alice := WithIdentity(context.Background(), "alice")

	empty, err := svc.Execute(alice, Request{Op: OpListTracks})
	if err != nil {
		t.Fatalf("empty list_tracks failed: %v", err)
	}
	if empty.Total != 0 || len(empty.Tracks) != 0 {
		t.Fatalf("expected 0 tracks, got total=%d len=%d", empty.Total, len(empty.Tracks))
	}

	for _, name := range []string{"alpha", "beta", "gamma"} {
		if _, err := svc.Execute(alice, Request{
			Op:       OpSetTrack,
			Track:    name,
			Headline: name + " headline",
		}); err != nil {
			t.Fatalf("set_track %s failed: %v", name, err)
		}
	}

	res, err := svc.Execute(alice, Request{Op: OpListTracks})
	if err != nil {
		t.Fatalf("list_tracks failed: %v", err)
	}
	if res.Total != len(res.Tracks) || res.Total != 3 {
		t.Fatalf("got total=%d len=%d, want 3/3", res.Total, len(res.Tracks))
	}
}

func TestReviseConflictPointsToLatestHeadAndChecksExpectedVersion(t *testing.T) {
	svc, _ := newEdgeTestService(t, "proj-revise-chain", "gen-1")
	alice := WithIdentity(context.Background(), "alice")

	p1, err := svc.Execute(alice, Request{Op: OpPost, Track: "main", Title: "Rev 1", Body: "v1"})
	if err != nil {
		t.Fatalf("post P1 failed: %v", err)
	}
	p2, err := svc.Execute(alice, Request{Op: OpRevise, Target: p1.Post.ID, Body: "v2"})
	if err != nil {
		t.Fatalf("revise P1->P2 failed: %v", err)
	}
	p3, err := svc.Execute(alice, Request{Op: OpRevise, Target: p2.Post.ID, Body: "v3"})
	if err != nil {
		t.Fatalf("revise P2->P3 failed: %v", err)
	}

	t.Run("revising already superseded root returns latest head", func(t *testing.T) {
		_, err := svc.Execute(alice, Request{Op: OpRevise, Target: p1.Post.ID, Body: "stale fork"})
		assertCode(t, err, ErrConflict)
		ce, ok := err.(*Error)
		if !ok {
			t.Fatalf("expected *Error, got %T", err)
		}
		if ce.CurrentPost == nil || ce.CurrentPost.ID != p3.Post.ID {
			t.Fatalf("expected CurrentPost.ID=%s, got %+v", p3.Post.ID, ce.CurrentPost)
		}
		if ce.CurrentVersion != p3.Post.Version {
			t.Fatalf("expected CurrentVersion=%d, got %d", p3.Post.Version, ce.CurrentVersion)
		}
	})

	t.Run("expected version mismatch on current head returns conflict with head", func(t *testing.T) {
		_, err := svc.Execute(alice, Request{
			Op:              OpRevise,
			Target:          p3.Post.ID,
			ExpectedVersion: p3.Post.Version - 1,
			Body:            "wrong expected version",
		})
		assertCode(t, err, ErrConflict)
		ce, ok := err.(*Error)
		if !ok {
			t.Fatalf("expected *Error, got %T", err)
		}
		if ce.CurrentPost == nil || ce.CurrentPost.ID != p3.Post.ID {
			t.Fatalf("expected CurrentPost.ID=%s, got %+v", p3.Post.ID, ce.CurrentPost)
		}
		if ce.CurrentVersion != p3.Post.Version {
			t.Fatalf("expected CurrentVersion=%d, got %d", p3.Post.Version, ce.CurrentVersion)
		}
	})
}

func TestValidateLocalCreateRequest(t *testing.T) {
	t.Run("valid post variations", func(t *testing.T) {
		cases := []struct {
			name string
			req  Request
		}{
			{
				name: "default kind",
				req:  Request{Op: OpPost, Body: "hello world"},
			},
			{
				name: "explicit kind normalized",
				req:  Request{Op: "  POST ", Kind: "  DECISION ", Body: "ship it"},
			},
			{
				name: "target with default relation",
				req:  Request{Op: OpPost, Target: "p0001", Body: "referencing P0001"},
			},
			{
				name: "target with valid relation",
				req:  Request{Op: OpPost, Target: "P0001", Relation: "  SUPPORTS ", Body: "strong agree"},
			},
			{
				name: "invalid relation ignored when target empty",
				req:  Request{Op: OpPost, Relation: "supersedes", Body: "no target"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if err := ValidateLocalCreateRequest(tc.req); err != nil {
					t.Fatalf("ValidateLocalCreateRequest(%+v) unexpected error: %v", tc.req, err)
				}
			})
		}
	})

	t.Run("invalid post cases", func(t *testing.T) {
		cases := []struct {
			name string
			req  Request
		}{
			{
				name: "empty body",
				req:  Request{Op: OpPost, Body: ""},
			},
			{
				name: "whitespace body",
				req:  Request{Op: OpPost, Body: "  \t\n  "},
			},
			{
				name: "invalid kind",
				req:  Request{Op: OpPost, Kind: "bogus", Body: "hello"},
			},
			{
				name: "invalid relation with target",
				req:  Request{Op: OpPost, Target: "P0001", Relation: "bogus", Body: "hello"},
			},
			{
				name: "supersedes relation with target",
				req:  Request{Op: OpPost, Target: "P0001", Relation: "  SUPERSEDES ", Body: "hello"},
			},
			{
				name: "invalid UTF-8 in body",
				req:  Request{Op: OpPost, Body: string([]byte{0xff, 0xfe})},
			},
			{
				name: "invalid UTF-8 in title",
				req:  Request{Op: OpPost, Title: string([]byte{0xff}), Body: "hello"},
			},
			{
				name: "oversized request_id",
				req:  Request{Op: OpPost, RequestID: strings.Repeat("r", maxRequestIDLen+1), Body: "hello"},
			},
			{
				name: "non-printable request_id",
				req:  Request{Op: OpPost, RequestID: "bad req id", Body: "hello"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assertCode(t, ValidateLocalCreateRequest(tc.req), ErrInvalid)
			})
		}
	})

	t.Run("non-post op bounds", func(t *testing.T) {
		if err := ValidateLocalCreateRequest(Request{Op: OpBrief, Track: "alpha"}); err != nil {
			t.Fatalf("valid non-post request failed: %v", err)
		}
		assertCode(t, ValidateLocalCreateRequest(Request{
			Op:        OpBrief,
			RequestID: strings.Repeat("x", maxRequestIDLen+1),
		}), ErrInvalid)
		assertCode(t, ValidateLocalCreateRequest(Request{
			Op:   OpReply,
			Body: string([]byte{0xff}),
		}), ErrInvalid)
		assertCode(t, ValidateLocalCreateRequest(Request{
			Op:   OpReply,
			Body: strings.Repeat("a", maxBodyBytes+1),
		}), ErrInvalid)
	})
}

func TestValidateBoundsRejectsNullBytes(t *testing.T) {
	cases := []struct {
		name string
		req  Request
	}{
		{name: "actor", req: Request{Actor: "al\x00ice"}},
		{name: "author", req: Request{Author: "bo\x00b"}},
		{name: "consumer", req: Request{Consumer: "c\x001"}},
		{name: "track", req: Request{Track: "tr\x00k"}},
		{name: "to", req: Request{To: "re\x00c"}},
		{name: "target", req: Request{Target: "P00\x001"}},
		{name: "post_id", req: Request{PostID: "P00\x002"}},
		{name: "query", req: Request{Query: "he\x00llo"}},
		{name: "cursor", req: Request{Cursor: "cu\x00r"}},
		{name: "evidence", req: Request{Evidence: "ev\x00id"}},
		{name: "body", req: Request{Body: "line1\x00line2"}},
		{name: "note", req: Request{Note: "no\x00te"}},
		{name: "quote", req: Request{Quote: "qu\x00ote"}},
		{name: "title", req: Request{Title: "ti\x00tle"}},
		{name: "summary", req: Request{Summary: "sum\x00mary"}},
		{name: "anchor", req: Request{Anchor: "L1\x00:L2"}},
		{name: "headline", req: Request{Headline: "hd\x00line"}},
		{name: "next_step", req: Request{NextStep: "next\x00step"}},
		{name: "state", req: Request{State: "ac\x00tive"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateBounds(tc.req)
			assertCode(t, err, ErrInvalid)
			if !strings.Contains(err.Error(), "null bytes") {
				t.Fatalf("expected null bytes error for %s, got %v", tc.name, err)
			}
		})
	}
}

// faultStore wraps *memStore and injects a single error on the Nth call to a
// named ReadTx/WriteTx method. It is intended for single-goroutine tests only.
type faultStore struct {
	*memStore
	err    error
	failOn string
	failAt int // 1-based call index; <= 0 defaults to 1.
	calls  map[string]int
}

func newFaultStore(base *memStore, failOn string, failAt int, err error) *faultStore {
	if failAt <= 0 {
		failAt = 1
	}
	return &faultStore{
		memStore: base,
		err:      err,
		failOn:   failOn,
		failAt:   failAt,
		calls:    make(map[string]int),
	}
}

func (s *faultStore) hit(method string) error {
	s.calls[method]++
	if s.failOn == method && s.calls[method] == s.failAt {
		return s.err
	}
	return nil
}

func (s *faultStore) Read(ctx context.Context, fn func(ReadTx) error) error {
	return s.memStore.Read(ctx, func(tx ReadTx) error {
		return fn(&faultReadTx{ReadTx: tx, s: s})
	})
}

func (s *faultStore) Write(ctx context.Context, fn func(WriteTx) error) error {
	return s.memStore.Write(ctx, func(tx WriteTx) error {
		return fn(&faultWriteTx{faultReadTx: faultReadTx{ReadTx: tx, s: s}, w: tx})
	})
}

type faultReadTx struct {
	ReadTx
	s *faultStore
}

func (t *faultReadTx) Meta() (Meta, error) {
	if err := t.s.hit("Meta"); err != nil {
		return Meta{}, err
	}
	return t.ReadTx.Meta()
}

func (t *faultReadTx) GetPost(id string) (Post, bool, error) {
	if err := t.s.hit("GetPost"); err != nil {
		return Post{}, false, err
	}
	return t.ReadTx.GetPost(id)
}

func (t *faultReadTx) ListPosts(q PostQuery) ([]Post, int, error) {
	if err := t.s.hit("ListPosts"); err != nil {
		return nil, 0, err
	}
	return t.ReadTx.ListPosts(q)
}

func (t *faultReadTx) SearchPosts(query, track string, includeHistory bool, limit, offset int) ([]Post, int, error) {
	if err := t.s.hit("SearchPosts"); err != nil {
		return nil, 0, err
	}
	return t.ReadTx.SearchPosts(query, track, includeHistory, limit, offset)
}

func (t *faultReadTx) ReplyCount(postID string) (int, error) {
	if err := t.s.hit("ReplyCount"); err != nil {
		return 0, err
	}
	return t.ReadTx.ReplyCount(postID)
}

func (t *faultReadTx) ListReplies(parentID string, includeHistory bool, limit int) ([]Post, error) {
	if err := t.s.hit("ListReplies"); err != nil {
		return nil, err
	}
	return t.ReadTx.ListReplies(parentID, includeHistory, limit)
}

func (t *faultReadTx) ListLineage(rootID string) ([]Post, error) {
	if err := t.s.hit("ListLineage"); err != nil {
		return nil, err
	}
	return t.ReadTx.ListLineage(rootID)
}

func (t *faultReadTx) ListRelations(postID string) ([]Relation, error) {
	if err := t.s.hit("ListRelations"); err != nil {
		return nil, err
	}
	return t.ReadTx.ListRelations(postID)
}

func (t *faultReadTx) GetItem(id string) (Item, bool, error) {
	if err := t.s.hit("GetItem"); err != nil {
		return Item{}, false, err
	}
	return t.ReadTx.GetItem(id)
}

func (t *faultReadTx) ListItems(q ItemQuery) ([]Item, int, error) {
	if err := t.s.hit("ListItems"); err != nil {
		return nil, 0, err
	}
	return t.ReadTx.ListItems(q)
}

func (t *faultReadTx) ListTracks() ([]Track, error) {
	if err := t.s.hit("ListTracks"); err != nil {
		return nil, err
	}
	return t.ReadTx.ListTracks()
}

func (t *faultReadTx) ListEventsSince(afterSeq int64, limit int) ([]Event, int64, error) {
	if err := t.s.hit("ListEventsSince"); err != nil {
		return nil, 0, err
	}
	return t.ReadTx.ListEventsSince(afterSeq, limit)
}

func (t *faultReadTx) LatestEventSeq() (int64, error) {
	if err := t.s.hit("LatestEventSeq"); err != nil {
		return 0, err
	}
	return t.ReadTx.LatestEventSeq()
}

func (t *faultReadTx) GetConsumerAck(consumerKey, filterHash string) (ConsumerState, bool, error) {
	if err := t.s.hit("GetConsumerAck"); err != nil {
		return ConsumerState{}, false, err
	}
	return t.ReadTx.GetConsumerAck(consumerKey, filterHash)
}

type faultWriteTx struct {
	faultReadTx
	w WriteTx
}

func (t *faultWriteTx) NextPostID() (string, int64, error) {
	if err := t.s.hit("NextPostID"); err != nil {
		return "", 0, err
	}
	return t.w.NextPostID()
}

func (t *faultWriteTx) NextItemID() (string, int64, error) {
	if err := t.s.hit("NextItemID"); err != nil {
		return "", 0, err
	}
	return t.w.NextItemID()
}

func (t *faultWriteTx) GetReceipt(projectID, identity, requestID string) (Receipt, bool, error) {
	if err := t.s.hit("GetReceipt"); err != nil {
		return Receipt{}, false, err
	}
	return t.w.GetReceipt(projectID, identity, requestID)
}

func (t *faultWriteTx) SaveReceipt(r Receipt) error {
	if err := t.s.hit("SaveReceipt"); err != nil {
		return err
	}
	return t.w.SaveReceipt(r)
}

func (t *faultWriteTx) InsertPost(p Post) error {
	if err := t.s.hit("InsertPost"); err != nil {
		return err
	}
	return t.w.InsertPost(p)
}

func (t *faultWriteTx) UpdatePostSupersede(targetID, rootID, newID string) error {
	if err := t.s.hit("UpdatePostSupersede"); err != nil {
		return err
	}
	return t.w.UpdatePostSupersede(targetID, rootID, newID)
}

func (t *faultWriteTx) InsertRelation(rel Relation) error {
	if err := t.s.hit("InsertRelation"); err != nil {
		return err
	}
	return t.w.InsertRelation(rel)
}

func (t *faultWriteTx) InsertItem(item Item) error {
	if err := t.s.hit("InsertItem"); err != nil {
		return err
	}
	return t.w.InsertItem(item)
}

func (t *faultWriteTx) UpdateItem(item Item) error {
	if err := t.s.hit("UpdateItem"); err != nil {
		return err
	}
	return t.w.UpdateItem(item)
}

func (t *faultWriteTx) EnsureTrack(name string) error {
	if err := t.s.hit("EnsureTrack"); err != nil {
		return err
	}
	return t.w.EnsureTrack(name)
}

func (t *faultWriteTx) UpsertTrack(tr Track) error {
	if err := t.s.hit("UpsertTrack"); err != nil {
		return err
	}
	return t.w.UpsertTrack(tr)
}

func (t *faultWriteTx) AppendEvent(ev Event) (int64, error) {
	if err := t.s.hit("AppendEvent"); err != nil {
		return 0, err
	}
	return t.w.AppendEvent(ev)
}

func (t *faultWriteTx) SaveConsumerAck(state ConsumerState) error {
	if err := t.s.hit("SaveConsumerAck"); err != nil {
		return err
	}
	return t.w.SaveConsumerAck(state)
}

func TestSearchFilterHistoryAndAll(t *testing.T) {
	svc, store := newEdgeTestService(t, "proj-search-filter", "gen-1")
	alice := WithIdentity(context.Background(), "alice")

	orig, err := svc.Execute(alice, Request{
		Op:    OpPost,
		Track: "alpha",
		Title: "Original spec",
		Body:  "needle token v1",
	})
	if err != nil {
		t.Fatalf("seed original post failed: %v", err)
	}
	rev, err := svc.Execute(alice, Request{
		Op:     OpRevise,
		Target: orig.Post.ID,
		Body:   "needle token v2",
	})
	if err != nil {
		t.Fatalf("revise post failed: %v", err)
	}
	if _, err := svc.Execute(alice, Request{
		Op:    OpPost,
		Track: "alpha",
		Title: "Unrelated",
		Body:  "haystack only",
	}); err != nil {
		t.Fatalf("seed unrelated post failed: %v", err)
	}

	t.Run("default excludes superseded posts", func(t *testing.T) {
		res, err := svc.Execute(alice, Request{Op: OpSearch, Track: "alpha", Query: "needle"})
		if err != nil {
			t.Fatalf("default search failed: %v", err)
		}
		if res.Total != 1 || len(res.Posts) != 1 || res.Posts[0].ID != rev.Post.ID {
			t.Fatalf("got total=%d posts=%+v, want only %s", res.Total, res.Posts, rev.Post.ID)
		}
		if res.More {
			t.Fatalf("expected More=false, got true")
		}
	})

	for _, filter := range []string{"history", "  HISTORY ", "all", "ALL"} {
		t.Run("filter "+strings.TrimSpace(filter)+" includes superseded posts", func(t *testing.T) {
			res, err := svc.Execute(alice, Request{
				Op:     OpSearch,
				Track:  "alpha",
				Query:  "needle",
				Filter: filter,
			})
			if err != nil {
				t.Fatalf("search with filter=%q failed: %v", filter, err)
			}
			if res.Total != 2 || len(res.Posts) != 2 {
				t.Fatalf("filter=%q: got total=%d len=%d, want 2/2", filter, res.Total, len(res.Posts))
			}
			seen := map[string]bool{res.Posts[0].ID: true, res.Posts[1].ID: true}
			if !seen[orig.Post.ID] || !seen[rev.Post.ID] {
				t.Fatalf("filter=%q: got IDs %v, want %s and %s", filter, seen, orig.Post.ID, rev.Post.ID)
			}
		})
	}

	t.Run("pagination with filter all sets More accurately", func(t *testing.T) {
		page1, err := svc.Execute(alice, Request{
			Op:     OpSearch,
			Track:  "alpha",
			Query:  "needle",
			Filter: "all",
			Limit:  1,
			Offset: 0,
		})
		if err != nil {
			t.Fatalf("page 1 search failed: %v", err)
		}
		if page1.Total != 2 || len(page1.Posts) != 1 || !page1.More {
			t.Fatalf("page 1: got total=%d len=%d more=%v, want 2/1/true", page1.Total, len(page1.Posts), page1.More)
		}
		page2, err := svc.Execute(alice, Request{
			Op:     OpSearch,
			Track:  "alpha",
			Query:  "needle",
			Filter: "all",
			Limit:  1,
			Offset: 1,
		})
		if err != nil {
			t.Fatalf("page 2 search failed: %v", err)
		}
		if page2.Total != 2 || len(page2.Posts) != 1 || page2.More {
			t.Fatalf("page 2: got total=%d len=%d more=%v, want 2/1/false", page2.Total, len(page2.Posts), page2.More)
		}
	})

	t.Run("propagates SearchPosts error", func(t *testing.T) {
		sentinel := errors.New("search boom")
		fs := newFaultStore(store, "SearchPosts", 1, sentinel)
		fsvc := NewService(fs)
		_, err := fsvc.Execute(alice, Request{Op: OpSearch, Query: "needle", Filter: "all"})
		if !errors.Is(err, sentinel) {
			t.Fatalf("got err=%v, want %v", err, sentinel)
		}
	})
}

func TestEventMatchesTrackEdgeCases(t *testing.T) {
	svc, store := newEdgeTestService(t, "proj-ev-match", "gen-1")
	alice := WithIdentity(context.Background(), "alice")

	alphaPost, err := svc.Execute(alice, Request{Op: OpPost, Track: "alpha", Body: "alpha body"})
	if err != nil {
		t.Fatalf("alpha post failed: %v", err)
	}
	betaPost, err := svc.Execute(alice, Request{Op: OpPost, Track: "beta", Body: "beta body"})
	if err != nil {
		t.Fatalf("beta post failed: %v", err)
	}
	alphaItem, err := svc.Execute(alice, Request{Op: OpAsk, Target: alphaPost.Post.ID, Body: "alpha item"})
	if err != nil {
		t.Fatalf("alpha item failed: %v", err)
	}
	betaItem, err := svc.Execute(alice, Request{Op: OpAsk, Target: betaPost.Post.ID, Body: "beta item"})
	if err != nil {
		t.Fatalf("beta item failed: %v", err)
	}

	cases := []struct {
		name string
		ev   Event
		want bool
	}{
		{name: "set_track matching", ev: Event{Op: OpSetTrack, Target: "alpha"}, want: true},
		{name: "set_track non-matching", ev: Event{Op: OpSetTrack, Target: "beta"}, want: false},
		{name: "existing post matching", ev: Event{Op: OpPost, Target: strings.ToLower(alphaPost.Post.ID)}, want: true},
		{name: "existing post non-matching", ev: Event{Op: OpPost, Target: betaPost.Post.ID}, want: false},
		{name: "missing post id", ev: Event{Op: OpPost, Target: "P9999"}, want: false},
		{name: "existing item matching", ev: Event{Op: OpAsk, Target: strings.ToLower(alphaItem.Item.ID)}, want: true},
		{name: "existing item non-matching", ev: Event{Op: OpAsk, Target: betaItem.Item.ID}, want: false},
		{name: "missing item id", ev: Event{Op: OpAsk, Target: "I999"}, want: false},
		{name: "unknown target prefix", ev: Event{Op: OpPost, Target: "X001"}, want: false},
		{name: "non-id target string", ev: Event{Op: OpPost, Target: "alpha"}, want: false},
		{name: "empty target", ev: Event{Op: OpPost, Target: ""}, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := store.Read(alice, func(tx ReadTx) error {
				got, err := eventMatchesTrack(tx, tc.ev, "alpha")
				if err != nil {
					return err
				}
				if got != tc.want {
					t.Fatalf("eventMatchesTrack(%+v, %q) = %v, want %v", tc.ev, "alpha", got, tc.want)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	t.Run("propagates GetPost and GetItem errors", func(t *testing.T) {
		sentinel := errors.New("lookup boom")
		for _, tc := range []struct {
			name   string
			failOn string
			ev     Event
		}{
			{name: "post lookup error", failOn: "GetPost", ev: Event{Op: OpPost, Target: alphaPost.Post.ID}},
			{name: "item lookup error", failOn: "GetItem", ev: Event{Op: OpAsk, Target: alphaItem.Item.ID}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fs := newFaultStore(store, tc.failOn, 1, sentinel)
				err := fs.Read(alice, func(tx ReadTx) error {
					_, err := eventMatchesTrack(tx, tc.ev, "alpha")
					return err
				})
				if !errors.Is(err, sentinel) {
					t.Fatalf("got err=%v, want %v", err, sentinel)
				}
			})
		}
	})
}

func TestStoreErrorPropagationBranches(t *testing.T) {
	alice := WithIdentity(context.Background(), "alice")
	sentinel := errors.New("injected store error")

	setupBase := func(t *testing.T) (*memStore, Post, Post, Item, string) {
		t.Helper()
		svc, store := newEdgeTestService(t, "proj-err", "gen-1")
		if _, err := svc.Execute(alice, Request{Op: OpSetTrack, Track: "alpha", Headline: "Alpha"}); err != nil {
			t.Fatalf("seed track failed: %v", err)
		}
		p1, err := svc.Execute(alice, Request{Op: OpPost, Track: "alpha", Kind: KindDecision, Title: "First", Body: "first body"})
		if err != nil {
			t.Fatalf("seed P1 failed: %v", err)
		}
		p2, err := svc.Execute(alice, Request{Op: OpRevise, Target: p1.Post.ID, Body: "second body"})
		if err != nil {
			t.Fatalf("seed P2 failed: %v", err)
		}
		it, err := svc.Execute(alice, Request{Op: OpAsk, Target: p2.Post.ID, To: "alice", Body: "review"})
		if err != nil {
			t.Fatalf("seed item failed: %v", err)
		}
		cu, err := svc.Execute(alice, Request{Op: OpCatchup, Track: "alpha"})
		if err != nil {
			t.Fatalf("seed catchup failed: %v", err)
		}
		return store, *p1.Post, *p2.Post, *it.Item, cu.Cursor
	}

	t.Run("helpers mustGetPost mustGetItem listRecentDecisions", func(t *testing.T) {
		store, p1, _, it, _ := setupBase(t)

		fsPost := newFaultStore(store, "GetPost", 1, sentinel)
		if err := fsPost.Read(alice, func(tx ReadTx) error {
			_, err := mustGetPost(tx, p1.ID)
			return err
		}); !errors.Is(err, sentinel) {
			t.Fatalf("mustGetPost: got %v, want %v", err, sentinel)
		}

		fsItem := newFaultStore(store, "GetItem", 1, sentinel)
		if err := fsItem.Read(alice, func(tx ReadTx) error {
			_, err := mustGetItem(tx, it.ID)
			return err
		}); !errors.Is(err, sentinel) {
			t.Fatalf("mustGetItem: got %v, want %v", err, sentinel)
		}

		for _, failAt := range []int{1, 2} {
			fsDec := newFaultStore(store, "ListPosts", failAt, sentinel)
			if err := fsDec.Read(alice, func(tx ReadTx) error {
				_, err := listRecentDecisions(tx, "alpha", 5)
				return err
			}); !errors.Is(err, sentinel) {
				t.Fatalf("listRecentDecisions failAt=%d: got %v, want %v", failAt, err, sentinel)
			}
		}
	})

	cases := []struct {
		name   string
		failOn string
		failAt int
		req    func(p1, p2 Post, it Item, cursor string) Request
	}{
		// handleBrief
		{name: "brief/ListTracks", failOn: "ListTracks", req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpBrief, Track: "alpha"}
		}},
		{name: "brief/listRecentDecisions_decisions", failOn: "ListPosts", failAt: 1, req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpBrief, Track: "alpha"}
		}},
		{name: "brief/listRecentDecisions_proposals", failOn: "ListPosts", failAt: 2, req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpBrief, Track: "alpha"}
		}},
		{name: "brief/ListItems", failOn: "ListItems", req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpBrief, Track: "alpha"}
		}},
		{name: "brief/ListPosts", failOn: "ListPosts", failAt: 3, req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpBrief, Track: "alpha"}
		}},

		// handleListTracks
		{name: "list_tracks/ListTracks", failOn: "ListTracks", req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpListTracks}
		}},

		// handleCatchup
		{name: "catchup/Meta", failOn: "Meta", req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpCatchup, Track: "alpha"}
		}},
		{name: "catchup/GetConsumerAck", failOn: "GetConsumerAck", req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpCatchup, Track: "alpha"}
		}},
		{name: "catchup/ListEventsSince", failOn: "ListEventsSince", req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpCatchup, Track: "alpha"}
		}},
		{name: "catchup/ListItems", failOn: "ListItems", req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpCatchup, Track: "alpha"}
		}},
		{name: "catchup/eventMatchesTrack_GetPost", failOn: "GetPost", failAt: 1, req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpCatchup, Track: "alpha"}
		}},
		{name: "catchup/post_GetPost", failOn: "GetPost", failAt: 2, req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpCatchup, Track: "alpha"}
		}},
		{name: "catchup/eventMatchesTrack_GetItem", failOn: "GetItem", failAt: 1, req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpCatchup, Track: "alpha"}
		}},
		{name: "catchup/listRecentDecisions", failOn: "ListPosts", failAt: 1, req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpCatchup, Track: "alpha"}
		}},

		// handleRevise
		{name: "revise/mustGetPost", failOn: "GetPost", failAt: 1, req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpRevise, Target: p2.ID, Body: "revised"}
		}},
		{name: "revise/conflict_current_GetPost", failOn: "GetPost", failAt: 2, req: func(p1, _ Post, _ Item, _ string) Request {
			return Request{Op: OpRevise, Target: p1.ID, Body: "stale"}
		}},
		{name: "revise/collectValidatedEdges", failOn: "GetPost", failAt: 2, req: func(p1, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpRevise, Target: p2.ID, Body: "revised", Cites: []string{p1.ID}}
		}},
		{name: "revise/EnsureTrack", failOn: "EnsureTrack", req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpRevise, Target: p2.ID, Body: "revised"}
		}},
		{name: "revise/NextPostID", failOn: "NextPostID", req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpRevise, Target: p2.ID, Body: "revised"}
		}},
		{name: "revise/InsertPost", failOn: "InsertPost", req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpRevise, Target: p2.ID, Body: "revised"}
		}},
		{name: "revise/UpdatePostSupersede", failOn: "UpdatePostSupersede", req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpRevise, Target: p2.ID, Body: "revised"}
		}},
		{name: "revise/InsertRelation", failOn: "InsertRelation", req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpRevise, Target: p2.ID, Body: "revised"}
		}},

		// handleReply
		{name: "reply/mustGetPost", failOn: "GetPost", failAt: 1, req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpReply, Target: p2.ID, Body: "reply"}
		}},
		{name: "reply/collectValidatedEdges", failOn: "GetPost", failAt: 2, req: func(p1, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpReply, Target: p2.ID, Body: "reply", Cites: []string{p1.ID}}
		}},
		{name: "reply/EnsureTrack", failOn: "EnsureTrack", req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpReply, Target: p2.ID, Body: "reply"}
		}},
		{name: "reply/NextPostID", failOn: "NextPostID", req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpReply, Target: p2.ID, Body: "reply"}
		}},
		{name: "reply/InsertPost", failOn: "InsertPost", req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpReply, Target: p2.ID, Body: "reply"}
		}},
		{name: "reply/InsertRelation", failOn: "InsertRelation", req: func(_, p2 Post, _ Item, _ string) Request {
			return Request{Op: OpReply, Target: p2.ID, Body: "reply"}
		}},

		// handleAck
		{name: "ack/Meta", failOn: "Meta", req: func(_, _ Post, _ Item, cursor string) Request {
			return Request{Op: OpAck, Track: "alpha", Cursor: cursor}
		}},
		{name: "ack/LatestEventSeq", failOn: "LatestEventSeq", req: func(_, _ Post, _ Item, cursor string) Request {
			return Request{Op: OpAck, Track: "alpha", Cursor: cursor}
		}},
		{name: "ack/GetConsumerAck", failOn: "GetConsumerAck", req: func(_, _ Post, _ Item, cursor string) Request {
			return Request{Op: OpAck, Track: "alpha", Cursor: cursor}
		}},
		{name: "ack/SaveConsumerAck", failOn: "SaveConsumerAck", req: func(_, _ Post, _ Item, cursor string) Request {
			return Request{Op: OpAck, Track: "alpha", Cursor: cursor}
		}},

		// handleSetTrack
		{name: "set_track/ListTracks_first", failOn: "ListTracks", failAt: 1, req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpSetTrack, Track: "alpha", Headline: "Updated"}
		}},
		{name: "set_track/UpsertTrack", failOn: "UpsertTrack", req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpSetTrack, Track: "alpha", Headline: "Updated"}
		}},
		{name: "set_track/ListTracks_second", failOn: "ListTracks", failAt: 2, req: func(_, _ Post, _ Item, _ string) Request {
			return Request{Op: OpSetTrack, Track: "alpha", Headline: "Updated"}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, p1, p2, it, cursor := setupBase(t)
			fs := newFaultStore(store, tc.failOn, tc.failAt, sentinel)
			fsvc := NewService(fs)
			_, err := fsvc.Execute(alice, tc.req(p1, p2, it, cursor))
			if !errors.Is(err, sentinel) {
				t.Fatalf("%s: got err=%v, want %v (calls=%v)", tc.name, err, sentinel, fs.calls)
			}
		})
	}

	t.Run("catchup/encodeCursor_empty_secret", func(t *testing.T) {
		store, _, _, _, _ := setupBase(t)
		store.state.meta.CursorSecret = ""
		fsvc := NewService(store)
		_, err := fsvc.Execute(alice, Request{Op: OpCatchup, Track: "alpha"})
		assertCode(t, err, ErrInternal)
	})
}
