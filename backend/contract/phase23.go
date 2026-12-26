package contract

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func runPhase23Suite(t *testing.T, factory Factory) {
	t.Run("Phase2ContextRecoveryAndThreadBounds", func(t *testing.T) {
		testPhase2ContextRecoveryAndThreadBounds(t, factory)
	})
	t.Run("Phase2CompoundReviewAndTracks", func(t *testing.T) {
		testPhase2CompoundReviewAndTracks(t, factory)
	})
	t.Run("Phase3SignedCursorsByteBudgetAndMultiSession", func(t *testing.T) {
		testPhase3SignedCursorsByteBudgetAndMultiSession(t, factory)
	})
	t.Run("Phase3ClaimIdempotencyAndReopenClearsClaimant", func(t *testing.T) {
		testPhase3ClaimIdempotencyAndReopenClearsClaimant(t, factory)
	})
	t.Run("Phase3CompetingReviseConflictPayload", func(t *testing.T) {
		testPhase3CompetingReviseConflictPayload(t, factory)
	})
	t.Run("Phase3SearchEdgeCases", func(t *testing.T) {
		testPhase3SearchEdgeCases(t, factory)
	})
	t.Run("Phase3HybridAndRefBoundarySearch", func(t *testing.T) {
		testPhase3HybridAndRefBoundarySearch(t, factory)
	})
	t.Run("Phase3CatchupBudgetAckAndTrackMerge", func(t *testing.T) {
		testPhase3CatchupBudgetAckAndTrackMerge(t, factory)
	})
	t.Run("Phase3InputBoundsAndLargeBodyParity", func(t *testing.T) {
		testPhase3InputBoundsAndLargeBodyParity(t, factory)
	})
}

func testPhase2ContextRecoveryAndThreadBounds(t *testing.T, factory Factory) {
	exec := factory(t, "phase2-thread")
	ctx := context.Background()

	// Seed a multi-hop graph rooted at P0001:
	//   P0001 ("搜索方案" containing "对空")
	//     <- p2 (reply, later superseded by p2Rev)
	//     <- p2Rev (revise p2; keeps ParentID == P0001)
	//          <- p3 (reply, depth 2 from P0001)
	//               <- p4 (reply, depth 3 from P0001)
	//     <- p6 (challenges P0001)
	// Items: i1 on P0001, i2 on p4.
	p1 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Title: "搜索方案",
		Body:  "改善中文二字词对空召回率的方案。",
	}))
	if p1.ID != "P0001" {
		t.Fatalf("p1.ID = %q, want P0001", p1.ID)
	}

	p2 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "codex",
		Target: p1.ID,
		Body:   "初版回复（将被修订）",
	}))
	p2Rev := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:              core.OpRevise,
		Actor:           "codex",
		Target:          p2.ID,
		ExpectedVersion: p2.Version,
		Body:            "修订版回复，替代旧回复",
	}))
	p3 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "gemini",
		Target: p2Rev.ID,
		Body:   "二跳回复：补充边界情况",
	}))
	p4 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "human",
		Target: p3.ID,
		Body:   "三跳回复：深层节点",
	}))
	p6 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:       core.OpPost,
		Actor:    "critic",
		Target:   p1.ID,
		Relation: core.RelChallenges,
		Body:     "质疑当前对空方案的误匹配率",
	}))

	i1 := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: p1.ID,
		To:     "codex",
		Body:   "根帖待办项",
	}))
	i2 := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: p4.ID,
		To:     "codex",
		Body:   "深层三跳帖待办项",
	}))

	// Depth 1 without history excludes p4, i2, and superseded p2; shows p2Rev and backlink p6.
	d1 := mustExec(t, exec, ctx, core.Request{
		Op:             core.OpThread,
		Target:         p1.ID,
		Depth:          1,
		IncludeHistory: false,
	})
	if d1.Post == nil || d1.Post.ID != p1.ID {
		t.Fatalf("thread(depth=1).Post = %+v, want %s", d1.Post, p1.ID)
	}
	if hasPostID(d1.Posts, p4.ID) {
		t.Errorf("thread(depth=1) unexpectedly included %s", p4.ID)
	}
	if hasPostID(d1.Posts, p2.ID) {
		t.Errorf("thread(include_history=false) unexpectedly included superseded %s", p2.ID)
	}
	if !hasPostID(d1.Posts, p2Rev.ID) {
		t.Errorf("thread(include_history=false) missing current reply %s: %+v", p2Rev.ID, d1.Posts)
	}
	if !hasPostID(d1.Backlinks, p6.ID) {
		t.Errorf("thread(depth=1).Backlinks missing challenge %s: %+v", p6.ID, d1.Backlinks)
	}
	if !hasItemID(d1.Items, i1.ID) {
		t.Errorf("thread(depth=1).Items missing root item %s: %+v", i1.ID, d1.Items)
	}
	if hasItemID(d1.Items, i2.ID) {
		t.Errorf("thread(depth=1).Items leaked excluded post item %s: %+v", i2.ID, d1.Items)
	}

	// A compact depth-one page keeps the target and uses the same order as
	// the unpaged neighborhood, including backlinks. Attachments are scoped
	// to the target and the current page, never a post skipped by offset.
	for i, want := range d1.Posts {
		req := core.Request{Op: core.OpThread, Target: p1.ID, Offset: i, Limit: 1, Compact: true}
		page := mustExec(t, exec, ctx, req)
		if page.Post == nil || page.Post.Body != p1.Body || page.Post.Truncated ||
			page.Total != len(d1.Posts) || page.Offset != i || page.More != (i+1 < len(d1.Posts)) ||
			page.Omitted != len(d1.Posts)-i-1 || len(page.Posts) != 1 ||
			page.Posts[0].ID != want.ID || page.Posts[0].Body != "" || !page.Posts[0].Truncated ||
			!hasItemID(page.Items, i1.ID) {
			t.Fatalf("bad thread page %d: %+v", i, page)
		}
		for _, rel := range page.Relations {
			if (rel.FromID != p1.ID && rel.FromID != want.ID) || (rel.ToID != p1.ID && rel.ToID != want.ID) {
				t.Errorf("unrelated edge on page %d: %+v", i, rel)
			}
		}
	}
	past := mustExec(t, exec, ctx, core.Request{Op: core.OpThread, Target: p1.ID, Offset: 100})
	if len(past.Posts) != 0 || past.More || past.Omitted != 0 || past.Total != d1.Total {
		t.Fatalf("unexpected page past end: %+v", past)
	}
	mustErrCode(t, exec, ctx, core.Request{Op: core.OpThread, Target: p1.ID, Depth: 2, Offset: 1}, core.ErrInvalid)
	mustErrCode(t, exec, ctx, core.Request{Op: core.OpPost, Body: "not a read", Compact: true}, core.ErrInvalid)

	// Depth 1 with history includes superseded reply p2.
	d1Hist := mustExec(t, exec, ctx, core.Request{
		Op:             core.OpThread,
		Target:         p1.ID,
		Depth:          1,
		IncludeHistory: true,
	})
	if !hasPostID(d1Hist.Posts, p2.ID) {
		t.Errorf("thread(include_history=true) missing superseded %s: %+v", p2.ID, d1Hist.Posts)
	}
	if !hasPostID(d1Hist.Posts, p2Rev.ID) {
		t.Errorf("thread(include_history=true) missing revision %s: %+v", p2Rev.ID, d1Hist.Posts)
	}
	if hasPostID(d1Hist.Posts, p4.ID) {
		t.Errorf("thread(depth=1, include_history=true) unexpectedly included %s", p4.ID)
	}
	if hasItemID(d1Hist.Items, i2.ID) {
		t.Errorf("thread(depth=1, include_history=true).Items leaked %s", i2.ID)
	}

	// Depth 3 with Limit 2 bounds neighborhood and scopes Relations and Items strictly to included IDs.
	bounded := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpThread,
		Target: p1.ID,
		Depth:  3,
		Limit:  2,
	})
	if bounded.Post == nil || bounded.Post.ID != p1.ID {
		t.Fatalf("bounded thread missing root %s", p1.ID)
	}
	if len(bounded.Posts) > 2 {
		t.Errorf("bounded thread len(Posts) = %d, want <= 2", len(bounded.Posts))
	}
	if !bounded.More {
		t.Errorf("bounded thread More = false, want true")
	}
	if bounded.Omitted <= 0 {
		t.Errorf("bounded thread Omitted = %d, want > 0", bounded.Omitted)
	}
	if bounded.Total != len(bounded.Posts)+bounded.Omitted {
		t.Errorf("bounded thread Total = %d, want %d (len(Posts)+Omitted)", bounded.Total, len(bounded.Posts)+bounded.Omitted)
	}
	includedIDs := map[string]bool{bounded.Post.ID: true}
	for _, p := range bounded.Posts {
		includedIDs[p.ID] = true
	}
	for _, rel := range bounded.Relations {
		if !includedIDs[rel.FromID] || !includedIDs[rel.ToID] {
			t.Errorf("bounded thread leaked out-of-scope relation %+v (included=%v)", rel, includedIDs)
		}
	}
	for _, it := range bounded.Items {
		if !includedIDs[it.PostID] {
			t.Errorf("bounded thread leaked out-of-scope item %+v (included=%v)", it, includedIDs)
		}
	}
	if !includedIDs[p4.ID] && hasItemID(bounded.Items, i2.ID) {
		t.Errorf("bounded thread included %s even though %s was omitted", i2.ID, p4.ID)
	}

	// Multi-term ID search matches post ID AND term.
	searchHit := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "P0001 对空",
	})
	if !hasPostID(searchHit.Posts, p1.ID) {
		t.Errorf("search(%q) missing %s: %+v", "P0001 对空", p1.ID, searchHit.Posts)
	}

	searchMiss := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "P0001 不存在词",
	})
	if len(searchMiss.Posts) != 0 {
		t.Errorf("search(%q) returned %d posts, want 0: %+v", "P0001 不存在词", len(searchMiss.Posts), searchMiss.Posts)
	}
}

