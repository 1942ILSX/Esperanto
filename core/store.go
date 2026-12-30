package core

import (
	"context"
	"fmt"
)

// Meta stores project-level identity, generation, and sequence counters.
type Meta struct {
	Project      Project
	Generation   string
	CursorSecret string
	NextPostSeq  int64
	NextItemSeq  int64
}

// String redacts CursorSecret so logging Meta never exposes secrets.
func (m Meta) String() string {
	return fmt.Sprintf(
		"Meta{Project:%+v, Generation:%q, HasCursorSecret:%v, NextPostSeq:%d, NextItemSeq:%d}",
		m.Project, m.Generation, m.CursorSecret != "", m.NextPostSeq, m.NextItemSeq,
	)
}

// GoString redacts CursorSecret for %#v formatting.
func (m Meta) GoString() string {
	return m.String()
}

// Receipt stores the committed outcome of a mutation keyed by
// (ProjectID, Identity, RequestID).
type Receipt struct {
	ProjectID   string
	Identity    string
	RequestID   string
	RequestHash string
	ResultJSON  []byte
	CreatedAt   string
}

// ConsumerState records an independent reader's monotonic ACK position.
type ConsumerState struct {
	ConsumerKey string
	FilterHash  string
	Generation  string
	AckedSeq    int64
	UpdatedAt   string
}

// PostQuery filters and paginates posts.
type PostQuery struct {
	Track          string
	Kind           string
	Author         string
	IncludeHistory bool
	Limit          int
	Offset         int
}

// ItemQuery filters and paginates items.
type ItemQuery struct {
	PostID         string
	Track          string
	Status         string
	Recipient      string
	Claimant       string
	Author         string
	OpenOnly       bool
	UnverifiedOnly bool
	Limit          int
	Offset         int
}

// Store persists a single project. Implementations must ensure that Write runs
// under an exclusive immediate transaction so receipt checks, domain writes,
// search index updates, and event appends (including Event.Change) commit
// atomically. ReadTx may also implement HistoryReader for indexed lookups.
type Store interface {
	Project() Project
	Close() error
	Read(ctx context.Context, fn func(ReadTx) error) error
	Write(ctx context.Context, fn func(WriteTx) error) error
}

// ReadTx exposes consistent snapshot reads for a single project.
type ReadTx interface {
	Meta() (Meta, error)
	GetPost(id string) (Post, bool, error)
	ListPosts(q PostQuery) ([]Post, int, error)
	SearchPosts(query, track string, includeHistory bool, limit, offset int) ([]Post, int, error)
	ReplyCount(postID string) (int, error)
	ListReplies(parentID string, includeHistory bool, limit int) ([]Post, error)
	ListLineage(rootID string) ([]Post, error)
	ListRelations(postID string) ([]Relation, error)
	GetItem(id string) (Item, bool, error)
	ListItems(q ItemQuery) ([]Item, int, error)
	// ListTracks returns all tracks in name order. Count is the number
	// of current posts on the track, excluding superseded versions.
	ListTracks() ([]Track, error)
	ListEventsSince(afterSeq int64, limit int) ([]Event, int64, error)
	LatestEventSeq() (int64, error)
	GetConsumerAck(consumerKey, filterHash string) (ConsumerState, bool, error)
}

// WriteTx extends ReadTx with mutations executed atomically in one transaction.
type WriteTx interface {
	ReadTx
	NextPostID() (string, int64, error)
	NextItemID() (string, int64, error)
	GetReceipt(projectID, identity, requestID string) (Receipt, bool, error)
	SaveReceipt(r Receipt) error
	InsertPost(p Post) error
	UpdatePostSupersede(targetID, rootID, newID string) error
	InsertRelation(rel Relation) error
	InsertItem(item Item) error
	UpdateItem(item Item) error
	EnsureTrack(name string) error
	UpsertTrack(t Track) error
	AppendEvent(ev Event) (int64, error)
	SaveConsumerAck(state ConsumerState) error
}
