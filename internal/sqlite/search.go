package sqlite

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/internal/core"
	moderncsqlite "modernc.org/sqlite"
)

const (
	maxSearchTerms          = 32
	maxSearchQueryBytes     = 4096 // Aligned with core.maxQueryBytes.
	maxFTS5TermRunes        = 64
	lowDiversityMinRunes    = 12
	lowDiversityMaxTrigrams = 4
)

var postIDRe = regexp.MustCompile(`^[Pp]\d+$`)

func init() {
	if err := moderncsqlite.RegisterDeterministicScalarFunction(
		"u_lower",
		1,
		func(_ *moderncsqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if len(args) != 1 || args[0] == nil {
				return nil, nil
			}
			switch v := args[0].(type) {
			case string:
				return strings.ToLower(v), nil
			case []byte:
				return strings.ToLower(string(v)), nil
			default:
				return strings.ToLower(fmt.Sprint(v)), nil
			}
		},
	); err != nil {
		panic(fmt.Sprintf("register sqlite u_lower function: %v", err))
	}
}

// SearchPosts performs hybrid search combining exact post ID matching, FTS5
// trigram lookup for terms of 3+ runes (with prefilter prefix truncation and
// exact per-column verification for terms over 64 runes or low-diversity
// repetitive terms of 12+ runes), and Unicode case-insensitive substring
// matching (instr with u_lower) for shorter terms such as 2-character Chinese
// words. Short (<3-rune), long (>64-rune), low-diversity repetitive, and
// newline-containing 3..64-rune terms match title, summary, body, and each ref
// independently (via json_each(p.refs_json)) to avoid false-positive matches
// across column or ref boundaries.
//
// Known limitation: SQLite FTS5 trigram case-folding can differ from Go's
// strings.ToLower (used by u_lower) on Turkish 'İ' (U+0130).
func (r *readTx) SearchPosts(query, track string, includeHistory bool, limit, offset int) ([]core.Post, int, error) {
	if len(query) > maxSearchQueryBytes {
		return nil, 0, fmt.Errorf("search query exceeds %d bytes", maxSearchQueryBytes)
	}
	if !utf8.ValidString(query) {
		return nil, 0, fmt.Errorf("search query must be valid UTF-8")
	}
	if strings.ContainsRune(query, '\x00') {
		return nil, 0, fmt.Errorf("search query contains NUL byte")
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, 0, nil
	}

	var exactID string
	if postIDRe.MatchString(q) {
		exactID = strings.ToUpper(q)
	}

	terms := dedupeSearchTerms(splitSearchTerms(q))
	if len(terms) == 0 && exactID == "" {
		return nil, 0, nil
	}

	var conds []string
	var args []any
	if track != "" {
		conds = append(conds, "p.track = ?")
		args = append(args, track)
	}
	if !includeHistory {
		conds = append(conds, "p.superseded_by = ''")
	}

	const verifyCond = "(instr(u_lower(p.title), ?) > 0 OR instr(u_lower(p.summary), ?) > 0 OR instr(u_lower(p.body), ?) > 0 OR EXISTS (SELECT 1 FROM json_each(p.refs_json) WHERE instr(u_lower(value), ?) > 0))"

	var matchConds []string
	var matchArgs []any
	var ftsExprs []string
	seenFTSPrefixes := make(map[string]struct{})
	for _, term := range terms {
		isIDTerm := exactID == "" && postIDRe.MatchString(term)
		lowerTerm := strings.ToLower(term)
		runeCount := utf8.RuneCountInString(term)
		if isIDTerm {
			// Never merge isIDTerm into ftsExprs: p.id = UPPER(?) must match even if absent from posts_fts.
			if runeCount >= 3 {
				prefixRaw, needsVerify := ftsPrefilterPrefix(term)
				if needsVerify {
					exactCond := "(p.id IN (SELECT post_id FROM posts_fts WHERE posts_fts MATCH ?) AND " + verifyCond + ")"
					matchConds = append(matchConds, "(p.id = UPPER(?) OR "+exactCond+")")
					matchArgs = append(matchArgs, term, quoteFTS5(prefixRaw), lowerTerm, lowerTerm, lowerTerm, lowerTerm)
				} else {
					matchConds = append(matchConds, "(p.id = UPPER(?) OR p.id IN (SELECT post_id FROM posts_fts WHERE posts_fts MATCH ?))")
					matchArgs = append(matchArgs, term, quoteFTS5(prefixRaw))
				}
			} else {
				matchConds = append(matchConds, "(p.id = UPPER(?) OR "+verifyCond+")")
				matchArgs = append(matchArgs, term, lowerTerm, lowerTerm, lowerTerm, lowerTerm)
			}
		} else if runeCount >= 3 {
			prefixRaw, needsVerify := ftsPrefilterPrefix(term)
			prefixKey := strings.ToLower(prefixRaw)
			if _, seen := seenFTSPrefixes[prefixKey]; !seen {
				seenFTSPrefixes[prefixKey] = struct{}{}
				ftsExprs = append(ftsExprs, quoteFTS5(prefixRaw))
			}
			if needsVerify {
				matchConds = append(matchConds, verifyCond)
				matchArgs = append(matchArgs, lowerTerm, lowerTerm, lowerTerm, lowerTerm)
			}
		} else {
			matchConds = append(matchConds, verifyCond)
			matchArgs = append(matchArgs, lowerTerm, lowerTerm, lowerTerm, lowerTerm)
		}
	}
	if len(ftsExprs) > 0 {
		// Prepend combined FTS5 lookup so SQLite narrows via the index before verifyCond scans.
		matchConds = append([]string{"p.id IN (SELECT post_id FROM posts_fts WHERE posts_fts MATCH ?)"}, matchConds...)
		matchArgs = append([]any{strings.Join(ftsExprs, " AND ")}, matchArgs...)
	}

	if exactID != "" {
		if len(matchConds) > 0 {
			conds = append(conds, "(p.id = ? OR ("+strings.Join(matchConds, " AND ")+"))")
			args = append(args, exactID)
			args = append(args, matchArgs...)
		} else {
			conds = append(conds, "p.id = ?")
			args = append(args, exactID)
		}
	} else {
		conds = append(conds, matchConds...)
		args = append(args, matchArgs...)
	}

	where := buildWhere(conds)

	var orderBy string
	var orderArgs []any
	if exactID != "" {
		orderBy = " ORDER BY CASE WHEN p.id = ? THEN 0 ELSE 1 END, p.rowid DESC"
		orderArgs = append(orderArgs, exactID)
	} else {
		orderBy = " ORDER BY p.rowid DESC"
	}

	queryArgs := make([]any, 0, len(args)+len(orderArgs)+2)
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, orderArgs...)

	querySQL := `SELECT ` + postSelectCols + `, COUNT(*) OVER() AS total_count FROM posts p` + where + orderBy
	querySQL, queryArgs = appendPagination(querySQL, queryArgs, limit, offset)

	rows, err := r.tx.Query(querySQL, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("search posts: %w", err)
	}
	defer rows.Close()

	posts, total, err := scanPostsWithTotal(rows)
	if err != nil {
		return nil, 0, fmt.Errorf("scan search posts: %w", err)
	}
	// Out-of-bounds pagination yields zero rows from COUNT(*) OVER(), so
	// re-evaluate where to report the exact total.
	if len(posts) == 0 && offset > 0 {
		if err := r.tx.QueryRow(`SELECT count(*) FROM posts p`+where, args...).Scan(&total); err != nil {
			return nil, 0, fmt.Errorf("count search posts: %w", err)
		}
	}
	return posts, total, nil
}