func testPhase2CompoundReviewAndTracks(t *testing.T, factory Factory) {
	exec := factory(t, "phase2-review")
	ctx := context.Background()

	review := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Kind:  core.KindReview,
		Track: "search",
		Body:  "复合审查帖：包含三项待处理问题。",
	}))
	i1 := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: review.ID,
		To:     "codex",
		Body:   "问题一：待核验并结案",
	}))
	i2 := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: review.ID,
		To:     "codex",
		Body:   "问题二：已回应但未核验",
	}))
	i3 := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: review.ID,
		To:     "codex",
		Body:   "问题三：转交 gemini",
	}))

	evPost := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "codex",
		Target: review.ID,
		Kind:   core.KindEvidence,
		Body:   "问题一核验证据",
	}))
	respPost := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "codex",
		Target: review.ID,
		Body:   "问题二回应正文",
	}))

	// Verify and resolve I001 with ACCEPT.
	mustExec(t, exec, ctx, core.Request{
		Op:       core.OpVerify,
		Actor:    "human",
		Target:   i1.ID,
		Evidence: evPost.ID,
	})
	mustExec(t, exec, ctx, core.Request{
		Op:          core.OpResolve,
		Actor:       "human",
		Target:      i1.ID,
		Disposition: core.DispositionAccept,
	})

	// Respond to I002 (leaves unverified).
	mustExec(t, exec, ctx, core.Request{
		Op:     core.OpRespond,
		Actor:  "codex",
		Target: i2.ID,
		PostID: respPost.ID,
	})

	// Hand off I003 to gemini via claim --to.
	handed := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpClaim,
		Actor:  "codex",
		Target: i3.ID,
		To:     "gemini",
	}))
	if handed.Claimant != "gemini" || handed.Recipient != "codex" {
		t.Fatalf("after handoff: claimant=%q recipient=%q, want (gemini, codex)", handed.Claimant, handed.Recipient)
	}

	wantIDs := []string{i2.ID, i3.ID}
	sort.Strings(wantIDs)

	// list_items filter=unverified returns strictly {I002, I003}.
	unverified := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpListItems,
		Filter: "unverified",
	})
	if got := sortedItemIDs(unverified.Items); !reflect.DeepEqual(got, wantIDs) {
		t.Errorf("list_items(unverified) IDs = %v, want %v", got, wantIDs)
	}

	// list_items filter=open returns strictly {I002, I003}.
	open := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpListItems,
		Filter: "open",
	})
	if got := sortedItemIDs(open.Items); !reflect.DeepEqual(got, wantIDs) {
		t.Errorf("list_items(open) IDs = %v, want %v", got, wantIDs)
	}

	// brief for gemini includes I003 in NeedsYou despite original recipient codex.
	gemBrief := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpBrief,
		Actor: "gemini",
	})
	if !hasItemID(gemBrief.NeedsYou, i3.ID) {
		t.Errorf("brief(gemini).NeedsYou missing handed-off item %s: %+v", i3.ID, gemBrief.NeedsYou)
	}
	if hasItemID(gemBrief.NeedsYou, i1.ID) || hasItemID(gemBrief.NeedsYou, i2.ID) {
		t.Errorf("brief(gemini).NeedsYou unexpectedly included %s or %s: %+v", i1.ID, i2.ID, gemBrief.NeedsYou)
	}

	// A handoff moves the request to its claimant's queue. The original
	// recipient can still follow it under waiting, independent of ACK.
	for _, tc := range []struct{ actor, filter, id string }{
		{"gemini", "needs-you", i3.ID},
		{"codex", "waiting", i3.ID},
		{"codex", "needs-you", i2.ID},
	} {
		page := mustExec(t, exec, ctx, core.Request{
			Op: core.OpListItems, Actor: tc.actor, Filter: tc.filter, Compact: true,
		})
		if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != tc.id || page.More {
			t.Errorf("%s %s = %+v, want only %s", tc.actor, tc.filter, page, tc.id)
		}
	}

	// set_track merges partial updates without clearing unset fields.
	mustExec(t, exec, ctx, core.Request{
		Op:       core.OpSetTrack,
		Actor:    "human",
		Track:    "search",
		Headline: "Search v2",
		NextStep: "Measure",
		State:    "active",
	})
	updated := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpSetTrack,
		Actor:    "human",
		Track:    "search",
		NextStep: "Verify English",
	})
	checkSearchTrack(t, updated.Tracks, "Search v2", "Verify English", "active")

	listed := mustExec(t, exec, ctx, core.Request{Op: core.OpListTracks})
	checkSearchTrack(t, listed.Tracks, "Search v2", "Verify English", "active")
}

