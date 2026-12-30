// Package contract provides reusable behavioral contract tests shared by every
// Esperanto Executor transport (direct local core, local UI HTTP backend, and
// remote server).
package contract

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

// Factory creates a fresh, isolated project executor for a test case.
// Implementations must register cleanup with t.Cleanup.
type Factory func(t *testing.T, projectName string) core.Executor

// RunSuite runs the shared Esperanto behavioral contract tests against any
// Executor transport (direct local core, local UI HTTP backend, remote server).
func RunSuite(t *testing.T, factory Factory) {
	t.Run("FoldByTrack", func(t *testing.T) {
		testFoldByTrack(t, factory)
	})
	t.Run("OrdinaryDiscussion", func(t *testing.T) {
		testOrdinaryDiscussion(t, factory)
	})
	t.Run("AtlasHandoffAndRoleSwap", func(t *testing.T) {
		testAtlasHandoffAndRoleSwap(t, factory)
	})
	t.Run("DecisionRevisionPreview", func(t *testing.T) {
		testDecisionRevisionPreview(t, factory)
	})
	t.Run("StatusSeparationInvariants", func(t *testing.T) {
		testStatusSeparationInvariants(t, factory)
	})
	t.Run("MultiItemSinglePost", func(t *testing.T) {
		testMultiItemSinglePost(t, factory)
	})
	t.Run("ConflictsAndChallenges", func(t *testing.T) {
		testConflictsAndChallenges(t, factory)
	})
	t.Run("CrossProjectIsolation", func(t *testing.T) {
		testCrossProjectIsolation(t, factory)
	})
	t.Run("TransactionalIdempotency", func(t *testing.T) {
		testTransactionalIdempotency(t, factory)
	})
	t.Run("HybridSearchAndMultiConsumerCatchup", func(t *testing.T) {
		testHybridSearchAndMultiConsumerCatchup(t, factory)
	})
	t.Run("ReviewAndTrackHistory", func(t *testing.T) {
		testReviewAndTrackHistory(t, factory)
	})
	t.Run("ImplementationVerification", func(t *testing.T) {
		testImplementationVerification(t, factory)
	})
	runPhase23Suite(t, factory)
}

func testOrdinaryDiscussion(t *testing.T, factory Factory) {
	exec := factory(t, "atlas")
	ctx := context.Background()

	const body1 = "为什么搜不到对空？\n保留原始换行与 `code` 片段。"
	postRes := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Body:  body1,
	})
	checkEnvelope(t, postRes, "atlas")
	if postRes.Post == nil {
		t.Fatalf("post result missing Post")
	}
	p1 := *postRes.Post
	if p1.ID != "P0001" {
		t.Errorf("post.ID = %q, want P0001", p1.ID)
	}
	if p1.Body != body1 {
		t.Errorf("post.Body = %q, want verbatim %q", p1.Body, body1)
	}
	if p1.Track != core.DefaultTrack {
		t.Errorf("post.Track = %q, want %q", p1.Track, core.DefaultTrack)
	}
	if p1.RootID != p1.ID || p1.CurrentID != p1.ID {
		t.Errorf("post lineage = (root=%q, current=%q), want both %q", p1.RootID, p1.CurrentID, p1.ID)
	}
	if p1.Version < 1 {
		t.Errorf("post.Version = %d, want >= 1", p1.Version)
	}

	const body2 = "已复现，三个字能命中。"
	replyRes := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "codex",
		Target: p1.ID,
		Body:   body2,
	})
	checkEnvelope(t, replyRes, "atlas")
	if replyRes.Post == nil {
		t.Fatalf("reply result missing Post")
	}
	p2 := *replyRes.Post
	if p2.ID != "P0002" {
		t.Errorf("reply.ID = %q, want P0002", p2.ID)
	}
	if p2.ParentID != p1.ID {
		t.Errorf("reply.ParentID = %q, want %q", p2.ParentID, p1.ID)
	}
	if p2.Relation != core.RelReply {
		t.Errorf("reply.Relation = %q, want %q", p2.Relation, core.RelReply)
	}
	if p2.Body != body2 {
		t.Errorf("reply.Body = %q, want verbatim %q", p2.Body, body2)
	}

	showRes := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpShow,
		Target: p1.ID,
	})
	checkEnvelope(t, showRes, "atlas")
	if showRes.Post == nil {
		t.Fatalf("show result missing Post")
	}
	if showRes.Post.Body != body1 {
		t.Errorf("show.Post.Body = %q, want verbatim %q", showRes.Post.Body, body1)
	}
	if showRes.Post.Replies != 1 {
		t.Errorf("show.Post.Replies = %d, want 1", showRes.Post.Replies)
	}
	if !hasRelation(showRes.Relations, p2.ID, p1.ID, core.RelReply) {
		t.Errorf("show.Relations missing reply %s -> %s: %+v", p2.ID, p1.ID, showRes.Relations)
	}
	if hasPostID(showRes.Backlinks, p2.ID) {
		t.Errorf("show.Backlinks should exclude plain reply %s: %+v", p2.ID, showRes.Backlinks)
	}

	briefRes := mustExec(t, exec, ctx, core.Request{Op: core.OpBrief})
	checkEnvelope(t, briefRes, "atlas")
	if briefRes.Latest < 2 {
		t.Errorf("brief.Latest = %d, want >= 2", briefRes.Latest)
	}
}

func testAtlasHandoffAndRoleSwap(t *testing.T, factory Factory) {
	t.Run("Forward", func(t *testing.T) {
		runHandoffFlow(t, factory(t, "atlas-forward"), "human", "codex", "gemini")
	})
	t.Run("Reversed", func(t *testing.T) {
		runHandoffFlow(t, factory(t, "atlas-reversed"), "codex", "human", "human")
	})
}

