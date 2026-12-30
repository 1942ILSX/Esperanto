package core

import (
	"fmt"
	"slices"
)

const (
	historyPreviewLimit = 6
	historyPageLimit    = 8
)

// ActionDetail describes an event without repeating the separately displayed
// note. Detail itself retains the original wire representation for v1 readers.
func (ev Event) ActionDetail() string {
	c := ev.Change
	if c == nil {
		return ev.Detail
	}
	switch ev.Op {
	case OpSetTrack:
		return fmt.Sprintf("%s [state=%s] next: %s", c.Headline, c.State, c.NextStep)
	case OpImplement:
		return c.Evidence
	case OpReopen:
		return c.Reason
	default:
		return ev.Detail
	}
}

// HistoryReader is an optional index on ReadTx. Match the target exactly,
// distinguishing track names from item IDs, and return events in seq order.
// Stores without the index can serve history via ListEventsSince.
type HistoryReader interface {
	ListHistory(target string, track bool, limit, offset int) ([]Event, int, error)
}

func readHistory(tx ReadTx, req Request) (Result, error) {
	if (req.Target == "") == (req.Track == "") || req.Offset < 0 || req.Limit < 0 {
		return Result{}, invalidf("history requires one item ID or track and non-negative pagination")
	}
	target := req.Track
	if target == "" {
		if !matchesItemID(req.Target) {
			return Result{}, invalidf("history requires an item ID or --track NAME")
		}
		if _, err := mustGetItem(tx, req.Target); err != nil {
			return Result{}, err
		}
		target = req.Target
	}
	// A direct API response can include a 256 KiB body per event before
	// JSON escaping. Keep even these pages within the HTTP response limit.
	limit := clampLimit(req.Limit, historyPageLimit, historyPageLimit)
	return historyPage(tx, target, req.Track != "", limit, req.Offset)
}

func historyPage(tx ReadTx, target string, track bool, limit, offset int) (Result, error) {
	var events []Event
	var total int
	var err error
	if reader, ok := tx.(HistoryReader); ok {
		events, total, err = reader.ListHistory(target, track, limit, offset)
	} else {
		events, total, err = scanHistory(tx, target, track, limit, offset)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{Events: events, Total: total, Offset: offset, More: offset+len(events) < total}, nil
}

// A thread's pagination belongs to posts. Preview a bounded number of
// actions in item order, skipping the opening ask already present in Items.
func previewThreadHistory(tx ReadTx, res *Result) error {
	for _, it := range res.Items {
		if it.Version <= 1 {
			continue
		}
		remaining := historyPreviewLimit - len(res.Events)
		if remaining <= 0 {
			res.Truncated = true
			break
		}
		page, err := historyPage(tx, it.ID, false, remaining, 1)
		if err != nil {
			return err
		}
		res.Events = append(res.Events, page.Events...)
		if page.More {
			res.Truncated = true
			break
		}
	}
	return nil
}

func scanHistory(tx ReadTx, target string, track bool, limit, offset int) ([]Event, int, error) {
	var page []Event
	var after int64
	total := 0
	for {
		events, latest, err := tx.ListEventsSince(after, maxPageLimit)
		if err != nil {
			return nil, 0, err
		}
		for _, ev := range events {
			if ev.Seq <= after {
				return nil, 0, &Error{Code: ErrInternal, Message: "event sequence did not advance"}
			}
			after = ev.Seq
			if ev.Target != target || (ev.Op == OpSetTrack) != track {
				continue
			}
			if total >= offset && len(page) < limit {
				page = append(page, ev)
			}
			total++
		}
		if after >= latest || len(events) == 0 {
			return page, total, nil
		}
	}
}

// Store implementations may reuse event values. Keep both the returned
// events and their change records independent of committed state.
func copyEvents(events []Event, compact bool) []Event {
	out := slices.Clone(events)
	for i, ev := range out {
		if ev.Change == nil {
			continue
		}
		c := *ev.Change
		if compact {
			c.Note = truncateRunes(c.Note, 280)
			c.Truncated = c.Truncated || c.Note != ev.Change.Note
			// Older clients also read the note from these two detail strings.
			if ev.Op == OpReopen || (ev.Op == OpImplement && c.Evidence == "") {
				out[i].Detail = truncateRunes(ev.Detail, 280)
			}
		}
		out[i].Change = &c
	}
	return out
}
