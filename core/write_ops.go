package core

import (
	"fmt"
	"strconv"
	"strings"
)

func (s *Service) handlePost(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if err := requireBody(req.Body); err != nil {
		return Result{}, nil, err
	}
	kind := firstNonEmpty(req.Kind, KindNote)
	if err := validatePostKind(kind); err != nil {
		return Result{}, nil, err
	}
	track := firstNonEmpty(req.Track, DefaultTrack)
	title := firstNonEmpty(req.Title, deriveTitle(req.Body))

	var (
		targetID string
		relKind  string
	)
	if req.Target != "" {
		target, err := mustGetPost(tx, req.Target)
		if err != nil {
			return Result{}, nil, err
		}
		relKind = firstNonEmpty(req.Relation, RelCites)
		if err := validateRelation(relKind); err != nil {
			return Result{}, nil, err
		}
		if relKind == RelSupersedes {
			return Result{}, nil, invalidf("use revise to supersede a post")
		}
		targetID = target.ID
	}

	edges, err := collectValidatedEdges(tx, targetID, relKind, req.Cites, req.Supports, req.Challenges)
	if err != nil {
		return Result{}, nil, err
	}
	if err := tx.EnsureTrack(track); err != nil {
		return Result{}, nil, err
	}

	id, _, err := tx.NextPostID()
	if err != nil {
		return Result{}, nil, err
	}

	post := Post{
		ID:        id,
		Author:    actor,
		CreatedAt: now,
		Title:     title,
		Summary:   req.Summary,
		Kind:      kind,
		Track:     track,
		Body:      req.Body,
		Relation:  relKind,
		RootID:    id,
		CurrentID: id,
		Refs:      req.Refs,
		Version:   1,
	}
	if err := tx.InsertPost(post); err != nil {
		return Result{}, nil, err
	}

	rels, err := insertEdges(tx, id, now, edges)
	if err != nil {
		return Result{}, nil, err
	}
	post.Relations = rels

	ev := &Event{
		Op:            OpPost,
		Actor:         actor,
		Target:        id,
		TargetVersion: post.Version,
		CreatedAt:     now,
		Detail:        post.Title,
	}
	return Result{Post: &post, Relations: rels}, ev, nil
}

func (s *Service) handleReply(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, nil, err
	}
	if err := requireBody(req.Body); err != nil {
		return Result{}, nil, err
	}
	target, err := mustGetPost(tx, req.Target)
	if err != nil {
		return Result{}, nil, err
	}

	relKind := firstNonEmpty(req.Relation, RelReply)
	if err := validateRelation(relKind); err != nil {
		return Result{}, nil, err
	}
	if relKind == RelSupersedes {
		return Result{}, nil, invalidf("use revise to supersede a post")
	}
	kind := firstNonEmpty(req.Kind, KindNote)
	if err := validatePostKind(kind); err != nil {
		return Result{}, nil, err
	}
	track := firstNonEmpty(req.Track, target.Track, DefaultTrack)
	title := firstNonEmpty(req.Title, deriveTitle(req.Body))

	edges, err := collectValidatedEdges(tx, target.ID, relKind, req.Cites, req.Supports, req.Challenges)
	if err != nil {
		return Result{}, nil, err
	}
	if err := tx.EnsureTrack(track); err != nil {
		return Result{}, nil, err
	}

	id, _, err := tx.NextPostID()
	if err != nil {
		return Result{}, nil, err
	}

	post := Post{
		ID:        id,
		Author:    actor,
		CreatedAt: now,
		Title:     title,
		Summary:   req.Summary,
		Kind:      kind,
		Track:     track,
		Body:      req.Body,
		ParentID:  target.ID,
		Relation:  relKind,
		RootID:    id,
		CurrentID: id,
		Refs:      req.Refs,
		Version:   1,
	}
	if err := tx.InsertPost(post); err != nil {
		return Result{}, nil, err
	}

	rels, err := insertEdges(tx, id, now, edges)
	if err != nil {
		return Result{}, nil, err
	}
	post.Relations = rels

	ev := &Event{
		Op:            OpReply,
		Actor:         actor,
		Target:        id,
		TargetVersion: post.Version,
		CreatedAt:     now,
		Detail:        target.ID,
	}
	return Result{Post: &post, Relations: rels}, ev, nil
}