func runHandoffFlow(t *testing.T, exec core.Executor, author, reviewer, responder string) {
	t.Helper()
	ctx := context.Background()

	// P0001: initial proposal.
	p1Res := mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: author,
		Title: "中文短词搜索修复方案",
		Kind:  core.KindProposal,
		Track: "search",
		Body:  "改善中文二字短词与英文缩写的召回率，附两组基准结果。",
	})
	p1 := requirePost(t, p1Res)
	if p1.ID != "P0001" {
		t.Fatalf("p1.ID = %q, want P0001", p1.ID)
	}

	// P0002: reviewer replies and challenges P0001.
	p2Res := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpReply,
		Actor:    reviewer,
		Target:   p1.ID,
		Kind:     core.KindReview,
		Relation: core.RelChallenges,
		Body:     "短词修复已复现，但英文缩写命中精度仍存疑，请补测。",
	})
	p2 := requirePost(t, p2Res)
	if p2.ID != "P0002" {
		t.Fatalf("p2.ID = %q, want P0002", p2.ID)
	}
	if p2.ParentID != p1.ID {
		t.Errorf("p2.ParentID = %q, want %q", p2.ParentID, p1.ID)
	}
	if p2.Relation != core.RelChallenges {
		t.Errorf("p2.Relation = %q, want %q", p2.Relation, core.RelChallenges)
	}
	if !hasRelation(p2.Relations, p2.ID, p1.ID, core.RelChallenges) {
		t.Errorf("p2.Relations missing (%s -> %s, %s): %+v", p2.ID, p1.ID, core.RelChallenges, p2.Relations)
	}

	// I001: extracted review request with quote & anchor.
	const (
		quote  = "英文缩写的召回率"
		anchor = "para-1:char-11"
	)
	askRes := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  reviewer,
		Target: p2.ID,
		To:     responder,
		Kind:   core.ItemReview,
		Quote:  quote,
		Anchor: anchor,
		Body:   "请补充英文缩写漏匹配与误匹配对比。",
	})
	i1 := requireItem(t, askRes)
	if i1.ID != "I001" {
		t.Fatalf("i1.ID = %q, want I001", i1.ID)
	}
	if i1.PostID != p2.ID || i1.Recipient != responder || i1.Quote != quote || i1.Anchor != anchor {
		t.Errorf("i1 fields mismatch: %+v", i1)
	}
	if i1.Status != core.StatusOpen || i1.Verified {
		t.Errorf("i1 initial state = (status=%q, verified=%v), want (OPEN, false)", i1.Status, i1.Verified)
	}

	// Responder claims I001.
	claimRes := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpClaim,
		Actor:  responder,
		Target: i1.ID,
	})
	i1 = requireItem(t, claimRes)
	if i1.Status != core.StatusClaimed || i1.Claimant != responder {
		t.Errorf("after claim: status=%q claimant=%q, want (CLAIMED, %q)", i1.Status, i1.Claimant, responder)
	}

	// P0003: responder replies with test plan and links it to I001.
	p3Res := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  responder,
		Target: p2.ID,
		Body:   "拟使用 50 条中英混合合成样本验证误匹配。",
	})
	p3 := requirePost(t, p3Res)
	if p3.ID != "P0003" {
		t.Fatalf("p3.ID = %q, want P0003", p3.ID)
	}

	respRes := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpRespond,
		Actor:  responder,
		Target: i1.ID,
		PostID: p3.ID,
		Note:   "已附补测计划",
	})
	i1 = requireItem(t, respRes)
	if i1.Status != core.StatusResponded || i1.Verified {
		t.Errorf("after respond: status=%q verified=%v, want (RESPONDED, false)", i1.Status, i1.Verified)
	}
	if i1.ResponseID != p3.ID || !hasString(i1.ResponseIDs, p3.ID) {
		t.Errorf("after respond: response_id=%q response_ids=%v, want %s", i1.ResponseID, i1.ResponseIDs, p3.ID)
	}

	// P0004: evidence post.
	p4Res := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  responder,
		Target: p3.ID,
		Kind:   core.KindEvidence,
		Body:   "补测报告：英文缩写精确度 100%，漏匹配 0 条。",
	})
	p4 := requirePost(t, p4Res)
	if p4.ID != "P0004" {
		t.Fatalf("p4.ID = %q, want P0004", p4.ID)
	}

	// Author (human in forward, codex in reversed) verifies I001 with P0004.
	verifyRes := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpVerify,
		Actor:    author,
		Target:   i1.ID,
		Evidence: p4.ID,
		Note:     "核对报告数字一致",
	})
	i1 = requireItem(t, verifyRes)
	if !i1.Verified || i1.VerifiedBy != author || i1.EvidenceID != p4.ID || !hasString(i1.EvidenceIDs, p4.ID) {
		t.Errorf("after verify: %+v", i1)
	}
	if i1.Status == core.StatusResolved {
		t.Errorf("verify must not auto-resolve; got status=%q", i1.Status)
	}

	// Author explicitly resolves I001 with ACCEPT.
	resolveRes := mustExec(t, exec, ctx, core.Request{
		Op:          core.OpResolve,
		Actor:       author,
		Target:      i1.ID,
		Disposition: core.DispositionAccept,
		Note:        "结果满足预期，同意结案",
	})
	i1 = requireItem(t, resolveRes)
	if i1.Status != core.StatusResolved || i1.Disposition != core.DispositionAccept || i1.ResolvedBy != author || i1.ResolvedAt == "" {
		t.Errorf("after resolve: %+v", i1)
	}

	// P0005: author revises P0001.
	p5Res := mustExec(t, exec, ctx, core.Request{
		Op:              core.OpRevise,
		Actor:           author,
		Target:          p1.ID,
		ExpectedVersion: p1.Version,
		Title:           "中文短词搜索修复方案 v2",
		Body:            "最终方案：保留精确搜索选项并补充缩写索引。",
	})
	p5 := requirePost(t, p5Res)
	if p5.ID != "P0005" {
		t.Fatalf("p5.ID = %q, want P0005", p5.ID)
	}
	if p5.Supersedes != p1.ID {
		t.Errorf("p5.Supersedes = %q, want %q", p5.Supersedes, p1.ID)
	}
	if p5.CurrentID != p5.ID {
		t.Errorf("p5.CurrentID = %q, want %q", p5.CurrentID, p5.ID)
	}
	if p5.RootID != p1.ID {
		t.Errorf("p5.RootID = %q, want %q", p5.RootID, p1.ID)
	}

	// Show old P0001: check SupersededBy and CurrentID point to P0005 while preserving original body.
	showP1 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpShow,
		Target: p1.ID,
	}))
	if showP1.SupersededBy != p5.ID {
		t.Errorf("p1.SupersededBy = %q, want %q", showP1.SupersededBy, p5.ID)
	}
	if showP1.CurrentID != p5.ID {
		t.Errorf("p1.CurrentID = %q, want %q", showP1.CurrentID, p5.ID)
	}
	if showP1.Body != p1.Body {
		t.Errorf("p1.Body mutated after revise: got %q, want %q", showP1.Body, p1.Body)
	}
	if showP1.ID != "P0001" {
		t.Errorf("showP1.ID = %q, want P0001", showP1.ID)
	}

	// Check challenges relation did not supersede P0001 when created (only P0005 did).
	showP2 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpShow,
		Target: p2.ID,
	}))
	if !hasRelation(showP2.Relations, p2.ID, p1.ID, core.RelChallenges) {
		t.Errorf("showP2.Relations missing challenges edge: %+v", showP2.Relations)
	}
	if !hasRelation(p5.Relations, p5.ID, p1.ID, core.RelSupersedes) {
		t.Errorf("p5.Relations missing supersedes edge: %+v", p5.Relations)
	}
}

