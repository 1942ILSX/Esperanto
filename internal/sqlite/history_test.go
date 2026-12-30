package sqlite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func historyExecutor(t *testing.T, s *Store) func(core.Request) core.Result {
	t.Helper()
	svc := core.NewService(s)
	return func(req core.Request) core.Result {
		t.Helper()
		res, err := svc.Execute(t.Context(), req)
		if err != nil {
			t.Fatalf("execute %s: %v", req.Op, err)
		}
		return res
	}
}

func TestHistoryRollbackAndRetry(t *testing.T) {
	s := openTestStore(t, "atlas")
	run := historyExecutor(t, s)
	run(core.Request{Op: core.OpPost, Body: "Search"})
	run(core.Request{Op: core.OpAsk, Target: "P0001", Body: "How?"})
	if _, err := s.writer.Exec(`CREATE TRIGGER fail_change BEFORE INSERT ON event_changes
		BEGIN SELECT RAISE(ABORT, 'change failed'); END;`); err != nil {
		t.Fatal(err)
	}
	req := core.Request{Op: core.OpRespond, Target: "I001", Note: "First answer", RequestID: "answer-1"}
	if _, err := core.NewService(s).Execute(t.Context(), req); err == nil || !strings.Contains(err.Error(), "change failed") {
		t.Fatalf("expected change failure, got %v", err)
	}
	show := run(core.Request{Op: core.OpShow, Target: "I001"})
	if show.Latest != 2 || show.Total != 1 || show.Item.Version != 1 || show.Item.Note != "" {
		t.Fatalf("failed transaction changed state: %+v", show)
	}
	if _, err := s.writer.Exec("DROP TRIGGER fail_change"); err != nil {
		t.Fatal(err)
	}
	if res := run(req); res.Replayed || res.Latest != 3 {
		t.Fatalf("retry replayed uncommitted receipt: %+v", res)
	}
	if res := run(req); !res.Replayed || res.Latest != 3 {
		t.Fatalf("retry did not replay committed receipt: %+v", res)
	}
}

func TestRecoverLegacyHistory(t *testing.T) {
	s := openTestStore(t, "atlas")
	run := historyExecutor(t, s)
	run(core.Request{Op: core.OpPost, Body: "Search"})
	run(core.Request{Op: core.OpAsk, Target: "P0001", Body: "How?"})
	early := core.Request{Op: core.OpRespond, Target: "I001", Actor: "A", Note: "Before", RequestID: "private-1"}
	run(early)
	run(core.Request{Op: core.OpRespond, Target: "I001", Actor: "B", Note: "Missing"})
	run(core.Request{Op: core.OpImplement, Target: "I001", Note: "Patch", Evidence: "build", RequestID: "private-2"})
	run(core.Request{Op: core.OpVerify, Target: "I001", Evidence: "case-a", Note: "Old check", RequestID: "private-3"})
	run(core.Request{Op: core.OpVerify, Target: "I001", Evidence: "case-b", Note: "New check"})
	run(core.Request{Op: core.OpResolve, Target: "I001", Note: "Later", Disposition: core.DispositionDefer})
	run(core.Request{Op: core.OpSetTrack, Track: "main", Headline: "First", State: "open", RequestID: "private-4"})
	last := run(core.Request{Op: core.OpSetTrack, Track: "main", NextStep: "Ship"})
	// Recreate the v2 layout. Some direct callers wrote without request IDs.
	if _, err := s.writer.Exec("DROP TABLE event_changes"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(t.TempDir(), "legacy.jsonl")
	if _, err := ExportFromPath(t.Context(), s.Path(), "jsonl", legacy, InspectOptions{}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(legacy); err != nil || strings.Contains(string(data), "Before") {
		t.Fatalf("read-only export upgraded legacy history: %v", err)
	}
	upgraded, err := Open(s.Path(), OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	run = historyExecutor(t, upgraded)
	if res := run(early); !res.Replayed || res.Item.Note != "Before" {
		t.Fatalf("migration changed receipt: %+v", res)
	}
	res := run(core.Request{Op: core.OpHistory, Target: "I001"})
	if res.Latest != last.Latest || len(res.Events) != 7 || res.Events[2].Change != nil {
		t.Fatalf("migration invented or lost events: %+v", res)
	}
	for i, note := range map[int]string{1: "Before", 3: "Patch", 4: "Old check", 5: "New check", 6: "Later"} {
		c := res.Events[i].Change
		if c == nil || !c.Snapshot || c.Note != note {
			t.Fatalf("event %d change = %+v, want snapshot %q", i, c, note)
		}
	}
	tracks := run(core.Request{Op: core.OpHistory, Track: "main"}).Events
	if len(tracks) != 2 || tracks[0].Change == nil || tracks[1].Change == nil ||
		tracks[0].Change.NextStep != "" || tracks[1].Change.NextStep != "Ship" || !tracks[1].Change.Snapshot {
		t.Fatalf("bad track snapshots: %+v", tracks)
	}
	run(core.Request{Op: core.OpReopen, Target: "I001", Note: "Again"})
	page := run(core.Request{Op: core.OpHistory, Target: "I001", Offset: 6})
	if len(page.Events) != 2 || page.Events[0].Change.Note != "Later" || page.Events[1].Change.Snapshot {
		t.Fatalf("new action replaced old snapshot: %+v", page.Events)
	}
}

func TestExportAndRestoreHistory(t *testing.T) {
	s := openTestStore(t, "atlas")
	run := historyExecutor(t, s)
	run(core.Request{Op: core.OpPost, Body: "Search"})
	run(core.Request{Op: core.OpAsk, Target: "P0001", Body: "How?"})
	const note = "Earlier response\n```\n## heading"
	run(core.Request{Op: core.OpRespond, Target: "I001", Actor: "Delta", Note: note, RequestID: "private-id"})
	run(core.Request{Op: core.OpResolve, Target: "I001", Disposition: core.DispositionDefer, Note: "New decision"})
	run(core.Request{Op: core.OpSetTrack, Track: "main", NextStep: "Early plan"})
	run(core.Request{Op: core.OpSetTrack, Track: "main", NextStep: "New plan"})
	dir := t.TempDir()
	for _, format := range []string{"markdown", "jsonl"} {
		out := filepath.Join(dir, format)
		if _, err := s.Export(t.Context(), format, out); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, want := range []string{"Delta", "Earlier response", "New decision", "Early plan", "New plan"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s missing %q", format, want)
			}
		}
		if strings.Contains(text, "private-id") || format == "markdown" && !strings.Contains(text, note) {
			t.Errorf("unexpected %s history export", format)
		}
	}
	backup, restored := filepath.Join(dir, "backup.db"), filepath.Join(dir, "restored.db")
	if err := s.Backup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(t.Context(), backup, restored, RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	dest, err := Open(restored, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	events := historyExecutor(t, dest)(core.Request{Op: core.OpHistory, Target: "I001"}).Events
	if len(events) != 3 || events[1].Change == nil || events[1].Change.Note != note || events[1].Change.Snapshot {
		t.Fatalf("bad restored history: %+v", events)
	}
}