func testPhase3SignedCursorsByteBudgetAndMultiSession(t *testing.T, factory Factory) {
	exec := factory(t, "phase3-cursors")
	ctx := context.Background()

	// Seed several posts with mixed Chinese/English bodies to produce a rich event log.
	bodies := []string{
		"First post: 中文短词搜索与 English abbreviation recall benchmark.",
		"Second post: 对空测试样本 alpha beta gamma delta.",
		"Third post: 漏怪定位与 R14 Fill 复现记录。",
		"Fourth post: Cross-session cursor isolation check for codex.",
		"Fifth post: Byte-budget pagination 零丢失验证用例。",
		"Sixth post: HMAC 签名游标防伪造与回放检查。",
	}
	var firstPost core.Post
	for i, body := range bodies {
		p := requirePost(t, mustExec(t, exec, ctx, core.Request{
			Op:    core.OpPost,
			Actor: "human",
			Body:  body,
		}))
		if i == 0 {
			firstPost = p
		}
	}

	item := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: firstPost.ID,
		To:     "codex",
		Body:   "Verify search recall and then reopen after ACK.",
	}))
	resolveRes := mustExec(t, exec, ctx, core.Request{
		Op:          core.OpResolve,
		Actor:       "human",
		Target:      item.ID,
		Disposition: core.DispositionAccept,
		Note:        "Initial close before reopen test",
	})
	latestSeq := resolveRes.Latest
	if latestSeq < 8 {
		t.Fatalf("expected at least 8 events seeded, got latestSeq=%d", latestSeq)
	}

	// Two sessions of the same actor: ACK on s1 advances only s1.
	s1Catch1 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "s1",
	})
	s2Catch1 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "s2",
	})
	if int64(len(s1Catch1.Events)) != latestSeq || int64(len(s2Catch1.Events)) != latestSeq {
		t.Fatalf("initial catchup counts: s1=%d s2=%d, want %d", len(s1Catch1.Events), len(s2Catch1.Events), latestSeq)
	}

	ackS1 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "s1",
		Cursor:   s1Catch1.Cursor,
	})
	if ackS1.AckedSeq != latestSeq {
		t.Fatalf("ackS1.AckedSeq = %d, want %d", ackS1.AckedSeq, latestSeq)
	}

	s1Catch2 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "s1",
	})
	if len(s1Catch2.Events) != 0 || s1Catch2.AckedSeq != latestSeq {
		t.Errorf("s1 after ACK: events=%d acked_seq=%d, want (0, %d)", len(s1Catch2.Events), s1Catch2.AckedSeq, latestSeq)
	}

	s2Catch2 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "s2",
	})
	if len(s2Catch2.Events) != len(s2Catch1.Events) {
		t.Errorf("s1 ACK affected s2: got %d events, want %d", len(s2Catch2.Events), len(s2Catch1.Events))
	}

	// Cursor forgery tests against s2's valid HMAC-signed cursor (payload.sig).
	parts := strings.Split(s2Catch2.Cursor, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		t.Fatalf("expected signed cursor in payload.sig format, got %q", s2Catch2.Cursor)
	}
	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode cursor payload: %v", err)
	}
	var payloadMap map[string]any
	if err := json.Unmarshal(payloadRaw, &payloadMap); err != nil {
		t.Fatalf("unmarshal cursor payload JSON: %v", err)
	}
	payloadMap["seq"] = float64(latestSeq - 1)
	tamperedBytes, err := json.Marshal(payloadMap)
	if err != nil {
		t.Fatalf("marshal tampered cursor payload: %v", err)
	}
	tamperedCursor := base64.RawURLEncoding.EncodeToString(tamperedBytes) + "." + parts[1]

	forgedCursors := []struct {
		name   string
		cursor string
	}{
		{name: "unsigned_payload", cursor: parts[0]},
		{name: "tampered_seq", cursor: tamperedCursor},
		{name: "extra_dot_segment", cursor: s2Catch2.Cursor + ".extra"},
	}
	for _, tc := range forgedCursors {
		t.Run("Forge_"+tc.name, func(t *testing.T) {
			mustErrCode(t, exec, ctx, core.Request{
				Op:       core.OpAck,
				Actor:    "codex",
				Consumer: "s2",
				Cursor:   tc.cursor,
			}, core.ErrInvalid)
		})
	}

	s2AfterForge := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "s2",
	})
	if s2AfterForge.AckedSeq != 0 || len(s2AfterForge.Events) != len(s2Catch1.Events) {
		t.Errorf("forged ACKs mutated s2 state: acked_seq=%d events=%d, want (0, %d)",
			s2AfterForge.AckedSeq, len(s2AfterForge.Events), len(s2Catch1.Events))
	}

	// Byte-budget catchup zero-loss loop using fresh consumer "budget".
	fullBudget := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "budget",
	})
	fullJSON, err := json.Marshal(fullBudget)
	if err != nil {
		t.Fatalf("marshal full budget catchup: %v", err)
	}
	// Size budget to fit at least the single largest event (plus truncation field overhead)
	// while remaining well below the full response size.
	probe := fullBudget
	probe.Posts = nil
	probe.RecentDecisions = nil
	probe.Truncated = true
	probe.More = true
	probe.Omitted = 999
	maxBytes := 0
	for i := range fullBudget.Events {
		probe.Events = fullBudget.Events[i : i+1]
		probe.Total = 1
		b, err := json.Marshal(probe)
		if err != nil {
			t.Fatalf("marshal probe event %d: %v", i, err)
		}
		if len(b)+32 > maxBytes {
			maxBytes = len(b) + 32
		}
	}
	if maxBytes >= len(fullJSON) {
		t.Fatalf("computed maxBytes=%d must be < full catchup size=%d", maxBytes, len(fullJSON))
	}

	var delivered []int64
	expectedSeq := int64(1)
	sawTruncated := false
	maxIters := int(latestSeq) + 5
	for iter := 0; iter < maxIters; iter++ {
		page := mustExec(t, exec, ctx, core.Request{
			Op:       core.OpCatchup,
			Actor:    "codex",
			Consumer: "budget",
			MaxBytes: maxBytes,
		})
		if page.Total != len(page.Events) {
			t.Fatalf("iter %d: Total=%d, want len(Events)=%d", iter, page.Total, len(page.Events))
		}
		if iter == 0 {
			if !page.Truncated || !page.More || page.Omitted <= 0 {
				t.Fatalf("iter 0 expected truncation: truncated=%v more=%v omitted=%d maxBytes=%d fullSize=%d",
					page.Truncated, page.More, page.Omitted, maxBytes, len(fullJSON))
			}
			sawTruncated = true
		}
		if len(page.Events) == 0 && !page.More {
			break
		}
		if len(page.Events) == 0 {
			t.Fatalf("iter %d made no progress: events=0 more=true maxBytes=%d", iter, maxBytes)
		}
		for _, ev := range page.Events {
			if ev.Seq != expectedSeq {
				t.Fatalf("iter %d event seq gap/duplicate: got %d, want %d", iter, ev.Seq, expectedSeq)
			}
			delivered = append(delivered, ev.Seq)
			expectedSeq++
		}
		mustExec(t, exec, ctx, core.Request{
			Op:       core.OpAck,
			Actor:    "codex",
			Consumer: "budget",
			Cursor:   page.Cursor,
		})
	}
	if !sawTruncated {
		t.Fatalf("byte-budget catchup never triggered truncation")
	}
	if int64(len(delivered)) != latestSeq || expectedSeq != latestSeq+1 {
		t.Fatalf("byte-budget loop delivered %d events (seqs=%v), want 1..%d", len(delivered), delivered, latestSeq)
	}

	// Reopen the previously resolved item after ACK and confirm catchup surfaces reopen.
	mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReopen,
		Actor:  "human",
		Target: item.ID,
		Note:   "Reopened after budget catchup ACK",
	})
	afterReopen := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "s1",
	})
	foundReopen := false
	for _, ev := range afterReopen.Events {
		if ev.Op == core.OpReopen && ev.Target == item.ID {
			if !strings.HasPrefix(ev.Detail, core.ReopenRegression) {
				t.Errorf("reopen event detail = %q, want prefix %q", ev.Detail, core.ReopenRegression)
			}
			foundReopen = true
			break
		}
	}
	if !foundReopen {
		t.Errorf("catchup after reopen missing reopen event for %s: %+v", item.ID, afterReopen.Events)
	}
	if !hasItemID(afterReopen.NeedsYou, item.ID) {
		t.Errorf("catchup after reopen missing %s in NeedsYou: %+v", item.ID, afterReopen.NeedsYou)
	}
}

