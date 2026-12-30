package core

import (
	"encoding/json"
	"slices"
	"strings"
)

// RevisionPreview leads with this version's takeaway, even for older
// revisions whose titles were inherited verbatim. A compact excerpt never
// becomes an authored summary or replaces the full stored body.
func (p Post) RevisionPreview() string {
	if p.Supersedes == "" || (p.Kind != KindDecision && p.Kind != KindProposal) {
		return ""
	}
	if p.Summary != "" {
		return p.Summary
	}
	if p.Body == "" {
		return p.Preview
	}
	text := strings.Join(strings.Fields(p.Body), " ")
	if preview := truncateRunes(text, 280); preview != text {
		return preview + "…"
	}
	return text
}

// Do not clear bodies in a slice that may still belong to a store or cache.
// Mark omitted bodies with the same per-post flag used by Catchup.
func compactPosts(posts []Post) []Post {
	out := slices.Clone(posts)
	for i := range out {
		if out[i].Body != "" {
			if out[i].Summary == "" {
				out[i].Preview = out[i].RevisionPreview()
			}
			out[i].Body = ""
			out[i].Truncated = true
		}
	}
	return out
}

func (s *Service) handleShow(tx ReadTx, req Request) (Result, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, err
	}
	if matchesItemID(req.Target) {
		item, err := mustGetItem(tx, req.Target)
		if err != nil {
			return Result{}, err
		}
		res, err := historyPage(tx, item.ID, false, historyPreviewLimit, 0)
		if err != nil {
			return Result{}, err
		}
		res.Item = &item
		if item.PostID != "" {
			if p, ok, err := tx.GetPost(item.PostID); err != nil {
				return Result{}, err
			} else if ok {
				res.Post = &p
			}
		}
		return res, nil
	}

	post, err := mustGetPost(tx, req.Target)
	if err != nil {
		return Result{}, err
	}
	replies, err := tx.ReplyCount(post.ID)
	if err != nil {
		return Result{}, err
	}
	rels, err := tx.ListRelations(post.ID)
	if err != nil {
		return Result{}, err
	}
	post.Replies = replies
	post.Relations = rels

	items, itemTotal, err := relatedItems(tx, post.ID, req.Compact)
	if err != nil {
		return Result{}, err
	}

	seenBack := make(map[string]bool)
	var backlinks []Post
	for _, rel := range rels {
		if rel.ToID != post.ID || rel.FromID == post.ID || rel.Kind == RelReply || seenBack[rel.FromID] {
			continue
		}
		seenBack[rel.FromID] = true
		bp, ok, err := tx.GetPost(rel.FromID)
		if err != nil {
			return Result{}, err
		}
		if ok {
			backlinks = append(backlinks, bp)
		}
	}

	return Result{
		Post:      &post,
		Relations: rels,
		Items:     items,
		ItemTotal: itemTotal,
		Backlinks: backlinks,
		Total:     1,
	}, nil
}