func testStatusSeparationInvariants(t *testing.T, factory Factory) {
	exec := factory(t, "atlas")
	ctx := context.Background()

	p1 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Body:  "基准讨论帖",
	}))
	pResp := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "codex",
		Target: p1.ID,
		Body:   "方案答复",
	}))
	pEv := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "codex",
		Target: p1.ID,
		Kind:   core.KindEvidence,
		Body:   "复核证据",
	}))

	// Item 1: respond -> implement -> verify -> resolve(ACCEPT) -> reopen.
	i1 := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: p1.ID,
		Body:   "需要答复、实现、核验并支持重新打开",
	}))

	i1 = requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpRespond,
		Actor:  "codex",
		Target: i1.ID,
		PostID: pResp.ID,
	}))
	if i1.Status != core.StatusResponded || i1.Verified {
		t.Errorf("respond: status=%q verified=%v, want (RESPONDED, false)", i1.Status, i1.Verified)
	}

	i1 = requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:       core.OpImplement,
		Actor:    "codex",
		Target:   i1.ID,
		Evidence: pResp.ID,
		Note:     "已完成改动",
	}))
	if !i1.Implemented || i1.Verified || i1.Status == core.StatusResolved {
		t.Errorf("implement: implemented=%v verified=%v status=%q", i1.Implemented, i1.Verified, i1.Status)
	}

	// Verify with nonexistent post must return ErrNotFound.
	mustErrCode(t, exec, ctx, core.Request{
		Op:       core.OpVerify,
		Actor:    "human",
		Target:   i1.ID,
		Evidence: "P9999",
	}, core.ErrNotFound)

	i1 = requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:       core.OpVerify,
		Actor:    "human",
		Target:   i1.ID,
		Evidence: pEv.ID,
		Note:     "证据核验通过",
	}))
	if !i1.Verified || i1.EvidenceID != pEv.ID || i1.VerifiedBy != "human" {
		t.Errorf("verify: %+v", i1)
	}
	if i1.Status == core.StatusResolved {
		t.Errorf("verify must not auto-resolve; got status=%q", i1.Status)
	}

	// Invalid disposition must return ErrInvalid.
	mustErrCode(t, exec, ctx, core.Request{
		Op:          core.OpResolve,
		Actor:       "human",
		Target:      i1.ID,
		Disposition: "MAYBE",
	}, core.ErrInvalid)

	resolveRes := mustExec(t, exec, ctx, core.Request{
		Op:          core.OpResolve,
		Actor:       "human",
		Target:      i1.ID,
		Disposition: core.DispositionAccept,
		Note:        "确认结案",
	})
	i1 = requireItem(t, resolveRes)
	resolvedSeq := resolveRes.Latest
	if i1.Status != core.StatusResolved || i1.Disposition != core.DispositionAccept {
		t.Errorf("resolve ACCEPT: status=%q disposition=%q", i1.Status, i1.Disposition)
	}

	// Reopen defaults to regression: clears active Verified while preserving
	// historical verification provenance and surfacing in Filter:"unverified".
	reopenRes := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReopen,
		Actor:  "human",
		Target: i1.ID,
		Note:   "回归发现新问题",
	})
	i1 = requireItem(t, reopenRes)
	if i1.Status != core.StatusOpen {
		t.Errorf("reopen: status=%q, want OPEN", i1.Status)
	}
	if i1.Disposition != "" || i1.ResolvedBy != "" || i1.ResolvedAt != "" {
		t.Errorf("reopen did not clear resolution fields: disposition=%q resolved_by=%q resolved_at=%q",
			i1.Disposition, i1.ResolvedBy, i1.ResolvedAt)
	}
	if i1.Verified {
		t.Errorf("default regression reopen kept Verified=true")
	}
	if !i1.HasPriorVerification() || i1.VerifiedBy != "human" || i1.VerifiedAt == "" || i1.EvidenceID != pEv.ID {
		t.Errorf("default regression reopen dropped provenance: %+v", i1)
	}
	if !hasString(i1.ResponseIDs, pResp.ID) {
		t.Errorf("reopen dropped response_ids: %v (want %s)", i1.ResponseIDs, pResp.ID)
	}
	if !hasString(i1.EvidenceIDs, pEv.ID) {
		t.Errorf("reopen dropped evidence_ids: %v (want %s)", i1.EvidenceIDs, pEv.ID)
	}
	if reopenRes.Latest <= resolvedSeq {
		t.Errorf("reopen did not emit new event: latest=%d, resolvedSeq=%d", reopenRes.Latest, resolvedSeq)
	}
	unvAfterReg := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpListItems,
		Filter: "unverified",
	})
	if !hasItemID(unvAfterReg.Items, i1.ID) {
		t.Errorf("list_items(unverified) missing regression-reopened item %s: %+v", i1.ID, unvAfterReg.Items)
	}
	mustErrCode(t, exec, ctx, core.Request{
		Op:     core.OpReopen,
		Actor:  "human",
		Target: i1.ID,
		Reason: "bogus",
	}, core.ErrInvalid)

	// Re-verifying clears it from unverified; followup reopen keeps Verified=true.
	i1 = requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:       core.OpVerify,
		Actor:    "human",
		Target:   i1.ID,
		Evidence: pEv.ID,
		Note:     "复核通过",
	}))
	if !i1.Verified {
		t.Errorf("re-verify failed to restore Verified=true")
	}
	unvAfterReverify := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpListItems,
		Filter: "unverified",
	})
	if hasItemID(unvAfterReverify.Items, i1.ID) {
		t.Errorf("list_items(unverified) unexpectedly included re-verified item %s", i1.ID)
	}
	mustExec(t, exec, ctx, core.Request{
		Op:          core.OpResolve,
		Actor:       "human",
		Target:      i1.ID,
		Disposition: core.DispositionAccept,
		Note:        "再次结案",
	})
	followRes := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReopen,
		Actor:  "human",
		Target: i1.ID,
		Reason: core.ReopenFollowup,
		Note:   "补充讨论",
	})
	i1 = requireItem(t, followRes)
	if i1.Status != core.StatusOpen || !i1.Verified {
		t.Errorf("followup reopen: status=%q verified=%v, want OPEN/true", i1.Status, i1.Verified)
	}
	unvAfterFollowup := mustExec(t, exec, ctx, core.Request{
		Op:     core.OpListItems,
		Filter: "unverified",
	})
	if hasItemID(unvAfterFollowup.Items, i1.ID) {
		t.Errorf("list_items(unverified) unexpectedly included followup-reopened item %s", i1.ID)
	}

	// Resolving without prior verify keeps Verified == false across dispositions.
	for _, disp := range []string{
		core.DispositionChallenge,
		core.DispositionDefer,
		core.DispositionDecline,
		core.DispositionAccept,
	} {
		it := requireItem(t, mustExec(t, exec, ctx, core.Request{
			Op:     core.OpAsk,
			Actor:  "human",
			Target: p1.ID,
			Body:   "未核验直接结案：" + disp,
		}))
		it = requireItem(t, mustExec(t, exec, ctx, core.Request{
			Op:          core.OpResolve,
			Actor:       "human",
			Target:      it.ID,
			Disposition: disp,
			Note:        "说明理由：" + disp,
		}))
		if it.Status != core.StatusResolved {
			t.Errorf("resolve(%s): status=%q, want RESOLVED", disp, it.Status)
		}
		if it.Disposition != disp {
			t.Errorf("resolve(%s): disposition=%q", disp, it.Disposition)
		}
		if it.Verified {
			t.Errorf("resolve(%s) without verify set Verified=true", disp)
		}
	}
}

