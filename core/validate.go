package core

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	maxBodyBytes      = 256 * 1024
	maxNoteBytes      = 64 * 1024
	maxQuoteBytes     = 64 * 1024
	maxTitleRunes     = 512
	maxSummaryRunes   = 1024
	maxAnchorRunes    = 512
	maxHeadlineRunes  = 512
	maxNextStepRunes  = 1024
	maxShortFieldLen  = 256
	maxEvidenceRunes  = 512
	maxQueryBytes     = 4096
	maxCursorBytes    = 4096
	maxIDBytes        = 64
	maxRefItemBytes   = 512
	maxRequestIDLen   = 200
	maxRefsCount      = 50
	maxEdgeIDsCount   = 50
	derivedTitleRunes = 80
	defaultPageLimit  = 20
	maxPageLimit      = 200
	defaultThreadDep  = 1
	maxThreadDep      = 10
)

var validPostKinds = map[string]bool{
	KindNote:     true,
	KindIdea:     true,
	KindProposal: true,
	KindReview:   true,
	KindEvidence: true,
	KindDecision: true,
	KindHandoff:  true,
}

var validItemKinds = map[string]bool{
	ItemReview:   true,
	ItemQuestion: true,
	ItemAction:   true,
}

var validRelations = map[string]bool{
	RelReply:      true,
	RelCites:      true,
	RelSupports:   true,
	RelChallenges: true,
	RelSupersedes: true,
}

var validDispositions = map[string]bool{
	DispositionAccept:    true,
	DispositionChallenge: true,
	DispositionDefer:     true,
	DispositionDecline:   true,
}

var validReopenReasons = map[string]bool{
	ReopenRegression: true,
	ReopenFollowup:   true,
}

var validStatuses = map[string]bool{
	StatusOpen:      true,
	StatusClaimed:   true,
	StatusResponded: true,
	StatusResolved:  true,
}