func (s *Service) handleThread(tx ReadTx, req Request) (Result, error) {
	if err := requireTarget(req.Target); err != nil {
		return Result{}, err
	}
	root, err := mustGetPost(tx, req.Target)
	if err != nil {
		return Result{}, err
	}
	depth := clampDepth(req.Depth, defaultThreadDep, maxThreadDep)
	limit := clampLimit(req.Limit, defaultPageLimit, maxPageLimit)

	type queueItem struct {
		post  Post
		depth int
	}

	visited := map[string]bool{root.ID: true}
	skipped, omitted := 0, 0
	queue := []queueItem{{post: root, depth: 0}}
	var neighborhood []Post

	allowSuperseded := func(id string) bool {
		if req.IncludeHistory {
			return true
		}
		return id == root.Supersedes || id == root.SupersededBy || id == root.CurrentID
	}

	considerPost := func(p Post, nextDepth int) {
		if p.ID == "" || visited[p.ID] {
			return
		}
		if !req.IncludeHistory && p.SupersededBy != "" && !allowSuperseded(p.ID) {
			return
		}
		visited[p.ID] = true
		// At depth 1 the target defines a stable ordered neighborhood. A
		// deeper traversal can discover new nodes through omitted parents,
		// so it keeps the original bounded breadth-first semantics.
		if skipped < req.Offset {
			skipped++
			return
		}
		if len(neighborhood) >= limit {
			omitted++
			return
		}
		neighborhood = append(neighborhood, p)
		if nextDepth < depth {
			queue = append(queue, queueItem{post: p, depth: nextDepth})
		}
	}

	considerID := func(id string, nextDepth int) error {
		if id == "" || visited[id] {
			return nil
		}
		p, ok, err := tx.GetPost(id)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		considerPost(p, nextDepth)
		return nil
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		if cur.depth >= depth {
			continue
		}
		nextDepth := cur.depth + 1

		// Always surface revision pointers for the target post first.
		if req.IncludeHistory && cur.post.RootID != "" {
			lineage, err := tx.ListLineage(cur.post.RootID)
			if err != nil {
				return Result{}, err
			}
			for _, lp := range lineage {
				considerPost(lp, nextDepth)
			}
		} else {
			if err := considerID(cur.post.Supersedes, nextDepth); err != nil {
				return Result{}, err
			}
			if err := considerID(cur.post.SupersededBy, nextDepth); err != nil {
				return Result{}, err
			}
			if cur.post.ID == root.ID {
				if err := considerID(root.CurrentID, nextDepth); err != nil {
					return Result{}, err
				}
			}
		}

		if err := considerID(cur.post.ParentID, nextDepth); err != nil {
			return Result{}, err
		}

		replies, err := tx.ListReplies(cur.post.ID, req.IncludeHistory, 0)
		if err != nil {
			return Result{}, err
		}
		for _, r := range replies {
			considerPost(r, nextDepth)
		}

		rels, err := tx.ListRelations(cur.post.ID)
		if err != nil {
			return Result{}, err
		}
		for _, r := range rels {
			if err := considerID(r.FromID, nextDepth); err != nil {
				return Result{}, err
			}
			if err := considerID(r.ToID, nextDepth); err != nil {
				return Result{}, err
			}
		}
	}

	// Scope relations and items strictly to included posts (root + neighborhood).
	includedIDs := map[string]bool{root.ID: true}
	allIDs := make([]string, 0, len(neighborhood)+1)
	allIDs = append(allIDs, root.ID)
	for _, p := range neighborhood {
		includedIDs[p.ID] = true
		allIDs = append(allIDs, p.ID)
	}

	relSeen := make(map[string]bool)
	itemSeen := make(map[string]bool)
	itemTotal := 0
	var (
		relations []Relation
		items     []Item
	)
	for _, id := range allIDs {
		rels, err := tx.ListRelations(id)
		if err != nil {
			return Result{}, err
		}
		for _, r := range rels {
			if !includedIDs[r.FromID] || !includedIDs[r.ToID] {
				continue
			}
			key := r.FromID + "\x00" + r.ToID + "\x00" + r.Kind
			if !relSeen[key] {
				relSeen[key] = true
				relations = append(relations, r)
			}
		}

		postItems, total, err := relatedItems(tx, id, req.Compact)
		if err != nil {
			return Result{}, err
		}
		itemTotal += total
		for _, it := range postItems {
			if !itemSeen[it.ID] {
				itemSeen[it.ID] = true
				items = append(items, it)
			}
		}
	}

	rootReplies, err := tx.ReplyCount(root.ID)
	if err != nil {
		return Result{}, err
	}
	rootRels, err := tx.ListRelations(root.ID)
	if err != nil {
		return Result{}, err
	}
	root.Replies = rootReplies
	root.Relations = rootRels

	seenBack := make(map[string]bool)
	var backlinks []Post
	for _, rel := range rootRels {
		if rel.ToID != root.ID || rel.FromID == root.ID || rel.Kind == RelReply || seenBack[rel.FromID] {
			continue
		}
		seenBack[rel.FromID] = true
		bp, ok, err := tx.GetPost(rel.FromID)
		if err != nil {
			return Result{}, err
		}
		if ok {
			backlinks = append(backlinks, bp)
		}
	}

	res := Result{
		Post:      &root,
		Posts:     neighborhood,
		Relations: relations,
		Items:     items,
		ItemTotal: itemTotal,
		Backlinks: backlinks,
		Total:     skipped + len(neighborhood) + omitted,
		Offset:    req.Offset,
		More:      omitted > 0,
		Omitted:   omitted,
	}
	if req.IncludeHistory {
		if err := previewThreadHistory(tx, &res); err != nil {
			return Result{}, err
		}
	}
	return res, nil
}