func (s *Service) handleRevise(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, nil, err
	}
	if err := requireBody(req.Body); err != nil {
		return Result{}, nil, err
	}
	target, err := mustGetPost(tx, req.Target)
	if err != nil {
		return Result{}, nil, err
	}

	if target.SupersededBy != "" || (req.ExpectedVersion > 0 && req.ExpectedVersion != target.Version) {
		current := target
		if target.CurrentID != "" && target.CurrentID != target.ID {
			if c, ok, err := tx.GetPost(target.CurrentID); err != nil {
				return Result{}, nil, err
			} else if ok {
				current = c
			}
		}
		return Result{}, nil, &Error{
			Code:           ErrConflict,
			Message:        "post has already been superseded or modified",
			CurrentVersion: current.Version,
			CurrentPost:    &current,
		}
	}

	kind := firstNonEmpty(req.Kind, target.Kind, KindNote)
	if err := validatePostKind(kind); err != nil {
		return Result{}, nil, err
	}
	track := firstNonEmpty(req.Track, target.Track, DefaultTrack)
	// A previous decision's title may itself be an obsolete instruction.
	title := req.Title
	if kind != KindDecision && kind != KindProposal {
		title = firstNonEmpty(title, target.Title)
	}
	if title == "" {
		title = deriveTitle(req.Body)
	}
	rootID := firstNonEmpty(target.RootID, target.ID)

	edges, err := collectValidatedEdges(tx, target.ID, RelSupersedes, req.Cites, req.Supports, req.Challenges)
	if err != nil {
		return Result{}, nil, err
	}
	if err := tx.EnsureTrack(track); err != nil {
		return Result{}, nil, err
	}

	newID, _, err := tx.NextPostID()
	if err != nil {
		return Result{}, nil, err
	}

	post := Post{
		ID:         newID,
		Author:     actor,
		CreatedAt:  now,
		Title:      title,
		Summary:    req.Summary,
		Kind:       kind,
		Track:      track,
		Body:       req.Body,
		ParentID:   target.ParentID,
		Relation:   RelSupersedes,
		Supersedes: target.ID,
		RootID:     rootID,
		CurrentID:  newID,
		Refs:       req.Refs,
		Version:    target.Version + 1,
	}
	if err := tx.InsertPost(post); err != nil {
		return Result{}, nil, err
	}
	if err := tx.UpdatePostSupersede(target.ID, rootID, newID); err != nil {
		return Result{}, nil, err
	}

	rels, err := insertEdges(tx, newID, now, edges)
	if err != nil {
		return Result{}, nil, err
	}
	post.Relations = rels

	ev := &Event{
		Op:            OpRevise,
		Actor:         actor,
		Target:        newID,
		TargetVersion: post.Version,
		CreatedAt:     now,
		Detail:        target.ID,
	}
	return Result{Post: &post, Relations: rels}, ev, nil
}

func (s *Service) handleAsk(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, nil, err
	}
	if err := requireBody(req.Body); err != nil {
		return Result{}, nil, err
	}
	target, err := mustGetPost(tx, req.Target)
	if err != nil {
		return Result{}, nil, err
	}

	kind := firstNonEmpty(req.Kind, ItemReview)
	if err := validateItemKind(kind); err != nil {
		return Result{}, nil, err
	}
	track := firstNonEmpty(req.Track, target.Track, DefaultTrack)
	if err := tx.EnsureTrack(track); err != nil {
		return Result{}, nil, err
	}

	id, _, err := tx.NextItemID()
	if err != nil {
		return Result{}, nil, err
	}

	item := Item{
		ID:        id,
		PostID:    target.ID,
		Author:    actor,
		CreatedAt: now,
		UpdatedAt: now,
		Track:     track,
		Kind:      kind,
		Body:      req.Body,
		Quote:     req.Quote,
		Anchor:    req.Anchor,
		Recipient: req.To,
		Status:    StatusOpen,
		Version:   1,
	}
	if err := tx.InsertItem(item); err != nil {
		return Result{}, nil, err
	}

	ev := &Event{
		Op:            OpAsk,
		Actor:         actor,
		Target:        id,
		TargetVersion: item.Version,
		CreatedAt:     now,
		Detail:        target.ID,
	}
	return Result{Item: &item}, ev, nil
}