func testPhase3ClaimIdempotencyAndReopenClearsClaimant(t *testing.T, factory Factory) {
	exec := factory(t, "phase3-claim-reopen")
	ctx := context.Background()

	p := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Title: "Claim & reopen contract",
		Body:  "Verify claim --to idempotency and reopen claimant clearing.",
	}))
	item := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: p.ID,
		To:     "codex",
		Body:   "Verify idempotent claim --to and reopen reset.",
	}))

	// First assignment to gemini bumps version and appends an event.
	firstRes := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpClaim,
		Actor:  "codex",
		Target: item.ID,
		To:     "gemini",
	})
	firstItem := requireItem(t, firstRes)
	if firstItem.Claimant != "gemini" || firstItem.Status != core.StatusClaimed {
		t.Fatalf("first claim --to gemini: status=%q claimant=%q, want (%q, %q)",
			firstItem.Status, firstItem.Claimant, core.StatusClaimed, "gemini")
	}
	if firstItem.Version != item.Version+1 {
		t.Fatalf("first claim --to gemini: version=%d, want %d", firstItem.Version, item.Version+1)
	}
	if firstRes.Latest <= 0 {
		t.Fatalf("first claim --to gemini: latest=%d, want > 0", firstRes.Latest)
	}

	// Repeating claim --to <same-actor> must be idempotent: no version bump,
	// no extra event, and Latest remains populated and unchanged.
	repeatRes := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpClaim,
		Actor:  "codex",
		Target: item.ID,
		To:     "gemini",
	})
	repeatItem := requireItem(t, repeatRes)
	if repeatItem.Claimant != "gemini" || repeatItem.Status != core.StatusClaimed {
		t.Errorf("repeat claim --to gemini: status=%q claimant=%q, want (%q, %q)",
			repeatItem.Status, repeatItem.Claimant, core.StatusClaimed, "gemini")
	}
	if repeatItem.Version != firstItem.Version {
		t.Errorf("repeat claim --to gemini bumped version: got %d, want %d",
			repeatItem.Version, firstItem.Version)
	}
	if repeatRes.Latest != firstRes.Latest {
		t.Errorf("repeat claim --to gemini changed latest: got %d, want %d",
			repeatRes.Latest, firstRes.Latest)
	}

	catchBeforeResolve := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "observer",
		Consumer: "claim-check",
	})
	if int64(len(catchBeforeResolve.Events)) != firstRes.Latest {
		t.Errorf("event count after repeat claim --to = %d, want %d (no extra event)",
			len(catchBeforeResolve.Events), firstRes.Latest)
	}

	// Resolve while gemini holds the claim, then reopen and verify stale Claimant is cleared.
	mustExec(t, exec, ctx, core.Request{
		Op:          core.OpResolve,
		Actor:       "human",
		Target:      item.ID,
		Disposition: core.DispositionAccept,
		Note:        "Closing before reopen claimant test",
	})
	reopened := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReopen,
		Actor:  "human",
		Target: item.ID,
		Note:   "Reopen should clear stale claimant",
	}))
	if reopened.Status != core.StatusOpen {
		t.Fatalf("reopened status = %q, want %q", reopened.Status, core.StatusOpen)
	}
	if reopened.Claimant != "" {
		t.Fatalf("reopened claimant = %q, want empty (stale claimant must be cleared)", reopened.Claimant)
	}

	// Another actor can now claim and release cleanly.
	claimedByAlice := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpClaim,
		Actor:  "alice",
		Target: item.ID,
	}))
	if claimedByAlice.Status != core.StatusClaimed || claimedByAlice.Claimant != "alice" {
		t.Fatalf("alice claim after reopen: status=%q claimant=%q, want (%q, %q)",
			claimedByAlice.Status, claimedByAlice.Claimant, core.StatusClaimed, "alice")
	}
	releasedByAlice := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:      core.OpClaim,
		Actor:   "alice",
		Target:  item.ID,
		Release: true,
	}))
	if releasedByAlice.Status != core.StatusOpen || releasedByAlice.Claimant != "" {
		t.Fatalf("alice release after reopen: status=%q claimant=%q, want (%q, %q)",
			releasedByAlice.Status, releasedByAlice.Claimant, core.StatusOpen, "")
	}
}

func testPhase3CompetingReviseConflictPayload(t *testing.T, factory Factory) {
	exec := factory(t, "phase3-revise-conflict")
	ctx := context.Background()

	orig := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Title: "Draft spec",
		Body:  "Initial draft body v1.",
	}))

	const winnerBody = "Winning revision v2.\nPreserve 中文 & English verbatim across transports."
	winner := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:              core.OpRevise,
		Actor:           "codex",
		Target:          orig.ID,
		ExpectedVersion: orig.Version,
		Body:            winnerBody,
	}))

	checkConflict := func(label string, ce *core.Error) {
		t.Helper()
		if ce.Code != core.ErrConflict {
			t.Errorf("%s: code = %q, want %q", label, ce.Code, core.ErrConflict)
		}
		if ce.CurrentVersion != winner.Version {
			t.Errorf("%s: CurrentVersion = %d, want %d", label, ce.CurrentVersion, winner.Version)
		}
		if ce.CurrentPost == nil {
			t.Fatalf("%s: CurrentPost is nil, want %s", label, winner.ID)
		}
		if ce.CurrentPost.ID != winner.ID || ce.CurrentPost.Version != winner.Version || ce.CurrentPost.Body != winner.Body {
			t.Errorf("%s: CurrentPost = {ID:%q Version:%d Body:%q}, want {ID:%q Version:%d Body:%q}",
				label, ce.CurrentPost.ID, ce.CurrentPost.Version, ce.CurrentPost.Body,
				winner.ID, winner.Version, winner.Body)
		}
	}

	// Competing revise against the now-superseded original post.
	supersededErr := mustErrCode(t, exec, ctx, core.Request{
		Op:              core.OpRevise,
		Actor:           "gemini",
		Target:          orig.ID,
		ExpectedVersion: orig.Version,
		Body:            "Conflicting revision targeting superseded post.",
	}, core.ErrConflict)
	checkConflict("competing revise on superseded post", supersededErr)

	// Competing revise against the current post with a stale ExpectedVersion.
	staleErr := mustErrCode(t, exec, ctx, core.Request{
		Op:              core.OpRevise,
		Actor:           "gemini",
		Target:          winner.ID,
		ExpectedVersion: orig.Version,
		Body:            "Conflicting revision with stale expected version.",
	}, core.ErrConflict)
	checkConflict("competing revise with stale version", staleErr)
}

