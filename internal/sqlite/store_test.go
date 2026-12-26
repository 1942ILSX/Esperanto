package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/core"
)

func openTestStore(t *testing.T, name string) *Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(dbPath, OpenOptions{Name: name, CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open(%q): %v", dbPath, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestOpenMissingDoesNotCreate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nonexistent")
	dbPath := filepath.Join(dir, "project.db")

	_, err := Open(dbPath, OpenOptions{CreateIfMissing: false})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
	if _, statErr := os.Stat(dir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("parent directory should not have been created, stat err = %v", statErr)
	}
}

func TestOpenValidationAndCloseIdempotent(t *testing.T) {
	if _, err := Open("", OpenOptions{CreateIfMissing: true}); err == nil {
		t.Fatal("expected error for empty path")
	}
	dir := t.TempDir()
	if _, err := Open(dir, OpenOptions{CreateIfMissing: true}); err == nil {
		t.Fatal("expected error when opening a directory")
	}

	s := openTestStore(t, "alpha")
	if err := s.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestOpenWALPermissionsAndIdempotentReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "atlas-notes.db")
	s1, err := Open(dbPath, OpenOptions{CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open create: %v", err)
	}
	p1 := s1.Project()
	if p1.ID == "" {
		t.Fatal("expected non-empty generated project ID")
	}
	if p1.Name != "atlas-notes" {
		t.Fatalf("derived name = %q, want %q", p1.Name, "atlas-notes")
	}
	if s1.Path() != dbPath {
		t.Fatalf("Path() = %q, want %q", s1.Path(), dbPath)
	}

	var mode string
	var userVersion int
	if err := s1.writer.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	if err := s1.writer.QueryRow("PRAGMA user_version").Scan(&userVersion); err != nil {
		t.Fatalf("query user_version: %v", err)
	}
	if userVersion != currentSchemaVersion {
		t.Fatalf("user_version = %d, want %d", userVersion, currentSchemaVersion)
	}
	var syncMode int
	if err := s1.writer.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil {
		t.Fatalf("query synchronous: %v", err)
	}
	if syncMode != 1 {
		t.Fatalf("synchronous = %d, want 1 (NORMAL)", syncMode)
	}

	if runtime.GOOS != "windows" {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			p := dbPath + suffix
			info, err := os.Stat(p)
			if errors.Is(err, os.ErrNotExist) && suffix != "" {
				continue
			}
			if err != nil {
				t.Fatalf("stat %s: %v", p, err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Fatalf("%s mode = %o, want 0600", p, got)
			}
		}
	}

	var gen1 string
	if err := s1.Read(context.Background(), func(tx core.ReadTx) error {
		m, err := tx.Meta()
		if err != nil {
			return err
		}
		gen1 = m.Generation
		if m.NextPostSeq != 1 || m.NextItemSeq != 1 {
			return fmt.Errorf("unexpected initial seqs: %+v", m)
		}
		return nil
	}); err != nil {
		t.Fatalf("read meta: %v", err)
	}
	if gen1 == "" {
		t.Fatal("expected non-empty generation")
	}

	if err := s1.Close(); err != nil {
		t.Fatalf("Close s1: %v", err)
	}

	// Reopen existing DB with a different explicit name; metadata must stay unchanged.
	s2, err := Open(dbPath, OpenOptions{Name: "ignored-name", CreateIfMissing: false})
	if err != nil {
		t.Fatalf("Open reopen: %v", err)
	}
	defer s2.Close()

	p2 := s2.Project()
	if p2 != p1 {
		t.Fatalf("reopened project = %+v, want %+v", p2, p1)
	}
	if err := s2.Read(context.Background(), func(tx core.ReadTx) error {
		m, err := tx.Meta()
		if err != nil {
			return err
		}
		if m.Generation != gen1 {
			return fmt.Errorf("generation changed on reopen: %q -> %q", gen1, m.Generation)
		}
		return nil
	}); err != nil {
		t.Fatalf("read reopened meta: %v", err)
	}
}

func TestOpenPathsWithSpacesAndSpecialChars(t *testing.T) {
	dirName := "my project #1 50%?"
	if runtime.GOOS == "windows" {
		dirName = "my project #1 50%"
	}
	dir := filepath.Join(t.TempDir(), dirName)
	dbPath := filepath.Join(dir, "board v1.db")

	s, err := Open(dbPath, OpenOptions{Name: "special", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open(%q): %v", dbPath, err)
	}
	defer s.Close()

	ctx := context.Background()
	if err := s.Write(ctx, func(tx core.WriteTx) error {
		id, _, err := tx.NextPostID()
		if err != nil {
			return err
		}
		return tx.InsertPost(core.Post{
			ID:        id,
			Author:    "alice",
			CreatedAt: "2026-12-24T10:00:00Z",
			Title:     "Path check",
			Kind:      core.KindNote,
			Track:     core.DefaultTrack,
			Body:      "Works with spaces and URL delimiters.",
			RootID:    id,
			CurrentID: id,
			Version:   1,
		})
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		p, ok, err := tx.GetPost("P0001")
		if err != nil || !ok {
			return fmt.Errorf("GetPost ok=%v err=%v", ok, err)
		}
		if p.Title != "Path check" {
			return fmt.Errorf("unexpected title %q", p.Title)
		}
		return nil
	}); err != nil {
		t.Fatalf("Read: %v", err)
	}

	backupPath := filepath.Join(dir, "backup #1 100%.db")
	if err := s.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup(%q): %v", backupPath, err)
	}
}

func TestDeriveProjectNameDefault(t *testing.T) {
	if got := deriveProjectName("/tmp/.db", ""); got != "default" {
		t.Fatalf("deriveProjectName(.db) = %q, want default", got)
	}
	if got := deriveProjectName("/tmp/foo.db", "  custom  "); got != "custom" {
		t.Fatalf("deriveProjectName explicit = %q, want custom", got)
	}
}

func TestWriteRollbackOnError(t *testing.T) {
	s := openTestStore(t, "rollback")
	ctx := context.Background()
	sentinel := errors.New("abort write")

	err := s.Write(ctx, func(tx core.WriteTx) error {
		id, _, err := tx.NextPostID()
		if err != nil {
			return err
		}
		if err := tx.InsertPost(core.Post{
			ID:        id,
			Author:    "bob",
			CreatedAt: "2026-12-24T10:00:00Z",
			Title:     "Rolled back",
			Kind:      core.KindNote,
			Track:     core.DefaultTrack,
			Body:      "Should not persist",
			RootID:    id,
			CurrentID: id,
			Version:   1,
		}); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(core.Event{
			Op:        core.OpPost,
			Actor:     "bob",
			Target:    id,
			CreatedAt: "2026-12-24T10:00:00Z",
		}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Write err = %v, want sentinel", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		m, err := tx.Meta()
		if err != nil {
			return err
		}
		if m.NextPostSeq != 1 {
			return fmt.Errorf("NextPostSeq = %d, want 1", m.NextPostSeq)
		}
		_, ok, err := tx.GetPost("P0001")
		if err != nil || ok {
			return fmt.Errorf("post should not exist: ok=%v err=%v", ok, err)
		}
		latest, err := tx.LatestEventSeq()
		if err != nil || latest != 0 {
			return fmt.Errorf("latest event seq = %d, err = %v", latest, err)
		}
		posts, total, err := tx.SearchPosts("Rolled", "", true, 10, 0)
		if err != nil || total != 0 || len(posts) != 0 {
			return fmt.Errorf("FTS should be empty: total=%d len=%d err=%v", total, len(posts), err)
		}
		return nil
	}); err != nil {
		t.Fatalf("Read after rollback: %v", err)
	}
}

func TestSupersedeChainAndRelations(t *testing.T) {
	s := openTestStore(t, "lineage")
	ctx := context.Background()

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		p1, _, _ := tx.NextPostID()
		p2, _, _ := tx.NextPostID()
		p3, _, _ := tx.NextPostID()
		replyID, _, _ := tx.NextPostID()

		insert := func(p core.Post) error {
			return tx.InsertPost(p)
		}
		if err := insert(core.Post{
			ID: p1, Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
			Title: "v1", Kind: core.KindProposal, Track: "plan", Body: "initial",
			RootID: p1, CurrentID: p1, Version: 1,
		}); err != nil {
			return err
		}
		if err := insert(core.Post{
			ID: p2, Author: "alice", CreatedAt: "2026-12-24T10:01:00Z",
			Title: "v2", Kind: core.KindProposal, Track: "plan", Body: "second",
			Supersedes: p1, RootID: p1, CurrentID: p2, Version: 1,
		}); err != nil {
			return err
		}
		if err := tx.UpdatePostSupersede(p1, p1, p2); err != nil {
			return err
		}
		if err := insert(core.Post{
			ID: p3, Author: "alice", CreatedAt: "2026-12-24T10:02:00Z",
			Title: "v3", Kind: core.KindProposal, Track: "plan", Body: "third",
			Supersedes: p2, RootID: p1, CurrentID: p3, Version: 1,
		}); err != nil {
			return err
		}
		if err := tx.UpdatePostSupersede(p2, p1, p3); err != nil {
			return err
		}
		if err := insert(core.Post{
			ID: replyID, Author: "bob", CreatedAt: "2026-12-24T10:03:00Z",
			Title: "reply", Kind: core.KindReview, Track: "plan", Body: "looks good",
			ParentID: p3, Relation: core.RelSupports, RootID: replyID, CurrentID: replyID, Version: 1,
		}); err != nil {
			return err
		}

		// Revise the reply and confirm ReplyCount / Post.Replies do not double-count.
		revReplyID, _, _ := tx.NextPostID()
		if err := insert(core.Post{
			ID: revReplyID, Author: "bob", CreatedAt: "2026-12-24T10:04:00Z",
			Title: "reply v2", Kind: core.KindReview, Track: "plan", Body: "looks even better",
			ParentID: p3, Relation: core.RelSupports, Supersedes: replyID, RootID: replyID, CurrentID: revReplyID, Version: 1,
		}); err != nil {
			return err
		}
		if err := tx.UpdatePostSupersede(replyID, replyID, revReplyID); err != nil {
			return err
		}

		// Insert relations including a duplicate (must be ignored idempotently).
		rels := []core.Relation{
			{FromID: p2, ToID: p1, Kind: core.RelSupersedes, CreatedAt: "2026-12-24T10:01:00Z"},
			{FromID: p3, ToID: p2, Kind: core.RelSupersedes, CreatedAt: "2026-12-24T10:02:00Z"},
			{FromID: p3, ToID: p2, Kind: core.RelSupersedes, CreatedAt: "2026-12-24T10:02:00Z"},
			{FromID: replyID, ToID: p3, Kind: core.RelSupports, CreatedAt: "2026-12-24T10:03:00Z"},
		}
		for _, rel := range rels {
			if err := tx.InsertRelation(rel); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		lineage, err := tx.ListLineage("P0001")
		if err != nil {
			return err
		}
		if len(lineage) != 3 {
			return fmt.Errorf("lineage len = %d, want 3", len(lineage))
		}
		wantSup := []string{"P0002", "P0003", ""}
		for i, p := range lineage {
			if p.SupersededBy != wantSup[i] {
				return fmt.Errorf("%s SupersededBy = %q, want %q", p.ID, p.SupersededBy, wantSup[i])
			}
			if p.CurrentID != "P0003" {
				return fmt.Errorf("%s CurrentID = %q, want P0003", p.ID, p.CurrentID)
			}
		}

		active, total, err := tx.ListPosts(core.PostQuery{Track: "plan", IncludeHistory: false})
		if err != nil {
			return err
		}
		if total != 2 || len(active) != 2 {
			return fmt.Errorf("active posts = %d (total %d), want 2", len(active), total)
		}

		all, total, err := tx.ListPosts(core.PostQuery{Track: "plan", IncludeHistory: true})
		if err != nil {
			return err
		}
		if total != 5 || len(all) != 5 {
			return fmt.Errorf("all posts = %d (total %d), want 5", len(all), total)
		}

		n, err := tx.ReplyCount("P0003")
		if err != nil || n != 1 {
			return fmt.Errorf("ReplyCount(P0003) = %d, err = %v", n, err)
		}
		p3, ok, err := tx.GetPost("P0003")
		if err != nil || !ok || p3.Replies != 1 {
			return fmt.Errorf("GetPost(P0003).Replies = %d, ok=%v err=%v", p3.Replies, ok, err)
		}
		replies, err := tx.ListReplies("P0003", true, 10)
		if err != nil || len(replies) != 2 || replies[0].ID != "P0004" || replies[1].ID != "P0005" {
			return fmt.Errorf("ListReplies(P0003, includeHistory=true) = %+v, err = %v", replies, err)
		}
		activeReplies, err := tx.ListReplies("P0003", false, 10)
		if err != nil || len(activeReplies) != 1 || activeReplies[0].ID != "P0005" {
			return fmt.Errorf("ListReplies(P0003, includeHistory=false) = %+v, err = %v", activeReplies, err)
		}

		// P0003 has both an incoming (P0004 -> P0003) and outgoing (P0003 -> P0002) relation.
		rels, err := tx.ListRelations("P0003")
		if err != nil {
			return err
		}
		if len(rels) != 2 {
			return fmt.Errorf("ListRelations(P0003) len = %d, want 2: %+v", len(rels), rels)
		}
		if rels[0].FromID != "P0003" || rels[0].ToID != "P0002" {
			return fmt.Errorf("rels[0] = %+v, want P0003->P0002", rels[0])
		}
		if rels[1].FromID != "P0004" || rels[1].ToID != "P0003" {
			return fmt.Errorf("rels[1] = %+v, want P0004->P0003", rels[1])
		}
		return nil
	}); err != nil {
		t.Fatalf("Read: %v", err)
	}
}