func (s *Service) handleClaim(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, nil, err
	}
	item, err := mustGetItem(tx, req.Target)
	if err != nil {
		return Result{}, nil, err
	}
	if err := checkItemVersion(item, req.ExpectedVersion); err != nil {
		return Result{}, nil, err
	}

	var (
		changed bool
		detail  string
	)
	switch {
	case req.Release:
		if item.Status != StatusClaimed || (item.Claimant != "" && item.Claimant != actor) {
			return Result{}, nil, itemConflict(item, "item cannot be released in its current state")
		}
		item.Status = StatusOpen
		item.Claimant = ""
		detail = "released"
		changed = true

	case req.To != "":
		if item.Status == StatusResolved {
			return Result{}, nil, itemConflict(item, "resolved item cannot be reassigned")
		}
		if item.Claimant == req.To && (item.Status == StatusClaimed || item.Status == StatusResponded) {
			return Result{Item: &item}, nil, nil
		}
		item.Claimant = req.To
		if item.Status == StatusOpen {
			item.Status = StatusClaimed
		}
		detail = "assigned:" + req.To
		changed = true

	default:
		switch item.Status {
		case StatusResolved:
			return Result{}, nil, itemConflict(item, "resolved item cannot be claimed")
		case StatusClaimed:
			if item.Claimant != "" && item.Claimant != actor {
				return Result{}, nil, itemConflict(item, "item is already claimed by another actor")
			}
			if item.Claimant == actor {
				detail = "already_claimed"
			} else {
				item.Claimant = actor
				detail = "claimed"
				changed = true
			}
		case StatusResponded:
			if item.Claimant != "" && item.Claimant != actor {
				return Result{}, nil, itemConflict(item, "item is already claimed by another actor")
			}
			if item.Claimant == actor {
				detail = "already_claimed"
			} else {
				item.Claimant = actor
				detail = "claimed"
				changed = true
			}
		case StatusOpen:
			item.Status = StatusClaimed
			item.Claimant = actor
			detail = "claimed"
			changed = true
		default:
			return Result{}, nil, itemConflict(item, "item cannot be claimed in its current state")
		}
	}

	if !changed {
		return Result{Item: &item}, nil, nil
	}

	item.UpdatedAt = now
	item.Version++
	if err := tx.UpdateItem(item); err != nil {
		return Result{}, nil, err
	}

	ev := &Event{
		Op:            OpClaim,
		Change:        &Change{Claimant: item.Claimant},
		Actor:         actor,
		Target:        item.ID,
		TargetVersion: item.Version,
		CreatedAt:     now,
		Detail:        detail,
	}
	return Result{Item: &item}, ev, nil
}

func (s *Service) handleRespond(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, nil, err
	}
	if req.PostID == "" && req.Note == "" && strings.TrimSpace(req.Body) == "" {
		return Result{}, nil, invalidf("respond requires post_id, note, or body")
	}
	item, err := mustGetItem(tx, req.Target)
	if err != nil {
		return Result{}, nil, err
	}
	if err := checkItemVersion(item, req.ExpectedVersion); err != nil {
		return Result{}, nil, err
	}
	if item.Status == StatusResolved {
		return Result{}, nil, itemConflict(item, "resolved item cannot accept responses")
	}

	if req.PostID != "" {
		if _, err := mustGetPost(tx, req.PostID); err != nil {
			return Result{}, nil, err
		}
		item.ResponseID = req.PostID
		item.ResponseIDs = appendUnique(item.ResponseIDs, req.PostID)
	}

	item.Status = StatusResponded
	note := firstNonEmpty(req.Note, req.Body)
	if note != "" {
		item.Note = note
	}
	item.UpdatedAt = now
	item.Version++
	if err := tx.UpdateItem(item); err != nil {
		return Result{}, nil, err
	}

	ev := &Event{
		Op:            OpRespond,
		Change:        &Change{PostID: req.PostID, Note: note},
		Actor:         actor,
		Target:        item.ID,
		TargetVersion: item.Version,
		CreatedAt:     now,
		Detail:        req.PostID,
	}
	return Result{Item: &item}, ev, nil
}