func testPhase3SearchEdgeCases(t *testing.T, factory Factory) {
	exec := factory(t, "phase3-search-edge")
	ctx := context.Background()

	// Seed track "search" with a superseded post and its revision, plus a
	// track "other" post sharing the same keywords for track scoping checks.
	orig := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Track: "search",
		Title: "对空召回初稿",
		Body:  "Legacy draft: 对空 recall Benchmark pagekey ä äbc β.",
	}))
	rev := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:              core.OpRevise,
		Actor:           "codex",
		Target:          orig.ID,
		ExpectedVersion: orig.Version,
		Body:            "Revised draft: 对空 recall Benchmark pagekey ä äbc β.",
	}))
	otherTrack := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "gemini",
		Track: "other",
		Title: "跨轨道对照",
		Body:  "Other track: 对空 recall pagekey ä β.",
	}))
	// Extra posts to exercise pagination over 4 active "pagekey" hits (rev, otherTrack, p3, p4).
	p3 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Track: "search",
		Body:  "Pagination sample three pagekey.",
	}))
	p4 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Track: "search",
		Body:  "Pagination sample four pagekey.",
	}))

	// 1. include_history=false vs include_history=true on superseded posts.
	noHist := mustExec(t, exec, ctx, core.Request{
		Op:             core.OpSearch,
		Query:          "对空",
		IncludeHistory: false,
	})
	if noHist.Total != 2 || hasPostID(noHist.Posts, orig.ID) || !hasPostID(noHist.Posts, rev.ID) || !hasPostID(noHist.Posts, otherTrack.ID) {
		t.Errorf("search(include_history=false) got total=%d posts=%+v, want {%s, %s} without %s",
			noHist.Total, noHist.Posts, rev.ID, otherTrack.ID, orig.ID)
	}

	withHist := mustExec(t, exec, ctx, core.Request{
		Op:             core.OpSearch,
		Query:          "对空",
		IncludeHistory: true,
	})
	if withHist.Total != 3 || !hasPostID(withHist.Posts, orig.ID) || !hasPostID(withHist.Posts, rev.ID) || !hasPostID(withHist.Posts, otherTrack.ID) {
		t.Errorf("search(include_history=true) got total=%d posts=%+v, want {%s, %s, %s}",
			withHist.Total, withHist.Posts, orig.ID, rev.ID, otherTrack.ID)
	}

	// 2. Track scoping.
	scoped := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "对空",
		Track: "search",
	})
	if scoped.Total != 1 || len(scoped.Posts) != 1 || scoped.Posts[0].ID != rev.ID {
		t.Errorf("search(track=search) got total=%d posts=%+v, want [%s]", scoped.Total, scoped.Posts, rev.ID)
	}
	scopedOther := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "对空",
		Track: "other",
	})
	if scopedOther.Total != 1 || len(scopedOther.Posts) != 1 || scopedOther.Posts[0].ID != otherTrack.ID {
		t.Errorf("search(track=other) got total=%d posts=%+v, want [%s]", scopedOther.Total, scopedOther.Posts, otherTrack.ID)
	}

	// 3. Multi-term CJK + ASCII + ID search.
	multiHit := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: strings.ToLower(rev.ID) + " 对空 benchmark",
	})
	if multiHit.Total != 1 || len(multiHit.Posts) != 1 || multiHit.Posts[0].ID != rev.ID {
		t.Errorf("multi-term ID+CJK+ASCII search got total=%d posts=%+v, want [%s]", multiHit.Total, multiHit.Posts, rev.ID)
	}
	multiMiss := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: rev.ID + " 对空 missingword",
	})
	if multiMiss.Total != 0 || len(multiMiss.Posts) != 0 {
		t.Errorf("multi-term miss got total=%d posts=%+v, want empty", multiMiss.Total, multiMiss.Posts)
	}

	// Unicode case-insensitive search ("Ä" matches "ä", Greek "Β" matches "β",
	// and 3+ rune "ÄBC" exercises FTS5 trigram Unicode case folding against "äbc").
	umlautHit := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "Ä",
		Track: "search",
	})
	if umlautHit.Total != 1 || len(umlautHit.Posts) != 1 || umlautHit.Posts[0].ID != rev.ID {
		t.Errorf(`search("Ä", track=search) got total=%d posts=%+v, want [%s]`, umlautHit.Total, umlautHit.Posts, rev.ID)
	}
	umlautTrigramHit := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "ÄBC",
		Track: "search",
	})
	if umlautTrigramHit.Total != 1 || len(umlautTrigramHit.Posts) != 1 || umlautTrigramHit.Posts[0].ID != rev.ID {
		t.Errorf(`search("ÄBC", track=search) got total=%d posts=%+v, want [%s]`, umlautTrigramHit.Total, umlautTrigramHit.Posts, rev.ID)
	}
	greekHit := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "Β",
		Track: "search",
	})
	if greekHit.Total != 1 || len(greekHit.Posts) != 1 || greekHit.Posts[0].ID != rev.ID {
		t.Errorf(`search("Β", track=search) got total=%d posts=%+v, want [%s]`, greekHit.Total, greekHit.Posts, rev.ID)
	}

	// 4. Paginated search including past-end offset returning empty Posts with accurate Total.
	wantOrder := []string{p4.ID, p3.ID, otherTrack.ID, rev.ID}
	var gotOrder []string
	for offset := 0; offset < len(wantOrder); offset += 2 {
		page := mustExec(t, exec, ctx, core.Request{
			Op:     core.OpSearch,
			Query:  "pagekey",
			Limit:  2,
			Offset: offset,
		})
		if page.Total != len(wantOrder) {
			t.Errorf("search page offset=%d total=%d, want %d", offset, page.Total, len(wantOrder))
		}
		if len(page.Posts) != 2 {
			t.Fatalf("search page offset=%d len=%d, want 2: %+v", offset, len(page.Posts), page.Posts)
		}
		for _, p := range page.Posts {
			gotOrder = append(gotOrder, p.ID)
		}
	}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Errorf("paginated search order = %v, want %v", gotOrder, wantOrder)
	}

	pastEnd := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpSearch,
		Query:  "pagekey",
		Limit:  2,
		Offset: 10,
	})
	if len(pastEnd.Posts) != 0 {
		t.Errorf("past-end search len(Posts) = %d, want 0: %+v", len(pastEnd.Posts), pastEnd.Posts)
	}
	if pastEnd.Total != len(wantOrder) {
		t.Errorf("past-end search Total = %d, want %d", pastEnd.Total, len(wantOrder))
	}
}

func testPhase3HybridAndRefBoundarySearch(t *testing.T, factory Factory) {
	exec := factory(t, "phase3-search-hybrid-refs")
	ctx := context.Background()

	// Combined multi-term FTS5 AND + <3-rune hybrid search ("第七回 Fill 对空"):
	// seed one matching post and one missing a term to prove strict AND.
	hybridHit := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Track: "search",
		Title: "第七回合战报",
		Body:  "R14 Fill phase with 对空 check.",
	}))
	mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Track: "search",
		Title: "第七回合记录",
		Body:  "R14 Fill phase without the short CJK term.",
	})
	gotHybrid := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "第七回 Fill 对空",
	})
	if gotHybrid.Total != 1 || len(gotHybrid.Posts) != 1 || gotHybrid.Posts[0].ID != hybridHit.ID {
		t.Errorf(`search("第七回 Fill 对空") got total=%d posts=%+v, want [%s]`,
			gotHybrid.Total, gotHybrid.Posts, hybridHit.ID)
	}

	// Quoted-phrase ref boundary: unquoted matches both refs, quoted cross-ref phrases miss.
	refPost := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Track: "refs",
		Title: "Unrelated ref boundary note",
		Body:  "No target tokens in body.",
		Refs:  []string{"alpha-one", "beta-two"},
	}))
	refUnquoted := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "alpha-one beta-two",
	})
	if refUnquoted.Total != 1 || len(refUnquoted.Posts) != 1 || refUnquoted.Posts[0].ID != refPost.ID {
		t.Errorf(`search("alpha-one beta-two") got total=%d posts=%+v, want [%s]`,
			refUnquoted.Total, refUnquoted.Posts, refPost.ID)
	}
	for _, q := range []string{`"alpha-one beta-two"`, `"one beta"`} {
		miss := mustExec(t, exec, ctx, core.Request{
			Op:    core.OpSearch,
			Query: q,
		})
		if miss.Total != 0 || len(miss.Posts) != 0 {
			t.Errorf("search(%s) got total=%d posts=%+v, want empty", q, miss.Total, miss.Posts)
		}
	}
}