func invalidf(format string, args ...any) *Error {
	return &Error{
		Code:    ErrInvalid,
		Message: fmt.Sprintf(format, args...),
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// strings.ToUpper and strings.ToLower can replace malformed bytes. Keep
// those bytes intact for validation before doing any case conversion.
func normalizeCase(raw string, convert func(string) string) string {
	trimmed := strings.TrimSpace(raw)
	if !utf8.ValidString(trimmed) {
		return trimmed
	}
	return convert(trimmed)
}

func normalizeID(raw string) string {
	return normalizeCase(raw, strings.ToUpper)
}

func matchesPrefixDigits(s string, prefix byte) bool {
	if len(s) < 2 {
		return false
	}
	p := s[0]
	if p != prefix && p != prefix+32 {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func matchesPostID(s string) bool {
	return matchesPrefixDigits(s, 'P')
}

func matchesItemID(s string) bool {
	return matchesPrefixDigits(s, 'I')
}

func dedupeStrings(in []string, normalize func(string) string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		v := normalize(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func appendUnique(slice []string, val string) []string {
	if val == "" {
		return slice
	}
	for _, existing := range slice {
		if existing == val {
			return slice
		}
	}
	return append(slice, val)
}

func normalizeOp(op string) string {
	return normalizeCase(op, strings.ToLower)
}

func normalizeRequest(req Request) Request {
	req.Op = normalizeOp(req.Op)
	req.Actor = strings.TrimSpace(req.Actor)
	req.Author = strings.TrimSpace(req.Author)
	req.Track = strings.TrimSpace(req.Track)
	req.Target = normalizeID(req.Target)
	req.PostID = normalizeID(req.PostID)
	req.Kind = normalizeCase(req.Kind, strings.ToLower)
	req.Relation = normalizeCase(req.Relation, strings.ToLower)
	req.Disposition = normalizeCase(req.Disposition, strings.ToUpper)
	req.Reason = normalizeCase(req.Reason, strings.ToLower)
	if req.Op == OpReopen && req.Reason == "" {
		req.Reason = ReopenRegression
	}
	req.Status = normalizeCase(req.Status, strings.ToUpper)
	req.Filter = normalizeCase(req.Filter, strings.ToLower)
	req.To = strings.TrimSpace(req.To)
	req.Consumer = strings.TrimSpace(req.Consumer)
	req.Title = strings.TrimSpace(req.Title)
	req.Summary = strings.TrimSpace(req.Summary)
	req.Headline = strings.TrimSpace(req.Headline)
	req.NextStep = strings.TrimSpace(req.NextStep)
	req.State = strings.TrimSpace(req.State)
	req.Note = strings.TrimSpace(req.Note)
	req.Cursor = strings.TrimSpace(req.Cursor)
	req.Evidence = strings.TrimSpace(req.Evidence)
	if matchesPostID(req.Evidence) {
		req.Evidence = strings.ToUpper(req.Evidence)
	}
	req.Refs = dedupeStrings(req.Refs, strings.TrimSpace)
	req.Cites = dedupeStrings(req.Cites, normalizeID)
	req.Supports = dedupeStrings(req.Supports, normalizeID)
	req.Challenges = dedupeStrings(req.Challenges, normalizeID)
	return req
}

// IsWrite reports whether the operation modifies project state, including
// a consumer's acknowledgment cursor. Unknown operations are not writes.
func (r Request) IsWrite() bool {
	switch normalizeOp(r.Op) {
	case OpPost, OpReply, OpRevise, OpAsk, OpClaim, OpRespond, OpImplement,
		OpVerify, OpResolve, OpReopen, OpAck, OpSetTrack, OpPluginSet, OpPluginWrite:
		return true
	}
	return false
}

// CanCreateProject reports whether the operation can be the first in a
// project. Call ValidateLocalCreateRequest before opening a new store.
func (r Request) CanCreateProject() bool {
	if normalizeOp(r.Op) != OpPost {
		return false
	}
	r = normalizeRequest(r)
	return r.Plugin == nil && r.Target == "" && len(r.Cites) == 0 && len(r.Supports) == 0 && len(r.Challenges) == 0
}

// ValidateLocalCreateRequest performs stateless normalization and validation on
// req before opening or creating a local project store, so invalid local
// creation requests fail without touching disk.
//
// Callers must disable createIfMissing when req references existing post IDs
// (Target, Cites, Supports, Challenges), since this function does not inspect
// store state. Operations other than OpPost receive bounds-only validation.
// Callers should also validate utf8.ValidString(IdentityFromContext(ctx))
// separately before creating a local store.
func ValidateLocalCreateRequest(req Request) error {
	req = normalizeRequest(req)
	if err := validateBounds(req); err != nil {
		return err
	}
	if req.Op == OpPost {
		if err := requireBody(req.Body); err != nil {
			return err
		}
		if err := validatePostKind(firstNonEmpty(req.Kind, KindNote)); err != nil {
			return err
		}
		if req.Target != "" {
			relKind := firstNonEmpty(req.Relation, RelCites)
			if err := validateRelation(relKind); err != nil {
				return err
			}
			if relKind == RelSupersedes {
				return invalidf("use revise to supersede a post")
			}
		}
	}
	return nil
}

func validateRequestID(id string) error {
	if id == "" {
		return nil
	}
	if len(id) > maxRequestIDLen {
		return invalidf("request_id exceeds %d bytes", maxRequestIDLen)
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7e {
			return invalidf("request_id must contain only printable ASCII characters without spaces")
		}
	}
	return nil
}

func validateBounds(req Request) error {
	if req.FoldByTrack && (req.Op != OpBrief || req.IncludeHistory || req.Limit < 0 || req.Offset < 0) {
		return invalidf("fold_by_track requires brief, current posts and non-negative pagination")
	}
	if req.Compact {
		switch req.Op {
		case OpShow, OpThread, OpBrief, OpListPosts, OpListItems, OpSearch, OpCatchup, OpHistory:
		default:
			return invalidf("compact requires a post or review read")
		}
	}
	if req.Op == OpThread && (req.Offset < 0 || (req.Offset > 0 && req.Depth > 1)) {
		return invalidf("thread offset must be non-negative and requires depth 1")
	}
	if err := validateRequestID(req.RequestID); err != nil {
		return err
	}
	if len(req.Body) > maxBodyBytes {
		return invalidf("body exceeds %d bytes", maxBodyBytes)
	}
	if len(req.Note) > maxNoteBytes {
		return invalidf("note exceeds %d bytes", maxNoteBytes)
	}
	if len(req.Quote) > maxQuoteBytes {
		return invalidf("quote exceeds %d bytes", maxQuoteBytes)
	}
	if utf8.RuneCountInString(req.Title) > maxTitleRunes {
		return invalidf("title exceeds %d characters", maxTitleRunes)
	}
	if utf8.RuneCountInString(req.Summary) > maxSummaryRunes {
		return invalidf("summary exceeds %d characters", maxSummaryRunes)
	}
	if utf8.RuneCountInString(req.Anchor) > maxAnchorRunes {
		return invalidf("anchor exceeds %d characters", maxAnchorRunes)
	}
	if utf8.RuneCountInString(req.Headline) > maxHeadlineRunes {
		return invalidf("headline exceeds %d characters", maxHeadlineRunes)
	}
	if utf8.RuneCountInString(req.NextStep) > maxNextStepRunes {
		return invalidf("next_step exceeds %d characters", maxNextStepRunes)
	}
	if utf8.RuneCountInString(req.Actor) > maxShortFieldLen {
		return invalidf("actor exceeds %d characters", maxShortFieldLen)
	}
	if utf8.RuneCountInString(req.Author) > maxShortFieldLen {
		return invalidf("author exceeds %d characters", maxShortFieldLen)
	}
	if utf8.RuneCountInString(req.Evidence) > maxEvidenceRunes {
		return invalidf("evidence exceeds %d characters", maxEvidenceRunes)
	}
	if len(req.Query) > maxQueryBytes {
		return invalidf("query exceeds %d bytes", maxQueryBytes)
	}
	if strings.IndexByte(req.Query, 0) >= 0 {
		return invalidf("query must not contain null bytes")
	}
	if len(req.Cursor) > maxCursorBytes {
		return invalidf("cursor exceeds %d bytes", maxCursorBytes)
	}
	if strings.IndexByte(req.Cursor, 0) >= 0 {
		return invalidf("cursor must not contain null bytes")
	}
	if len(req.Target) > maxIDBytes {
		return invalidf("target exceeds %d bytes", maxIDBytes)
	}
	if strings.IndexByte(req.Target, 0) >= 0 {
		return invalidf("target must not contain null bytes")
	}
	if len(req.PostID) > maxIDBytes {
		return invalidf("post_id exceeds %d bytes", maxIDBytes)
	}
	if strings.IndexByte(req.PostID, 0) >= 0 {
		return invalidf("post_id must not contain null bytes")
	}
	if utf8.RuneCountInString(req.Track) > maxShortFieldLen {
		return invalidf("track exceeds %d characters", maxShortFieldLen)
	}
	if utf8.RuneCountInString(req.To) > maxShortFieldLen {
		return invalidf("to exceeds %d characters", maxShortFieldLen)
	}
	if utf8.RuneCountInString(req.Consumer) > maxShortFieldLen {
		return invalidf("consumer exceeds %d characters", maxShortFieldLen)
	}
	if utf8.RuneCountInString(req.State) > maxShortFieldLen {
		return invalidf("state exceeds %d characters", maxShortFieldLen)
	}
	if utf8.RuneCountInString(req.Reason) > maxShortFieldLen {
		return invalidf("reason exceeds %d characters", maxShortFieldLen)
	}
	if len(req.Refs) > maxRefsCount {
		return invalidf("refs exceeds %d entries", maxRefsCount)
	}
	for _, ref := range req.Refs {
		if len(ref) > maxRefItemBytes {
			return invalidf("ref entry exceeds %d bytes", maxRefItemBytes)
		}
	}
	if len(req.Cites) > maxEdgeIDsCount {
		return invalidf("cites exceeds %d entries", maxEdgeIDsCount)
	}
	if len(req.Supports) > maxEdgeIDsCount {
		return invalidf("supports exceeds %d entries", maxEdgeIDsCount)
	}
	if len(req.Challenges) > maxEdgeIDsCount {
		return invalidf("challenges exceeds %d entries", maxEdgeIDsCount)
	}
	for _, group := range []struct {
		name string
		ids  []string
	}{
		{"cites", req.Cites},
		{"supports", req.Supports},
		{"challenges", req.Challenges},
	} {
		for _, id := range group.ids {
			if len(id) > maxIDBytes {
				return invalidf("%s entry exceeds %d bytes", group.name, maxIDBytes)
			}
		}
	}
	return req.ValidateText()
}

// ValidateText rejects invalid UTF-8 and embedded null bytes. Call before
// JSON encoding, which can silently replace invalid bytes with U+FFFD.
func (req Request) ValidateText() error {
	if err := validatePluginCall(req); err != nil {
		return err
	}
	for _, f := range []struct {
		name string
		val  string
	}{
		{"op", req.Op},
		{"request_id", req.RequestID},
		{"kind", req.Kind},
		{"relation", req.Relation},
		{"disposition", req.Disposition},
		{"status", req.Status},
		{"filter", req.Filter},
		{"actor", req.Actor},
		{"author", req.Author},
		{"consumer", req.Consumer},
		{"track", req.Track},
		{"to", req.To},
		{"target", req.Target},
		{"post_id", req.PostID},
		{"query", req.Query},
		{"cursor", req.Cursor},
		{"evidence", req.Evidence},
		{"body", req.Body},
		{"note", req.Note},
		{"quote", req.Quote},
		{"title", req.Title},
		{"summary", req.Summary},
		{"anchor", req.Anchor},
		{"headline", req.Headline},
		{"next_step", req.NextStep},
		{"state", req.State},
		{"reason", req.Reason},
	} {
		if strings.IndexByte(f.val, 0) >= 0 {
			return invalidf("%s must not contain null bytes", f.name)
		}
		if !utf8.ValidString(f.val) {
			return invalidf("%s must be valid UTF-8", f.name)
		}
	}
	for _, group := range []struct {
		name   string
		values []string
	}{
		{"ref", req.Refs},
		{"cites", req.Cites},
		{"supports", req.Supports},
		{"challenges", req.Challenges},
	} {
		for _, value := range group.values {
			if strings.IndexByte(value, 0) >= 0 {
				return invalidf("%s entry must not contain null bytes", group.name)
			}
			if !utf8.ValidString(value) {
				return invalidf("%s entry must be valid UTF-8", group.name)
			}
		}
	}
	return nil
}

func validatePostKind(kind string) error {
	if !validPostKinds[kind] {
		return invalidf("invalid post kind %q", kind)
	}
	return nil
}

func validateItemKind(kind string) error {
	if !validItemKinds[kind] {
		return invalidf("invalid item kind %q", kind)
	}
	return nil
}

func validateRelation(rel string) error {
	if !validRelations[rel] {
		return invalidf("invalid relation %q", rel)
	}
	return nil
}

func validateDisposition(d string) error {
	if !validDispositions[d] {
		return invalidf("invalid disposition %q (expected ACCEPT, CHALLENGE, DEFER, or DECLINE)", d)
	}
	return nil
}

func validateReopenReason(reason string) error {
	if !validReopenReasons[reason] {
		return invalidf("invalid reopen reason %q (expected regression or followup)", reason)
	}
	return nil
}

func validateStatus(s string) error {
	if !validStatuses[s] {
		return invalidf("invalid status %q", s)
	}
	return nil
}

func requireBody(body string) error {
	if strings.TrimSpace(body) == "" {
		return invalidf("body is required")
	}
	return nil
}

func requireTarget(target string) error {
	if target == "" {
		return invalidf("target is required")
	}
	return nil
}

func deriveTitle(body string) string {
	var fallback string
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if fallback == "" {
			fallback = trimmed
		}
		cleaned := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		if cleaned != "" {
			return truncateRunes(cleaned, derivedTitleRunes)
		}
	}
	return truncateRunes(fallback, derivedTitleRunes)
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}

func clampLimit(limit, def, max int) int {
	if limit <= 0 {
		return def
	}
	if limit > max {
		return max
	}
	return limit
}

func clampOffset(offset int) int {
	if offset < 0 {
		return 0
	}
	return offset
}

func clampDepth(depth, def, max int) int {
	if depth <= 0 {
		return def
	}
	if depth > max {
		return max
	}
	return depth
}
