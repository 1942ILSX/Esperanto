package cli

import (
	"strings"
	"testing"
)

func TestImplementationRequiresFreshVerification(t *testing.T) {
	env := newCLIEnv(t)
	env.env["ESPERANTO_PROJECT"] = "atlas"
	env.mustRunText("post", "Plan")
	env.mustRunText("ask", "P0001", "Please check")
	env.mustRunText("implement", "I001", "--evidence", "build-a")
	env.mustRunText("--as", "Mira", "verify", "I001", "--evidence", "report-a")
	env.mustRunText("resolve", "I001", "--disposition", "ACCEPT")
	if rr := env.run("implement", "I001", "--evidence", "build-b"); rr.code != 4 || !strings.Contains(rr.stderr, "reopen") {
		t.Fatalf("expected reopen instruction, got %+v", rr)
	}
	env.mustRunText("reopen", "I001", "--reason", "followup")
	env.mustRunText("implement", "I001", "--evidence", "build-b")
	out := env.mustRunText("show", "I001")
	for _, want := range []string{"Current implementation: v6", "NEEDS RE-VERIFY", "by Mira via report-a", "Ordinary verification of implementation v2"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	// A check can also precede the first implementation. It cannot cover
	// work submitted later under the same reference.
	env.mustRunText("ask", "P0001", "Second question")
	env.mustRunText("verify", "I002", "--evidence", "P0001")
	env.mustRunText("implement", "I002", "--evidence", "P0001")
	it := env.mustRunJSON("show", "I002", "--json").Item
	if it.Verified || it.VerifiedImplementationVersion != 0 || it.ImplementationVersion != 3 || !it.HasPriorVerification() {
		t.Fatalf("unbound check covered a later implementation: %+v", it)
	}
}