func (s *Service) handleImplement(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, nil, err
	}
	item, err := mustGetItem(tx, req.Target)
	if err != nil {
		return Result{}, nil, err
	}
	if err := checkItemVersion(item, req.ExpectedVersion); err != nil {
		return Result{}, nil, err
	}

	if item.Status == StatusResolved {
		return Result{}, nil, itemConflict(item, "reopen the resolved item before recording a new implementation")
	}
	evRef := firstNonEmpty(req.Evidence, req.PostID)
	if matchesPostID(evRef) {
		evRef = strings.ToUpper(evRef)
		if _, err := mustGetPost(tx, evRef); err != nil {
			return Result{}, nil, err
		}
	}

	item.Implemented = true
	item.ImplementedBy = actor
	item.ImplementedAt = now
	item.ImplementedEvidence = evRef
	// A repeated reference can point to changed work. Only a receipt replay
	// represents the same submission. Retain the last check as history.
	item.ImplementationVersion = item.Version + 1
	item.Verified = false
	if req.Note != "" {
		item.Note = req.Note
	}
	item.UpdatedAt = now
	item.Version++
	if err := tx.UpdateItem(item); err != nil {
		return Result{}, nil, err
	}

	detail := evRef
	if detail == "" {
		detail = req.Note
	}
	ev := &Event{
		Op:            OpImplement,
		Change:        &Change{Evidence: evRef, Note: req.Note},
		Actor:         actor,
		Target:        item.ID,
		TargetVersion: item.Version,
		CreatedAt:     now,
		Detail:        detail,
	}
	return Result{Item: &item}, ev, nil
}

func (s *Service) handleVerify(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, nil, err
	}
	evRef := firstNonEmpty(req.Evidence, req.PostID)
	if evRef == "" {
		return Result{}, nil, invalidf("evidence is required to verify an item")
	}
	item, err := mustGetItem(tx, req.Target)
	if err != nil {
		return Result{}, nil, err
	}
	if err := checkItemVersion(item, req.ExpectedVersion); err != nil {
		return Result{}, nil, err
	}

	if matchesPostID(evRef) {
		evRef = strings.ToUpper(evRef)
		if _, err := mustGetPost(tx, evRef); err != nil {
			return Result{}, nil, err
		}
	}

	item.Verified = true
	item.VerifiedImplementationVersion = item.ImplementationVersion
	item.VerificationKind = VerificationOrdinary
	item.VerifiedBy = actor
	item.VerifiedAt = now
	item.EvidenceID = evRef
	item.EvidenceIDs = appendUnique(item.EvidenceIDs, evRef)
	item.VerifiedNote = req.Note
	item.UpdatedAt = now
	item.Version++
	if err := tx.UpdateItem(item); err != nil {
		return Result{}, nil, err
	}

	ev := &Event{
		Op:            OpVerify,
		Change:        &Change{Evidence: evRef, Note: req.Note},
		Actor:         actor,
		Target:        item.ID,
		TargetVersion: item.Version,
		CreatedAt:     now,
		Detail:        evRef,
	}
	return Result{Item: &item}, ev, nil
}

func (s *Service) handleResolve(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, nil, err
	}
	if err := validateDisposition(req.Disposition); err != nil {
		return Result{}, nil, err
	}
	item, err := mustGetItem(tx, req.Target)
	if err != nil {
		return Result{}, nil, err
	}
	if err := checkItemVersion(item, req.ExpectedVersion); err != nil {
		return Result{}, nil, err
	}
	if item.Status == StatusResolved {
		return Result{}, nil, itemConflict(item, "item is already resolved")
	}

	item.Status = StatusResolved
	item.Disposition = req.Disposition
	if req.Note != "" {
		item.Note = req.Note
	}
	item.ResolvedBy = actor
	item.ResolvedAt = now
	item.UpdatedAt = now
	item.Version++
	if err := tx.UpdateItem(item); err != nil {
		return Result{}, nil, err
	}

	ev := &Event{
		Op:            OpResolve,
		Change:        &Change{Disposition: req.Disposition, Note: req.Note},
		Actor:         actor,
		Target:        item.ID,
		TargetVersion: item.Version,
		CreatedAt:     now,
		Detail:        req.Disposition,
	}
	return Result{Item: &item}, ev, nil
}

