package sqlite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func TestLegacyImplementationAfterResolution(t *testing.T) {
	s := openTestStore(t, "atlas")
	run := historyExecutor(t, s)
	run(core.Request{Op: core.OpPost, Body: "Plan"})
	run(core.Request{Op: core.OpAsk, Target: "P0001", Body: "Please check", To: "Mira"})
	run(core.Request{Op: core.OpImplement, Target: "I001", Evidence: "A"})
	check := run(core.Request{Op: core.OpVerify, Target: "I001", Evidence: "report", Actor: "Mira"})
	accepted := run(core.Request{Op: core.OpResolve, Target: "I001", Disposition: core.DispositionAccept, Actor: "Mira"})
	// Simulate the old writer. The clock is deliberately earlier than the
	// resolution. Only event order can tell us what the approval covered.
	if _, err := s.writer.Exec(`UPDATE items SET implemented_evidence='B', version=5 WHERE id='I001';
 INSERT INTO events(op, actor, target, target_version, created_at, detail)
 VALUES('implement','Delta','I001',5,'2001-01-01T00:00:00Z','B')`); err != nil {
		t.Fatal(err)
	}
	show := run(core.Request{Op: core.OpShow, Target: "I001"})
	it := show.Item
	if it.Status != core.StatusOpen || it.Verified || it.Disposition != "" || it.ResolvedBy != "" ||
		it.ImplementationVersion != 5 || it.VerifiedImplementationVersion != 2 || it.EvidenceID != "report" ||
		it.VerifiedBy != "Mira" || show.Latest != accepted.Latest+1 || show.Pending != 1 ||
		len(show.Events) != 5 || show.Events[2].Seq != check.Latest || show.Events[3].Detail != core.DispositionAccept {
		t.Fatalf("incorrect legacy state: %+v, events %+v", it, show.Events)
	}
	for _, filter := range []string{"open", "unverified", "needs-you"} {
		if page := run(core.Request{Op: core.OpListItems, Actor: "Mira", Filter: filter}); page.Total != 1 || page.Items[0].Verified {
			t.Fatalf("%s lost the stale item: %+v", filter, page)
		}
	}
	if tracks := run(core.Request{Op: core.OpListTracks}).Tracks; len(tracks) != 1 || tracks[0].OpenItems != 1 {
		t.Fatalf("tracks: %+v", tracks)
	}
	doc, err := s.Doctor(t.Context())
	if err != nil || doc.Stats.OpenItems != 1 || doc.Stats.UnverifiedItems != 1 {
		t.Fatalf("doctor: %+v, %v", doc.Stats, err)
	}
	for _, format := range []string{"markdown", "jsonl"} {
		path := filepath.Join(t.TempDir(), "export")
		if _, err := s.Export(t.Context(), format, path); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		output := string(raw)
		if format == "markdown" && (!strings.Contains(output, "Ordinary verification of implementation v2 via report") || !strings.Contains(output, "Needs re-verification")) ||
			format == "jsonl" && (!strings.Contains(output, `"verified_implementation_version":2`) || !strings.Contains(output, `"implementation_version":5`)) {
			t.Errorf("%s omitted previous check", format)
		}
	}
	var stored string
	if err := s.writer.QueryRow("SELECT disposition FROM items WHERE id='I001'").Scan(&stored); err != nil || stored != core.DispositionAccept {
		t.Fatalf("read overwrote original record: %q %v", stored, err)
	}
	run(core.Request{Op: core.OpVerify, Target: "I001", Evidence: "report", Actor: "Mira"})
	current := run(core.Request{Op: core.OpShow, Target: "I001"}).Item
	if !current.Verified || current.VerifiedImplementationVersion != 5 || current.Status != core.StatusOpen {
		t.Fatalf("new verification did not supersede old one: %+v", current)
	}
}