func (s *Service) handleBrief(tx ReadTx, req Request, identity string) (Result, error) {
	actor := firstNonEmpty(req.Actor, req.Author, identity)

	tracks, err := tx.ListTracks()
	if err != nil {
		return Result{}, err
	}
	if req.Track != "" {
		i := slices.IndexFunc(tracks, func(tr Track) bool { return tr.Name == req.Track })
		if i < 0 {
			tracks = nil
		} else {
			tracks = tracks[i : i+1]
		}
	}
	if req.FoldByTrack {
		return foldedBrief(tx, tracks, req)
	}
	recentDecisions, err := listRecentDecisions(tx, req.Track, 10)
	if err != nil {
		return Result{}, err
	}
	needs, waiting, err := readQueues(tx, ItemQuery{Track: req.Track, Limit: maxPageLimit}, actor)
	if err != nil {
		return Result{}, err
	}

	posts, total, err := tx.ListPosts(PostQuery{
		Track:          req.Track,
		IncludeHistory: req.IncludeHistory,
		Limit:          10,
	})
	if err != nil {
		return Result{}, err
	}

	return Result{
		Tracks:          tracks,
		RecentDecisions: recentDecisions,
		NeedsYou:        needs.items,
		NeedsYouTotal:   needs.total,
		Waiting:         waiting.items,
		WaitingTotal:    waiting.total,
		Posts:           posts,
		Total:           total,
		More:            total > len(posts),
	}, nil
}

// foldedBrief pages the complete track index instead of grouping a page of
// posts. Name order keeps a track on the same page when a new post arrives.
// Fetch bodies only for this page so even a very busy track costs one slot.
func foldedBrief(tx ReadTx, tracks []Track, req Request) (Result, error) {
	// A full post can expand to 1.5 MiB after JSON escaping.
	const maxTracks = 8
	limit := clampLimit(req.Limit, maxTracks, maxTracks)
	res := Result{Offset: req.Offset}
	for _, tr := range tracks {
		if tr.Count == 0 {
			continue
		}
		res.Total++
		if res.Total <= req.Offset || len(res.Tracks) == limit {
			continue
		}
		posts, _, err := tx.ListPosts(PostQuery{Track: tr.Name, Limit: 1})
		if err != nil {
			return Result{}, err
		}
		if len(posts) != 1 || posts[0].Track != tr.Name || posts[0].SupersededBy != "" {
			return Result{}, &Error{Code: ErrInternal, Message: "inconsistent track and post snapshot"}
		}
		res.Tracks = append(res.Tracks, tr)
		res.Posts = append(res.Posts, posts[0])
	}
	res.More = req.Offset+len(res.Tracks) < res.Total
	return res, nil
}

func (s *Service) handleSearch(tx ReadTx, req Request) (Result, error) {
	limit := clampLimit(req.Limit, defaultPageLimit, maxPageLimit)
	offset := clampOffset(req.Offset)
	includeHistory := req.IncludeHistory || req.Filter == "history" || req.Filter == "all"

	posts, total, err := tx.SearchPosts(req.Query, req.Track, includeHistory, limit, offset)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Posts: posts,
		Total: total,
		More:  offset+len(posts) < total,
	}, nil
}

func eventMatchesTrack(tx ReadTx, ev Event, track string) (bool, error) {
	if ev.Op == OpSetTrack {
		return ev.Target == track, nil
	}
	if matchesPostID(ev.Target) {
		p, ok, err := tx.GetPost(strings.ToUpper(ev.Target))
		if err != nil {
			return false, err
		}
		return ok && p.Track == track, nil
	}
	if matchesItemID(ev.Target) {
		it, ok, err := tx.GetItem(strings.ToUpper(ev.Target))
		if err != nil {
			return false, err
		}
		return ok && it.Track == track, nil
	}
	return false, nil
}

