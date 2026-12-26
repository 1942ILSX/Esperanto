package core

import "slices"

func itemsPage(items []Item, total, offset int) Result {
	return Result{Items: items, Total: total, Offset: offset, More: offset+len(items) < total}
}

// A personal queue is paged after assignment and claim rules have been
// applied. Unrelated open items must not hide someone's first request.
type reviewQueue struct {
	items []Item
	total int
}

func (q *reviewQueue) collect(matches []Item, offset, limit int) {
	start := max(0, offset-q.total)
	q.total += len(matches)
	if start >= len(matches) || len(q.items) == limit {
		return
	}
	end := min(len(matches), start+limit-len(q.items))
	q.items = append(q.items, matches[start:end]...)
}

// readQueues scans a consistent snapshot in bounded pages. This lets all
// storage providers share the same rules for claims and recipients.
func readQueues(tx ReadTx, query ItemQuery, actor string) (needs, waiting reviewQueue, err error) {
	offset, limit := query.Offset, query.Limit
	query.OpenOnly = true
	query.Offset = 0
	query.Limit = maxPageLimit
	for {
		items, total, err := tx.ListItems(query)
		if err != nil {
			return reviewQueue{}, reviewQueue{}, err
		}
		mine, theirs := partitionItems(items, actor)
		needs.collect(mine, offset, limit)
		waiting.collect(theirs, offset, limit)
		query.Offset += len(items)
		if query.Offset >= total {
			return needs, waiting, nil
		}
		if len(items) == 0 {
			return reviewQueue{}, reviewQueue{}, &Error{Code: ErrInternal, Message: "backend returned an empty page before the end of the review queue"}
		}
	}
}

// relatedItems keeps compact show and thread responses bounded even when
// many reviewers left long notes. Include the newest four requests so a
// new request is visible immediately. list_items provides every page.
func relatedItems(tx ReadTx, id string, compact bool) ([]Item, int, error) {
	query := ItemQuery{PostID: id, Limit: maxPageLimit}
	if !compact {
		return tx.ListItems(query)
	}
	query.Limit = 4
	items, total, err := tx.ListItems(query)
	if err != nil {
		return nil, 0, err
	}
	if total > query.Limit {
		query.Offset = total - query.Limit
		items, total, err = tx.ListItems(query)
		if err != nil {
			return nil, 0, err
		}
	}
	return compactItems(items), total, nil
}

// Compact lists are previews. The item returned by show retains all fields.
func compactItems(items []Item) []Item {
	const previewRunes = 280
	out := slices.Clone(items)
	for i := range out {
		item := &out[i]
		body := truncateRunes(item.Body, previewRunes)
		if body == item.Body && item.Quote == "" && item.Note == "" && item.VerifiedNote == "" {
			continue
		}
		item.Body = body
		item.Quote = ""
		item.Note = ""
		item.VerifiedNote = ""
		item.Truncated = true
	}
	return out
}

func partitionItems(items []Item, actor string) (needsYou, waiting []Item) {
	for _, it := range items {
		if it.Status == StatusResolved {
			continue
		}
		if it.Claimant != "" {
			if it.Claimant == actor {
				needsYou = append(needsYou, it)
			} else if it.Author == actor || it.Recipient == actor {
				waiting = append(waiting, it)
			}
			continue
		}
		switch {
		case it.Recipient == actor || it.Recipient == "":
			needsYou = append(needsYou, it)
		case it.Author == actor:
			waiting = append(waiting, it)
		}
	}
	return needsYou, waiting
}