func testPhase3CatchupBudgetAckAndTrackMerge(t *testing.T, factory Factory) {
	exec := factory(t, "phase3-budget-ack-track")
	ctx := context.Background()

	// Seed tracks alpha and beta with all fields populated.
	mustExec(t, exec, ctx, core.Request{
		Op:       core.OpSetTrack,
		Actor:    "human",
		Track:    "alpha",
		Headline: "Alpha initial headline",
		NextStep: "Alpha initial next step",
		State:    "active",
	})
	mustExec(t, exec, ctx, core.Request{
		Op:       core.OpSetTrack,
		Actor:    "human",
		Track:    "beta",
		Headline: "Beta initial headline",
		NextStep: "Beta initial next step",
		State:    "queued",
	})

	// Seed multiple posts across tracks, including proposal and decision posts.
	seedPosts := []struct {
		actor string
		track string
		kind  string
		title string
		body  string
	}{
		{
			actor: "human",
			track: "alpha",
			kind:  core.KindProposal,
			title: "Alpha architecture proposal",
			body:  "Proposal body for byte-budget catchup trimming and cursor verification across transports.",
		},
		{
			actor: "codex",
			track: "alpha",
			kind:  core.KindDecision,
			title: "Alpha decision record",
			body:  "Decision body recorded so recent_decisions is populated in initial catchup responses.",
		},
		{
			actor: "gemini",
			track: "beta",
			kind:  core.KindProposal,
			title: "Beta follow-up proposal",
			body:  "Additional beta proposal content to push catchup payload past a tight byte budget.",
		},
		{
			actor: "human",
			track: "beta",
			kind:  core.KindDecision,
			title: "Beta decision record",
			body:  "Second decision record ensuring multiple recent decisions and posts can be trimmed.",
		},
		{
			actor: "codex",
			track: "alpha",
			kind:  core.KindNote,
			title: "Alpha note on Chinese tokens",
			body:  "补充说明：中文与 English 混合日志用于校验字节预算截断后的游标签名与确认行为。",
		},
	}
	var firstPost core.Post
	for i, sp := range seedPosts {
		p := requirePost(t, mustExec(t, exec, ctx, core.Request{
			Op:    core.OpPost,
			Actor: sp.actor,
			Track: sp.track,
			Kind:  sp.kind,
			Title: sp.title,
			Body:  sp.body,
		}))
		if i == 0 {
			firstPost = p
		}
	}

	// Seed one NeedsYou item (to codex) and one Waiting item (from codex to gemini).
	needsYouItem := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: firstPost.ID,
		To:     "codex",
		Body:   "NeedsYou item for codex in catchup budget test.",
	}))
	waitingItem := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "codex",
		Target: firstPost.ID,
		To:     "gemini",
		Body:   "Waiting item sent by codex to gemini.",
	}))

	// Full catchup establishes baseline payload size and verifies seeded state.
	full := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "primary",
	})
	if !hasItemID(full.NeedsYou, needsYouItem.ID) {
		t.Fatalf("full catchup missing NeedsYou item %s: %+v", needsYouItem.ID, full.NeedsYou)
	}
	if !hasItemID(full.Waiting, waitingItem.ID) {
		t.Fatalf("full catchup missing Waiting item %s: %+v", waitingItem.ID, full.Waiting)
	}
	if len(full.RecentDecisions) == 0 {
		t.Fatalf("full catchup missing RecentDecisions")
	}
	if len(full.Events) < 9 {
		t.Fatalf("full catchup got %d events, want >= 9", len(full.Events))
	}

	fullJSON, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("marshal full catchup: %v", err)
	}

	// Choose a tight MaxBytes large enough for one event + truncation metadata,
	// forcing truncation of RecentDecisions, Posts, and trailing Events.
	probe := full
	probe.Posts = nil
	probe.RecentDecisions = nil
	probe.NeedsYou = nil
	probe.Waiting = nil
	probe.Events = full.Events[:1]
	probe.Total = 1
	probe.Truncated = true
	probe.More = true
	probe.Omitted = 999
	probeJSON, err := json.Marshal(probe)
	if err != nil {
		t.Fatalf("marshal probe catchup: %v", err)
	}
	maxBytes := len(probeJSON) + 64
	if maxBytes >= len(fullJSON) {
		t.Fatalf("maxBytes=%d must be < full catchup size=%d", maxBytes, len(fullJSON))
	}

	trimmed := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "primary",
		MaxBytes: maxBytes,
	})
	if !trimmed.Truncated {
		t.Fatalf("trimmed catchup Truncated = false, want true (maxBytes=%d fullSize=%d)", maxBytes, len(fullJSON))
	}
	if !trimmed.More {
		t.Fatalf("trimmed catchup More = false, want true (maxBytes=%d fullSize=%d)", maxBytes, len(fullJSON))
	}
	if trimmed.Omitted <= 0 {
		t.Fatalf("trimmed catchup Omitted = %d, want > 0", trimmed.Omitted)
	}
	if trimmed.Total != len(trimmed.Events) {
		t.Fatalf("trimmed catchup Total = %d, want len(Events)=%d", trimmed.Total, len(trimmed.Events))
	}
	if trimmed.Cursor == "" {
		t.Fatalf("trimmed catchup Cursor is empty")
	}
	if len(trimmed.Events) == 0 || len(trimmed.Events) >= len(full.Events) {
		t.Fatalf("trimmed catchup len(Events) = %d, want 1..%d", len(trimmed.Events), len(full.Events)-1)
	}
	trimmedJSON, err := json.Marshal(trimmed)
	if err != nil {
		t.Fatalf("marshal trimmed catchup: %v", err)
	}
	if len(trimmedJSON) > maxBytes {
		t.Fatalf("trimmed catchup JSON size = %d, want <= %d", len(trimmedJSON), maxBytes)
	}

	// ACK with the trimmed cursor must succeed cleanly.
	earlierCursor := trimmed.Cursor
	ackTrimmed := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "primary",
		Cursor:   earlierCursor,
	})
	wantTrimmedSeq := trimmed.Events[len(trimmed.Events)-1].Seq
	if ackTrimmed.AckedSeq != wantTrimmedSeq {
		t.Fatalf("ackTrimmed.AckedSeq = %d, want %d", ackTrimmed.AckedSeq, wantTrimmedSeq)
	}

	// Empty cursor -> ErrInvalid.
	mustErrCode(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "primary",
		Cursor:   "",
	}, core.ErrInvalid)

	// Tampered cursor (flip MSB of last base64url character so a real signature bit changes) -> ErrInvalid.
	tamperedCursor := flipLastBase64URLChar(t, earlierCursor)
	mustErrCode(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "primary",
		Cursor:   tamperedCursor,
	}, core.ErrInvalid)

	// Wrong consumer acking primary's cursor -> ErrConflict.
	mustErrCode(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "other-consumer",
		Cursor:   earlierCursor,
	}, core.ErrConflict)

	// Advance primary with a newer cursor, then reject regressing back to earlierCursor -> ErrConflict.
	newerCatch := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "primary",
	})
	if newerCatch.Cursor == "" || len(newerCatch.Events) == 0 {
		t.Fatalf("expected remaining events after trimmed ACK: events=%d cursor=%q", len(newerCatch.Events), newerCatch.Cursor)
	}
	ackNewer := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "primary",
		Cursor:   newerCatch.Cursor,
	})
	if ackNewer.AckedSeq <= ackTrimmed.AckedSeq {
		t.Fatalf("ackNewer.AckedSeq = %d, want > %d", ackNewer.AckedSeq, ackTrimmed.AckedSeq)
	}
	mustErrCode(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "primary",
		Cursor:   earlierCursor,
	}, core.ErrConflict)

	// Confirm rejected ACKs did not regress primary's persisted cursor position.
	afterRejects := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "primary",
	})
	if afterRejects.AckedSeq != ackNewer.AckedSeq || len(afterRejects.Events) != 0 {
		t.Errorf("after rejected ACKs: acked_seq=%d events=%d, want (%d, 0)",
			afterRejects.AckedSeq, len(afterRejects.Events), ackNewer.AckedSeq)
	}

	// Partial OpSetTrack update (State only) on alpha must preserve Headline and NextStep,
	// and must leave beta untouched.
	checkTrack := func(tracks []core.Track, name, wantHeadline, wantNextStep, wantState string) {
		t.Helper()
		for _, tr := range tracks {
			if tr.Name != name {
				continue
			}
			if tr.Headline != wantHeadline || tr.NextStep != wantNextStep || tr.State != wantState {
				t.Errorf("track %q = {Headline:%q NextStep:%q State:%q}, want {%q %q %q}",
					tr.Name, tr.Headline, tr.NextStep, tr.State, wantHeadline, wantNextStep, wantState)
			}
			return
		}
		t.Errorf("track %q not found in %+v", name, tracks)
	}

	updated := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpSetTrack,
		Actor: "human",
		Track: "alpha",
		State: "paused",
	})
	checkTrack(updated.Tracks, "alpha", "Alpha initial headline", "Alpha initial next step", "paused")
	checkTrack(updated.Tracks, "beta", "Beta initial headline", "Beta initial next step", "queued")

	listed := mustExec(t, exec, ctx, core.Request{Op: core.OpListTracks})
	checkTrack(listed.Tracks, "alpha", "Alpha initial headline", "Alpha initial next step", "paused")
	checkTrack(listed.Tracks, "beta", "Beta initial headline", "Beta initial next step", "queued")
}