func testMultiItemSinglePost(t *testing.T, factory Factory) {
	exec := factory(t, "atlas")
	ctx := context.Background()

	p1 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Body:  "复合 review 原文",
	}))
	i1 := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: p1.ID,
		Body:   "问题一：短词匹配",
	}))
	i2 := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: p1.ID,
		Body:   "问题二：英文缩写",
	}))
	pEv := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "codex",
		Target: p1.ID,
		Kind:   core.KindEvidence,
		Body:   "仅覆盖问题一的测试证据",
	}))
	p3 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "codex",
		Target: p1.ID,
		Body:   "统一回应问题一和问题二",
	}))

	i1 = requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpRespond,
		Actor:  "codex",
		Target: i1.ID,
		PostID: p3.ID,
	}))
	i2 = requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpRespond,
		Actor:  "codex",
		Target: i2.ID,
		PostID: p3.ID,
	}))
	if !hasString(i1.ResponseIDs, p3.ID) || !hasString(i2.ResponseIDs, p3.ID) {
		t.Errorf("single post response missing: i1=%v i2=%v", i1.ResponseIDs, i2.ResponseIDs)
	}

	// Verify only I001; I002 must remain unverified.
	i1 = requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:       core.OpVerify,
		Actor:    "human",
		Target:   i1.ID,
		Evidence: pEv.ID,
	}))
	if !i1.Verified {
		t.Fatalf("i1.Verified = false, want true")
	}

	i2After := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpShow,
		Target: i2.ID,
	}))
	if i2After.Verified {
		t.Errorf("verifying %s unexpectedly marked %s as Verified", i1.ID, i2.ID)
	}
	if i2After.Status != core.StatusResponded {
		t.Errorf("i2After.Status = %q, want RESPONDED", i2After.Status)
	}
}

