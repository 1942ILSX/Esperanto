// Package core defines the project operations, domain types, and business
// rules shared by the CLI, local Web UI, and remote server.
package core

import (
	"context"
	"encoding/json"
)

// SchemaVersion is the JSON contract version returned by every operation.
const SchemaVersion = 1

// DefaultTrack is assigned to posts that do not specify a track.
const DefaultTrack = "inbox"

// Operation names accepted by Request.Op.
const (
	OpBrief      = "brief"
	OpShow       = "show"
	OpThread     = "thread"
	OpSearch     = "search"
	OpCatchup    = "catchup"
	OpHistory    = "history"
	OpListPosts  = "list_posts"
	OpListItems  = "list_items"
	OpListTracks = "list_tracks"

	OpPost      = "post"
	OpReply     = "reply"
	OpRevise    = "revise"
	OpAsk       = "ask"
	OpClaim     = "claim"
	OpRespond   = "respond"
	OpImplement = "implement"
	OpVerify    = "verify"
	OpResolve   = "resolve"
	OpReopen    = "reopen"
	OpAck       = "ack"
	OpSetTrack  = "set_track"
)

// Item workflow statuses. Verification and resolution are tracked separately.
const (
	StatusOpen      = "OPEN"
	StatusClaimed   = "CLAIMED"
	StatusResponded = "RESPONDED"
	StatusResolved  = "RESOLVED"
)

// Item resolution dispositions.
const (
	DispositionAccept    = "ACCEPT"
	DispositionChallenge = "CHALLENGE"
	DispositionDefer     = "DEFER"
	DispositionDecline   = "DECLINE"
)

// Item reopen reasons.
const (
	ReopenRegression = "regression"
	ReopenFollowup   = "followup"
)

// Post kinds.
const (
	KindNote     = "note"
	KindIdea     = "idea"
	KindProposal = "proposal"
	KindReview   = "review"
	KindEvidence = "evidence"
	KindDecision = "decision"
	KindHandoff  = "handoff"
)

// Item kinds.
const (
	ItemReview   = "review"
	ItemQuestion = "question"
	ItemAction   = "action"
)

// Directed relation kinds between posts.
const (
	RelReply      = "reply"
	RelCites      = "cites"
	RelSupports   = "supports"
	RelChallenges = "challenges"
	RelSupersedes = "supersedes"
)

// Stable machine-readable Error.Code values.
const (
	ErrInvalid      = "invalid"
	ErrUnauthorized = "unauthorized"
	ErrForbidden    = "forbidden"
	ErrNotFound     = "not_found"
	ErrConflict     = "conflict"
	ErrTooLarge     = "too_large"
	ErrUnavailable  = "unavailable"
	ErrInternal     = "internal"
)

type contextKey int

const identityKey contextKey = iota

// WithIdentity returns a child context tagged with the authenticated principal
// (OS user or HTTP caller identity). Display authorship (Request.Actor) never
// overrides this identity.
func WithIdentity(ctx context.Context, identity string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, identityKey, identity)
}

// IdentityFromContext returns the authenticated principal for ctx, defaulting
// to "local" when no identity was attached.
func IdentityFromContext(ctx context.Context) string {
	if ctx == nil {
		return "local"
	}
	if v, ok := ctx.Value(identityKey).(string); ok && v != "" {
		return v
	}
	return "local"
}

// Executor operates on a single project. Callers authenticate the principal
// and attach it with WithIdentity before calling Execute.
type Executor interface {
	Execute(context.Context, Request) (Result, error)
}

// Project identifies a single Esperanto project scope.
type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Reference names a record without choosing a host, credential or alias.
// Recipients select their own project and compare both its name and ID.
type Reference struct {
	Project Project `json:"project"`
	Target  string  `json:"target"`
}

// Valid reports whether r identifies one post or review in a named project.
func (r Reference) Valid() bool {
	return r.Project.ID != "" && ValidateProjectName(r.Project.Name) == nil &&
		(matchesPostID(r.Target) || matchesItemID(r.Target))
}

// Relation records a directed edge from FromID to ToID.
type Relation struct {
	FromID    string `json:"from_id"`
	ToID      string `json:"to_id"`
	Kind      string `json:"kind"`
	CreatedAt string `json:"created_at"`
}