func testPhase3InputBoundsAndLargeBodyParity(t *testing.T, factory Factory) {
	exec := factory(t, "phase3-bounds-large-body")
	ctx := context.Background()

	// 1. NUL byte rejection parity across OpPost, OpAsk, OpRespond, and OpSearch.
	seedPost := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Track: "bounds",
		Title: "Bounds baseline post",
		Body:  "Clean seed body for NUL rejection checks.",
	}))
	seedItem := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: seedPost.ID,
		To:     "codex",
		Body:   "Clean seed item for NUL rejection checks.",
	}))

	briefBefore := mustExec(t, exec, ctx, core.Request{Op: core.OpBrief})
	postsBefore := mustExec(t, exec, ctx, core.Request{Op: core.OpListPosts})
	itemsBefore := mustExec(t, exec, ctx, core.Request{Op: core.OpListItems})

	nulCases := []struct {
		name string
		req  core.Request
	}{
		{
			name: "PostBody",
			req: core.Request{
				Op:    core.OpPost,
				Actor: "human",
				Body:  "valid prefix\x00invalid suffix",
			},
		},
		{
			name: "PostTitle",
			req: core.Request{
				Op:    core.OpPost,
				Actor: "human",
				Title: "bad\x00title",
				Body:  "Valid body with NUL title.",
			},
		},
		{
			name: "PostSummary",
			req: core.Request{
				Op:      core.OpPost,
				Actor:   "human",
				Summary: "bad\x00summary",
				Body:    "Valid body with NUL summary.",
			},
		},
		{
			name: "AskBody",
			req: core.Request{
				Op:     core.OpAsk,
				Actor:  "human",
				Target: seedPost.ID,
				To:     "codex",
				Body:   "bad\x00ask body",
			},
		},
		{
			name: "AskQuote",
			req: core.Request{
				Op:     core.OpAsk,
				Actor:  "human",
				Target: seedPost.ID,
				To:     "codex",
				Quote:  "bad\x00quote",
				Body:   "Valid ask body with NUL quote.",
			},
		},
		{
			name: "RespondBody",
			req: core.Request{
				Op:     core.OpRespond,
				Actor:  "codex",
				Target: seedItem.ID,
				PostID: seedPost.ID,
				Body:   "bad\x00respond body",
			},
		},
		{
			name: "RespondNote",
			req: core.Request{
				Op:     core.OpRespond,
				Actor:  "codex",
				Target: seedItem.ID,
				PostID: seedPost.ID,
				Note:   "bad\x00respond note",
			},
		},
		{
			name: "SearchQuery",
			req: core.Request{
				Op:    core.OpSearch,
				Query: "seed\x00query",
			},
		},
	}
	for _, tc := range nulCases {
		t.Run("NUL_"+tc.name, func(t *testing.T) {
			mustErrCode(t, exec, ctx, tc.req, core.ErrInvalid)
		})
	}

	briefAfter := mustExec(t, exec, ctx, core.Request{Op: core.OpBrief})
	postsAfter := mustExec(t, exec, ctx, core.Request{Op: core.OpListPosts})
	itemsAfter := mustExec(t, exec, ctx, core.Request{Op: core.OpListItems})
	if briefAfter.Latest != briefBefore.Latest {
		t.Errorf("NUL rejections changed brief.Latest: got %d, want %d", briefAfter.Latest, briefBefore.Latest)
	}
	if postsAfter.Total != postsBefore.Total {
		t.Errorf("NUL rejections changed post count: got %d, want %d", postsAfter.Total, postsBefore.Total)
	}
	if itemsAfter.Total != itemsBefore.Total {
		t.Errorf("NUL rejections changed item count: got %d, want %d", itemsAfter.Total, itemsBefore.Total)
	}
	itemAfter := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpShow,
		Target: seedItem.ID,
	}))
	if itemAfter.Status != core.StatusOpen || itemAfter.Note != "" || len(itemAfter.ResponseIDs) != 0 {
		t.Errorf("NUL rejections mutated %s: %+v", seedItem.ID, itemAfter)
	}

	// 2. Heavily JSON-escaped 256 KiB body parity (exceeds old 512 KiB HTTP cap, fits in 1 MiB).
	const maxBodyBytes = 256 * 1024
	const oldMaxRequest = 512 << 10
	const newMaxRequest = 1 << 20
	largeBody := strings.Repeat("\"\\\n", maxBodyBytes/3) + "\""
	if len(largeBody) != maxBodyBytes {
		t.Fatalf("len(largeBody) = %d, want %d", len(largeBody), maxBodyBytes)
	}
	largeReq := core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Track: "bounds",
		Title: "Heavily escaped large body parity",
		Body:  largeBody,
	}
	encodedLarge, err := json.Marshal(largeReq)
	if err != nil {
		t.Fatalf("marshal large request: %v", err)
	}
	if len(encodedLarge) <= oldMaxRequest || len(encodedLarge) > newMaxRequest {
		t.Fatalf("encoded large request len = %d, want (%d, %d]", len(encodedLarge), oldMaxRequest, newMaxRequest)
	}
	largePost := requirePost(t, mustExec(t, exec, ctx, largeReq))
	if largePost.Body != largeBody {
		t.Errorf("OpPost returned body len=%d (match=%v), want exact len=%d", len(largePost.Body), largePost.Body == largeBody, len(largeBody))
	}
	shownLarge := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpShow,
		Target: largePost.ID,
	}))
	if shownLarge.Body != largeBody {
		t.Errorf("OpShow returned body len=%d (match=%v), want exact len=%d", len(shownLarge.Body), shownLarge.Body == largeBody, len(largeBody))
	}

	// 3. OpCatchup / OpAck track-filter & cursor-mismatch parity + EnsureTrack metadata.
	alphaPost := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Track: "alpha",
		Title: "Alpha track event",
		Body:  "Activity scoped to track alpha.",
	}))
	alphaItem := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: alphaPost.ID,
		To:     "codex",
		Body:   "Track alpha follow-up item.",
	}))
	betaPost := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Track: "beta",
		Title: "Beta track event",
		Body:  "Activity scoped to track beta.",
	}))

	alphaCatch := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "track-filter",
		Track:    "alpha",
	})
	if alphaCatch.Cursor == "" {
		t.Fatalf("alpha catchup returned empty cursor")
	}
	if !hasPostID(alphaCatch.Posts, alphaPost.ID) || hasPostID(alphaCatch.Posts, betaPost.ID) {
		t.Errorf("alpha catchup Posts = %+v, want %s and not %s", alphaCatch.Posts, alphaPost.ID, betaPost.ID)
	}
	if !hasItemID(alphaCatch.NeedsYou, alphaItem.ID) {
		t.Errorf("alpha catchup NeedsYou missing %s: %+v", alphaItem.ID, alphaCatch.NeedsYou)
	}
	if len(alphaCatch.Events) == 0 {
		t.Errorf("alpha catchup Events is empty, want > 0")
	}
	for _, ev := range alphaCatch.Events {
		if ev.Target == betaPost.ID {
			t.Errorf("alpha catchup leaked beta event %+v", ev)
		}
	}

	// verifyCursor returns ErrConflict on scope/filter mismatch (same as project/generation/consumer).
	mustErrCode(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "track-filter",
		Track:    "",
		Cursor:   alphaCatch.Cursor,
	}, core.ErrConflict)
	mustErrCode(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "track-filter",
		Track:    "beta",
		Cursor:   alphaCatch.Cursor,
	}, core.ErrConflict)

	// Rejected ACKs must not advance alpha's cursor.
	alphaBeforeAck := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "track-filter",
		Track:    "alpha",
	})
	if alphaBeforeAck.AckedSeq != 0 || len(alphaBeforeAck.Events) != len(alphaCatch.Events) {
		t.Errorf("rejected ACKs mutated alpha cursor: acked_seq=%d events=%d, want (0, %d)",
			alphaBeforeAck.AckedSeq, len(alphaBeforeAck.Events), len(alphaCatch.Events))
	}

	// Matching track filter ACKs cleanly without advancing unfiltered catchup on the same consumer.
	ackAlpha := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "track-filter",
		Track:    "alpha",
		Cursor:   alphaCatch.Cursor,
	})
	if ackAlpha.AckedSeq == 0 {
		t.Fatalf("ackAlpha.AckedSeq = 0, want > 0")
	}
	alphaAfterAck := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "track-filter",
		Track:    "alpha",
	})
	if alphaAfterAck.AckedSeq != ackAlpha.AckedSeq || len(alphaAfterAck.Events) != 0 {
		t.Errorf("alpha after ACK: acked_seq=%d events=%d, want (%d, 0)",
			alphaAfterAck.AckedSeq, len(alphaAfterAck.Events), ackAlpha.AckedSeq)
	}
	unfilteredCatch := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "track-filter",
	})
	if unfilteredCatch.AckedSeq != 0 {
		t.Errorf("alpha ACK unexpectedly advanced unfiltered AckedSeq to %d", unfilteredCatch.AckedSeq)
	}
	if !hasPostID(unfilteredCatch.Posts, alphaPost.ID) || !hasPostID(unfilteredCatch.Posts, betaPost.ID) {
		t.Errorf("unfiltered catchup missing alpha/beta posts: %+v", unfilteredCatch.Posts)
	}

	// Both OpBrief and OpListTracks must reflect EnsureTrack-created tracks cleanly.
	briefTracks := mustExec(t, exec, ctx, core.Request{Op: core.OpBrief})
	listTracks := mustExec(t, exec, ctx, core.Request{Op: core.OpListTracks})
	if listTracks.Total != len(listTracks.Tracks) {
		t.Errorf("OpListTracks Total=%d, want len(Tracks)=%d", listTracks.Total, len(listTracks.Tracks))
	}
	checkEnsuredTracks := func(label string, tracks []core.Track) {
		t.Helper()
		byName := make(map[string]core.Track, len(tracks))
		for _, tr := range tracks {
			if _, dup := byName[tr.Name]; dup {
				t.Errorf("%s returned duplicate track %q", label, tr.Name)
			}
			byName[tr.Name] = tr
		}
		for _, want := range []string{"bounds", "alpha", "beta"} {
			tr, ok := byName[want]
			if !ok {
				t.Errorf("%s missing ensured track %q: %+v", label, want, tracks)
				continue
			}
			if tr.Headline != "" || tr.NextStep != "" || tr.State != "" {
				t.Errorf("%s auto-ensured track %q has unexpected metadata: %+v", label, want, tr)
			}
		}
	}
	checkEnsuredTracks("OpBrief", briefTracks.Tracks)
	checkEnsuredTracks("OpListTracks", listTracks.Tracks)
	if !reflect.DeepEqual(briefTracks.Tracks, listTracks.Tracks) {
		t.Errorf("OpBrief.Tracks (%+v) != OpListTracks.Tracks (%+v)", briefTracks.Tracks, listTracks.Tracks)
	}
}