func testConflictsAndChallenges(t *testing.T, factory Factory) {
	exec := factory(t, "atlas")
	ctx := context.Background()

	p1 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "author",
		Body:  "版本一内容",
	}))
	item := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "reviewer",
		Target: p1.ID,
		Body:   "待领取的审查项",
	}))

	// Two actors try to claim the same OPEN item.
	claimed := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpClaim,
		Actor:  "agent-a",
		Target: item.ID,
	}))
	if claimed.Claimant != "agent-a" || claimed.Status != core.StatusClaimed {
		t.Fatalf("first claim = (%q, %q), want (agent-a, CLAIMED)", claimed.Claimant, claimed.Status)
	}

	conflictErr := mustErrCode(t, exec, ctx, core.Request{
		Op:     core.OpClaim,
		Actor:  "agent-b",
		Target: item.ID,
	}, core.ErrConflict)
	if conflictErr.CurrentItem == nil {
		t.Errorf("claim conflict error missing CurrentItem")
	} else if conflictErr.CurrentItem.ID != item.ID {
		t.Errorf("claim conflict CurrentItem.ID = %q, want %q", conflictErr.CurrentItem.ID, item.ID)
	}
	if conflictErr.CurrentVersion != claimed.Version {
		t.Errorf("claim conflict CurrentVersion = %d, want %d", conflictErr.CurrentVersion, claimed.Version)
	}

	// Respond, then handoff claim with --to: claimant transfers, responses preserved.
	respPost := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "agent-a",
		Target: p1.ID,
		Body:   "初步回应",
	}))
	responded := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpRespond,
		Actor:  "agent-a",
		Target: item.ID,
		PostID: respPost.ID,
	}))
	handedOff := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpClaim,
		Actor:  "agent-a",
		Target: item.ID,
		To:     "agent-b",
	}))
	if handedOff.Claimant != "agent-b" {
		t.Errorf("handoff claimant = %q, want agent-b", handedOff.Claimant)
	}
	if !hasString(handedOff.ResponseIDs, respPost.ID) {
		t.Errorf("handoff dropped responses: got %v, want %s (before: %v)",
			handedOff.ResponseIDs, respPost.ID, responded.ResponseIDs)
	}

	// Challenges relation never invalidates or supersedes the target post.
	chalPost := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:         core.OpPost,
		Actor:      "critic",
		Body:       "对版本一提出异议",
		Challenges: []string{p1.ID},
	}))
	if !hasRelation(chalPost.Relations, chalPost.ID, p1.ID, core.RelChallenges) {
		t.Errorf("challenge post missing challenges relation: %+v", chalPost.Relations)
	}
	p1AfterChal := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpShow,
		Target: p1.ID,
	}))
	if p1AfterChal.SupersededBy != "" || p1AfterChal.CurrentID != p1.ID {
		t.Errorf("challenge invalidated post: superseded_by=%q current_id=%q",
			p1AfterChal.SupersededBy, p1AfterChal.CurrentID)
	}

	// Three-step revision chain P1 -> P2 -> P3.
	p2 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:              core.OpRevise,
		Actor:           "author",
		Target:          p1.ID,
		ExpectedVersion: p1AfterChal.Version,
		Body:            "版本二内容",
	}))
	// Revising already-superseded P1 fails with ErrConflict and CurrentPost populated.
	revSupErr := mustErrCode(t, exec, ctx, core.Request{
		Op:     core.OpRevise,
		Actor:  "author",
		Target: p1.ID,
		Body:   "试图分叉旧版本",
	}, core.ErrConflict)
	if revSupErr.CurrentPost == nil {
		t.Errorf("revise superseded error missing CurrentPost")
	}
	if revSupErr.CurrentVersion < 1 {
		t.Errorf("revise superseded error CurrentVersion = %d, want >= 1", revSupErr.CurrentVersion)
	}

	// Stale ExpectedVersion on P2 fails with ErrConflict.
	revStaleErr := mustErrCode(t, exec, ctx, core.Request{
		Op:              core.OpRevise,
		Actor:           "author",
		Target:          p2.ID,
		ExpectedVersion: p2.Version + 99,
		Body:            "陈旧版本号修订",
	}, core.ErrConflict)
	if revStaleErr.CurrentPost == nil || revStaleErr.CurrentPost.ID != p2.ID {
		t.Errorf("stale revise CurrentPost = %+v, want %s", revStaleErr.CurrentPost, p2.ID)
	}
	if revStaleErr.CurrentVersion != p2.Version {
		t.Errorf("stale revise CurrentVersion = %d, want %d", revStaleErr.CurrentVersion, p2.Version)
	}

	// Advance chain to P3.
	p3 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:              core.OpRevise,
		Actor:           "author",
		Target:          p2.ID,
		ExpectedVersion: p2.Version,
		Body:            "版本三内容",
	}))

	s1 := requirePost(t, mustExec(t, exec, ctx, core.Request{Op: core.OpShow, Target: p1.ID}))
	s2 := requirePost(t, mustExec(t, exec, ctx, core.Request{Op: core.OpShow, Target: p2.ID}))
	s3 := requirePost(t, mustExec(t, exec, ctx, core.Request{Op: core.OpShow, Target: p3.ID}))

	if s1.SupersededBy != p2.ID || s2.SupersededBy != p3.ID || s3.SupersededBy != "" {
		t.Errorf("chain SupersededBy: p1=%q (want %q), p2=%q (want %q), p3=%q (want empty)",
			s1.SupersededBy, p2.ID, s2.SupersededBy, p3.ID, s3.SupersededBy)
	}
	for _, post := range []core.Post{s1, s2, s3} {
		if post.CurrentID != p3.ID {
			t.Errorf("%s.CurrentID = %q, want %q", post.ID, post.CurrentID, p3.ID)
		}
	}

	// Concurrent goroutine claim race: 8 goroutines contend for one OPEN item.
	raceItem := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: p3.ID,
		Body:   "并发领取竞争测试项",
	}))

	const contenders = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, contenders)
	winners := make([]string, contenders)

	for i := range contenders {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			actor := fmt.Sprintf("racer-%d", idx)
			<-start
			res, err := exec.Execute(ctx, core.Request{
				Op:        core.OpClaim,
				Actor:     actor,
				Target:    raceItem.ID,
				RequestID: fmt.Sprintf("race-claim-%d", idx),
			})
			errs[idx] = err
			if err == nil && res.Item != nil {
				winners[idx] = res.Item.Claimant
			}
		}(i)
	}
	close(start)
	wg.Wait()

	successCount := 0
	conflictCount := 0
	var winner string
	for i, err := range errs {
		if err == nil {
			successCount++
			winner = winners[i]
			continue
		}
		var ce *core.Error
		if errors.As(err, &ce) && ce.Code == core.ErrConflict {
			conflictCount++
			continue
		}
		t.Errorf("goroutine %d got unexpected error: %v", i, err)
	}
	if successCount != 1 || conflictCount != contenders-1 {
		t.Fatalf("claim race outcomes: success=%d conflict=%d, want (1, %d)",
			successCount, conflictCount, contenders-1)
	}

	finalItem := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpShow,
		Target: raceItem.ID,
	}))
	if finalItem.Status != core.StatusClaimed || finalItem.Claimant != winner {
		t.Errorf("after race: status=%q claimant=%q, want (CLAIMED, %q)",
			finalItem.Status, finalItem.Claimant, winner)
	}
}

