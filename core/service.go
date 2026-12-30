package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
	"unicode/utf8"
)

// Service implements the shared read and write operations over a Store.
type Service struct {
	plugins map[string]Plugin
	store   Store
	now     func() time.Time
}

// NewService constructs a Service backed by store.
func NewService(store Store) *Service {
	return &Service{
		store: store,
		now:   time.Now,
	}
}

// Project returns the identity shared by direct and hosted operations.
func (s *Service) Project() Project { return s.store.Project() }

// Close releases the underlying Store if non-nil.
func (s *Service) Close() error {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.Close()
}

// Execute runs a single read or write operation described by req.
func (s *Service) Execute(ctx context.Context, req Request) (Result, error) {
	if s == nil || s.store == nil {
		return Result{}, &Error{Code: ErrUnavailable, Message: "store is not configured"}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	req = normalizeRequest(req)
	if err := validateBounds(req); err != nil {
		return Result{}, withRequestID(err, req.RequestID)
	}
	if !utf8.ValidString(IdentityFromContext(ctx)) {
		return Result{}, withRequestID(invalidf("identity must be valid UTF-8"), req.RequestID)
	}

	if req.IsWrite() {
		result, err := s.executeWrite(ctx, req)
		return result, withRequestID(err, req.RequestID)
	}
	switch req.Op {
	case OpBrief, OpShow, OpThread, OpSearch, OpCatchup, OpListPosts, OpListItems, OpListTracks, OpHistory, OpPlugins, OpPluginRead:
		result, err := s.executeRead(ctx, req)
		return result, withRequestID(err, req.RequestID)
	default:
		return Result{}, withRequestID(invalidf("unknown operation %q", req.Op), req.RequestID)
	}
}

func (s *Service) nowRFC3339() string {
	return s.now().UTC().Format(time.RFC3339Nano)
}

func withRequestID(err error, requestID string) error {
	if err == nil || requestID == "" {
		return err
	}
	var ce *Error
	if errors.As(err, &ce) && ce != nil && ce.RequestID == "" {
		// A provider can reuse an error value across concurrent operations.
		result := *ce
		result.RequestID = requestID
		return &result
	}
	return err
}

func (s *Service) finalizeResult(res *Result, reqID string) {
	res.SchemaVersion = SchemaVersion
	res.Project = s.store.Project()
	res.RequestID = reqID
}

func (s *Service) executeWrite(ctx context.Context, req Request) (Result, error) {
	identity := IdentityFromContext(ctx)
	actor := firstNonEmpty(req.Actor, req.Author, identity)
	project := s.store.Project()
	reqHash := computeRequestHash(req, actor)

	var out Result
	err := s.store.Write(ctx, func(tx WriteTx) error {
		if req.RequestID != "" {
			receipt, ok, err := tx.GetReceipt(project.ID, identity, req.RequestID)
			if err != nil {
				return err
			}
			if ok {
				if receipt.RequestHash != reqHash {
					return &Error{
						Code:      ErrConflict,
						Message:   "request_id was already used with a different request",
						RequestID: req.RequestID,
					}
				}
				var replayed Result
				if err := json.Unmarshal(receipt.ResultJSON, &replayed); err != nil {
					return &Error{
						Code:    ErrInternal,
						Message: "corrupt receipt payload",
					}
				}
				replayed.Replayed = true
				s.finalizeResult(&replayed, req.RequestID)
				out = replayed
				return nil
			}
		}

		now := s.nowRFC3339()
		var (
			res   Result
			ev    *Event
			err   error
			evSeq int64
		)

		switch req.Op {
		case OpPost:
			res, ev, err = s.handlePost(tx, req, actor, now)
		case OpReply:
			res, ev, err = s.handleReply(tx, req, actor, now)
		case OpRevise:
			res, ev, err = s.handleRevise(tx, req, actor, now)
		case OpAsk:
			res, ev, err = s.handleAsk(tx, req, actor, now)
		case OpClaim:
			res, ev, err = s.handleClaim(tx, req, actor, now)
		case OpRespond:
			res, ev, err = s.handleRespond(tx, req, actor, now)
		case OpImplement:
			res, ev, err = s.handleImplement(tx, req, actor, now)
		case OpVerify:
			res, ev, err = s.handleVerify(tx, req, actor, now)
		case OpResolve:
			res, ev, err = s.handleResolve(tx, req, actor, now)
		case OpReopen:
			res, ev, err = s.handleReopen(tx, req, actor, now)
		case OpAck:
			res, evSeq, err = s.handleAck(tx, req, project, identity, now)
		case OpPluginSet:
			res, err = s.setPlugin(tx, *req.Plugin)
		case OpPluginWrite:
			err = s.pluginWrite(tx, *req.Plugin, actor, now, &res)
		case OpSetTrack:
			res, ev, err = s.handleSetTrack(tx, req, actor, now)
		default:
			return invalidf("unknown operation %q", req.Op)
		}
		if err != nil {
			return err
		}

		if req.Plugin != nil && res.Post != nil {
			if err := s.pluginWrite(tx, *req.Plugin, actor, now, &res); err != nil {
				return err
			}
		}

		if ev != nil {
			evSeq, err = tx.AppendEvent(*ev)
			if err != nil {
				return err
			}
		} else if req.Op != OpAck {
			evSeq, err = tx.LatestEventSeq()
			if err != nil {
				return err
			}
		}

		pending, err := countOpenItems(tx, "")
		if err != nil {
			return err
		}

		res.Replayed = false
		res.Latest = evSeq
		res.Pending = pending
		s.finalizeResult(&res, req.RequestID)

		if req.RequestID != "" {
			raw, err := json.Marshal(res)
			if err != nil {
				return err
			}
			if err := tx.SaveReceipt(Receipt{
				ProjectID:   project.ID,
				Identity:    identity,
				RequestID:   req.RequestID,
				RequestHash: reqHash,
				ResultJSON:  raw,
				CreatedAt:   now,
			}); err != nil {
				return err
			}
		}

		out = res
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	return out, nil
}

func (s *Service) executeRead(ctx context.Context, req Request) (Result, error) {
	identity := IdentityFromContext(ctx)
	var out Result

	err := s.store.Read(ctx, func(tx ReadTx) error {
		var (
			res Result
			err error
		)
		switch req.Op {
		case OpPlugins:
			res, err = s.pluginList(tx)
		case OpPluginRead:
			res, err = s.pluginRead(tx, *req.Plugin)
		case OpShow:
			res, err = s.handleShow(tx, req)
		case OpHistory:
			res, err = readHistory(tx, req)
		case OpThread:
			res, err = s.handleThread(tx, req)
		case OpBrief:
			res, err = s.handleBrief(tx, req, identity)
		case OpSearch:
			res, err = s.handleSearch(tx, req)
		case OpCatchup:
			res, err = s.handleCatchup(tx, req, identity)
		case OpListPosts:
			res, err = s.handleListPosts(tx, req)
		case OpListItems:
			res, err = s.handleListItems(tx, req, identity)
		case OpListTracks:
			res, err = s.handleListTracks(tx)
		default:
			return invalidf("unknown operation %q", req.Op)
		}
		if err != nil {
			return err
		}

		latest, err := tx.LatestEventSeq()
		if err != nil {
			return err
		}
		track := ""
		if req.Op == OpBrief {
			track = req.Track
		}
		pending, err := countOpenItems(tx, track)
		if err != nil {
			return err
		}
		res.Latest = latest
		res.Pending = pending
		s.finalizeResult(&res, req.RequestID)

		s.previewPlugins(tx, req, &res)
		res.Events = copyEvents(res.Events, req.Compact)
		if req.Compact {
			res.Posts = compactPosts(res.Posts)
			res.RecentDecisions = compactPosts(res.RecentDecisions)
			res.Backlinks = compactPosts(res.Backlinks)
			res.NeedsYou = compactItems(res.NeedsYou)
			res.Waiting = compactItems(res.Waiting)
			if req.Op == OpListItems {
				res.Items = compactItems(res.Items)
			}
		}

		if req.Op == OpCatchup && req.MaxBytes > 0 {
			meta, err := tx.Meta()
			if err != nil {
				return err
			}
			if err := trimCatchupResult(&res, req, s.store.Project().ID, identity, meta.CursorSecret); err != nil {
				return err
			}
		}

		out = res
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	return out, nil
}

func encodeConsumerKey(identity, consumer string) string {
	b, _ := json.Marshal([2]string{identity, consumer})
	return string(b)
}

func catchupScope(req Request, identity string) (actor, consumerKey, filterHash string) {
	actor = firstNonEmpty(req.Actor, req.Author, identity)
	consumer := firstNonEmpty(req.Consumer, req.Actor, identity)
	consumerKey = encodeConsumerKey(identity, consumer)
	filterHash = computeFilterHash(req.Track, actor)
	return actor, consumerKey, filterHash
}

func mustGetPost(tx ReadTx, id string) (Post, error) {
	id = normalizeID(id)
	p, ok, err := tx.GetPost(id)
	if err != nil {
		return Post{}, err
	}
	if !ok {
		return Post{}, &Error{Code: ErrNotFound, Message: fmt.Sprintf("post %s not found", id)}
	}
	return p, nil
}

func mustGetItem(tx ReadTx, id string) (Item, error) {
	id = normalizeID(id)
	item, ok, err := tx.GetItem(id)
	if err != nil {
		return Item{}, err
	}
	if !ok {
		return Item{}, &Error{Code: ErrNotFound, Message: fmt.Sprintf("item %s not found", id)}
	}
	return item, nil
}

func checkItemVersion(item Item, expected int) error {
	if expected > 0 && expected != item.Version {
		return itemConflict(item, fmt.Sprintf("item %s version mismatch (expected %d, current %d)", item.ID, expected, item.Version))
	}
	return nil
}

func itemConflict(item Item, msg string) *Error {
	cp := item
	return &Error{
		Code:           ErrConflict,
		Message:        msg,
		CurrentVersion: cp.Version,
		CurrentItem:    &cp,
	}
}

func countOpenItems(tx ReadTx, track string) (int, error) {
	_, total, err := tx.ListItems(ItemQuery{Track: track, OpenOnly: true, Limit: 1})
	return total, err
}

type pendingEdge struct {
	toID string
	kind string
}

func collectValidatedEdges(tx ReadTx, targetID, targetKind string, cites, supports, challenges []string) ([]pendingEdge, error) {
	seen := make(map[string]bool)
	var edges []pendingEdge

	add := func(toID, kind string, verify bool) error {
		if toID == "" {
			return nil
		}
		if verify {
			p, err := mustGetPost(tx, toID)
			if err != nil {
				return err
			}
			toID = p.ID
		}
		key := toID + "\x00" + kind
		if seen[key] {
			return nil
		}
		seen[key] = true
		edges = append(edges, pendingEdge{toID: toID, kind: kind})
		return nil
	}

	if targetID != "" && targetKind != "" {
		if err := add(targetID, targetKind, false); err != nil {
			return nil, err
		}
	}
	for _, id := range cites {
		if err := add(id, RelCites, true); err != nil {
			return nil, err
		}
	}
	for _, id := range supports {
		if err := add(id, RelSupports, true); err != nil {
			return nil, err
		}
	}
	for _, id := range challenges {
		if err := add(id, RelChallenges, true); err != nil {
			return nil, err
		}
	}
	return edges, nil
}

func insertEdges(tx WriteTx, fromID, now string, edges []pendingEdge) ([]Relation, error) {
	if len(edges) == 0 {
		return nil, nil
	}
	out := make([]Relation, 0, len(edges))
	for _, e := range edges {
		rel := Relation{
			FromID:    fromID,
			ToID:      e.toID,
			Kind:      e.kind,
			CreatedAt: now,
		}
		if err := tx.InsertRelation(rel); err != nil {
			return nil, err
		}
		out = append(out, rel)
	}
	return out, nil
}

func listRecentDecisions(tx ReadTx, track string, limit int) ([]Post, error) {
	decisions, _, err := tx.ListPosts(PostQuery{
		Track:          track,
		Kind:           KindDecision,
		IncludeHistory: false,
		Limit:          limit,
	})
	if err != nil {
		return nil, err
	}
	proposals, _, err := tx.ListPosts(PostQuery{
		Track:          track,
		Kind:           KindProposal,
		IncludeHistory: false,
		Limit:          limit,
	})
	if err != nil {
		return nil, err
	}
	combined := append(decisions, proposals...)
	sort.SliceStable(combined, func(i, j int) bool {
		return combined[i].CreatedAt > combined[j].CreatedAt
	})
	if len(combined) > limit {
		combined = combined[:limit]
	}
	return combined, nil
}