func flipLastBase64URLChar(t *testing.T, cursor string) string {
	t.Helper()
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	if cursor == "" {
		t.Fatal("cannot flip empty cursor")
	}
	last := cursor[len(cursor)-1]
	idx := strings.IndexByte(alphabet, last)
	if idx < 0 {
		t.Fatalf("cursor %q last byte %q is not base64url", cursor, last)
	}
	// Toggle bit 5 (the MSB of the 6-bit symbol) so the decoded signature bytes
	// always change even when the final base64url character carries trailing padding bits.
	return cursor[:len(cursor)-1] + string(alphabet[(idx+32)%len(alphabet)])
}

func sortedItemIDs(items []core.Item) []string {
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	sort.Strings(ids)
	return ids
}

func checkSearchTrack(t *testing.T, tracks []core.Track, wantHeadline, wantNextStep, wantState string) {
	t.Helper()
	for _, tr := range tracks {
		if tr.Name != "search" {
			continue
		}
		if tr.Headline != wantHeadline || tr.NextStep != wantNextStep || tr.State != wantState {
			t.Errorf("track %q = {Headline:%q NextStep:%q State:%q}, want {%q %q %q}",
				tr.Name, tr.Headline, tr.NextStep, tr.State, wantHeadline, wantNextStep, wantState)
		}
		return
	}
	t.Errorf("track %q not found in %+v", "search", tracks)
}