func testCrossProjectIsolation(t *testing.T, factory Factory) {
	atlas := factory(t, "atlas")
	beta := factory(t, "beta")
	ctx := context.Background()

	atlasP1 := requirePost(t, mustExec(t, atlas, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Body:  "Atlas 独有标记 ALPHA_ONLY_TOKEN",
	}))
	betaP1 := requirePost(t, mustExec(t, beta, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Body:  "Beta 独有标记 BETA_ONLY_TOKEN",
	}))
	if atlasP1.ID != "P0001" || betaP1.ID != "P0001" {
		t.Fatalf("expected both projects to allocate P0001; got atlas=%q beta=%q", atlasP1.ID, betaP1.ID)
	}

	atlasI1 := requireItem(t, mustExec(t, atlas, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: atlasP1.ID,
		Body:   "Atlas 专属待办",
	}))
	betaI1 := requireItem(t, mustExec(t, beta, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: betaP1.ID,
		Body:   "Beta 专属待办",
	}))
	if atlasI1.ID != "I001" || betaI1.ID != "I001" {
		t.Fatalf("expected both projects to allocate I001; got atlas=%q beta=%q", atlasI1.ID, betaI1.ID)
	}

	atlasBrief := mustExec(t, atlas, ctx, core.Request{Op: core.OpBrief})
	betaBrief := mustExec(t, beta, ctx, core.Request{Op: core.OpBrief})
	checkEnvelope(t, atlasBrief, "atlas")
	checkEnvelope(t, betaBrief, "beta")
	if atlasBrief.Project.ID == "" || betaBrief.Project.ID == "" || atlasBrief.Project.ID == betaBrief.Project.ID {
		t.Fatalf("project IDs must be distinct non-empty strings: atlas=%q beta=%q",
			atlasBrief.Project.ID, betaBrief.Project.ID)
	}

	// Search must not leak across projects.
	atlasSearchBeta := mustExec(t, atlas, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "BETA_ONLY_TOKEN",
	})
	if len(atlasSearchBeta.Posts) != 0 {
		t.Errorf("atlas search leaked beta posts: %+v", atlasSearchBeta.Posts)
	}
	betaSearchAtlas := mustExec(t, beta, ctx, core.Request{
		Op:    core.OpSearch,
		Query: "ALPHA_ONLY_TOKEN",
	})
	if len(betaSearchAtlas.Posts) != 0 {
		t.Errorf("beta search leaked atlas posts: %+v", betaSearchAtlas.Posts)
	}

	atlasLatestBefore := atlasBrief.Latest

	// Mutate beta extensively: revise P0001, respond/verify/resolve I001.
	betaResp := requirePost(t, mustExec(t, beta, ctx, core.Request{
		Op:     core.OpReply,
		Actor:  "codex",
		Target: betaP1.ID,
		Body:   "Beta 回应",
	}))
	mustExec(t, beta, ctx, core.Request{
		Op:     core.OpRespond,
		Actor:  "codex",
		Target: betaI1.ID,
		PostID: betaResp.ID,
	})
	mustExec(t, beta, ctx, core.Request{
		Op:       core.OpVerify,
		Actor:    "human",
		Target:   betaI1.ID,
		Evidence: betaResp.ID,
	})
	mustExec(t, beta, ctx, core.Request{
		Op:          core.OpResolve,
		Actor:       "human",
		Target:      betaI1.ID,
		Disposition: core.DispositionAccept,
	})
	mustExec(t, beta, ctx, core.Request{
		Op:     core.OpRevise,
		Actor:  "human",
		Target: betaP1.ID,
		Body:   "Beta 修订版",
	})

	// Atlas records and event sequence must be completely untouched.
	atlasP1After := requirePost(t, mustExec(t, atlas, ctx, core.Request{
		Op:     core.OpShow,
		Target: "P0001",
	}))
	if atlasP1After.Body != atlasP1.Body || atlasP1After.SupersededBy != "" || atlasP1After.CurrentID != "P0001" {
		t.Errorf("atlas P0001 affected by beta mutations: %+v", atlasP1After)
	}
	atlasI1After := requireItem(t, mustExec(t, atlas, ctx, core.Request{
		Op:     core.OpShow,
		Target: "I001",
	}))
	if atlasI1After.Body != atlasI1.Body || atlasI1After.Status != core.StatusOpen || atlasI1After.Verified {
		t.Errorf("atlas I001 affected by beta mutations: %+v", atlasI1After)
	}
	atlasBriefAfter := mustExec(t, atlas, ctx, core.Request{Op: core.OpBrief})
	if atlasBriefAfter.Latest != atlasLatestBefore {
		t.Errorf("atlas Latest changed from %d to %d after beta mutations",
			atlasLatestBefore, atlasBriefAfter.Latest)
	}
}