func (s *Service) handleCatchup(tx ReadTx, req Request, identity string) (Result, error) {
	project := s.store.Project()
	actor, consumerKey, filterHash := catchupScope(req, identity)
	limit := clampLimit(req.Limit, defaultPageLimit, maxPageLimit)

	meta, err := tx.Meta()
	if err != nil {
		return Result{}, err
	}
	state, ok, err := tx.GetConsumerAck(consumerKey, filterHash)
	if err != nil {
		return Result{}, err
	}
	var ackedSeq int64
	if ok && state.Generation == meta.Generation {
		ackedSeq = state.AckedSeq
	}

	events, latest, err := tx.ListEventsSince(ackedSeq, limit)
	if err != nil {
		return Result{}, err
	}

	maxSeq := ackedSeq
	if len(events) > 0 {
		maxSeq = events[len(events)-1].Seq
	}

	needs, waiting, err := readQueues(tx, ItemQuery{Track: req.Track, Limit: maxPageLimit}, actor)
	if err != nil {
		return Result{}, err
	}

	var filteredEvents []Event
	seenPosts := make(map[string]bool)
	var posts []Post
	for _, ev := range events {
		if req.Track != "" {
			match, err := eventMatchesTrack(tx, ev, req.Track)
			if err != nil {
				return Result{}, err
			}
			if !match {
				continue
			}
		}
		filteredEvents = append(filteredEvents, ev)
		if ev.Op == OpSetTrack || !matchesPostID(ev.Target) {
			continue
		}
		id := strings.ToUpper(ev.Target)
		if seenPosts[id] {
			continue
		}
		seenPosts[id] = true
		p, ok, err := tx.GetPost(id)
		if err != nil {
			return Result{}, err
		}
		if !ok {
			continue
		}
		if req.Track != "" && p.Track != req.Track {
			continue
		}
		posts = append(posts, p)
	}

	var recentDecisions []Post
	if ackedSeq == 0 {
		recentDecisions, err = listRecentDecisions(tx, req.Track, 10)
		if err != nil {
			return Result{}, err
		}
	}

	cursor, err := encodeCursor(cursorPayload{
		ProjectID:  project.ID,
		Generation: meta.Generation,
		Consumer:   consumerKey,
		FilterHash: filterHash,
		Seq:        maxSeq,
	}, meta.CursorSecret)
	if err != nil {
		return Result{}, err
	}

	return Result{
		Events:          filteredEvents,
		Posts:           posts,
		NeedsYou:        needs.items,
		NeedsYouTotal:   needs.total,
		Waiting:         waiting.items,
		WaitingTotal:    waiting.total,
		RecentDecisions: recentDecisions,
		Cursor:          cursor,
		Generation:      meta.Generation,
		AckedSeq:        ackedSeq,
		Latest:          latest,
		Total:           len(filteredEvents),
		More:            maxSeq < latest,
	}, nil
}

func trimCatchupResult(res *Result, req Request, projectID, identity, secret string) error {
	if req.MaxBytes <= 0 {
		return nil
	}
	size := func() int {
		b, err := json.Marshal(res)
		if err != nil {
			return 0
		}
		return len(b)
	}
	if size() <= req.MaxBytes {
		return nil
	}

	_, consumerKey, filterHash := catchupScope(req, identity)
	omitted := 0

	setCursor := func() error {
		maxSeq := res.AckedSeq
		if len(res.Events) > 0 {
			maxSeq = res.Events[len(res.Events)-1].Seq
		}
		cur, err := encodeCursor(cursorPayload{
			ProjectID:  projectID,
			Generation: res.Generation,
			Consumer:   consumerKey,
			FilterHash: filterHash,
			Seq:        maxSeq,
		}, secret)
		if err != nil {
			return err
		}
		res.Cursor = cur
		return nil
	}

	res.Truncated = true
	res.Omitted = 0

	// 1. Drop trailing RecentDecisions.
	for len(res.RecentDecisions) > 0 && size() > req.MaxBytes {
		res.RecentDecisions = res.RecentDecisions[:len(res.RecentDecisions)-1]
		omitted++
		res.Omitted = omitted
	}
	if size() <= req.MaxBytes {
		return nil
	}

	// 2. Drop trailing Posts.
	for len(res.Posts) > 0 && size() > req.MaxBytes {
		res.Posts = res.Posts[:len(res.Posts)-1]
		omitted++
		res.Omitted = omitted
	}
	if size() <= req.MaxBytes {
		return nil
	}

	// 3. Binary-search the largest prefix of Events that fits within MaxBytes.
	if len(res.Events) > 0 {
		origEvents := res.Events
		origMore := res.More
		fitEvents := func(baseOmitted int) (int, error) {
			lo, hi := 0, len(origEvents)
			best := 0
			for lo <= hi {
				mid := (lo + hi) / 2
				res.Events = origEvents[:mid]
				res.Total = mid
				dropped := len(origEvents) - mid
				res.Omitted = baseOmitted + dropped
				res.More = origMore || dropped > 0
				if err := setCursor(); err != nil {
					return 0, err
				}
				if size() <= req.MaxBytes {
					best = mid
					lo = mid + 1
				} else {
					hi = mid - 1
				}
			}
			res.Events = origEvents[:best]
			res.Total = best
			dropped := len(origEvents) - best
			res.Omitted = baseOmitted + dropped
			res.More = origMore || dropped > 0
			if err := setCursor(); err != nil {
				return 0, err
			}
			return best, nil
		}

		best, err := fitEvents(omitted)
		if err != nil {
			return err
		}
		// Avoid event starvation/livelock when Waiting/NeedsYou squeeze out all events.
		if best == 0 && (len(res.Waiting) > 0 || len(res.NeedsYou) > 0) {
			fitsOne := func() (bool, error) {
				res.Events = origEvents[:1]
				res.Total = 1
				dropped := len(origEvents) - 1
				res.Omitted = omitted + dropped
				res.More = origMore || dropped > 0
				if err := setCursor(); err != nil {
					return false, err
				}
				return size() <= req.MaxBytes, nil
			}
			for len(res.Waiting) > 0 || len(res.NeedsYou) > 0 {
				ok, err := fitsOne()
				if err != nil {
					return err
				}
				if ok {
					break
				}
				if len(res.Waiting) > 0 {
					res.Waiting = res.Waiting[:len(res.Waiting)-1]
				} else {
					res.NeedsYou = res.NeedsYou[:len(res.NeedsYou)-1]
				}
				omitted++
			}
			if _, err := fitEvents(omitted); err != nil {
				return err
			}
		}
		// A long note alone can keep the next event from fitting forever.
		// Allow a marked preview, with the full text available via history.
		if len(res.Events) == 0 && origEvents[0].Change != nil && !req.Compact {
			origEvents = copyEvents(origEvents, true)
			if _, err := fitEvents(omitted); err != nil {
				return err
			}
		}
		omitted = res.Omitted
		if size() <= req.MaxBytes {
			return nil
		}
	}

	// 4. Drop trailing Waiting, then NeedsYou if still over budget.
	for len(res.Waiting) > 0 && size() > req.MaxBytes {
		res.Waiting = res.Waiting[:len(res.Waiting)-1]
		omitted++
		res.Omitted = omitted
	}
	for len(res.NeedsYou) > 0 && size() > req.MaxBytes {
		res.NeedsYou = res.NeedsYou[:len(res.NeedsYou)-1]
		omitted++
		res.Omitted = omitted
	}
	return nil
}