func TestItemsTracksEventsReceiptsAndConsumers(t *testing.T) {
	s := openTestStore(t, "workflow")
	ctx := context.Background()

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		pid, _, _ := tx.NextPostID()
		if err := tx.InsertPost(core.Post{
			ID: pid, Author: "human", CreatedAt: "2026-12-24T10:00:00Z",
			Title: "Check", Kind: core.KindReview, Track: "alpha", Body: "body",
			RootID: pid, CurrentID: pid, Version: 1,
		}); err != nil {
			return err
		}
		if err := tx.UpsertTrack(core.Track{Name: "alpha", Headline: "Alpha", NextStep: "Verify", State: "active"}); err != nil {
			return err
		}
		// EnsureTrack must not overwrite existing metadata.
		if err := tx.EnsureTrack("alpha"); err != nil {
			return err
		}
		// EnsureTrack creates a missing track with empty defaults.
		if err := tx.EnsureTrack("ensured-track"); err != nil {
			return err
		}
		if err := tx.UpsertTrack(core.Track{Name: "empty-track", Headline: "Empty"}); err != nil {
			return err
		}

		i1, _, _ := tx.NextItemID()
		item1 := core.Item{
			ID: i1, PostID: pid, Author: "human", CreatedAt: "2026-12-24T10:00:00Z", UpdatedAt: "2026-12-24T10:00:00Z",
			Track: "alpha", Kind: core.ItemAction, Body: "Check timing",
			Recipient: "agent", Status: core.StatusOpen, Version: 1,
		}
		if err := tx.InsertItem(item1); err != nil {
			return err
		}
		item1.Claimant = "agent"
		item1.Status = core.StatusResponded
		item1.ResponseID = pid
		item1.ResponseIDs = []string{pid}
		item1.Implemented = true
		item1.ImplementedBy = "agent"
		item1.ImplementedAt = "2026-12-24T10:05:00Z"
		item1.Verified = true
		item1.EvidenceID = pid
		item1.EvidenceIDs = []string{pid}
		item1.VerifiedBy = "human"
		item1.VerifiedAt = "2026-12-24T10:06:00Z"
		item1.Version = 2
		if err := tx.UpdateItem(item1); err != nil {
			return err
		}

		i2, _, _ := tx.NextItemID()
		if err := tx.InsertItem(core.Item{
			ID: i2, PostID: pid, Author: "human", CreatedAt: "2026-12-24T10:01:00Z", UpdatedAt: "2026-12-24T10:02:00Z",
			Track: "beta", Kind: core.ItemQuestion, Body: "Done question",
			Status: core.StatusResolved, Disposition: core.DispositionAccept, ResolvedBy: "human", ResolvedAt: "2026-12-24T10:02:00Z",
			Version: 1,
		}); err != nil {
			return err
		}

		seq1, err := tx.AppendEvent(core.Event{Op: core.OpPost, Actor: "human", Target: pid, TargetVersion: 1, CreatedAt: "2026-12-24T10:00:00Z"})
		if err != nil {
			return err
		}
		seq2, err := tx.AppendEvent(core.Event{Op: core.OpAsk, Actor: "human", Target: i1, TargetVersion: 1, CreatedAt: "2026-12-24T10:00:30Z"})
		if err != nil {
			return err
		}
		if seq2 != seq1+1 {
			return fmt.Errorf("non-monotonic seq: %d -> %d", seq1, seq2)
		}

		if err := tx.SaveReceipt(core.Receipt{
			ProjectID: s.Project().ID, Identity: "local", RequestID: "req-1",
			RequestHash: "hash-1", ResultJSON: []byte(`{"ok":true}`), CreatedAt: "2026-12-24T10:00:00Z",
		}); err != nil {
			return err
		}
		rc, ok, err := tx.GetReceipt(s.Project().ID, "local", "req-1")
		if err != nil || !ok || string(rc.ResultJSON) != `{"ok":true}` {
			return fmt.Errorf("GetReceipt = %+v ok=%v err=%v", rc, ok, err)
		}

		return tx.SaveConsumerAck(core.ConsumerState{
			ConsumerKey: "cli-default", FilterHash: "all", Generation: "gen-1", AckedSeq: seq1, UpdatedAt: "2026-12-24T10:01:00Z",
		})
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		it, ok, err := tx.GetItem("I001")
		if err != nil || !ok {
			return fmt.Errorf("GetItem ok=%v err=%v", ok, err)
		}
		if !it.Implemented || !it.Verified || it.Status != core.StatusResponded || it.Version != 2 {
			return fmt.Errorf("unexpected item state: %+v", it)
		}
		if len(it.ResponseIDs) != 1 || len(it.EvidenceIDs) != 1 {
			return fmt.Errorf("unexpected ID slices: %+v", it)
		}

		openItems, total, err := tx.ListItems(core.ItemQuery{OpenOnly: true})
		if err != nil || total != 1 || len(openItems) != 1 || openItems[0].ID != "I001" {
			return fmt.Errorf("ListItems OpenOnly = %+v total=%d err=%v", openItems, total, err)
		}
		unverifiedItems, total, err := tx.ListItems(core.ItemQuery{UnverifiedOnly: true})
		if err != nil || total != 1 || len(unverifiedItems) != 1 || unverifiedItems[0].ID != "I002" {
			return fmt.Errorf("ListItems UnverifiedOnly = %+v total=%d err=%v", unverifiedItems, total, err)
		}

		tracks, err := tx.ListTracks()
		if err != nil {
			return err
		}
		if len(tracks) != 4 {
			return fmt.Errorf("tracks len = %d, want 4: %+v", len(tracks), tracks)
		}
		// Ordered alphabetically: alpha, beta, empty-track, ensured-track
		if tracks[0].Name != "alpha" || tracks[0].Headline != "Alpha" || tracks[0].NextStep != "Verify" || tracks[0].State != "active" || tracks[0].Count != 1 || tracks[0].OpenItems != 1 {
			return fmt.Errorf("unexpected alpha track: %+v", tracks[0])
		}
		if tracks[1].Name != "beta" || tracks[1].Count != 0 || tracks[1].OpenItems != 0 {
			return fmt.Errorf("unexpected beta track: %+v", tracks[1])
		}
		if tracks[2].Name != "empty-track" || tracks[2].Count != 0 || tracks[2].OpenItems != 0 {
			return fmt.Errorf("unexpected empty-track: %+v", tracks[2])
		}
		if tracks[3].Name != "ensured-track" || tracks[3].Headline != "" || tracks[3].Count != 0 || tracks[3].OpenItems != 0 {
			return fmt.Errorf("unexpected ensured-track: %+v", tracks[3])
		}

		evs, latest, err := tx.ListEventsSince(1, 10)
		if err != nil || latest != 2 || len(evs) != 1 || evs[0].Seq != 2 {
			return fmt.Errorf("ListEventsSince = %+v latest=%d err=%v", evs, latest, err)
		}

		ack, ok, err := tx.GetConsumerAck("cli-default", "all")
		if err != nil || !ok || ack.AckedSeq != 1 {
			return fmt.Errorf("GetConsumerAck = %+v ok=%v err=%v", ack, ok, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("Read: %v", err)
	}
}

func TestHybridSearch(t *testing.T) {
	s := openTestStore(t, "search")
	ctx := context.Background()

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		posts := []core.Post{
			{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "第七回合战报", Summary: "对空不足与漏怪", Kind: core.KindEvidence, Track: "combat",
				Body: "R14 Fill phase suffered air leak. go routine tuned.", RootID: "P0001", CurrentID: "P0001",
				Refs: []string{"atlas/r14.log", "rx"}, Version: 1,
			},
			{
				ID: "P0002", Author: "bob", CreatedAt: "2026-12-24T10:01:00Z",
				Title: "引用 P0001 的复盘", Summary: "特殊符号", Kind: core.KindReview, Track: "review",
				Body: "Test literal operators: OR NEAR * (foo)？ and quote \"x\"", RootID: "P0002", CurrentID: "P0002",
				Version: 1,
			},
			{
				ID: "P0003", Author: "alice", CreatedAt: "2026-12-24T10:02:00Z",
				Title: "旧版本", Summary: "对空历史", Kind: core.KindNote, Track: "combat",
				Body: "第七回 superseded draft", SupersededBy: "P0001", RootID: "P0003", CurrentID: "P0001",
				Version: 1,
			},
		}
		for _, p := range posts {
			if err := tx.InsertPost(p); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	cases := []struct {
		name           string
		query          string
		track          string
		includeHistory bool
		wantIDs        []string
	}{
		{name: "empty", query: "   ", wantIDs: nil},
		{name: "quotes only", query: `""`, wantIDs: nil},
		{name: "2-char chinese 对空", query: "对空", wantIDs: []string{"P0001"}},
		{name: "2-char chinese 对空 with history", query: "对空", includeHistory: true, wantIDs: []string{"P0003", "P0001"}},
		{name: "2-char chinese 漏怪", query: "漏怪", wantIDs: []string{"P0001"}},
		{name: "3-char chinese 第七回", query: "第七回", wantIDs: []string{"P0001"}},
		{name: "3-char chinese track filter", query: "第七回", track: "review", wantIDs: nil},
		{name: "ascii Fill", query: "Fill", wantIDs: []string{"P0001"}},
		{name: "ascii lowercase fill", query: "fill", wantIDs: []string{"P0001"}},
		{name: "2-char ascii GO", query: "GO", wantIDs: []string{"P0001"}},
		{name: "exact id lowercase first", query: "p0001", wantIDs: []string{"P0001", "P0002"}},
		{name: "multi-term id match", query: "P0001 对空", wantIDs: []string{"P0001"}},
		{name: "multi-term id match lowercase", query: "p0001 第七回", wantIDs: []string{"P0001"}},
		{name: "ref match", query: "r14.log", wantIDs: []string{"P0001"}},
		{name: "short ref match", query: "rx", wantIDs: []string{"P0001"}},
		{name: "short brackets no refs false match", query: "[]", wantIDs: nil},
		{name: "mixed terms", query: "对空 第七回 Fill", wantIDs: []string{"P0001"}},
		{name: "quoted punctuation", query: `"OR NEAR * (foo)？"`, wantIDs: []string{"P0002"}},
		{name: "unquoted punctuation", query: `OR NEAR * (foo)？`, wantIDs: []string{"P0002"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Read(ctx, func(tx core.ReadTx) error {
				got, total, err := tx.SearchPosts(tc.query, tc.track, tc.includeHistory, 10, 0)
				if err != nil {
					return err
				}
				if total != len(tc.wantIDs) {
					return fmt.Errorf("total = %d, want %d (got %+v)", total, len(tc.wantIDs), got)
				}
				if len(got) != len(tc.wantIDs) {
					return fmt.Errorf("len = %d, want %d", len(got), len(tc.wantIDs))
				}
				for i, wantID := range tc.wantIDs {
					if got[i].ID != wantID {
						return fmt.Errorf("got[%d].ID = %q, want %q", i, got[i].ID, wantID)
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := s.Read(ctx, func(tx core.ReadTx) error {
		if _, _, err := tx.SearchPosts("bad\x00query", "", false, 10, 0); err == nil {
			return errors.New("expected error for search query containing NUL byte")
		}
		many := strings.Repeat("对空 ", maxSearchTerms+20)
		got, total, err := tx.SearchPosts(many, "", false, 10, 0)
		if err != nil {
			return fmt.Errorf("SearchPosts with >%d terms: %w", maxSearchTerms, err)
		}
		if total != 1 || len(got) != 1 || got[0].ID != "P0001" {
			return fmt.Errorf("SearchPosts many terms = %+v total=%d, want [P0001]", got, total)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if terms := splitSearchTerms(strings.Repeat("a ", maxSearchTerms+20)); len(terms) != maxSearchTerms {
		t.Fatalf("splitSearchTerms len = %d, want %d", len(terms), maxSearchTerms)
	}
}

func TestSearchShortTermPerColumn(t *testing.T) {
	t.Run("title to summary boundary", func(t *testing.T) {
		s := openTestStore(t, "short-term-title-summary")
		ctx := context.Background()

		if err := s.Write(ctx, func(tx core.WriteTx) error {
			posts := []core.Post{
				{
					ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
					Title: "LongTitleEnd", Summary: "StartSummary", Kind: core.KindNote, Track: core.DefaultTrack,
					Body: "NoMatchHere", RootID: "P0001", CurrentID: "P0001", Version: 1,
				},
				{
					ID: "P0002", Author: "alice", CreatedAt: "2026-12-24T10:01:00Z",
					Title: "LongTitleEnd", Summary: "StartSummary", Kind: core.KindNote, Track: core.DefaultTrack,
					Body: "contains word next", RootID: "P0002", CurrentID: "P0002", Version: 1,
				},
				{
					ID: "P0003", Author: "alice", CreatedAt: "2026-12-24T10:02:00Z",
					Title: "Lead note", Summary: "CleanSummary", Kind: core.KindNote, Track: core.DefaultTrack,
					Body: "NoMatchHere", RootID: "P0003", CurrentID: "P0003", Version: 1,
				},
			}
			for _, p := range posts {
				if err := tx.InsertPost(p); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("Write: %v", err)
		}

		if err := s.Read(ctx, func(tx core.ReadTx) error {
			got, total, err := tx.SearchPosts(`"d "`, "", false, 10, 0)
			if err != nil {
				return err
			}
			wantIDs := []string{"P0003", "P0002"}
			if total != len(wantIDs) || len(got) != len(wantIDs) {
				return fmt.Errorf(`SearchPosts("d ") = %+v total=%d, want %v`, got, total, wantIDs)
			}
			for i, wantID := range wantIDs {
				if got[i].ID != wantID {
					return fmt.Errorf(`got[%d].ID = %q, want %q`, i, got[i].ID, wantID)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("summary to body boundary", func(t *testing.T) {
		s := openTestStore(t, "short-term-summary-body")
		ctx := context.Background()

		if err := s.Write(ctx, func(tx core.WriteTx) error {
			posts := []core.Post{
				{
					ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
					Title: "Alpha", Summary: "TailZ", Kind: core.KindNote, Track: core.DefaultTrack,
					Body: "HeadQ", RootID: "P0001", CurrentID: "P0001", Version: 1,
				},
				{
					ID: "P0002", Author: "alice", CreatedAt: "2026-12-24T10:01:00Z",
					Title: "Beta", Summary: "Contains z inside", Kind: core.KindNote, Track: core.DefaultTrack,
					Body: "Clean", RootID: "P0002", CurrentID: "P0002", Version: 1,
				},
			}
			for _, p := range posts {
				if err := tx.InsertPost(p); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("Write: %v", err)
		}

		if err := s.Read(ctx, func(tx core.ReadTx) error {
			got, total, err := tx.SearchPosts(`"z "`, "", false, 10, 0)
			if err != nil {
				return err
			}
			if total != 1 || len(got) != 1 || got[0].ID != "P0002" {
				return fmt.Errorf(`SearchPosts("z ") = %+v total=%d, want [P0002]`, got, total)
			}
			got, total, err = tx.SearchPosts(`"zq"`, "", false, 10, 0)
			if err != nil {
				return err
			}
			if total != 0 || len(got) != 0 {
				return fmt.Errorf(`SearchPosts("zq") = %+v total=%d, want []`, got, total)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("cross element refs boundary", func(t *testing.T) {
		s := openTestStore(t, "short-term-refs-boundary")
		ctx := context.Background()

		if err := s.Write(ctx, func(tx core.WriteTx) error {
			return tx.InsertPost(core.Post{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "Alpha", Summary: "Sum", Kind: core.KindNote, Track: core.DefaultTrack,
				Body: "Body", Refs: []string{"ab", "cd"}, RootID: "P0001", CurrentID: "P0001", Version: 1,
			})
		}); err != nil {
			t.Fatalf("Write: %v", err)
		}

		if err := s.Read(ctx, func(tx core.ReadTx) error {
			for _, q := range []string{`"b "`, "bc"} {
				got, total, err := tx.SearchPosts(q, "", false, 10, 0)
				if err != nil {
					return err
				}
				if total != 0 || len(got) != 0 {
					return fmt.Errorf("SearchPosts(%s) = %+v total=%d, want []", q, got, total)
				}
			}
			got, total, err := tx.SearchPosts("ab", "", false, 10, 0)
			if err != nil {
				return err
			}
			if total != 1 || len(got) != 1 || got[0].ID != "P0001" {
				return fmt.Errorf(`SearchPosts("ab") = %+v total=%d, want [P0001]`, got, total)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("short isIDTerm matches exact ID and body substring", func(t *testing.T) {
		s := openTestStore(t, "short-term-is-id")
		ctx := context.Background()

		if err := s.Write(ctx, func(tx core.WriteTx) error {
			posts := []core.Post{
				{
					ID: "P1", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
					Title: "Exact ID target", Summary: "No token", Kind: core.KindNote, Track: core.DefaultTrack,
					Body: "anchor only", RootID: "P1", CurrentID: "P1", Version: 1,
				},
				{
					ID: "P2", Author: "alice", CreatedAt: "2026-12-24T10:01:00Z",
					Title: "Mentions id", Summary: "No token", Kind: core.KindNote, Track: core.DefaultTrack,
					Body: "references p1 anchor", RootID: "P2", CurrentID: "P2", Version: 1,
				},
				{
					ID: "P3", Author: "alice", CreatedAt: "2026-12-24T10:02:00Z",
					Title: "Unrelated", Summary: "No token", Kind: core.KindNote, Track: core.DefaultTrack,
					Body: "anchor without id", RootID: "P3", CurrentID: "P3", Version: 1,
				},
				{
					ID: "P4", Author: "alice", CreatedAt: "2026-12-24T10:03:00Z",
					Title: "Missing keyword", Summary: "No token", Kind: core.KindNote, Track: core.DefaultTrack,
					Body: "mentions p1 alone", RootID: "P4", CurrentID: "P4", Version: 1,
				},
			}
			for _, p := range posts {
				if err := tx.InsertPost(p); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("Write: %v", err)
		}

		if err := s.Read(ctx, func(tx core.ReadTx) error {
			// Multi-term query leaves exactID empty so <3-rune "p1" enters the isIDTerm branch.
			got, total, err := tx.SearchPosts("p1 anchor", "", false, 10, 0)
			if err != nil {
				return err
			}
			wantIDs := []string{"P2", "P1"}
			if total != len(wantIDs) || len(got) != len(wantIDs) {
				return fmt.Errorf(`SearchPosts("p1 anchor") = %+v total=%d, want %v`, got, total, wantIDs)
			}
			for i, wantID := range wantIDs {
				if got[i].ID != wantID {
					return fmt.Errorf(`got[%d].ID = %q, want %q`, i, got[i].ID, wantID)
				}
			}

			got, total, err = tx.SearchPosts("p1", "", false, 10, 0)
			if err != nil {
				return err
			}
			wantExact := []string{"P1", "P4", "P2"}
			if total != len(wantExact) || len(got) != len(wantExact) {
				return fmt.Errorf(`SearchPosts("p1") = %+v total=%d, want %v`, got, total, wantExact)
			}
			for i, wantID := range wantExact {
				if got[i].ID != wantID {
					return fmt.Errorf(`got[%d].ID = %q, want %q`, i, got[i].ID, wantID)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSearchQuotedPhraseDoesNotCrossRefBoundary(t *testing.T) {
	s := openTestStore(t, "quoted-ref-boundary")
	ctx := context.Background()

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		return tx.InsertPost(core.Post{
			ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
			Title: "Unrelated title", Summary: "Nothing here", Kind: core.KindNote, Track: core.DefaultTrack,
			Body: "Generic placeholder text", Refs: []string{"alpha-one", "beta-two"},
			RootID: "P0001", CurrentID: "P0001", Version: 1,
		})
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	cases := []struct {
		name      string
		query     string
		wantTotal int
	}{
		{name: "unquoted_two_refs", query: `alpha-one beta-two`, wantTotal: 1},
		{name: "quoted_first_ref", query: `"alpha-one"`, wantTotal: 1},
		{name: "quoted_second_ref", query: `"beta-two"`, wantTotal: 1},
		{name: "quoted_both_refs", query: `"alpha-one beta-two"`, wantTotal: 0},
		{name: "quoted_space_cross_ref", query: `"one beta"`, wantTotal: 0},
		{name: "quoted_short_cross_ref", query: `"e b"`, wantTotal: 0},
		{name: "quoted_short_within_ref", query: `"ne"`, wantTotal: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Read(ctx, func(tx core.ReadTx) error {
				got, total, err := tx.SearchPosts(tc.query, "", false, 10, 0)
				if err != nil {
					return err
				}
				if total != tc.wantTotal || len(got) != tc.wantTotal {
					return fmt.Errorf("SearchPosts(%q) = %+v total=%d, want total=%d", tc.query, got, total, tc.wantTotal)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}

	t.Run("quoted_newline_cross_ref", func(t *testing.T) {
		if err := s.Read(ctx, func(tx core.ReadTx) error {
			for _, q := range []string{"\"one\nbeta\"", "\"e\nb\""} {
				got, total, err := tx.SearchPosts(q, "", false, 10, 0)
				if err != nil {
					return err
				}
				if total != 0 || len(got) != 0 {
					return fmt.Errorf("SearchPosts(%q) = %+v total=%d, want total=0", q, got, total)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("quoted_newline_within_body", func(t *testing.T) {
		localStore := openTestStore(t, "quoted-newline-body")
		if err := localStore.Write(ctx, func(tx core.WriteTx) error {
			return tx.InsertPost(core.Post{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "Unrelated title", Summary: "Nothing here", Kind: core.KindNote, Track: core.DefaultTrack,
				Body: "prefix one\nbeta suffix", RootID: "P0001", CurrentID: "P0001", Version: 1,
			})
		}); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if err := localStore.Read(ctx, func(tx core.ReadTx) error {
			got, total, err := tx.SearchPosts("\"one\nbeta\"", "", false, 10, 0)
			if err != nil {
				return err
			}
			if total != 1 || len(got) != 1 || got[0].ID != "P0001" {
				return fmt.Errorf("SearchPosts(%q) = %+v total=%d, want [P0001]", "\"one\nbeta\"", got, total)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("quoted_newline_within_single_ref", func(t *testing.T) {
		localStore := openTestStore(t, "quoted-newline-single-ref")
		if err := localStore.Write(ctx, func(tx core.WriteTx) error {
			return tx.InsertPost(core.Post{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "Unrelated title", Summary: "Nothing here", Kind: core.KindNote, Track: core.DefaultTrack,
				Body: "Generic placeholder text", Refs: []string{"one\nbeta"},
				RootID: "P0001", CurrentID: "P0001", Version: 1,
			})
		}); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if err := localStore.Read(ctx, func(tx core.ReadTx) error {
			got, total, err := tx.SearchPosts("\"one\nbeta\"", "", false, 10, 0)
			if err != nil {
				return err
			}
			if total != 1 || len(got) != 1 || got[0].ID != "P0001" {
				return fmt.Errorf("SearchPosts(%q) = %+v total=%d, want [P0001]", "\"one\nbeta\"", got, total)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestConcurrentReadsAndWrites(t *testing.T) {
	s := openTestStore(t, "concurrent")
	ctx := context.Background()

	const writers = 4
	const writesPerWorker = 25
	const readers = 4

	start := make(chan struct{})
	doneWriting := make(chan struct{})
	var writerWG sync.WaitGroup
	var readerWG sync.WaitGroup
	errCh := make(chan error, writers*writesPerWorker+readers*100)

	for w := range writers {
		writerWG.Add(1)
		go func(worker int) {
			defer writerWG.Done()
			<-start
			for i := range writesPerWorker {
				err := s.Write(ctx, func(tx core.WriteTx) error {
					id, _, err := tx.NextPostID()
					if err != nil {
						return err
					}
					if err := tx.InsertPost(core.Post{
						ID:        id,
						Author:    fmt.Sprintf("w%d", worker),
						CreatedAt: "2026-12-24T10:00:00Z",
						Title:     fmt.Sprintf("Post %d-%d", worker, i),
						Kind:      core.KindNote,
						Track:     "bench",
						Body:      fmt.Sprintf("concurrent body %d 对空", i),
						RootID:    id,
						CurrentID: id,
						Version:   1,
					}); err != nil {
						return err
					}
					_, err = tx.AppendEvent(core.Event{
						Op:        core.OpPost,
						Actor:     fmt.Sprintf("w%d", worker),
						Target:    id,
						CreatedAt: "2026-12-24T10:00:00Z",
					})
					return err
				})
				if err != nil {
					errCh <- fmt.Errorf("writer %d iter %d: %w", worker, i, err)
					return
				}
			}
		}(w)
	}

	for r := range readers {
		readerWG.Add(1)
		go func(worker int) {
			defer readerWG.Done()
			<-start
			for {
				select {
				case <-doneWriting:
					return
				default:
				}
				if err := s.Read(ctx, func(tx core.ReadTx) error {
					if _, _, err := tx.ListPosts(core.PostQuery{Limit: 10}); err != nil {
						return err
					}
					if _, _, err := tx.SearchPosts("对空", "", false, 10, 0); err != nil {
						return err
					}
					return nil
				}); err != nil {
					errCh <- fmt.Errorf("reader %d: %w", worker, err)
					return
				}
			}
		}(r)
	}

	close(start)
	writerWG.Wait()
	close(doneWriting)
	readerWG.Wait()
	close(errCh)

	for err := range errCh {
		t.Error(err)
	}

	want := writers * writesPerWorker
	if err := s.Read(ctx, func(tx core.ReadTx) error {
		_, total, err := tx.ListPosts(core.PostQuery{})
		if err != nil {
			return err
		}
		if total != want {
			return fmt.Errorf("total posts = %d, want %d", total, want)
		}
		latest, err := tx.LatestEventSeq()
		if err != nil {
			return err
		}
		if latest != int64(want) {
			return fmt.Errorf("latest event seq = %d, want %d", latest, want)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBackupIntegrityAndNoOverwrite(t *testing.T) {
	s := openTestStore(t, "backup")
	ctx := context.Background()

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		id, _, err := tx.NextPostID()
		if err != nil {
			return err
		}
		return tx.InsertPost(core.Post{
			ID: id, Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
			Title: "Snapshot", Kind: core.KindNote, Track: core.DefaultTrack, Body: "preserved",
			RootID: id, CurrentID: id, Version: 1,
		})
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	dest := filepath.Join(t.TempDir(), "nested", "snapshot.db")
	if err := s.Backup(ctx, dest); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	// Reject overwriting an existing file.
	if err := s.Backup(ctx, dest); err == nil {
		t.Fatal("expected error when backup destination already exists")
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(dest)
		if err != nil {
			t.Fatalf("stat backup: %v", err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("backup mode = %o, want 0600", got)
		}
	}

	// Verify failed VACUUM INTO removes any partial destination file.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	failDest := filepath.Join(t.TempDir(), "aborted.db")
	if err := s.Backup(canceledCtx, failDest); err == nil {
		t.Fatal("expected error when backup context is canceled")
	}
	if _, err := os.Stat(failDest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed backup should not leave partial file, stat err = %v", err)
	}

	cp, err := sql.Open("sqlite", buildDSN(dest, url.Values{"mode": {"ro"}, "_pragma": {"query_only(1)"}}))
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer cp.Close()

	var ok string
	if err := cp.QueryRow("PRAGMA integrity_check").Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity_check = %q, err = %v", ok, err)
	}
	var count int
	if err := cp.QueryRow("SELECT count(*) FROM posts").Scan(&count); err != nil || count != 1 {
		t.Fatalf("posts count = %d, err = %v", count, err)
	}
}

func TestListTracksEdgeCases(t *testing.T) {
	s := openTestStore(t, "tracks-edge")
	ctx := context.Background()

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		if err := tx.UpsertTrack(core.Track{Name: "meta-only", Headline: "Meta", State: "idle"}); err != nil {
			return err
		}
		posts := []core.Post{
			{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "Superseded only", Kind: core.KindNote, Track: "posts-all-superseded",
				Body: "old", SupersededBy: "P0002", RootID: "P0001", CurrentID: "P0002", Version: 1,
			},
			{
				ID: "P0002", Author: "alice", CreatedAt: "2026-12-24T10:01:00Z",
				Title: "Active post", Kind: core.KindNote, Track: "posts-mixed",
				Body: "current", RootID: "P0002", CurrentID: "P0002", Version: 1,
			},
			{
				ID: "P0003", Author: "alice", CreatedAt: "2026-12-24T10:02:00Z",
				Title: "Superseded sibling", Kind: core.KindNote, Track: "posts-mixed",
				Body: "old", SupersededBy: "P0002", RootID: "P0003", CurrentID: "P0002", Version: 1,
			},
			{
				ID: "P0004", Author: "alice", CreatedAt: "2026-12-24T10:03:00Z",
				Title: "Empty track post", Kind: core.KindNote, Track: "",
				Body: "ignored", RootID: "P0004", CurrentID: "P0004", Version: 1,
			},
		}
		for _, p := range posts {
			if err := tx.InsertPost(p); err != nil {
				return err
			}
		}
		items := []core.Item{
			{
				ID: "I001", PostID: "P0002", Author: "bob",
				CreatedAt: "2026-12-24T10:04:00Z", UpdatedAt: "2026-12-24T10:04:00Z",
				Track: "items-all-resolved", Kind: core.ItemQuestion, Body: "done",
				Status: core.StatusResolved, Version: 1,
			},
			{
				ID: "I002", PostID: "P0002", Author: "bob",
				CreatedAt: "2026-12-24T10:05:00Z", UpdatedAt: "2026-12-24T10:05:00Z",
				Track: "items-mixed", Kind: core.ItemQuestion, Body: "open",
				Status: core.StatusOpen, Version: 1,
			},
			{
				ID: "I003", PostID: "P0002", Author: "bob",
				CreatedAt: "2026-12-24T10:06:00Z", UpdatedAt: "2026-12-24T10:06:00Z",
				Track: "items-mixed", Kind: core.ItemQuestion, Body: "done",
				Status: core.StatusResolved, Version: 1,
			},
			{
				ID: "I004", PostID: "P0002", Author: "bob",
				CreatedAt: "2026-12-24T10:07:00Z", UpdatedAt: "2026-12-24T10:07:00Z",
				Track: "", Kind: core.ItemQuestion, Body: "ignored",
				Status: core.StatusOpen, Version: 1,
			},
		}
		for _, it := range items {
			if err := tx.InsertItem(it); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		tracks, err := tx.ListTracks()
		if err != nil {
			return err
		}
		want := []core.Track{
			{Name: "items-all-resolved", Count: 0, OpenItems: 0},
			{Name: "items-mixed", Count: 0, OpenItems: 1},
			{Name: "meta-only", Headline: "Meta", State: "idle", Count: 0, OpenItems: 0},
			{Name: "posts-all-superseded", Count: 0, OpenItems: 0},
			{Name: "posts-mixed", Count: 1, OpenItems: 0},
		}
		if len(tracks) != len(want) {
			return fmt.Errorf("tracks len = %d, want %d: %+v", len(tracks), len(want), tracks)
		}
		for i := range want {
			if tracks[i] != want[i] {
				return fmt.Errorf("tracks[%d] = %+v, want %+v", i, tracks[i], want[i])
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Read: %v", err)
	}
}

func TestUpsertTrackEmptyAndListTracksIgnoresBlankRow(t *testing.T) {
	s := openTestStore(t, "tracks-blank")
	ctx := context.Background()

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		if err := tx.EnsureTrack(""); err == nil {
			return errors.New("expected error for EnsureTrack(\"\")")
		}
		if err := tx.UpsertTrack(core.Track{Name: ""}); err == nil {
			return errors.New("expected error for UpsertTrack(\"\")")
		}
		if err := tx.UpsertTrack(core.Track{Name: "   \t  "}); err == nil {
			return errors.New("expected error for whitespace UpsertTrack")
		}
		return tx.UpsertTrack(core.Track{Name: "valid", Headline: "Valid"})
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	// Simulate a hand-edited DB containing a blank track row.
	if _, err := s.writer.Exec(`INSERT INTO tracks (name, headline) VALUES ('', 'ghost')`); err != nil {
		t.Fatalf("insert blank track row: %v", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		tracks, err := tx.ListTracks()
		if err != nil {
			return err
		}
		if len(tracks) != 1 || tracks[0].Name != "valid" {
			return fmt.Errorf("ListTracks() = %+v, want only [valid]", tracks)
		}
		return nil
	}); err != nil {
		t.Fatalf("Read: %v", err)
	}
}

func TestListPostsAndItemsFilters(t *testing.T) {
	s := openTestStore(t, "filters")
	ctx := context.Background()

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		posts := []core.Post{
			{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "One", Kind: core.KindProposal, Track: "t1", Body: "b1",
				RootID: "P0001", CurrentID: "P0001", Version: 1,
			},
			{
				ID: "P0002", Author: "bob", CreatedAt: "2026-12-24T10:01:00Z",
				Title: "Two", Kind: core.KindReview, Track: "t1", Body: "b2",
				RootID: "P0002", CurrentID: "P0002", Version: 1,
			},
			{
				ID: "P0003", Author: "alice", CreatedAt: "2026-12-24T10:02:00Z",
				Title: "Three", Kind: core.KindNote, Track: "t2", Body: "b3",
				RootID: "P0003", CurrentID: "P0003", Version: 1,
			},
		}
		for _, p := range posts {
			if err := tx.InsertPost(p); err != nil {
				return err
			}
		}

		items := []core.Item{
			{
				ID: "I001", PostID: "P0001", Author: "alice",
				CreatedAt: "2026-12-24T10:00:00Z", UpdatedAt: "2026-12-24T10:00:00Z",
				Track: "t1", Kind: core.ItemAction, Body: "a1",
				Recipient: "bob", Claimant: "bob", Status: core.StatusOpen, Version: 1,
			},
			{
				ID: "I002", PostID: "P0002", Author: "bob",
				CreatedAt: "2026-12-24T10:01:00Z", UpdatedAt: "2026-12-24T10:01:00Z",
				Track: "t2", Kind: core.ItemQuestion, Body: "q1",
				Recipient: "carol", Claimant: "carol", Status: core.StatusResponded, Version: 1,
			},
			{
				ID: "I003", PostID: "P0002", Author: "carol",
				CreatedAt: "2026-12-24T10:02:00Z", UpdatedAt: "2026-12-24T10:02:00Z",
				Track: "t2", Kind: core.ItemReview, Body: "r1",
				Recipient: "alice", Claimant: "alice", Status: core.StatusResolved, Version: 1,
			},
		}
		for _, it := range items {
			if err := tx.InsertItem(it); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		// ListPosts filters: Kind, Author, Offset (without and with Limit).
		posts, total, err := tx.ListPosts(core.PostQuery{Kind: core.KindReview})
		if err != nil || total != 1 || len(posts) != 1 || posts[0].ID != "P0002" {
			return fmt.Errorf("ListPosts(Kind) = %+v total=%d err=%v", posts, total, err)
		}
		posts, total, err = tx.ListPosts(core.PostQuery{Author: "alice"})
		if err != nil || total != 2 || len(posts) != 2 || posts[0].ID != "P0003" || posts[1].ID != "P0001" {
			return fmt.Errorf("ListPosts(Author) = %+v total=%d err=%v", posts, total, err)
		}
		posts, total, err = tx.ListPosts(core.PostQuery{Offset: 1})
		if err != nil || total != 3 || len(posts) != 2 || posts[0].ID != "P0002" || posts[1].ID != "P0001" {
			return fmt.Errorf("ListPosts(Offset=1) = %+v total=%d err=%v", posts, total, err)
		}
		posts, total, err = tx.ListPosts(core.PostQuery{Limit: 1, Offset: 1})
		if err != nil || total != 3 || len(posts) != 1 || posts[0].ID != "P0002" {
			return fmt.Errorf("ListPosts(Limit=1,Offset=1) = %+v total=%d err=%v", posts, total, err)
		}

		// ListItems filters: PostID, Track, Status, Recipient, Claimant, Author, Offset.
		cases := []struct {
			name   string
			q      core.ItemQuery
			wantID string
			wantN  int
			wantT  int
		}{
			{name: "PostID", q: core.ItemQuery{PostID: "P0001"}, wantID: "I001", wantN: 1, wantT: 1},
			{name: "Track", q: core.ItemQuery{Track: "t1"}, wantID: "I001", wantN: 1, wantT: 1},
			{name: "Status", q: core.ItemQuery{Status: core.StatusResponded}, wantID: "I002", wantN: 1, wantT: 1},
			{name: "Recipient", q: core.ItemQuery{Recipient: "alice"}, wantID: "I003", wantN: 1, wantT: 1},
			{name: "Claimant", q: core.ItemQuery{Claimant: "carol"}, wantID: "I002", wantN: 1, wantT: 1},
			{name: "Author", q: core.ItemQuery{Author: "carol"}, wantID: "I003", wantN: 1, wantT: 1},
			{name: "OffsetOnly", q: core.ItemQuery{Offset: 2}, wantID: "I003", wantN: 1, wantT: 3},
			{name: "LimitOffset", q: core.ItemQuery{Limit: 1, Offset: 1}, wantID: "I002", wantN: 1, wantT: 3},
		}
		for _, tc := range cases {
			items, itTotal, err := tx.ListItems(tc.q)
			if err != nil || itTotal != tc.wantT || len(items) != tc.wantN || items[0].ID != tc.wantID {
				return fmt.Errorf("ListItems(%s) = %+v total=%d err=%v, want ID=%s len=%d total=%d",
					tc.name, items, itTotal, err, tc.wantID, tc.wantN, tc.wantT)
			}
		}

		// Missing lookups return ok=false with nil error.
		if _, ok, err := tx.GetPost("P9999"); err != nil || ok {
			return fmt.Errorf("GetPost(missing) ok=%v err=%v", ok, err)
		}
		if _, ok, err := tx.GetItem("I999"); err != nil || ok {
			return fmt.Errorf("GetItem(missing) ok=%v err=%v", ok, err)
		}
		if _, ok, err := tx.GetConsumerAck("missing", "all"); err != nil || ok {
			return fmt.Errorf("GetConsumerAck(missing) ok=%v err=%v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("Read: %v", err)
	}
}

func TestBackupInvalidPaths(t *testing.T) {
	s := openTestStore(t, "backup-invalid")
	ctx := context.Background()

	if err := s.Backup(ctx, ""); err == nil {
		t.Fatal("expected error for empty backup path")
	}
	if err := s.Backup(ctx, "   "); err == nil {
		t.Fatal("expected error for whitespace backup path")
	}

	// Using a regular file as a parent directory fails MkdirAll.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	if err := s.Backup(ctx, filepath.Join(blocker, "snap.db")); err == nil {
		t.Fatal("expected error when backup parent is a regular file")
	}
}

func TestStoreEdgeCasesAndNilContext(t *testing.T) {
	// Open fails when parent directory is a regular file.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := Open(filepath.Join(blocker, "db.sqlite"), OpenOptions{CreateIfMissing: true}); err == nil {
		t.Fatal("expected error when store parent is a regular file")
	}

	// Open fails on a corrupt existing file.
	corrupt := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(corrupt, []byte("not sqlite"), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	if _, err := Open(corrupt, OpenOptions{CreateIfMissing: false}); err == nil {
		t.Fatal("expected error opening corrupt database file")
	}

	s := openTestStore(t, "edge")
	// Nil contexts default cleanly to context.Background().
	if err := s.Write(nil, func(tx core.WriteTx) error { //nolint:staticcheck // testing nil ctx fallback
		if err := tx.UpdatePostSupersede("P9999", "P9999", "P0001"); err == nil {
			return errors.New("expected error updating missing post supersede")
		}
		if err := tx.UpdateItem(core.Item{ID: "I999"}); err == nil {
			return errors.New("expected error updating missing item")
		}
		if _, ok, err := tx.GetReceipt(s.Project().ID, "local", "missing"); err != nil || ok {
			return fmt.Errorf("GetReceipt(missing) ok=%v err=%v", ok, err)
		}
		// Default Version <= 0 is normalized to 1 on insert.
		if err := tx.InsertPost(core.Post{
			ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
			Title: "Default version", Kind: core.KindNote, Track: core.DefaultTrack,
			Body: "body", RootID: "P0001", CurrentID: "P0001", Version: 0,
		}); err != nil {
			return err
		}
		return tx.InsertItem(core.Item{
			ID: "I001", PostID: "P0001", Author: "alice",
			CreatedAt: "2026-12-24T10:00:00Z", UpdatedAt: "2026-12-24T10:00:00Z",
			Track: core.DefaultTrack, Kind: core.ItemAction, Body: "b",
			Status: core.StatusOpen, Version: 0,
		})
	}); err != nil {
		t.Fatalf("Write(nil): %v", err)
	}

	if err := s.Read(nil, func(tx core.ReadTx) error { //nolint:staticcheck // testing nil ctx fallback
		p, ok, err := tx.GetPost("P0001")
		if err != nil || !ok || p.Version != 1 {
			return fmt.Errorf("GetPost default version = %+v ok=%v err=%v", p, ok, err)
		}
		it, ok, err := tx.GetItem("I001")
		if err != nil || !ok || it.Version != 1 {
			return fmt.Errorf("GetItem default version = %+v ok=%v err=%v", it, ok, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("Read(nil): %v", err)
	}

	snap := filepath.Join(t.TempDir(), "nil-ctx-backup.db")
	if err := s.Backup(nil, snap); err != nil { //nolint:staticcheck // testing nil ctx fallback
		t.Fatalf("Backup(nil): %v", err)
	}

	// decodeStringSlice edge cases.
	for _, empty := range []string{"", "[]", "null"} {
		got, err := decodeStringSlice(empty)
		if err != nil || got != nil {
			t.Fatalf("decodeStringSlice(%q) = %v, %v; want nil, nil", empty, got, err)
		}
	}
	if _, err := decodeStringSlice("{bad-json"); err == nil {
		t.Fatal("expected error for invalid JSON in decodeStringSlice")
	}
}

func TestBackupRefusesDanglingSymlinkAndPreservesExisting(t *testing.T) {
	s := openTestStore(t, "backup-noclobber")
	ctx := context.Background()
	dir := t.TempDir()

	// Existing regular file must not be overwritten or deleted.
	existing := filepath.Join(dir, "existing.db")
	sentinel := []byte("keep-me")
	if err := os.WriteFile(existing, sentinel, 0o600); err != nil {
		t.Fatalf("write existing: %v", err)
	}
	if err := s.Backup(ctx, existing); err == nil {
		t.Fatal("expected Backup to refuse existing file")
	}
	got, err := os.ReadFile(existing)
	if err != nil || string(got) != string(sentinel) {
		t.Fatalf("existing file mutated: %q, err=%v", got, err)
	}

	// Dangling symlink must be refused without creating its target.
	target := filepath.Join(dir, "missing-target.db")
	link := filepath.Join(dir, "dangling.db")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := s.Backup(ctx, link); err == nil {
		t.Fatal("expected Backup to refuse dangling symlink")
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dangling symlink target should not exist, err=%v", err)
	}
}

func TestInspectWithOptionsNoImmutable(t *testing.T) {
	s := openTestStore(t, "inspect-live")
	ctx := context.Background()
	dbPath := s.path

	// Inspecting a live store with AllowImmutable:false succeeds cleanly even
	// after checkpointing removes any uncheckpointed WAL pages.
	if _, err := s.writer.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	rep, err := InspectWithOptions(ctx, dbPath, InspectOptions{AllowImmutable: false})
	if err != nil {
		t.Fatalf("InspectWithOptions(AllowImmutable:false): %v", err)
	}
	if !rep.OK {
		t.Fatalf("expected healthy report, got %+v", rep)
	}
}

func TestSearchLongTermNoFTS5Blowup(t *testing.T) {
	s := openTestStore(t, "long-term-search")
	ctx := context.Background()

	// Build a 200-rune mixed Chinese/English phrase.
	const unit = "检索长词Alphaβ" // 10 runes
	phrase := strings.Repeat(unit, 20)
	if got := utf8.RuneCountInString(phrase); got != 200 {
		t.Fatalf("fixture phrase rune count = %d, want 200", got)
	}
	// Share the first 80 runes (> maxFTS5TermRunes) with the target post, but differ at the end.
	mismatchPhrase := strings.Repeat(unit, 8) + strings.Repeat("不同后缀Omegaγ", 12)
	if got := utf8.RuneCountInString(mismatchPhrase); got != 200 {
		t.Fatalf("mismatch phrase rune count = %d, want 200", got)
	}

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		posts := []core.Post{
			{
				ID:        "P0001",
				Author:    "alice",
				CreatedAt: "2026-12-24T10:00:00Z",
				Title:     "Long phrase target",
				Summary:   "mixed CJK and ASCII",
				Kind:      core.KindNote,
				Track:     core.DefaultTrack,
				Body:      "prefix " + phrase + " suffix",
				RootID:    "P0001",
				CurrentID: "P0001",
				Version:   1,
			},
			{
				ID:        "P0002",
				Author:    "alice",
				CreatedAt: "2026-12-24T10:01:00Z",
				Title:     "Unicode folding target",
				Summary:   "üb пр",
				Kind:      core.KindNote,
				Track:     core.DefaultTrack,
				Body:      strings.Repeat("ä", 65) + " " + strings.Repeat("检索长词Alphaβ", 8),
				RootID:    "P0002",
				CurrentID: "P0002",
				Version:   1,
			},
			{
				ID:        "P0003",
				Author:    "alice",
				CreatedAt: "2026-12-24T10:02:00Z",
				Title:     "Repeated a stress target",
				Summary:   "dedup and prefix check",
				Kind:      core.KindNote,
				Track:     core.DefaultTrack,
				Body:      strings.Repeat("a", 20*1024),
				RootID:    "P0003",
				CurrentID: "P0003",
				Version:   1,
			},
		}
		for _, p := range posts {
			if err := tx.InsertPost(p); err != nil {
				return err
			}
		}
		// Seed 5 posts sharing a common pagination token.
		for i := 1; i <= 5; i++ {
			id := fmt.Sprintf("P%04d", 10+i)
			if err := tx.InsertPost(core.Post{
				ID:        id,
				Author:    "bob",
				CreatedAt: fmt.Sprintf("2026-12-24T10:1%d:00Z", i),
				Title:     fmt.Sprintf("Pagination item %d", i),
				Summary:   "pagewindowtoken",
				Kind:      core.KindNote,
				Track:     core.DefaultTrack,
				Body:      "window count check",
				RootID:    id,
				CurrentID: id,
				Version:   1,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed post: %v", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		// 1. Queries exceeding maxSearchQueryBytes are rejected explicitly.
		if _, _, err := tx.SearchPosts(strings.Repeat("a", maxSearchQueryBytes+1), "", false, 10, 0); err == nil {
			t.Fatalf("expected error for query exceeding %d bytes, got nil", maxSearchQueryBytes)
		}

		// 2. Invalid UTF-8 queries are rejected explicitly.
		for _, bad := range []string{"\xff", strings.Repeat("\xff", 65)} {
			if _, _, err := tx.SearchPosts(bad, "", false, 10, 0); err == nil {
				t.Fatalf("expected error for invalid UTF-8 query %q, got nil", bad)
			}
		}

		// 3. Exact 200-rune mixed Chinese/English quoted phrase matches target post.
		posts, total, err := tx.SearchPosts(`"`+phrase+`"`, "", false, 10, 0)
		if err != nil {
			t.Fatalf("exact long phrase SearchPosts error: %v", err)
		}
		if total != 1 || len(posts) != 1 || posts[0].ID != "P0001" {
			t.Fatalf("exact long phrase got total=%d posts=%+v, want [P0001]", total, posts)
		}

		// 4. 200-rune query sharing the first 80 runes but differing at the end returns 0 matches.
		posts, total, err = tx.SearchPosts(`"`+mismatchPhrase+`"`, "", false, 10, 0)
		if err != nil {
			t.Fatalf("mismatched long phrase SearchPosts error: %v", err)
		}
		if total != 0 || len(posts) != 0 {
			t.Fatalf("mismatched long phrase got total=%d posts=%+v, want 0 matches", total, posts)
		}

		// 5. Unicode case-folding continuity across <3, 64, and 65+ runes.
		unicodeCases := []struct {
			name    string
			query   string
			wantIDs []string
		}{
			{name: "short German umlaut", query: "ÜB", wantIDs: []string{"P0002"}},
			{name: "short Cyrillic", query: "ПР", wantIDs: []string{"P0002"}},
			{name: "64-rune uppercase A-umlaut", query: strings.Repeat("Ä", 64), wantIDs: []string{"P0002"}},
			{name: "65-rune uppercase A-umlaut", query: strings.Repeat("Ä", 65), wantIDs: []string{"P0002"}},
			{name: "uppercase Greek beta", query: strings.Repeat("检索长词ALPHA\u0392", 8), wantIDs: []string{"P0002", "P0001"}},
		}
		for _, tc := range unicodeCases {
			posts, total, err = tx.SearchPosts(tc.query, "", false, 10, 0)
			if err != nil {
				t.Fatalf("unicode case %s SearchPosts error: %v", tc.name, err)
			}
			if total != len(tc.wantIDs) || len(posts) != len(tc.wantIDs) {
				t.Fatalf("unicode case %s got total=%d posts=%+v, want %v", tc.name, total, posts, tc.wantIDs)
			}
			for i, wantID := range tc.wantIDs {
				if posts[i].ID != wantID {
					t.Fatalf("unicode case %s posts[%d].ID=%s, want %s", tc.name, i, posts[i].ID, wantID)
				}
			}
		}

		// 6. Distinct >64-rune terms sharing the same 64-rune prefix still verify both full terms.
		sharedA := strings.Repeat("a", 65)
		sharedAB := strings.Repeat("a", 65) + "b"
		posts, total, err = tx.SearchPosts(sharedA+" "+sharedAB, "", false, 10, 0)
		if err != nil {
			t.Fatalf("shared-prefix distinct long terms error: %v", err)
		}
		if total != 0 || len(posts) != 0 {
			t.Fatalf("shared-prefix distinct long terms got total=%d posts=%+v, want 0 matches", total, posts)
		}

		// 7. 32 identical 65*'a'+"b" terms mismatch and 32 identical 65*'a' terms match P0003 quickly.
		start := time.Now()
		mismatch32 := strings.TrimSpace(strings.Repeat(sharedAB+" ", maxSearchTerms))
		posts, total, err = tx.SearchPosts(mismatch32, "", false, 10, 0)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("32x repeated 65a+b SearchPosts error: %v", err)
		}
		if total != 0 || len(posts) != 0 {
			t.Fatalf("32x repeated 65a+b got total=%d posts=%+v, want 0 matches", total, posts)
		}
		if elapsed >= 2*time.Second {
			t.Fatalf("32x repeated 65a+b SearchPosts took %v, want < 2s", elapsed)
		}

		start = time.Now()
		match32 := strings.TrimSpace(strings.Repeat(sharedA+" ", maxSearchTerms))
		posts, total, err = tx.SearchPosts(match32, "", false, 10, 0)
		elapsed = time.Since(start)
		if err != nil {
			t.Fatalf("32x repeated 65a SearchPosts error: %v", err)
		}
		if total != 1 || len(posts) != 1 || posts[0].ID != "P0003" {
			t.Fatalf("32x repeated 65a got total=%d posts=%+v, want [P0003]", total, posts)
		}
		if elapsed >= 2*time.Second {
			t.Fatalf("32x repeated 65a SearchPosts took %v, want < 2s", elapsed)
		}

		// 8. Max-length 4,096-byte repeated "a" query finishes quickly with 1 match (P0003).
		start = time.Now()
		posts, total, err = tx.SearchPosts(strings.Repeat("a", maxSearchQueryBytes), "", false, 10, 0)
		elapsed = time.Since(start)
		if err != nil {
			t.Fatalf("4096-byte repeated-a SearchPosts error: %v", err)
		}
		if total != 1 || len(posts) != 1 || posts[0].ID != "P0003" {
			t.Fatalf("4096-byte repeated-a got total=%d posts=%+v, want [P0003]", total, posts)
		}
		if elapsed >= 2*time.Second {
			t.Fatalf("4096-byte repeated-a SearchPosts took %v, want < 2s", elapsed)
		}

		// 9. COUNT(*) OVER() pagination accuracy including offset past end.
		pageCases := []struct {
			offset  int
			wantIDs []string
		}{
			{offset: 0, wantIDs: []string{"P0015", "P0014"}},
			{offset: 2, wantIDs: []string{"P0013", "P0012"}},
			{offset: 4, wantIDs: []string{"P0011"}},
			{offset: 10, wantIDs: nil},
		}
		for _, tc := range pageCases {
			posts, total, err = tx.SearchPosts("pagewindowtoken", "", false, 2, tc.offset)
			if err != nil {
				t.Fatalf("pagination offset=%d error: %v", tc.offset, err)
			}
			if total != 5 {
				t.Fatalf("pagination offset=%d total=%d, want 5", tc.offset, total)
			}
			if len(posts) != len(tc.wantIDs) {
				t.Fatalf("pagination offset=%d len=%d, want %d", tc.offset, len(posts), len(tc.wantIDs))
			}
			for i, wantID := range tc.wantIDs {
				if posts[i].ID != wantID {
					t.Fatalf("pagination offset=%d posts[%d].ID=%s, want %s", tc.offset, i, posts[i].ID, wantID)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSearchOffsetPastEndAndPaginationAccuracy(t *testing.T) {
	s := openTestStore(t, "search-offset-pagination")
	ctx := context.Background()

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		posts := []core.Post{
			{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "对空算法 FillOrder 基线", Summary: "第七回测量与 P0001 对照",
				Kind: core.KindEvidence, Track: "search",
				Body: "FillOrder baseline for 第七回测量 and 对空算法", RootID: "P0001", CurrentID: "P0001", Version: 1,
			},
			{
				ID: "P0002", Author: "bob", CreatedAt: "2026-12-24T10:01:00Z",
				Title: "第七回测量补充", Summary: "引用 P0001 的 FillOrder",
				Kind: core.KindNote, Track: "search",
				Body: "对空算法复核与 FillOrder 参数", RootID: "P0002", CurrentID: "P0002", Version: 1,
			},
			{
				ID: "P0003", Author: "carol", CreatedAt: "2026-12-24T10:02:00Z",
				Title: "收件箱对空算法", Summary: "第七回测量收件记录",
				Kind: core.KindNote, Track: "inbox",
				Body: "FillOrder P0001 inbox copy", RootID: "P0003", CurrentID: "P0003", Version: 1,
			},
			{
				ID: "P0004", Author: "dave", CreatedAt: "2026-12-24T10:03:00Z",
				Title: "收件箱 FillOrder 汇总", Summary: "无测量标签",
				Kind: core.KindReview, Track: "inbox",
				Body: "对空算法参考 P0001", RootID: "P0004", CurrentID: "P0004", Version: 1,
			},
			{
				ID: "P0005", Author: "alice", CreatedAt: "2026-12-24T10:04:00Z",
				Title: "对空算法旧稿", Summary: "第七回测量历史版本",
				Kind: core.KindNote, Track: "search",
				Body: "FillOrder 旧版引用 P0001", SupersededBy: "P0002", RootID: "P0005", CurrentID: "P0002", Version: 1,
			},
		}
		for _, p := range posts {
			if err := tx.InsertPost(p); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	cases := []struct {
		name           string
		query          string
		track          string
		includeHistory bool
		wantIDs        []string
	}{
		{
			name:    "fts5 cjk active all tracks",
			query:   "第七回",
			wantIDs: []string{"P0003", "P0002", "P0001"},
		},
		{
			name:           "fts5 cjk with history all tracks",
			query:          "第七回",
			includeHistory: true,
			wantIDs:        []string{"P0005", "P0003", "P0002", "P0001"},
		},
		{
			name:    "fts5 cjk search track active",
			query:   "第七回",
			track:   "search",
			wantIDs: []string{"P0002", "P0001"},
		},
		{
			name:           "fts5 cjk search track with history",
			query:          "第七回",
			track:          "search",
			includeHistory: true,
			wantIDs:        []string{"P0005", "P0002", "P0001"},
		},
		{
			name:    "fts5 ascii active all tracks",
			query:   "FillOrder",
			wantIDs: []string{"P0004", "P0003", "P0002", "P0001"},
		},
		{
			name:    "fts5 ascii inbox track active",
			query:   "FillOrder",
			track:   "inbox",
			wantIDs: []string{"P0004", "P0003"},
		},
		{
			name:    "short cjk active all tracks",
			query:   "对空",
			wantIDs: []string{"P0004", "P0003", "P0002", "P0001"},
		},
		{
			name:           "short cjk with history all tracks",
			query:          "对空",
			includeHistory: true,
			wantIDs:        []string{"P0005", "P0004", "P0003", "P0002", "P0001"},
		},
		{
			name:    "short cjk search track active",
			query:   "对空",
			track:   "search",
			wantIDs: []string{"P0002", "P0001"},
		},
		{
			name:           "short cjk search track with history",
			query:          "对空",
			track:          "search",
			includeHistory: true,
			wantIDs:        []string{"P0005", "P0002", "P0001"},
		},
		{
			name:    "post id active all tracks",
			query:   "P0001",
			wantIDs: []string{"P0001", "P0004", "P0003", "P0002"},
		},
		{
			name:           "post id with history all tracks",
			query:          "P0001",
			includeHistory: true,
			wantIDs:        []string{"P0001", "P0005", "P0004", "P0003", "P0002"},
		},
		{
			name:    "post id search track active",
			query:   "P0001",
			track:   "search",
			wantIDs: []string{"P0001", "P0002"},
		},
		{
			name:    "post id inbox track active",
			query:   "P0001",
			track:   "inbox",
			wantIDs: []string{"P0004", "P0003"},
		},
	}

	postIDs := func(posts []core.Post) []string {
		ids := make([]string, len(posts))
		for i, p := range posts {
			ids[i] = p.ID
		}
		return ids
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Read(ctx, func(tx core.ReadTx) error {
				wantTotal := len(tc.wantIDs)

				// Full unpaginated result set.
				full, fullTotal, err := tx.SearchPosts(tc.query, tc.track, tc.includeHistory, 0, 0)
				if err != nil {
					return fmt.Errorf("unpaginated SearchPosts: %w", err)
				}
				if fullTotal != wantTotal {
					return fmt.Errorf("unpaginated total = %d, want %d", fullTotal, wantTotal)
				}
				gotFullIDs := postIDs(full)
				if !slices.Equal(gotFullIDs, tc.wantIDs) {
					return fmt.Errorf("unpaginated IDs = %v, want %v", gotFullIDs, tc.wantIDs)
				}

				// Offsets 0, 1, total, and total+5 with limit=2 (and fallback SELECT count(*)).
				for _, offset := range []int{0, 1, wantTotal, wantTotal + 5} {
					posts, total, err := tx.SearchPosts(tc.query, tc.track, tc.includeHistory, 2, offset)
					if err != nil {
						return fmt.Errorf("SearchPosts(limit=2, offset=%d): %w", offset, err)
					}
					if total != wantTotal {
						return fmt.Errorf("offset=%d total = %d, want %d", offset, total, wantTotal)
					}
					if offset >= wantTotal {
						if len(posts) != 0 {
							return fmt.Errorf("offset=%d (>= total=%d) returned %d posts: %v", offset, wantTotal, len(posts), postIDs(posts))
						}
						continue
					}
					end := min(offset+2, wantTotal)
					wantPage := tc.wantIDs[offset:end]
					gotPage := postIDs(posts)
					if !slices.Equal(gotPage, wantPage) {
						return fmt.Errorf("offset=%d IDs = %v, want %v", offset, gotPage, wantPage)
					}
				}

				// Offset past end with limit=0 exercises the LIMIT -1 OFFSET ? fallback count path.
				posts, total, err := tx.SearchPosts(tc.query, tc.track, tc.includeHistory, 0, wantTotal+5)
				if err != nil {
					return fmt.Errorf("SearchPosts(limit=0, offset=%d): %w", wantTotal+5, err)
				}
				if total != wantTotal {
					return fmt.Errorf("limit=0 offset=%d total = %d, want %d", wantTotal+5, total, wantTotal)
				}
				if len(posts) != 0 {
					return fmt.Errorf("limit=0 offset=%d returned %d posts: %v", wantTotal+5, len(posts), postIDs(posts))
				}

				// Paginated union of offset=0..total-1 with limit=1 must match exact order.
				var paged []string
				for offset := range wantTotal {
					posts, total, err := tx.SearchPosts(tc.query, tc.track, tc.includeHistory, 1, offset)
					if err != nil {
						return fmt.Errorf("SearchPosts(limit=1, offset=%d): %w", offset, err)
					}
					if total != wantTotal {
						return fmt.Errorf("limit=1 offset=%d total = %d, want %d", offset, total, wantTotal)
					}
					if len(posts) != 1 {
						return fmt.Errorf("limit=1 offset=%d len = %d, want 1", offset, len(posts))
					}
					paged = append(paged, posts[0].ID)
				}
				if !slices.Equal(paged, gotFullIDs) {
					return fmt.Errorf("paginated union = %v, want %v", paged, gotFullIDs)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSearchInvalidUTF8AndOverlengthBounds(t *testing.T) {
	s := openTestStore(t, "search-utf8-bounds")
	ctx := context.Background()

	cjk63 := strings.Repeat("测", 63)
	cjk64 := cjk63 + "界"
	cjk65 := cjk64 + "甲"
	cjkMismatch65 := cjk64 + "乙"

	latin63Lower := strings.Repeat("ä", 63)
	latin64Lower := latin63Lower + "ö"
	latin65Lower := latin64Lower + "ü"
	latin63Upper := strings.Repeat("Ä", 63)
	latin64Upper := latin63Upper + "Ö"
	latin65Upper := latin64Upper + "Ü"
	latinMismatch65 := latin64Upper + "ß"

	// Verify firstNRunes slices multi-byte CJK and accented Latin strings cleanly on rune boundaries.
	for _, tc := range []struct {
		name string
		in   string
		n    int
		want string
	}{
		{name: "cjk 63", in: cjk65, n: 63, want: cjk63},
		{name: "cjk 64", in: cjk65, n: 64, want: cjk64},
		{name: "cjk 65", in: cjk65, n: 65, want: cjk65},
		{name: "latin 63", in: latin65Lower, n: 63, want: latin63Lower},
		{name: "latin 64", in: latin65Lower, n: 64, want: latin64Lower},
		{name: "latin 65", in: latin65Lower, n: 65, want: latin65Lower},
		{name: "zero", in: cjk65, n: 0, want: ""},
	} {
		got := firstNRunes(tc.in, tc.n)
		if !utf8.ValidString(got) || got != tc.want {
			t.Fatalf("firstNRunes(%s, %d): valid=%v len=%d runes=%d, want runes=%d",
				tc.name, tc.n, utf8.ValidString(got), len(got), utf8.RuneCountInString(got), utf8.RuneCountInString(tc.want))
		}
	}

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		posts := []core.Post{
			{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "CJK boundary target", Summary: "65-rune CJK",
				Kind: core.KindNote, Track: "search",
				Body: cjk65, RootID: "P0001", CurrentID: "P0001", Version: 1,
			},
			{
				ID: "P0002", Author: "bob", CreatedAt: "2026-12-24T10:01:00Z",
				Title: "Latin boundary target", Summary: "65-rune accented Latin",
				Kind: core.KindNote, Track: "search",
				Body: latin65Lower, RootID: "P0002", CurrentID: "P0002", Version: 1,
			},
		}
		for _, p := range posts {
			if err := tx.InsertPost(p); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		// Invalid UTF-8 rejected.
		if _, _, err := tx.SearchPosts("abc\xff", "", false, 10, 0); err == nil {
			return errors.New("expected error for invalid UTF-8 query \"abc\\xff\"")
		}

		// Exceeding maxSearchQueryBytes (4097 bytes) rejected; exact boundary (4096 bytes) allowed.
		if _, _, err := tx.SearchPosts(strings.Repeat("x", maxSearchQueryBytes+1), "", false, 10, 0); err == nil {
			return fmt.Errorf("expected error for %d-byte query", maxSearchQueryBytes+1)
		}
		posts, total, err := tx.SearchPosts(strings.Repeat("x", maxSearchQueryBytes), "", false, 10, 0)
		if err != nil {
			return fmt.Errorf("expected %d-byte query to succeed, got %w", maxSearchQueryBytes, err)
		}
		if total != 0 || len(posts) != 0 {
			return fmt.Errorf("expected %d-byte query to return no results, got total=%d len=%d", maxSearchQueryBytes, total, len(posts))
		}

		// 63-, 64-, and 65-rune multi-byte CJK and accented Latin terms (with u_lower folding on >=64 runes).
		cases := []struct {
			name    string
			query   string
			wantIDs []string
		}{
			{name: "cjk 63 runes", query: cjk63, wantIDs: []string{"P0001"}},
			{name: "cjk 64 runes", query: cjk64, wantIDs: []string{"P0001"}},
			{name: "cjk 65 runes match", query: cjk65, wantIDs: []string{"P0001"}},
			{name: "cjk 65 runes mismatch at rune 65", query: cjkMismatch65, wantIDs: nil},
			{name: "latin 63 runes uppercase", query: latin63Upper, wantIDs: []string{"P0002"}},
			{name: "latin 64 runes uppercase", query: latin64Upper, wantIDs: []string{"P0002"}},
			{name: "latin 65 runes uppercase match", query: latin65Upper, wantIDs: []string{"P0002"}},
			{name: "latin 65 runes mismatch at rune 65", query: latinMismatch65, wantIDs: nil},
		}
		for _, tc := range cases {
			posts, total, err := tx.SearchPosts(tc.query, "", false, 10, 0)
			if err != nil {
				return fmt.Errorf("%s: SearchPosts error: %w", tc.name, err)
			}
			if total != len(tc.wantIDs) || len(posts) != len(tc.wantIDs) {
				return fmt.Errorf("%s: got total=%d len=%d, want %d", tc.name, total, len(posts), len(tc.wantIDs))
			}
			for i, wantID := range tc.wantIDs {
				if posts[i].ID != wantID {
					return fmt.Errorf("%s: posts[%d].ID = %q, want %q", tc.name, i, posts[i].ID, wantID)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSearchCombinedFTS5MultiTermAndCrossColumn(t *testing.T) {
	s := openTestStore(t, "search-combined-fts5")
	ctx := context.Background()

	long65 := strings.Repeat("长词X", 21) + "AB" // 65 runes
	long65Lower := strings.Repeat("长词X", 21) + "ab"
	long65Mismatch := strings.Repeat("长词X", 21) + "AC"
	long64Prefix := firstNRunes(long65, maxFTS5TermRunes)
	if utf8.RuneCountInString(long65) != 65 || utf8.RuneCountInString(long64Prefix) != maxFTS5TermRunes {
		t.Fatalf("unexpected rune counts: long65=%d long64Prefix=%d",
			utf8.RuneCountInString(long65), utf8.RuneCountInString(long64Prefix))
	}

	// Build 32 distinct valid 3+ rune terms for the stress check.
	stressTerms := make([]string, maxSearchTerms)
	for i := range stressTerms {
		stressTerms[i] = fmt.Sprintf("stress%02d", i)
	}

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		posts := []core.Post{
			{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "第七回 TitleAlpha", Summary: "对空不足 SumBeta",
				Kind: core.KindEvidence, Track: "combat",
				Body:   "BodyGamma " + long65,
				Refs:   []string{"refs/RefDelta.log"},
				RootID: "P0001", CurrentID: "P0001", Version: 1,
			},
			{
				ID: "P0002", Author: "bob", CreatedAt: "2026-12-24T10:01:00Z",
				Title: "TitleAlpha missing ref", Summary: "SumBeta",
				Kind: core.KindNote, Track: "combat",
				Body:   "BodyGamma",
				RootID: "P0002", CurrentID: "P0002", Version: 1,
			},
			{
				ID: "P0003", Author: "carol", CreatedAt: "2026-12-24T10:02:00Z",
				Title: "提及 P0001 的第七回", Summary: "对空验证",
				Kind: core.KindReview, Track: "combat",
				Body:   "引用了 " + long65,
				RootID: "P0003", CurrentID: "P0003", Version: 1,
			},
			{
				ID: "P0004", Author: "dave", CreatedAt: "2026-12-24T10:03:00Z",
				Title: "FTS5 operator literal", Summary: "OR NOT NEAR",
				Kind: core.KindNote, Track: "syntax",
				Body:   `literal title:foo and quote "token" here`,
				RootID: "P0004", CurrentID: "P0004", Version: 1,
			},
			{
				ID: "P0005", Author: "eve", CreatedAt: "2026-12-24T10:04:00Z",
				Title: "Operator decoy", Summary: "foo only",
				Kind: core.KindNote, Track: "syntax",
				Body:   "no NOT or NEAR keyword",
				RootID: "P0005", CurrentID: "P0005", Version: 1,
			},
		}
		for _, p := range posts {
			if err := tx.InsertPost(p); err != nil {
				return err
			}
		}

		// Seed 50 stress posts; only P0030 contains all 32 distinct terms.
		for i := 1; i <= 50; i++ {
			id := fmt.Sprintf("P%04d", 10+i)
			var body string
			if i == 20 {
				body = strings.Join(stressTerms, " ")
			} else {
				// Include 31 of the 32 terms (omit a rotating term so none match all 32).
				omit := i % len(stressTerms)
				var subset []string
				for j, term := range stressTerms {
					if j != omit {
						subset = append(subset, term)
					}
				}
				body = strings.Join(subset, " ")
			}
			if err := tx.InsertPost(core.Post{
				ID: id, Author: "stress", CreatedAt: "2026-12-24T11:00:00Z",
				Title: "Stress post", Summary: "multi-term FTS5",
				Kind: core.KindNote, Track: "stress",
				Body: body, RootID: id, CurrentID: id, Version: 1,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		// 1. Cross-column multi-term match (title, summary, body, refs — all 3+ runes).
		got, total, err := tx.SearchPosts("TitleAlpha SumBeta BodyGamma RefDelta", "", false, 10, 0)
		if err != nil {
			return fmt.Errorf("cross-column search: %w", err)
		}
		if total != 1 || len(got) != 1 || got[0].ID != "P0001" {
			return fmt.Errorf("cross-column search = %+v total=%d, want [P0001]", got, total)
		}

		// 2. Mixed query: isIDTerm + 3..64-rune CJK + <3-rune CJK + >64-rune term.
		got, total, err = tx.SearchPosts("P0001 第七回 对空 "+long65, "", false, 10, 0)
		if err != nil {
			return fmt.Errorf("mixed query search: %w", err)
		}
		wantMixed := []string{"P0003", "P0001"}
		if total != len(wantMixed) || len(got) != len(wantMixed) {
			return fmt.Errorf("mixed query = %+v total=%d, want %v", got, total, wantMixed)
		}
		for i, wantID := range wantMixed {
			if got[i].ID != wantID {
				return fmt.Errorf("mixed query got[%d].ID = %q, want %q", i, got[i].ID, wantID)
			}
		}

		// Case-insensitive >64-rune term sharing 64-rune prefix with a 64-rune term still verifies full length.
		got, total, err = tx.SearchPosts(long64Prefix+" "+long65Mismatch, "", false, 10, 0)
		if err != nil {
			return fmt.Errorf("shared-prefix mismatch search: %w", err)
		}
		if total != 0 || len(got) != 0 {
			return fmt.Errorf("shared-prefix mismatch = %+v total=%d, want 0", got, total)
		}
		got, total, err = tx.SearchPosts(long64Prefix+" "+long65Lower, "", false, 10, 0)
		if err != nil {
			return fmt.Errorf("shared-prefix match search: %w", err)
		}
		if total != 2 || len(got) != 2 || got[0].ID != "P0003" || got[1].ID != "P0001" {
			return fmt.Errorf("shared-prefix match = %+v total=%d, want [P0003 P0001]", got, total)
		}

		// Two distinct >64-rune terms sharing the same 64-rune prefix still verify both full terms.
		got, total, err = tx.SearchPosts(long65+" "+long65Mismatch, "", false, 10, 0)
		if err != nil {
			return fmt.Errorf("two >64-rune shared-prefix mismatch search: %w", err)
		}
		if total != 0 || len(got) != 0 {
			return fmt.Errorf("two >64-rune shared-prefix mismatch = %+v total=%d, want 0", got, total)
		}
		got, total, err = tx.SearchPosts(long65+" "+long65Lower, "", false, 10, 0)
		if err != nil {
			return fmt.Errorf("two >64-rune shared-prefix match search: %w", err)
		}
		if total != 2 || len(got) != 2 || got[0].ID != "P0003" || got[1].ID != "P0001" {
			return fmt.Errorf("two >64-rune shared-prefix match = %+v total=%d, want [P0003 P0001]", got, total)
		}

		// Duplicate terms differing only in case deduplicate cleanly.
		got, total, err = tx.SearchPosts("TitleAlpha titlealpha", "", false, 10, 0)
		if err != nil {
			return fmt.Errorf("case-duplicate term search: %w", err)
		}
		if total != 2 || len(got) != 2 || got[0].ID != "P0002" || got[1].ID != "P0001" {
			return fmt.Errorf("case-duplicate term search = %+v total=%d, want [P0002 P0001]", got, total)
		}

		// 3. FTS5 operator-keyword literal safety inside multi-term queries.
		got, total, err = tx.SearchPosts(`OR NOT NEAR title:foo "token"`, "", false, 10, 0)
		if err != nil {
			return fmt.Errorf("operator literal search: %w", err)
		}
		if total != 1 || len(got) != 1 || got[0].ID != "P0004" {
			return fmt.Errorf("operator literal search = %+v total=%d, want [P0004]", got, total)
		}
		if quoted := quoteFTS5(`a"b"c`); quoted != `"a""b""c"` {
			return fmt.Errorf("quoteFTS5 embedded quotes = %q, want %q", quoted, `"a""b""c"`)
		}

		// 4. Stress check: 32 distinct valid 3+ rune terms across 50 posts.
		start := time.Now()
		got, total, err = tx.SearchPosts(strings.Join(stressTerms, " "), "stress", false, 10, 0)
		elapsed := time.Since(start)
		if err != nil {
			return fmt.Errorf("32-term stress search: %w", err)
		}
		if total != 1 || len(got) != 1 || got[0].ID != "P0030" {
			return fmt.Errorf("32-term stress search = %+v total=%d, want [P0030]", got, total)
		}
		if elapsed >= 2*time.Second {
			return fmt.Errorf("32-term stress search took %v, want < 2s", elapsed)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 5. An isIDTerm post absent from posts_fts still matches via p.id = UPPER(?).
	t.Run("isIDTerm absent from posts_fts", func(t *testing.T) {
		localStore := openTestStore(t, "search-id-absent-fts")
		if err := localStore.Write(ctx, func(tx core.WriteTx) error {
			return tx.InsertPost(core.Post{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "Missing from FTS", Summary: "对空",
				Kind: core.KindNote, Track: core.DefaultTrack,
				Body: "detached from posts_fts", RootID: "P0001", CurrentID: "P0001", Version: 1,
			})
		}); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if _, err := localStore.writer.ExecContext(ctx, `DELETE FROM posts_fts WHERE post_id = 'P0001'`); err != nil {
			t.Fatalf("delete P0001 from posts_fts: %v", err)
		}
		if err := localStore.Read(ctx, func(tx core.ReadTx) error {
			// Multi-term query with a <3-rune companion keeps exactID empty so "P0001"
			// enters the isIDTerm branch without pulling in an FTS5 clause.
			got, total, err := tx.SearchPosts("P0001 对空", "", false, 10, 0)
			if err != nil {
				return fmt.Errorf("isIDTerm absent-from-FTS search: %w", err)
			}
			if total != 1 || len(got) != 1 || got[0].ID != "P0001" {
				return fmt.Errorf("isIDTerm absent-from-FTS search = %+v total=%d, want [P0001]", got, total)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestOpenConcurrentCreateSameNewDB(t *testing.T) {
	const (
		iterations = 10
		workers    = 8
	)
	ctx := context.Background()

	for iter := range iterations {
		t.Run(fmt.Sprintf("iter-%d", iter), func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "board.db")
			start := make(chan struct{})
			type workerResult struct {
				proj    core.Project
				created bool
				err     error
			}
			results := make([]workerResult, workers)

			var wg sync.WaitGroup
			wg.Add(workers)
			for i := range workers {
				go func(idx int) {
					defer wg.Done()
					<-start

					s, err := Open(dbPath, OpenOptions{Name: "raceproj", CreateIfMissing: true})
					if err != nil {
						results[idx].err = fmt.Errorf("Open: %w", err)
						return
					}
					results[idx].proj = s.Project()
					results[idx].created = s.Created()

					var rwErr error
					if idx%2 == 0 {
						rwErr = s.Write(ctx, func(tx core.WriteTx) error {
							id, _, err := tx.NextPostID()
							if err != nil {
								return err
							}
							return tx.InsertPost(core.Post{
								ID:        id,
								Author:    fmt.Sprintf("agent-%d", idx),
								CreatedAt: "2026-12-24T10:00:00Z",
								Title:     fmt.Sprintf("concurrent-%d", idx),
								Kind:      core.KindNote,
								Track:     core.DefaultTrack,
								Body:      "concurrent cold open write",
								RootID:    id,
								CurrentID: id,
								Version:   1,
							})
						})
					} else {
						rwErr = s.Read(ctx, func(tx core.ReadTx) error {
							_, err := tx.Meta()
							return err
						})
					}
					closeErr := s.Close()
					results[idx].err = errors.Join(rwErr, closeErr)
				}(i)
			}

			close(start)
			wg.Wait()

			var (
				wantProj     core.Project
				createdCount int
			)
			for i, res := range results {
				if res.err != nil {
					t.Errorf("worker %d failed: %v", i, res.err)
					continue
				}
				if res.created {
					createdCount++
				}
				if res.proj.ID == "" {
					t.Errorf("worker %d got empty project ID", i)
					continue
				}
				if res.proj.Name != "raceproj" {
					t.Errorf("worker %d project Name = %q, want %q", i, res.proj.Name, "raceproj")
				}
				if wantProj.ID == "" {
					wantProj = res.proj
				} else if res.proj != wantProj {
					t.Errorf("worker %d project = %+v, want %+v", i, res.proj, wantProj)
				}
			}
			if createdCount != 1 {
				t.Errorf("createdCount = %d, want exactly 1 (out of %d openers)", createdCount, workers)
			}

			report, err := InspectWithOptions(ctx, dbPath, InspectOptions{AllowImmutable: false})
			if err != nil {
				t.Fatalf("InspectWithOptions: %v", err)
			}
			if !report.OK {
				t.Fatalf("InspectWithOptions report not OK: %+v", report)
			}
			if wantPosts := workers / 2; report.Stats.Posts != wantPosts {
				t.Fatalf("report.Stats.Posts = %d, want %d", report.Stats.Posts, wantPosts)
			}

			entries, err := os.ReadDir(filepath.Dir(dbPath))
			if err != nil {
				t.Fatalf("ReadDir(%q): %v", filepath.Dir(dbPath), err)
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), ".esperanto-init-") {
					t.Errorf("leftover temp dir/file in store directory: %s", entry.Name())
				}
			}
		})
	}
}

func TestStoreCreatedFlag(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "board.db")
	s1, err := Open(dbPath, OpenOptions{Name: "alpha", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open create: %v", err)
	}
	if !s1.Created() {
		t.Fatal("s1.Created() = false, want true")
	}
	if err := s1.Close(); err != nil {
		t.Fatalf("s1.Close: %v", err)
	}

	s2, err := Open(dbPath, OpenOptions{Name: "alpha", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open reopen: %v", err)
	}
	if s2.Created() {
		t.Fatal("s2.Created() = true, want false")
	}
	if err := s2.Close(); err != nil {
		t.Fatalf("s2.Close: %v", err)
	}
}

func TestOpenRejectsProjectNameCaseMismatch(t *testing.T) {
	projectsDir := filepath.Join(t.TempDir(), "projects")
	atlasPath := filepath.Join(projectsDir, "atlas", "board.db")

	s, err := Open(atlasPath, OpenOptions{Name: "atlas", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open(atlas): %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close(atlas): %v", err)
	}

	// Same case reopen succeeds.
	reopen, err := Open(atlasPath, OpenOptions{Name: "atlas", CreateIfMissing: false})
	if err != nil {
		t.Fatalf("reopen(atlas): %v", err)
	}
	if err := reopen.Close(); err != nil {
		t.Fatalf("Close(reopen): %v", err)
	}

	// Case mismatch with explicit Name is rejected for both create and open.
	upperPath := filepath.Join(projectsDir, "Atlas", "board.db")
	for _, create := range []bool{false, true} {
		s, err := Open(upperPath, OpenOptions{Name: "Atlas", CreateIfMissing: create})
		if !errors.Is(err, os.ErrExist) {
			if err == nil {
				_ = s.Close()
			}
			t.Fatalf("Open(Atlas, create=%v) = %v, want os.ErrExist", create, err)
		}
	}

	// Case mismatch with empty Name inside a projects directory is also rejected.
	if s, err := Open(upperPath, OpenOptions{CreateIfMissing: false}); !errors.Is(err, os.ErrExist) {
		if err == nil {
			_ = s.Close()
		}
		t.Fatalf("Open(Atlas, empty Name) = %v, want os.ErrExist", err)
	}
}

func TestOpenRejectsProjectNameCaseMismatchViaSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks may require elevated privileges on Windows")
	}
	baseDir := t.TempDir()
	projDir := filepath.Join(baseDir, "projects", "myproj")
	realDB := filepath.Join(projDir, "board.db")

	s, err := Open(realDB, OpenOptions{Name: "myproj", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("Open(myproj): %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close(myproj): %v", err)
	}

	symDir := filepath.Join(baseDir, "sym")
	if err := os.Symlink(projDir, symDir); err != nil {
		t.Fatalf("Symlink(%q, %q): %v", projDir, symDir, err)
	}
	symDB := filepath.Join(symDir, "board.db")

	// Opening through a differently-named symlink with mismatched Name case is rejected.
	if s, err := Open(symDB, OpenOptions{Name: "MyProj", CreateIfMissing: false}); !errors.Is(err, os.ErrExist) {
		if err == nil {
			_ = s.Close()
		}
		t.Fatalf("Open(symDB, MyProj) = %v, want os.ErrExist", err)
	}

	// Opening through the symlink with exact matching Name succeeds.
	reopen, err := Open(symDB, OpenOptions{Name: "myproj", CreateIfMissing: false})
	if err != nil {
		t.Fatalf("Open(symDB, myproj): %v", err)
	}
	if err := reopen.Close(); err != nil {
		t.Fatalf("Close(reopen): %v", err)
	}
}

func TestStoreNilReceiverSafety(t *testing.T) {
	var s *Store
	ctx := context.Background()

	if err := s.Close(); err != nil {
		t.Fatalf("Close() = %v, want nil", err)
	}
	if got := s.Project(); got != (core.Project{}) {
		t.Fatalf("Project() = %+v, want zero value", got)
	}
	if s.Created() {
		t.Fatal("Created() = true, want false")
	}
	if got := s.Path(); got != "" {
		t.Fatalf("Path() = %q, want empty string", got)
	}

	const wantErr = "sqlite store is nil"
	checkNilErr := func(name string, err error) {
		t.Helper()
		if err == nil || err.Error() != wantErr {
			t.Fatalf("%s() err = %v, want %q", name, err, wantErr)
		}
	}

	checkNilErr("Read", s.Read(ctx, nil))
	checkNilErr("Write", s.Write(ctx, nil))
	checkNilErr("Backup", s.Backup(ctx, filepath.Join(t.TempDir(), "backup.db")))
	if rep, err := s.Doctor(ctx); err == nil || err.Error() != wantErr || rep.OK {
		t.Fatalf("Doctor() = (%+v, %v), want zero report and %q", rep, err, wantErr)
	}
	if rep, err := s.Export(ctx, "jsonl", filepath.Join(t.TempDir(), "export.jsonl")); err == nil || err.Error() != wantErr || rep.Bytes != 0 {
		t.Fatalf("Export() = (%+v, %v), want zero report and %q", rep, err, wantErr)
	}
}

type adversarialQueryCase struct {
	name  string
	query string
}

func buildAdversarialQueries() []adversarialQueryCase {
	matchTerms := make([]string, maxSearchTerms)
	noMatchTerms := make([]string, maxSearchTerms)
	idTerms := make([]string, maxSearchTerms)
	shortTerms := make([]string, maxSearchTerms)
	nlTerms := make([]string, maxSearchTerms)

	cjkPrefixes := []rune("一二三四五六七八九十甲乙丙丁戊己庚辛壬癸子丑寅卯辰巳午未申酉戌亥")
	for i := range maxSearchTerms {
		matchTerms[i] = fmt.Sprintf("tok%02d%s", i, strings.Repeat("x", 59))
		noMatchTerms[i] = fmt.Sprintf("zzz%02d%s", i, strings.Repeat("q", 59))
		idTerms[i] = fmt.Sprintf("P%064d", i+1)
		if i%2 == 0 {
			shortTerms[i] = string([]rune{cjkPrefixes[i], '空'})
		} else {
			shortTerms[i] = fmt.Sprintf("%c%c", 'a'+rune(i%26), '0'+rune(i%10))
		}
		nlTerms[i] = fmt.Sprintf("\"%02d\nab\"", i)
	}

	return []adversarialQueryCase{
		{name: "32x64_matching", query: strings.Join(matchTerms, " ")},
		{name: "32x64_non_matching", query: strings.Join(noMatchTerms, " ")},
		{name: "32x65_isIDTerm", query: strings.Join(idTerms, " ")},
		{name: "32x2_short_CJK_ASCII", query: strings.Join(shortTerms, " ")},
		{name: "32_quoted_newline", query: strings.Join(nlTerms, " ")},
		{name: "4096_exactID", query: "P" + strings.Repeat("0", 4094) + "1"},
		{name: "4096_repeated_a", query: strings.Repeat("a", 4096)},
	}
}

func seedSyntheticSearchCorpus(t testing.TB, s *Store, n int) {
	t.Helper()
	ctx := context.Background()
	matchTerms := make([]string, maxSearchTerms)
	shortTerms := make([]string, maxSearchTerms)
	nlParts := make([]string, maxSearchTerms)
	cjkPrefixes := []rune("一二三四五六七八九十甲乙丙丁戊己庚辛壬癸子丑寅卯辰巳午未申酉戌亥")
	for i := range maxSearchTerms {
		matchTerms[i] = fmt.Sprintf("tok%02d%s", i, strings.Repeat("x", 59))
		if i%2 == 0 {
			shortTerms[i] = string([]rune{cjkPrefixes[i], '空'})
		} else {
			shortTerms[i] = fmt.Sprintf("%c%c", 'a'+rune(i%26), '0'+rune(i%10))
		}
		nlParts[i] = fmt.Sprintf("%02d\nab", i)
	}
	allMatchText := strings.Join(matchTerms, " ")
	allShortText := strings.Join(shortTerms, " ")
	allNLText := strings.Join(nlParts, " ")
	longRepeatedA := strings.Repeat("a", 4100)

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		for i := range n {
			id := fmt.Sprintf("P%04d", i+1)
			track := "combat"
			if i%3 == 0 {
				track = "review"
			} else if i%3 == 1 {
				track = "infra"
			}
			body := fmt.Sprintf("第%d回合战报 对空不足与漏怪 R%d Fill phase air leak analysis. %s", i+1, i%30, strings.Repeat("signal noise ", 15))
			summary := fmt.Sprintf("Summary %d 对空 %s", i, shortTerms[i%len(shortTerms)])
			refs := []string{fmt.Sprintf("atlas/r%04d.log", i), "rx"}

			switch {
			case i == 0:
				body = body + "\n" + allMatchText + "\n" + allShortText + "\n" + allNLText + "\n" + longRepeatedA
			case i%100 == 0:
				body = body + "\n" + strings.Repeat("a", 4200)
			case i%50 == 0:
				body = body + "\n" + allMatchText[:len(allMatchText)/2] + "\n" + strings.Repeat("a", 2048)
			case i%25 == 0:
				body = body + "\n" + allNLText
			case i%29 == 0:
				body = body + "\n" + matchTerms[i%len(matchTerms)]
			}

			if err := tx.InsertPost(core.Post{
				ID:        id,
				Author:    "bench-agent",
				CreatedAt: fmt.Sprintf("2026-12-24T10:%02d:%02dZ", (i/60)%60, i%60),
				Title:     fmt.Sprintf("合成帖子 %04d %s", i+1, shortTerms[(i*3)%len(shortTerms)]),
				Summary:   summary,
				Kind:      core.KindEvidence,
				Track:     track,
				Body:      body,
				RootID:    id,
				CurrentID: id,
				Refs:      refs,
				Version:   1,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed synthetic corpus (%d posts): %v", n, err)
	}
}

func TestSearchAdversarialQueryLatencyBounds(t *testing.T) {
	cases := buildAdversarialQueries()
	wantMatch := map[string]bool{
		"32x64_matching":       true,
		"32x64_non_matching":   false,
		"32x65_isIDTerm":       false,
		"32x2_short_CJK_ASCII": true,
		"32_quoted_newline":    true,
		"4096_exactID":         false,
		"4096_repeated_a":      true,
	}
	for _, tc := range cases {
		if len(tc.query) > maxSearchQueryBytes {
			t.Fatalf("case %s query exceeds %d bytes: %d", tc.name, maxSearchQueryBytes, len(tc.query))
		}
	}

	const (
		corpusSize = 500
		maxAllowed = adversarialSearchMaxLatency
	)
	ctx := context.Background()
	s := openTestStore(t, "adversarial-500")
	seedSyntheticSearchCorpus(t, s, corpusSize)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var total int
			start := time.Now()
			err := s.Read(ctx, func(tx core.ReadTx) error {
				var searchErr error
				_, total, searchErr = tx.SearchPosts(tc.query, "", false, 20, 0)
				return searchErr
			})
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("SearchPosts(%s) err=%v", tc.name, err)
			}
			want, ok := wantMatch[tc.name]
			if !ok {
				t.Fatalf("missing wantMatch entry for %q", tc.name)
			}
			if want && total < 1 {
				t.Fatalf("SearchPosts(%s) total=%d, want >= 1", tc.name, total)
			}
			if !want && total != 0 {
				t.Fatalf("SearchPosts(%s) total=%d, want 0", tc.name, total)
			}
			if tc.name == "4096_repeated_a" && total != corpusSize/100 {
				t.Fatalf("SearchPosts(%s) total=%d, want %d", tc.name, total, corpusSize/100)
			}
			t.Logf("corpus=%d case=%-22s bytes=%4d total=%d elapsed=%.3fms", corpusSize, tc.name, len(tc.query), total, float64(elapsed.Microseconds())/1000.0)
			if elapsed >= maxAllowed {
				t.Fatalf("SearchPosts(%s) took %v, want < %v", tc.name, elapsed, maxAllowed)
			}
		})
	}
}

func TestSearchULowerAndCorruptRefsError(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, "ulower-edge")

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		sqlTx := tx.(*readTx).tx
		var nullOut sql.NullString
		if err := sqlTx.QueryRow(`SELECT u_lower(NULL)`).Scan(&nullOut); err != nil {
			return fmt.Errorf("u_lower(NULL): %w", err)
		}
		if nullOut.Valid {
			return fmt.Errorf("u_lower(NULL) = %q, want NULL", nullOut.String)
		}

		var blobOut string
		if err := sqlTx.QueryRow(`SELECT u_lower(CAST('HeLLo' AS BLOB))`).Scan(&blobOut); err != nil {
			return fmt.Errorf("u_lower(BLOB): %w", err)
		}
		if blobOut != "hello" {
			return fmt.Errorf("u_lower(BLOB) = %q, want %q", blobOut, "hello")
		}

		var intOut string
		if err := sqlTx.QueryRow(`SELECT u_lower(42)`).Scan(&intOut); err != nil {
			return fmt.Errorf("u_lower(42): %w", err)
		}
		if intOut != "42" {
			return fmt.Errorf("u_lower(42) = %q, want %q", intOut, "42")
		}
		return nil
	}); err != nil {
		t.Fatalf("u_lower edge cases: %v", err)
	}

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		return tx.InsertPost(core.Post{
			ID:        "P0001",
			Author:    "alice",
			CreatedAt: "2026-12-24T10:00:00Z",
			Title:     "Corrupt refs test",
			Summary:   "valid initially",
			Kind:      core.KindNote,
			Track:     "ops",
			Body:      "needle token",
			RootID:    "P0001",
			CurrentID: "P0001",
			Refs:      []string{"ref-1"},
			Version:   1,
		})
	}); err != nil {
		t.Fatalf("seed post: %v", err)
	}
	if _, err := s.writer.ExecContext(ctx, `UPDATE posts SET refs_json = '{bad-json' WHERE id = 'P0001'`); err != nil {
		t.Fatalf("corrupt refs_json: %v", err)
	}

	if err := s.Read(ctx, func(tx core.ReadTx) error {
		_, _, err := tx.SearchPosts("needle", "", false, 10, 0)
		return err
	}); err == nil || !strings.Contains(err.Error(), "decode post refs") {
		t.Fatalf("SearchPosts with corrupt refs_json err = %v, want decode post refs error", err)
	}
}

func TestStoreCanceledContextAndWALBusyHelpers(t *testing.T) {
	s := openTestStore(t, "ctx-wal-helpers")
	// Verify empty path is a safe no-op without panicking.
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("chmodSidecars(\"\") panicked: %v", r)
			}
		}()
		chmodSidecars("")
	}()

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	if err := s.Read(canceled, func(core.ReadTx) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read(canceled) err = %v, want context.Canceled", err)
	}
	if err := s.Write(canceled, func(core.WriteTx) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("Write(canceled) err = %v, want context.Canceled", err)
	}
	if err := s.Backup(canceled, filepath.Join(t.TempDir(), "canceled.db")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Backup(canceled) err = %v, want context.Canceled", err)
	}

	if isSQLiteBusy(nil) {
		t.Fatal("isSQLiteBusy(nil) = true, want false")
	}
	if isSQLiteBusy(errors.New("plain error")) {
		t.Fatal("isSQLiteBusy(plain) = true, want false")
	}

	// Trigger a transient SQLITE_BUSY during enableWALMode so the retry loop runs and succeeds.
	dbPath := filepath.Join(t.TempDir(), "wal-retry.db")
	holder, err := sql.Open("sqlite", buildDSN(dbPath, url.Values{
		"_pragma": {"journal_mode(DELETE)", "busy_timeout(5000)"},
	}))
	if err != nil {
		t.Fatalf("open holder: %v", err)
	}
	holder.SetMaxOpenConns(1)
	defer holder.Close()
	if _, err := holder.Exec(`CREATE TABLE t(x INTEGER)`); err != nil {
		t.Fatalf("create table: %v", err)
	}

	tx, err := holder.Begin()
	if err != nil {
		t.Fatalf("begin holder tx: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO t(x) VALUES (1)`); err != nil {
		t.Fatalf("holder insert: %v", err)
	}

	target, err := sql.Open("sqlite", buildDSN(dbPath, url.Values{
		"_pragma": {"busy_timeout(0)"},
	}))
	if err != nil {
		t.Fatalf("open target: %v", err)
	}
	target.SetMaxOpenConns(1)
	defer target.Close()

	// Verify isSQLiteBusy recognizes a genuine SQLITE_BUSY error.
	var mode string
	if busyErr := target.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); !isSQLiteBusy(busyErr) {
		_ = tx.Rollback()
		t.Fatalf("expected SQLITE_BUSY from concurrent journal_mode=WAL, got %v (mode=%q)", busyErr, mode)
	}

	done := make(chan struct{})
	commitErrCh := make(chan error, 1)
	go func() {
		defer close(done)
		time.Sleep(40 * time.Millisecond)
		commitErrCh <- tx.Commit()
	}()

	gotMode, err := enableWALMode(target)
	<-done
	if commitErr := <-commitErrCh; commitErr != nil {
		t.Fatalf("holder tx.Commit() failed: %v", commitErr)
	}
	if err != nil {
		t.Fatalf("enableWALMode retry failed: %v", err)
	}
	if !strings.EqualFold(gotMode, "wal") {
		t.Fatalf("enableWALMode mode = %q, want wal", gotMode)
	}
}

func TestFTSPrefilterPrefix(t *testing.T) {
	en20 := "abcdefghijklmnopqrst"
	zh20 := "一二三四五六七八九十甲乙丙丁戊己庚辛壬癸"
	hiDiv64 := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-_"
	hiDiv80 := hiDiv64 + "αβγδεζηθικλμνξοπ"
	nlTerm := "alpha\nbeta"
	turkishI := strings.Repeat("İ", 12)

	cases := []struct {
		name       string
		term       string
		wantPrefix string
		wantVerify bool
	}{
		{name: "repeated_a_11_below_min", term: strings.Repeat("a", 11), wantPrefix: strings.Repeat("a", 11), wantVerify: false},
		{name: "repeated_a_12", term: strings.Repeat("a", 12), wantPrefix: "aaa", wantVerify: true},
		{name: "repeated_a_4096", term: strings.Repeat("a", 4096), wantPrefix: "aaa", wantVerify: true},
		{name: "periodic_ab_12", term: "abababababab", wantPrefix: "abab", wantVerify: true},
		{name: "periodic_abc_12", term: "abcabcabcabc", wantPrefix: "abcab", wantVerify: true},
		{name: "periodic_abcd_4_trigrams", term: "abcdabcdabcd", wantPrefix: "abcdab", wantVerify: true},
		{name: "periodic_abcde_5_trigrams", term: "abcdeabcdeab", wantPrefix: "abcdeabcdeab", wantVerify: false},
		{name: "repeated_dash_20", term: strings.Repeat("-", 20), wantPrefix: "---", wantVerify: true},
		{name: "repeated_cjk_duikong_6", term: strings.Repeat("对空", 6), wantPrefix: "对空对空", wantVerify: true},
		{name: "id_prefix_P_zeros_100", term: "P" + strings.Repeat("0", 100), wantPrefix: "P000", wantVerify: true},
		{name: "turkish_dotted_I_12", term: turkishI, wantPrefix: "İİİ", wantVerify: true},
		{name: "high_div_en_20", term: en20, wantPrefix: en20, wantVerify: false},
		{name: "high_div_zh_20", term: zh20, wantPrefix: zh20, wantVerify: false},
		{name: "high_div_exact_64", term: hiDiv64, wantPrefix: hiDiv64, wantVerify: false},
		{name: "high_div_over_64", term: hiDiv80, wantPrefix: hiDiv64, wantVerify: true},
		{name: "low_div_prefix_high_div_tail", term: strings.Repeat("a", 64) + "bcdefghij", wantPrefix: "aaa", wantVerify: true},
		{name: "term_with_newline", term: nlTerm, wantPrefix: nlTerm, wantVerify: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotPrefix, gotVerify := ftsPrefilterPrefix(tc.term)
			if !utf8.ValidString(gotPrefix) {
				t.Fatalf("ftsPrefilterPrefix(%q) returned invalid UTF-8: %q", tc.term, gotPrefix)
			}
			if gotPrefix != tc.wantPrefix || gotVerify != tc.wantVerify {
				t.Fatalf("ftsPrefilterPrefix(%q) = (%q, %v), want (%q, %v)",
					tc.term, gotPrefix, gotVerify, tc.wantPrefix, tc.wantVerify)
			}
		})
	}
}

func TestSearchLowDiversityPeriodicQueries(t *testing.T) {
	s := openTestStore(t, "search-low-diversity")
	ctx := context.Background()

	longID := "P" + strings.Repeat("0", 20)
	fullNL := "aaaaaaaaaa\na"

	if err := s.Write(ctx, func(tx core.WriteTx) error {
		posts := []core.Post{
			{
				ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
				Title: "Full patterns", Summary: "periodic targets",
				Kind: core.KindNote, Track: "ld",
				Body:   strings.Repeat("a", 16) + " abababababab " + strings.Repeat("-", 20) + " " + strings.Repeat("对空", 6),
				RootID: "P0001", CurrentID: "P0001", Version: 1,
			},
			{
				ID: "P0002", Author: "bob", CreatedAt: "2026-12-24T10:01:00Z",
				Title: "Prefix-only decoys", Summary: "short fragments",
				Kind: core.KindNote, Track: "ld",
				Body:   "aaa abab --- 对空对 对空对空 " + strings.Repeat("a", 12),
				RootID: "P0002", CurrentID: "P0002", Version: 1,
			},
			{
				ID: "P0003", Author: "carol", CreatedAt: "2026-12-24T10:02:00Z",
				Title: "Exact 12-a decoy only", Summary: "no other full patterns",
				Kind: core.KindNote, Track: "ld",
				Body:   "only aaa and abab and --- and 对空对 here",
				RootID: "P0003", CurrentID: "P0003", Version: 1,
			},
			{
				ID: longID, Author: "dave", CreatedAt: "2026-12-24T10:03:00Z",
				Title: "Low-diversity ID target", Summary: "marker 对空",
				Kind: core.KindNote, Track: "ld",
				Body:   "exact id absent from FTS",
				RootID: longID, CurrentID: longID, Version: 1,
			},
			{
				ID: "P0004", Author: "eve", CreatedAt: "2026-12-24T10:04:00Z",
				Title: "Mentions full long ID", Summary: "marker 对空",
				Kind: core.KindNote, Track: "ld",
				Body:   "ref " + longID + " " + fullNL,
				RootID: "P0004", CurrentID: "P0004", Version: 1,
			},
			{
				ID: "P0005", Author: "frank", CreatedAt: "2026-12-24T10:05:00Z",
				Title: "Long ID prefix decoy", Summary: "marker 对空",
				Kind: core.KindNote, Track: "ld",
				Body:   "ref P000000 and aaaaaaaaaa",
				RootID: "P0005", CurrentID: "P0005", Version: 1,
			},
		}
		for _, p := range posts {
			if err := tx.InsertPost(p); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}

	// Ensure isIDTerm still matches exact ID even when absent from posts_fts.
	if _, err := s.writer.ExecContext(ctx, `DELETE FROM posts_fts WHERE post_id = ?`, longID); err != nil {
		t.Fatalf("delete longID from posts_fts: %v", err)
	}

	cases := []struct {
		name    string
		query   string
		wantIDs []string
	}{
		{name: "12_a", query: "aaaaaaaaaaaa", wantIDs: []string{"P0002", "P0001"}},
		{name: "16_a", query: strings.Repeat("a", 16), wantIDs: []string{"P0001"}},
		{name: "shared_prefix_12_and_16_a", query: "aaaaaaaaaaaa " + strings.Repeat("a", 16), wantIDs: []string{"P0001"}},
		{name: "shared_prefix_aaa_and_12_a", query: "aaa aaaaaaaaaaaa", wantIDs: []string{"P0002", "P0001"}},
		{name: "abab_12", query: "abababababab", wantIDs: []string{"P0001"}},
		{name: "dash_20", query: strings.Repeat("-", 20), wantIDs: []string{"P0001"}},
		{name: "cjk_duikong_6", query: strings.Repeat("对空", 6), wantIDs: []string{"P0001"}},
		{name: "low_div_isIDTerm_absent_fts", query: longID + " 对空", wantIDs: []string{"P0004", longID}},
		{name: "low_div_isIDTerm_with_fts_term", query: longID + " marker", wantIDs: []string{"P0004"}},
		{name: "low_div_with_newline", query: `"` + fullNL + `"`, wantIDs: []string{"P0004"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Read(ctx, func(tx core.ReadTx) error {
				got, total, err := tx.SearchPosts(tc.query, "", false, 20, 0)
				if err != nil {
					return err
				}
				gotIDs := make([]string, len(got))
				for i, p := range got {
					gotIDs[i] = p.ID
				}
				if total != len(tc.wantIDs) || !slices.Equal(gotIDs, tc.wantIDs) {
					return fmt.Errorf("SearchPosts(%q) = %v (total=%d), want %v", tc.query, gotIDs, total, tc.wantIDs)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}

	t.Run("low_div_prefix_high_div_tail", func(t *testing.T) {
		tailStore := openTestStore(t, "search-low-div-tail")
		prefix64 := strings.Repeat("a", 64)
		fullTerm := prefix64 + "bcdefghij"
		if err := tailStore.Write(ctx, func(tx core.WriteTx) error {
			for _, p := range []core.Post{
				{
					ID: "P0001", Author: "alice", CreatedAt: "2026-12-24T10:00:00Z",
					Title: "Full term", Summary: "low-div prefix high-div tail",
					Kind: core.KindNote, Track: "ld",
					Body:   fullTerm,
					RootID: "P0001", CurrentID: "P0001", Version: 1,
				},
				{
					ID: "P0002", Author: "bob", CreatedAt: "2026-12-24T10:01:00Z",
					Title: "Prefix only", Summary: "64 repeated a decoy",
					Kind: core.KindNote, Track: "ld",
					Body:   prefix64,
					RootID: "P0002", CurrentID: "P0002", Version: 1,
				},
			} {
				if err := tx.InsertPost(p); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("Write: %v", err)
		}

		if err := tailStore.Read(ctx, func(tx core.ReadTx) error {
			got, total, err := tx.SearchPosts(fullTerm, "", false, 20, 0)
			if err != nil {
				return err
			}
			gotIDs := make([]string, len(got))
			for i, p := range got {
				gotIDs[i] = p.ID
			}
			wantIDs := []string{"P0001"}
			if total != len(wantIDs) || !slices.Equal(gotIDs, wantIDs) {
				return fmt.Errorf("SearchPosts(%q) = %v (total=%d), want %v", fullTerm, gotIDs, total, wantIDs)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestFormatSQLiteFileURI(t *testing.T) {
	query := url.Values{
		"mode": {"ro"},
	}
	tests := []struct {
		name      string
		slashPath string
		query     url.Values
		want      string
	}{
		{
			name:      "POSIX path with spaces and reserved characters",
			slashPath: "/tmp/my dir/board#1?v=2%20.db",
			query:     query,
			want:      "file:///tmp/my%20dir/board%231%3Fv=2%2520.db?mode=ro",
		},
		{
			name:      "Windows drive letter with spaces and hash",
			slashPath: "C:/foo bar/board#1.db",
			query:     query,
			want:      "file:///C:/foo%20bar/board%231.db?mode=ro",
		},
		{
			name:      "Windows UNC path",
			slashPath: "//server/share/path/board.db",
			query:     query,
			want:      "file:////server/share/path/board.db?mode=ro",
		},
		{
			name:      "Windows UNC path with spaces and reserved characters",
			slashPath: "//server/my share/board#1?q=%20.db",
			query:     nil,
			want:      "file:////server/my%20share/board%231%3Fq=%2520.db",
		},
		{
			name:      "Windows extended-length path",
			slashPath: "//?/C:/foo/board.db",
			query:     query,
			want:      "file:////%3F/C:/foo/board.db?mode=ro",
		},
		{
			name:      "Windows UNC server only",
			slashPath: "//server",
			query:     query,
			want:      "file:////server?mode=ro",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatSQLiteFileURI(tc.slashPath, tc.query); got != tc.want {
				t.Fatalf("formatSQLiteFileURI(%q, %v) = %q, want %q", tc.slashPath, tc.query, got, tc.want)
			}
		})
	}

	t.Run("SQLite rejects non-empty non-localhost URI authority", func(t *testing.T) {
		db, err := sql.Open("sqlite", "file://server/share/path/board.db?mode=ro")
		if err != nil {
			if !strings.Contains(err.Error(), "invalid uri authority") {
				t.Fatalf("sql.Open err = %v, want invalid uri authority", err)
			}
			return
		}
		defer db.Close()
		err = db.Ping()
		if err == nil || !strings.Contains(err.Error(), "invalid uri authority") {
			t.Fatalf("db.Ping() err = %v, want invalid uri authority", err)
		}
	})
}

func TestChmodSidecarsSkipsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced on Windows")
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "board.db")
	if err := os.WriteFile(dbPath, []byte("db"), 0o644); err != nil {
		t.Fatalf("write db: %v", err)
	}
	if err := os.Chmod(dbPath, 0o644); err != nil {
		t.Fatalf("chmod db 0644: %v", err)
	}

	targetPath := filepath.Join(dir, "outside-target")
	if err := os.WriteFile(targetPath, []byte("keep"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.Chmod(targetPath, 0o644); err != nil {
		t.Fatalf("chmod target 0644: %v", err)
	}

	walLink := dbPath + "-wal"
	if err := os.Symlink(targetPath, walLink); err != nil {
		t.Fatalf("symlink wal: %v", err)
	}

	chmodSidecars(dbPath)

	dbInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat db: %v", err)
	}
	if got := dbInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("db perm = %04o, want 0600", got)
	}

	targetInfo, err := os.Stat(targetPath)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if got := targetInfo.Mode().Perm(); got != 0o644 {
		t.Fatalf("symlink target perm = %04o, want 0644 (must not be altered)", got)
	}
}

func BenchmarkSearchRepeatedA1000(b *testing.B) {
	dbPath := filepath.Join(b.TempDir(), "bench.db")
	s, err := Open(dbPath, OpenOptions{Name: "bench-1000", CreateIfMissing: true})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	b.Cleanup(func() { _ = s.Close() })

	seedSyntheticSearchCorpus(b, s, 1000)

	ctx := context.Background()
	query := strings.Repeat("a", 4096)
	for b.Loop() {
		var total int
		if err := s.Read(ctx, func(tx core.ReadTx) error {
			var err error
			_, total, err = tx.SearchPosts(query, "", false, 20, 0)
			return err
		}); err != nil {
			b.Fatalf("SearchPosts: %v", err)
		}
		if total != 10 {
			b.Fatalf("total = %d, want 10", total)
		}
	}
}

// A correlated reply count runs for every displayed post. An empty DB is
// deliberate here. A new board has no ANALYZE statistics to guide SQLite.
func TestReplyCountsLookUpParent(t *testing.T) {
	store := openTestStore(t, "atlas")
	rows, err := store.reader.QueryContext(t.Context(),
		`EXPLAIN QUERY PLAN SELECT `+postSelectCols+` FROM posts p WHERE p.id = ?`, "P0001")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	// Allow a covering or composite index as long as SQLite constrains
	// the lookup by parent. Merely filtering on superseded_by is too broad.
	for _, step := range plan {
		if strings.Contains(step, "parent_id=?") {
			return
		}
	}
	t.Fatalf("reply count has no parent lookup: %v", plan)
}