func testTransactionalIdempotency(t *testing.T, factory Factory) {
	exec := factory(t, "atlas")
	aliceCtx := core.WithIdentity(context.Background(), "alice-id")
	otherCtx := core.WithIdentity(context.Background(), "other-user")

	// First submission with RequestID "req-1".
	first := mustExec(t, exec, aliceCtx, core.Request{
		Op:        core.OpPost,
		Actor:     "alice",
		Body:      "只写入一次的内容",
		RequestID: "req-1",
	})
	p1 := requirePost(t, first)
	if first.Replayed {
		t.Errorf("first request unexpectedly marked Replayed=true")
	}

	// Exact retry returns the same Post.ID and Replayed=true without duplicating posts.
	retry := mustExec(t, exec, aliceCtx, core.Request{
		Op:        core.OpPost,
		Actor:     "alice",
		Body:      "只写入一次的内容",
		RequestID: "req-1",
	})
	p1Retry := requirePost(t, retry)
	if !retry.Replayed {
		t.Errorf("retry expected Replayed=true")
	}
	if p1Retry.ID != p1.ID {
		t.Errorf("retry Post.ID = %q, want %q", p1Retry.ID, p1.ID)
	}
	list := mustExec(t, exec, aliceCtx, core.Request{Op: core.OpListPosts})
	if list.Total != 1 || len(list.Posts) != 1 {
		t.Fatalf("after exact retry: total=%d len=%d, want 1", list.Total, len(list.Posts))
	}

	// Reusing "req-1" with different Body returns ErrConflict.
	mustErrCode(t, exec, aliceCtx, core.Request{
		Op:        core.OpPost,
		Actor:     "alice",
		Body:      "被篡改的内容",
		RequestID: "req-1",
	}, core.ErrConflict)

	// Reusing "req-1" with different Actor returns ErrConflict.
	mustErrCode(t, exec, aliceCtx, core.Request{
		Op:        core.OpPost,
		Actor:     "bob",
		Body:      "只写入一次的内容",
		RequestID: "req-1",
	}, core.ErrConflict)

	// Same RequestID under a different authenticated identity is a separate logical request.
	otherRes := mustExec(t, exec, otherCtx, core.Request{
		Op:        core.OpPost,
		Actor:     "other",
		Body:      "另一位身份的独立请求",
		RequestID: "req-1",
	})
	pOther := requirePost(t, otherRes)
	if otherRes.Replayed {
		t.Errorf("different identity unexpectedly marked Replayed=true")
	}
	if pOther.ID == p1.ID {
		t.Errorf("different identity reused Post.ID %q", p1.ID)
	}

	// Failed mutation leaves no receipt and no event; RequestID can be reused.
	beforeFail := mustExec(t, exec, aliceCtx, core.Request{Op: core.OpBrief})
	mustErrCode(t, exec, aliceCtx, core.Request{
		Op:        core.OpReply,
		Actor:     "alice",
		Target:    "P9999",
		Body:      "失败的回复",
		RequestID: "req-fail",
	}, core.ErrNotFound)

	afterFail := mustExec(t, exec, aliceCtx, core.Request{Op: core.OpBrief})
	if afterFail.Latest != beforeFail.Latest {
		t.Errorf("failed mutation appended event: before=%d after=%d", beforeFail.Latest, afterFail.Latest)
	}

	reuseRes := mustExec(t, exec, aliceCtx, core.Request{
		Op:        core.OpPost,
		Actor:     "alice",
		Body:      "复用失败 request_id 的有效请求",
		RequestID: "req-fail",
	})
	if reuseRes.Replayed {
		t.Errorf("reusing failed request_id unexpectedly marked Replayed=true")
	}
	listAfter := mustExec(t, exec, aliceCtx, core.Request{Op: core.OpListPosts})
	if listAfter.Total != 3 {
		t.Errorf("final post total = %d, want 3", listAfter.Total)
	}
}