func (s *Service) handleReopen(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, nil, err
	}
	reason := firstNonEmpty(req.Reason, ReopenRegression)
	if err := validateReopenReason(reason); err != nil {
		return Result{}, nil, err
	}
	item, err := mustGetItem(tx, req.Target)
	if err != nil {
		return Result{}, nil, err
	}
	if err := checkItemVersion(item, req.ExpectedVersion); err != nil {
		return Result{}, nil, err
	}
	if item.Status != StatusResolved {
		return Result{}, nil, itemConflict(item, "only resolved items can be reopened")
	}

	item.Status = StatusOpen
	item.Claimant = ""
	item.Disposition = ""
	item.ResolvedBy = ""
	item.ResolvedAt = ""
	if reason == ReopenRegression {
		// Clear active verification while preserving historical verification
		// provenance (VerifiedBy, VerifiedAt, EvidenceID, EvidenceIDs,
		// VerifiedNote) so callers distinguish "needs re-verification" from
		// "never verified" and doctor/UnverifiedOnly immediately surface it.
		item.Verified = false
	}
	if req.Note != "" {
		item.Note = req.Note
	}
	item.UpdatedAt = now
	item.Version++
	if err := tx.UpdateItem(item); err != nil {
		return Result{}, nil, err
	}

	detail := reason
	if req.Note != "" {
		detail = reason + ": " + req.Note
	}
	ev := &Event{
		Op:            OpReopen,
		Change:        &Change{Reason: reason, Note: req.Note},
		Actor:         actor,
		Target:        item.ID,
		TargetVersion: item.Version,
		CreatedAt:     now,
		Detail:        detail,
	}
	return Result{Item: &item}, ev, nil
}

func (s *Service) handleAck(tx WriteTx, req Request, project Project, identity, now string) (Result, int64, error) {
	if req.Cursor == "" {
		return Result{}, 0, invalidf("cursor is required")
	}
	meta, err := tx.Meta()
	if err != nil {
		return Result{}, 0, err
	}
	cur, cerr := decodeCursor(req.Cursor, meta.CursorSecret)
	if cerr != nil {
		return Result{}, 0, cerr
	}
	latestSeq, err := tx.LatestEventSeq()
	if err != nil {
		return Result{}, 0, err
	}

	_, consumerKey, filterHash := catchupScope(req, identity)
	if err := verifyCursor(cur, project.ID, meta.Generation, consumerKey, filterHash); err != nil {
		return Result{}, 0, err
	}
	if cur.Seq > latestSeq {
		return Result{}, 0, &Error{
			Code:    ErrConflict,
			Message: fmt.Sprintf("cursor seq %d exceeds latest committed seq %d", cur.Seq, latestSeq),
		}
	}

	existing, ok, err := tx.GetConsumerAck(consumerKey, filterHash)
	if err != nil {
		return Result{}, 0, err
	}
	if ok && existing.Generation == meta.Generation && cur.Seq < existing.AckedSeq {
		return Result{}, 0, &Error{
			Code:    ErrConflict,
			Message: fmt.Sprintf("cursor seq %d is behind already acked seq %d", cur.Seq, existing.AckedSeq),
		}
	}

	if err := tx.SaveConsumerAck(ConsumerState{
		ConsumerKey: consumerKey,
		FilterHash:  filterHash,
		Generation:  meta.Generation,
		AckedSeq:    cur.Seq,
		UpdatedAt:   now,
	}); err != nil {
		return Result{}, 0, err
	}

	return Result{
		AckedSeq:   cur.Seq,
		Generation: meta.Generation,
	}, latestSeq, nil
}

func (s *Service) handleSetTrack(tx WriteTx, req Request, actor, now string) (Result, *Event, error) {
	if req.Track == "" {
		return Result{}, nil, invalidf("track is required")
	}
	merged := Track{
		Name:     req.Track,
		Headline: req.Headline,
		NextStep: req.NextStep,
		State:    req.State,
	}
	tracks, err := tx.ListTracks()
	if err != nil {
		return Result{}, nil, err
	}
	for _, existing := range tracks {
		if existing.Name == req.Track {
			merged.Headline = firstNonEmpty(req.Headline, existing.Headline)
			merged.NextStep = firstNonEmpty(req.NextStep, existing.NextStep)
			merged.State = firstNonEmpty(req.State, existing.State)
			break
		}
	}
	if err := tx.UpsertTrack(merged); err != nil {
		return Result{}, nil, err
	}
	tracks, err = tx.ListTracks()
	if err != nil {
		return Result{}, nil, err
	}
	ev := &Event{
		Op:        OpSetTrack,
		Change:    &Change{Headline: merged.Headline, NextStep: merged.NextStep, State: merged.State},
		Actor:     actor,
		Target:    req.Track,
		CreatedAt: now,
		Detail:    strconv.Quote(merged.Headline),
	}
	return Result{Tracks: tracks, Total: len(tracks)}, ev, nil
}