// Request describes one read or write operation against a project.
// Target identifies the record being acted on. Actor is a display name (--as),
// not a security principal. RequestID identifies a logical mutation across
// retries.
type Request struct {
	Plugin *PluginCall `json:"plugin,omitempty"`

	Op              string   `json:"op"`
	Actor           string   `json:"actor,omitempty"`
	Author          string   `json:"author,omitempty"`
	RequestID       string   `json:"request_id,omitempty"`
	Target          string   `json:"target,omitempty"`
	Body            string   `json:"body,omitempty"`
	Title           string   `json:"title,omitempty"`
	Summary         string   `json:"summary,omitempty"`
	Kind            string   `json:"kind,omitempty"`
	Track           string   `json:"track,omitempty"`
	Relation        string   `json:"relation,omitempty"`
	Refs            []string `json:"refs,omitempty"`
	Cites           []string `json:"cites,omitempty"`
	Supports        []string `json:"supports,omitempty"`
	Challenges      []string `json:"challenges,omitempty"`
	To              string   `json:"to,omitempty"`
	Quote           string   `json:"quote,omitempty"`
	Anchor          string   `json:"anchor,omitempty"`
	PostID          string   `json:"post_id,omitempty"`
	Evidence        string   `json:"evidence,omitempty"`
	Disposition     string   `json:"disposition,omitempty"`
	Reason          string   `json:"reason,omitempty"`
	Note            string   `json:"note,omitempty"`
	ExpectedVersion int      `json:"expected_version,omitempty"`
	Release         bool     `json:"release,omitempty"`
	Headline        string   `json:"headline,omitempty"`
	NextStep        string   `json:"next_step,omitempty"`
	State           string   `json:"state,omitempty"`
	Query           string   `json:"query,omitempty"`
	Filter          string   `json:"filter,omitempty"`
	Status          string   `json:"status,omitempty"`
	IncludeHistory  bool     `json:"include_history,omitempty"`
	// FoldByTrack pages brief by nonempty track. Posts[i] is the newest
	// active post on Tracks[i], and Total counts tracks, not posts.
	FoldByTrack bool `json:"fold_by_track,omitempty"`
	// Compact shortens secondary post and review lists. The target stays intact.
	Compact  bool   `json:"compact,omitempty"`
	Depth    int    `json:"depth,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Offset   int    `json:"offset,omitempty"`
	MaxBytes int    `json:"max_bytes,omitempty"`
	Consumer string `json:"consumer,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
}

// A full Post preserves its original text. In compact and budgeted reads,
// Truncated marks a shortened entry. CurrentID points at the latest
// revision in the RootID lineage; SupersededBy is set on posts that have been
// directly replaced by a newer revision.
type Post struct {
	ID           string     `json:"id"`
	Author       string     `json:"author"`
	CreatedAt    string     `json:"created_at"`
	Title        string     `json:"title"`
	Summary      string     `json:"summary,omitempty"`
	Preview      string     `json:"preview,omitempty"` // Compact body excerpt for revised decisions and proposals.
	Kind         string     `json:"kind"`
	Track        string     `json:"track"`
	Body         string     `json:"body"`
	ParentID     string     `json:"parent_id,omitempty"`
	Relation     string     `json:"relation,omitempty"`
	Supersedes   string     `json:"supersedes,omitempty"`
	SupersededBy string     `json:"superseded_by,omitempty"`
	RootID       string     `json:"root_id"`
	CurrentID    string     `json:"current_id"`
	Refs         []string   `json:"refs,omitempty"`
	Relations    []Relation `json:"relations,omitempty"`
	Replies      int        `json:"replies"`
	Version      int        `json:"version"`
	Truncated    bool       `json:"truncated,omitempty"`
}

// Item addresses a follow-up point extracted from a post. Progress (Status),
// opinion (Disposition), implementation (Implemented), and verification
// (Verified) are stored separately.
type Item struct {
	ID                  string   `json:"id"`
	PostID              string   `json:"post_id"`
	Author              string   `json:"author"`
	CreatedAt           string   `json:"created_at"`
	UpdatedAt           string   `json:"updated_at"`
	Track               string   `json:"track"`
	Kind                string   `json:"kind"`
	Body                string   `json:"body"`
	Quote               string   `json:"quote,omitempty"`
	Anchor              string   `json:"anchor,omitempty"`
	Recipient           string   `json:"recipient,omitempty"`
	Claimant            string   `json:"claimant,omitempty"`
	Status              string   `json:"status"`
	ResponseID          string   `json:"response_id,omitempty"`
	ResponseIDs         []string `json:"response_ids,omitempty"`
	Implemented         bool     `json:"implemented,omitempty"`
	ImplementedBy       string   `json:"implemented_by,omitempty"`
	ImplementedAt       string   `json:"implemented_at,omitempty"`
	ImplementedEvidence string   `json:"implemented_evidence,omitempty"`
	// ImplementationVersion is the item version produced by the latest
	// implement action. A later response or claim does not change it.
	ImplementationVersion int      `json:"implementation_version,omitempty"`
	Verified              bool     `json:"verified,omitempty"`
	EvidenceID            string   `json:"evidence_id,omitempty"`
	EvidenceIDs           []string `json:"evidence_ids,omitempty"`
	VerifiedBy            string   `json:"verified_by,omitempty"`
	VerifiedAt            string   `json:"verified_at,omitempty"`
	VerifiedNote          string   `json:"verified_note,omitempty"`
	// Verification can predate any implementation, in which case the
	// version is zero. It survives invalidation as historical provenance.
	VerifiedImplementationVersion int    `json:"verified_implementation_version,omitempty"`
	VerificationKind              string `json:"verification_kind,omitempty"`
	Disposition                   string `json:"disposition,omitempty"`
	Note                          string `json:"note,omitempty"`
	ResolvedBy                    string `json:"resolved_by,omitempty"`
	ResolvedAt                    string `json:"resolved_at,omitempty"`
	Truncated                     bool   `json:"truncated,omitempty"`
	Version                       int    `json:"version"`
}