func testHybridSearchAndMultiConsumerCatchup(t *testing.T, factory Factory) {
	exec := factory(t, "atlas")
	ctx := context.Background()

	p1 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Body:  "第七回合对空不足与漏怪 R14 Fill",
	}))
	p2 := requirePost(t, mustExec(t, exec, ctx, core.Request{
		Op:    core.OpPost,
		Actor: "human",
		Body:  "英文缩写搜索精度测试",
	}))

	searchCases := []struct {
		query  string
		wantID string
	}{
		{query: "P0001", wantID: p1.ID},
		{query: "对空", wantID: p1.ID},
		{query: "漏怪", wantID: p1.ID},
		{query: "第七回", wantID: p1.ID},
		{query: "英文缩写", wantID: p2.ID},
		{query: "Fill", wantID: p1.ID},
		{query: "OR NEAR * (foo)？", wantID: ""},
		{query: "' DROP TABLE posts; --", wantID: ""},
		{query: "不存在词", wantID: ""},
	}
	for _, tc := range searchCases {
		res := mustExec(t, exec, ctx, core.Request{
			Op:    core.OpSearch,
			Query: tc.query,
		})
		if tc.wantID == "" {
			if len(res.Posts) != 0 {
				t.Errorf("search(%q) returned %d posts, want 0: %+v", tc.query, len(res.Posts), res.Posts)
			}
			continue
		}
		if !hasPostID(res.Posts, tc.wantID) {
			t.Errorf("search(%q) missing %s: %+v", tc.query, tc.wantID, res.Posts)
		}
	}

	// Add an unresolved item addressed to codex for catchup visibility checks.
	item := requireItem(t, mustExec(t, exec, ctx, core.Request{
		Op:     core.OpAsk,
		Actor:  "human",
		Target: p1.ID,
		To:     "codex",
		Body:   "请核对 R14 Fill 漏怪记录",
	}))

	// Two independent consumers catch up from the beginning.
	catchA1 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "session-a",
	})
	catchB1 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "session-b",
	})
	if len(catchA1.Events) == 0 || len(catchB1.Events) == 0 {
		t.Fatalf("expected initial events for both consumers: a=%d b=%d",
			len(catchA1.Events), len(catchB1.Events))
	}
	if catchA1.Cursor == "" || catchB1.Cursor == "" {
		t.Fatalf("expected non-empty cursors: a=%q b=%q", catchA1.Cursor, catchB1.Cursor)
	}

	// ACK on session-a advances only session-a.
	ackA1 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "session-a",
		Cursor:   catchA1.Cursor,
	})
	if ackA1.AckedSeq == 0 {
		t.Errorf("ackA1.AckedSeq = 0, want > 0")
	}

	// Cursor bound to wrong consumer must fail with ErrConflict.
	mustErrCode(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "session-b",
		Cursor:   catchA1.Cursor,
	}, core.ErrConflict)

	// session-a has no new events, but unresolved item stays visible.
	catchA2 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "session-a",
	})
	if len(catchA2.Events) != 0 || catchA2.Pending != 1 {
		t.Errorf("session-a after ACK: events=%d pending=%d, want (0, 1)",
			len(catchA2.Events), catchA2.Pending)
	}
	if !hasItemID(catchA2.NeedsYou, item.ID) {
		t.Errorf("session-a after ACK missing unresolved item %s in NeedsYou: %+v",
			item.ID, catchA2.NeedsYou)
	}

	// session-b still sees all its unacked events.
	catchB2 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "session-b",
	})
	if len(catchB2.Events) != len(catchB1.Events) {
		t.Errorf("session-a ACK affected session-b: got %d events, want %d",
			len(catchB2.Events), len(catchB1.Events))
	}

	// Resolve item, session-a catches up and ACKs the resolve event.
	mustExec(t, exec, ctx, core.Request{
		Op:          core.OpResolve,
		Actor:       "human",
		Target:      item.ID,
		Disposition: core.DispositionAccept,
		Note:        "已处理",
	})
	catchA3 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "session-a",
	})
	if catchA3.Cursor == "" {
		t.Fatalf("session-a catchup after resolve returned empty cursor")
	}
	ackA2 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "session-a",
		Cursor:   catchA3.Cursor,
	})
	if ackA2.AckedSeq <= ackA1.AckedSeq {
		t.Errorf("ackA2.AckedSeq = %d, want > %d", ackA2.AckedSeq, ackA1.AckedSeq)
	}

	// Out-of-order / regressive ACK with older cursor must return ErrConflict.
	mustErrCode(t, exec, ctx, core.Request{
		Op:       core.OpAck,
		Actor:    "codex",
		Consumer: "session-a",
		Cursor:   catchA1.Cursor,
	}, core.ErrConflict)

	// Reopening an older item surfaces as a new event in catchup after the previous ACK.
	mustExec(t, exec, ctx, core.Request{
		Op:     core.OpReopen,
		Actor:  "human",
		Target: item.ID,
		Note:   "新证据表明仍需复核",
	})
	catchA4 := mustExec(t, exec, ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    "codex",
		Consumer: "session-a",
	})
	foundReopen := false
	for _, ev := range catchA4.Events {
		if ev.Op == core.OpReopen && ev.Target == item.ID {
			foundReopen = true
			break
		}
	}
	if !foundReopen {
		t.Errorf("session-a catchup missed reopen event for %s: %+v", item.ID, catchA4.Events)
	}
	if !hasItemID(catchA4.NeedsYou, item.ID) {
		t.Errorf("session-a catchup missing reopened item %s in NeedsYou: %+v", item.ID, catchA4.NeedsYou)
	}
}

func mustExec(t *testing.T, exec core.Executor, ctx context.Context, req core.Request) core.Result {
	t.Helper()
	res, err := exec.Execute(ctx, req)
	if err != nil {
		t.Fatalf("Execute(%s) unexpected error: %v", req.Op, err)
	}
	return res
}

func mustErrCode(t *testing.T, exec core.Executor, ctx context.Context, req core.Request, wantCode string) *core.Error {
	t.Helper()
	_, err := exec.Execute(ctx, req)
	if err == nil {
		t.Fatalf("Execute(%s) succeeded, want error code %q", req.Op, wantCode)
	}
	var ce *core.Error
	if !errors.As(err, &ce) {
		t.Fatalf("Execute(%s) returned %T (%v), want *core.Error with code %q", req.Op, err, err, wantCode)
	}
	if ce.Code != wantCode {
		t.Fatalf("Execute(%s) error code = %q (%s), want %q", req.Op, ce.Code, ce.Message, wantCode)
	}
	return ce
}

func checkEnvelope(t *testing.T, res core.Result, wantProjectName string) {
	t.Helper()
	if res.SchemaVersion != core.SchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", res.SchemaVersion, core.SchemaVersion)
	}
	if res.Project.Name != wantProjectName {
		t.Errorf("Project.Name = %q, want %q", res.Project.Name, wantProjectName)
	}
	if res.Project.ID == "" {
		t.Errorf("Project.ID is empty")
	}
}

func requirePost(t *testing.T, res core.Result) core.Post {
	t.Helper()
	if res.Post == nil {
		t.Fatalf("expected non-nil Post in result")
	}
	return *res.Post
}

func requireItem(t *testing.T, res core.Result) core.Item {
	t.Helper()
	if res.Item == nil {
		t.Fatalf("expected non-nil Item in result")
	}
	return *res.Item
}

func hasPostID(posts []core.Post, id string) bool {
	for _, p := range posts {
		if p.ID == id {
			return true
		}
	}
	return false
}

func hasItemID(items []core.Item, id string) bool {
	for _, it := range items {
		if it.ID == id {
			return true
		}
	}
	return false
}

func hasString(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

func hasRelation(rels []core.Relation, fromID, toID, kind string) bool {
	for _, r := range rels {
		if r.FromID == fromID && r.ToID == toID && r.Kind == kind {
			return true
		}
	}
	return false
}
