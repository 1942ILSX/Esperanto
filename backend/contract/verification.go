package contract

import (
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func testImplementationVerification(t *testing.T, factory Factory) {
	exec := factory(t, "atlas")
	ctx := t.Context()
	run := func(req core.Request) core.Result {
		t.Helper()
		return mustExec(t, exec, ctx, req)
	}
	for _, body := range []string{"Change", "Build A", "Report A", "Build B"} {
		run(core.Request{Op: core.OpPost, Actor: "author", Body: body})
	}
	item := requireItem(t, run(core.Request{Op: core.OpAsk, Actor: "author", Target: "P0001", To: "other", Body: "Please check"}))
	id := item.ID
	impl := core.Request{Op: core.OpImplement, Actor: "author", Target: id, Evidence: "P0002", RequestID: "build-a"}
	a := requireItem(t, run(impl))
	verify := core.Request{Op: core.OpVerify, Actor: "other", Target: id, Evidence: "P0003", Note: "Check A"}
	checked := requireItem(t, run(verify))
	if !checked.Verified || checked.VerifiedBy != "other" || checked.EvidenceID != "P0003" ||
		checked.ImplementationVersion != a.Version || checked.VerifiedImplementationVersion != a.Version ||
		checked.VerificationKind != "ordinary" {
		t.Fatalf("check not bound to implementation: %+v", checked)
	}
	// A retry does not submit a new version or invalidate a later check.
	if !run(impl).Replayed {
		t.Fatal("implementation did not replay")
	}
	close := core.Request{Op: core.OpResolve, Actor: "other", Target: id, Disposition: core.DispositionAccept}
	accepted := run(close)
	if !accepted.Item.Verified || accepted.Item.Disposition != core.DispositionAccept {
		t.Fatal("lost valid check on acceptance")
	}
	replacement := core.Request{Op: core.OpImplement, Actor: "author", Target: id, Evidence: "P0004"}
	conflict := mustErrCode(t, exec, ctx, replacement, core.ErrConflict)
	if conflict.CurrentItem == nil || conflict.CurrentItem.ImplementationVersion != a.Version || !conflict.CurrentItem.Verified {
		t.Fatalf("conflict lost accepted version: %+v", conflict)
	}
	show := core.Request{Op: core.OpShow, Target: id}
	if res := run(show); res.Latest != accepted.Latest || res.Item.ImplementedEvidence != "P0002" || res.Item.Disposition != core.DispositionAccept {
		t.Fatalf("failed replacement changed item: %+v", res)
	}
	reopen := core.Request{Op: core.OpReopen, Actor: "other", Target: id, Reason: core.ReopenFollowup}
	if !run(reopen).Item.Verified {
		t.Fatal("discussion alone invalidated the check")
	}
	b := requireItem(t, run(replacement))
	if b.Verified || b.Status != core.StatusOpen || b.Disposition != "" || b.ImplementedEvidence != "P0004" ||
		b.ImplementationVersion != b.Version || b.VerifiedImplementationVersion != a.Version ||
		b.VerifiedBy != "other" || b.EvidenceID != "P0003" || b.VerifiedNote != "Check A" {
		t.Fatalf("new implementation inherited or erased sign-off: %+v", b)
	}
	verify.ExpectedVersion = checked.Version
	mustErrCode(t, exec, ctx, verify, core.ErrConflict)
	verify.ExpectedVersion = b.Version
	verify.Actor = "author"
	verify.Evidence = "P0004"
	if it := run(verify).Item; !it.Verified || it.VerificationKind != "ordinary" || it.VerifiedImplementationVersion != b.Version {
		t.Fatalf("self-verification or display name credited as independent: %+v", it)
	}
	// Reusing a mutable reference still submits new work.
	if it := run(replacement).Item; it.Verified || it.ImplementationVersion == b.Version || it.VerifiedImplementationVersion != b.Version {
		t.Fatalf("same reference kept previous check: %+v", it)
	}
	for _, d := range []string{core.DispositionDefer, core.DispositionDecline, core.DispositionAccept} {
		close.Disposition = d
		if it := run(close).Item; it.Verified || it.Status != core.StatusResolved || it.Disposition != d {
			t.Fatalf("unverified close %q: %+v", d, it)
		}
		mustErrCode(t, exec, ctx, replacement, core.ErrConflict)
		reopen.Reason = core.ReopenRegression
		if it := run(reopen).Item; it.Verified || !it.HasPriorVerification() || it.Disposition != "" {
			t.Fatalf("regression lost history or inherited verification: %+v", it)
		}
	}
	history := run(core.Request{Op: core.OpHistory, Target: id})
	if len(history.Events) != 8 || history.Events[2].Actor != "other" || history.Events[2].Detail != "P0003" ||
		history.Events[3].Detail != core.DispositionAccept || history.Events[5].Detail != "P0004" {
		t.Fatalf("historical checks no longer readable: %+v", history.Events)
	}
}
