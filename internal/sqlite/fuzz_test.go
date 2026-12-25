package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/internal/core"
)

func FuzzSearchPosts(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		"\t\n\r",
		"\u3000",
		"对空",
		"漏怪",
		"第七回",
		"Fill",
		"fill",
		"P0001",
		"p0001",
		"P0001 对空",
		"P1",
		"OR",
		"NEAR",
		`"`,
		`""`,
		`"   "`,
		"*",
		"-",
		"(",
		")",
		":",
		"OR NEAR * - ( ) :",
		`"OR NEAR * (foo)"`,
		`unclosed "quote test`,
		"title:Fill",
		"NEAR/2 (对空 Fill)",
		"' OR '1'='1",
		`"; DROP TABLE posts; --`,
		`') UNION SELECT * FROM posts --`,
		"/* comment */ SELECT 1",
		"\x00",
		"abc\x00def",
		"\x00对空",
		"\xff",
		strings.Repeat("\xff", 65),
		strings.Repeat("ä", 70),
		strings.Repeat("Ä", 70),
		strings.Repeat("检索长词Alphaβ", 8),
		strings.Repeat("检索长词ALPHA\u0392", 8),
		strings.Repeat("a", 4096),
		strings.Repeat("对空 ", maxSearchTerms+20),
		strings.Repeat(`"`, 512),
		strings.Repeat("第七回 ", maxSearchTerms+5),
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	s, err := Open(filepath.Join(f.TempDir(), "fuzz.db"), OpenOptions{
		Name:            "fuzz-board",
		CreateIfMissing: true,
	})
	if err != nil {
		f.Fatalf("open fuzz store: %v", err)
	}
	f.Cleanup(func() {
		_ = s.Close()
	})

	ctx := context.Background()
	if err := s.Write(ctx, func(tx core.WriteTx) error {
		posts := []core.Post{
			{
				ID:        "P0001",
				Author:    "alice",
				CreatedAt: "2026-12-24T10:00:00Z",
				Title:     "第七回合战报",
				Summary:   "对空不足与漏怪",
				Kind:      core.KindEvidence,
				Track:     "combat",
				Body:      "R14 Fill phase suffered air leak. Special chars: OR NEAR * - ( ) : \"x\"",
				RootID:    "P0001",
				CurrentID: "P0001",
				Refs:      []string{"atlas/r14.log", "rx"},
				Version:   1,
			},
			{
				ID:        "P0002",
				Author:    "bob",
				CreatedAt: "2026-12-24T10:01:00Z",
				Title:     "复盘 P0001",
				Summary:   "SQL literal test",
				Kind:      core.KindReview,
				Track:     "review",
				Body:      "Quoted ' OR '1'='1 and P1 token.",
				RootID:    "P0002",
				CurrentID: "P0002",
				Version:   1,
			},
			{
				ID:           "P0003",
				Author:       "alice",
				CreatedAt:    "2026-12-24T10:02:00Z",
				Title:        "旧版本",
				Summary:      "对空历史",
				Kind:         core.KindNote,
				Track:        "combat",
				Body:         "第七回 superseded draft",
				SupersededBy: "P0001",
				RootID:       "P0003",
				CurrentID:    "P0001",
				Version:      1,
			},
			{
				ID:        "P0004",
				Author:    "alice",
				CreatedAt: "2026-12-24T10:03:00Z",
				Title:     "Unicode long phrase",
				Summary:   "accented CJK Latin Greek",
				Kind:      core.KindNote,
				Track:     "combat",
				Body:      strings.Repeat("ä", 70) + " " + strings.Repeat("检索长词Alphaβ", 8),
				RootID:    "P0004",
				CurrentID: "P0004",
				Version:   1,
			},
		}
		for _, p := range posts {
			if err := tx.InsertPost(p); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		f.Fatalf("seed fuzz store: %v", err)
	}

	f.Fuzz(func(t *testing.T, query string) {
		var posts []core.Post
		var total int
		err := s.Read(ctx, func(tx core.ReadTx) error {
			var readErr error
			posts, total, readErr = tx.SearchPosts(query, "", false, 20, 0)
			return readErr
		})

		if len(query) > maxSearchQueryBytes || !utf8.ValidString(query) || strings.ContainsRune(query, '\x00') {
			if err == nil {
				t.Fatalf("expected error for invalid query %q (len=%d validUTF8=%v), got nil", query, len(query), utf8.ValidString(query))
			}
			return
		}
		if err != nil {
			t.Fatalf("SearchPosts(%q) returned unexpected error: %v", query, err)
		}
		if total < len(posts) || total < 0 {
			t.Fatalf("SearchPosts(%q) invalid counts: len=%d total=%d", query, len(posts), total)
		}
		if len(posts) > 20 {
			t.Fatalf("SearchPosts(%q) exceeded limit: len=%d", query, len(posts))
		}
		for _, p := range posts {
			if p.SupersededBy != "" {
				t.Fatalf("SearchPosts(%q) returned superseded post %s (superseded_by=%s)", query, p.ID, p.SupersededBy)
			}
		}
	})
}

func FuzzSplitSearchTerms(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		`""`,
		`"   "`,
		"对空 漏怪 第七回",
		`"quoted phrase" unquoted`,
		`"unclosed quote`,
		strings.Repeat("a ", maxSearchTerms+20),
		strings.Repeat(`"t" `, maxSearchTerms+10),
		strings.Repeat("对空", 500),
		"P0001 对空",
		"OR NEAR * - ( ) :",
		"\x00\x01\xff\xfe",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, query string) {
		terms := splitSearchTerms(query)
		if len(terms) > maxSearchTerms {
			t.Fatalf("splitSearchTerms(%q) returned %d terms, want <= %d", query, len(terms), maxSearchTerms)
		}
		for i, term := range terms {
			if term == "" {
				t.Fatalf("splitSearchTerms(%q) returned empty term at index %d", query, i)
			}
		}
	})
}