func scanPostsWithTotal(rows *sql.Rows) ([]core.Post, int, error) {
	var posts []core.Post
	var total int
	for rows.Next() {
		var p core.Post
		var refsJSON string
		if err := rows.Scan(
			&p.ID, &p.Author, &p.CreatedAt, &p.Title, &p.Summary, &p.Kind, &p.Track, &p.Body,
			&p.ParentID, &p.Relation, &p.Supersedes, &p.SupersededBy, &p.RootID, &p.CurrentID,
			&refsJSON, &p.Version, &p.Replies, &total,
		); err != nil {
			return nil, 0, err
		}
		refs, err := decodeStringSlice(refsJSON)
		if err != nil {
			return nil, 0, fmt.Errorf("decode post refs: %w", err)
		}
		p.Refs = refs
		posts = append(posts, p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return posts, total, nil
}

// dedupeSearchTerms removes duplicate terms case-insensitively while
// preserving first-occurrence order.
func dedupeSearchTerms(terms []string) []string {
	if len(terms) <= 1 {
		return terms
	}
	seen := make(map[string]struct{}, len(terms))
	out := make([]string, 0, len(terms))
	for _, term := range terms {
		key := strings.ToLower(term)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, term)
	}
	return out
}

// ftsPrefilterPrefix returns the FTS5 trigram prefilter prefix for term and
// whether callers must also verify the full term with verifyCond. For
// low-diversity terms of at least lowDiversityMinRunes runes whose first
// maxFTS5TermRunes runes contain at most lowDiversityMaxTrigrams distinct
// lowercased trigrams, it truncates the prefix to the end of the last newly
// seen trigram so FTS5 avoids expensive phrase matching over repetitive runs.
func ftsPrefilterPrefix(term string) (prefix string, needsVerify bool) {
	win := firstNRunes(term, maxFTS5TermRunes)
	wRunes := []rune(win)
	if len(wRunes) >= lowDiversityMinRunes {
		seen := make(map[string]struct{}, lowDiversityMaxTrigrams+1)
		lastNewEnd := 3
		for i := 0; i <= len(wRunes)-3; i++ {
			// Index wRunes directly because lowercasing (e.g. Turkish 'İ'
			// U+0130) can change the rune count.
			tri := strings.ToLower(string(wRunes[i : i+3]))
			if _, ok := seen[tri]; !ok {
				seen[tri] = struct{}{}
				lastNewEnd = i + 3
				if len(seen) > lowDiversityMaxTrigrams {
					break
				}
			}
		}
		if len(seen) <= lowDiversityMaxTrigrams {
			return string(wRunes[:lastNewEnd]), true
		}
	}
	if utf8.RuneCountInString(term) > maxFTS5TermRunes {
		return win, true
	}
	return term, strings.ContainsRune(term, '\n')
}

// firstNRunes returns the prefix of s containing at most n runes, slicing
// cleanly on rune boundaries.
func firstNRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}

// quoteFTS5 wraps a literal search string in double quotes with internal
// quotes doubled so FTS5 operators and punctuation are treated literally.
func quoteFTS5(term string) string {
	return `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
}

// splitSearchTerms splits q on whitespace while keeping double-quoted phrases
// intact. Unbalanced quotes degrade gracefully by treating the remainder as a
// literal token.
func splitSearchTerms(q string) []string {
	var terms []string
	var buf strings.Builder
	inQuote := false

	flush := func() {
		if buf.Len() > 0 {
			terms = append(terms, buf.String())
			buf.Reset()
		}
	}

	for _, r := range q {
		if len(terms) >= maxSearchTerms {
			return terms
		}
		switch {
		case r == '"':
			if inQuote {
				flush()
				inQuote = false
			} else {
				flush()
				inQuote = true
			}
		case unicode.IsSpace(r) && !inQuote:
			flush()
		default:
			buf.WriteRune(r)
		}
	}
	if len(terms) < maxSearchTerms {
		flush()
	}
	return terms
}