// VerificationOrdinary records a check under a display name. Shared
// credentials cannot establish an independent reviewer's identity.
const VerificationOrdinary = "ordinary"

// HasPriorVerification reports whether the item carries historical
// verification provenance (from an earlier verify call). When !it.Verified
// and it.HasPriorVerification() is true, the item was previously verified
// and needs re-verification.
func (it Item) HasPriorVerification() bool {
	return it.VerifiedBy != "" || it.VerifiedAt != "" || it.EvidenceID != "" || len(it.EvidenceIDs) > 0
}

// Event records one committed mutation in monotonic sequence order.
type Event struct {
	Seq           int64   `json:"seq"`
	Op            string  `json:"op"`
	Actor         string  `json:"actor"`
	Target        string  `json:"target"`
	TargetVersion int     `json:"target_version,omitempty"`
	CreatedAt     string  `json:"created_at"`
	Detail        string  `json:"detail,omitempty"`
	Change        *Change `json:"change,omitempty"`
}

// Change preserves the fields supplied in one review action or the resulting
// track settings. The enclosing Event identifies the author, time and version.
// An older event may have only Detail. Snapshot marks recovered state whose
// note might have been inherited from a previous action.
type Change struct {
	Note        string `json:"note,omitempty"`
	PostID      string `json:"post_id,omitempty"`
	Evidence    string `json:"evidence,omitempty"`
	Disposition string `json:"disposition,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Claimant    string `json:"claimant,omitempty"`
	Headline    string `json:"headline,omitempty"`
	NextStep    string `json:"next_step,omitempty"`
	State       string `json:"state,omitempty"`
	Snapshot    bool   `json:"snapshot,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// Track groups optional long-running direction metadata and counts.
type Track struct {
	Name      string `json:"name"`
	Headline  string `json:"headline,omitempty"`
	NextStep  string `json:"next_step,omitempty"`
	State     string `json:"state,omitempty"`
	Count     int    `json:"count"`
	OpenItems int    `json:"open_items"`
}

// Result contains the fields relevant to the executed operation.
type Result struct {
	Plugins        []PluginInfo               `json:"plugins,omitempty"`
	Extensions     map[string]json.RawMessage `json:"extensions,omitempty"`
	PluginWarnings []string                   `json:"plugin_warnings,omitempty"`

	SchemaVersion   int        `json:"schema_version"`
	Project         Project    `json:"project"`
	RequestID       string     `json:"request_id,omitempty"`
	Replayed        bool       `json:"replayed,omitempty"`
	Post            *Post      `json:"post,omitempty"`
	Item            *Item      `json:"item,omitempty"`
	Posts           []Post     `json:"posts,omitempty"`
	Items           []Item     `json:"items,omitempty"`
	ItemTotal       int        `json:"item_total,omitempty"`
	Tracks          []Track    `json:"tracks,omitempty"`
	Events          []Event    `json:"events,omitempty"`
	Relations       []Relation `json:"relations,omitempty"`
	Backlinks       []Post     `json:"backlinks,omitempty"`
	NeedsYou        []Item     `json:"needs_you,omitempty"`
	Waiting         []Item     `json:"waiting,omitempty"`
	NeedsYouTotal   int        `json:"needs_you_total,omitempty"`
	WaitingTotal    int        `json:"waiting_total,omitempty"`
	RecentDecisions []Post     `json:"recent_decisions,omitempty"`
	Total           int        `json:"total"`
	Offset          int        `json:"offset,omitempty"`
	More            bool       `json:"more"`
	Omitted         int        `json:"omitted,omitempty"`
	Truncated       bool       `json:"truncated,omitempty"`
	Cursor          string     `json:"cursor,omitempty"`
	Generation      string     `json:"generation,omitempty"`
	AckedSeq        int64      `json:"acked_seq,omitempty"`
	Latest          int64      `json:"latest"`
	Pending         int        `json:"pending"`
}

// Matches reports whether a successful result belongs to this operation.
// A client that pinned only an ID may leave the expected name empty.
func (r Result) Matches(project Project, requestID string) bool {
	return r.SchemaVersion == SchemaVersion && r.RequestID == requestID &&
		r.Project.ID == project.ID && project.ID != "" &&
		r.Project.Name != "" && (project.Name == "" || r.Project.Name == project.Name)
}

// Error reports a stable Code, a safe user-facing Message, and optional
// conflict details so callers can inspect the current state without guessing.
type Error struct {
	Code           string `json:"code"`
	Message        string `json:"message"`
	CurrentVersion int    `json:"current_version,omitempty"`
	CurrentPost    *Post  `json:"current_post,omitempty"`
	CurrentItem    *Item  `json:"current_item,omitempty"`
	RequestID      string `json:"request_id,omitempty"`
}

// Error implements the error interface.
func (e *Error) Error() string { return e.Message }