func (s *Service) handleListPosts(tx ReadTx, req Request) (Result, error) {
	if req.Kind != "" {
		if err := validatePostKind(req.Kind); err != nil {
			return Result{}, err
		}
	}
	limit := clampLimit(req.Limit, defaultPageLimit, maxPageLimit)
	offset := clampOffset(req.Offset)
	posts, total, err := tx.ListPosts(PostQuery{
		Track:          req.Track,
		Kind:           req.Kind,
		Author:         req.Author,
		IncludeHistory: req.IncludeHistory,
		Limit:          limit,
		Offset:         offset,
	})
	if err != nil {
		return Result{}, err
	}
	return Result{
		Posts: posts,
		Total: total,
		More:  offset+len(posts) < total,
	}, nil
}

func (s *Service) handleListItems(tx ReadTx, req Request, identity string) (Result, error) {
	if req.Status != "" {
		if err := validateStatus(req.Status); err != nil {
			return Result{}, err
		}
	}
	limit := clampLimit(req.Limit, defaultPageLimit, maxPageLimit)
	offset := clampOffset(req.Offset)
	filter := strings.ToLower(req.Filter)
	switch filter {
	case "", "all", "open", "unverified", "needs-you", "waiting":
	default:
		return Result{}, invalidf("unknown item filter %q", req.Filter)
	}
	q := ItemQuery{
		PostID:         firstNonEmpty(req.PostID, req.Target),
		Track:          req.Track,
		Status:         req.Status,
		Recipient:      req.To,
		Author:         req.Author,
		OpenOnly:       filter == "open",
		UnverifiedOnly: filter == "unverified",
		Limit:          limit,
		Offset:         offset,
	}
	if filter == "needs-you" || filter == "waiting" {
		needs, waiting, err := readQueues(tx, q, firstNonEmpty(req.Actor, identity))
		if err != nil {
			return Result{}, err
		}
		queue := needs
		if filter == "waiting" {
			queue = waiting
		}
		return itemsPage(queue.items, queue.total, offset), nil
	}
	items, total, err := tx.ListItems(q)
	if err != nil {
		return Result{}, err
	}
	return itemsPage(items, total, offset), nil
}

func (s *Service) handleListTracks(tx ReadTx) (Result, error) {
	tracks, err := tx.ListTracks()
	if err != nil {
		return Result{}, err
	}
	return Result{
		Tracks: tracks,
		Total:  len(tracks),
	}, nil
}
