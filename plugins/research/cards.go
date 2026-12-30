package research

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/1942ILSX/Esperanto/core"
)

const cards = "cards"
const citations = "citations"

// Card holds an immutable version of a project-wide reference. External
// sources are labels, never paths the project host is asked to open.
type Card struct {
	Revision
	Title        string   `json:"title"`
	Topic        string   `json:"topic,omitempty"`
	Summary      string   `json:"summary,omitempty"`
	Sources      []string `json:"sources"`
	Conditions   string   `json:"conditions,omitempty"`
	Limitations  string   `json:"limitations,omitempty"`
	Body         string   `json:"body,omitempty"`
	External     string   `json:"external,omitempty"`
	Availability string   `json:"availability,omitempty"`
	CheckedAt    string   `json:"checked_at,omitempty"`
}

// CardEdit patches fields supplied by the caller. Omitted fields retain
// their old values, an explicit empty string removes an optional value.
type CardEdit struct {
	ID              string   `json:"id,omitempty"`
	ExpectedVersion int      `json:"expected_version,omitempty"`
	Title           *string  `json:"title,omitempty"`
	Topic           *string  `json:"topic,omitempty"`
	Summary         *string  `json:"summary,omitempty"`
	Sources         []string `json:"sources,omitempty"`
	Conditions      *string  `json:"conditions,omitempty"`
	Limitations     *string  `json:"limitations,omitempty"`
	Body            *string  `json:"body,omitempty"`
	External        *string  `json:"external,omitempty"`
	Availability    string   `json:"availability,omitempty"`
}

// Citation records an exact pair of post and card revisions. CurrentVersion
// and Title are computed on read and never replace the cited revision.
type Citation struct {
	ID             string `json:"id"`
	Version        int    `json:"version"`
	PostID         string `json:"post_id"`
	Track          string `json:"track"`
	Title          string `json:"title"`
	CurrentVersion int    `json:"current_version,omitempty"`
}

// CardDetail retains citations from superseded posts. Explicit versions
// narrow the backlinks to the exact revision.
type CardDetail struct {
	Card           Card           `json:"card"`
	CurrentVersion int            `json:"current_version"`
	Backlinks      Page[Citation] `json:"backlinks"`
}

func cardFrom(r core.PluginRecord) (Card, error) {
	var card Card
	if err := json.Unmarshal(r.Data, &card); err != nil {
		return card, err
	}
	card.Revision = revision(r)
	card.Body = r.Body
	return card, nil
}

func writeCard(e core.PluginEdit, c core.PluginCall) (Card, error) {
	var in CardEdit
	var card Card
	if err := decode(c.Input, &in); err != nil {
		return card, err
	}
	if c.Action == "ref.add" {
		if in.ID != "" || in.ExpectedVersion != 0 {
			return card, invalid("new cards have no ID or expected version")
		}
		id, err := e.Writer.NextID(cards, "R")
		if err != nil {
			return card, err
		}
		card.ID = id
	} else {
		if in.ExpectedVersion < 1 {
			return card, invalid("expected_version is required")
		}
		id, version, err := parseID(in.ID, "R")
		if err != nil {
			return card, err
		}
		if version != 0 {
			return card, invalid("use a stable card ID with expected_version")
		}
		r, err := get(e.Records, cards, id, 0)
		if err != nil {
			return card, err
		}
		if r.Version != in.ExpectedVersion {
			return card, conflict(r.Version)
		}
		card, err = cardFrom(r)
		if err != nil {
			return card, err
		}
	}
	if c.Action == "ref.check" {
		if card.External == "" || in.External == nil || *in.External != card.External {
			return card, invalid("external source does not match this card")
		}
		if in.Title != nil || in.Topic != nil || in.Summary != nil || in.Sources != nil || in.Conditions != nil || in.Limitations != nil || in.Body != nil {
			return card, invalid("a source check cannot edit card content")
		}
		if in.Availability != "available" && in.Availability != "unavailable" {
			return card, invalid("expected available or unavailable")
		}
		card.Availability = in.Availability
		card.CheckedAt = e.Time
	} else {
		if in.Availability != "" {
			return card, invalid("use ref.check to record a file check")
		}
		for _, field := range []struct{ value, target *string }{
			{in.Title, &card.Title}, {in.Topic, &card.Topic}, {in.Summary, &card.Summary},
			{in.Conditions, &card.Conditions}, {in.Limitations, &card.Limitations},
		} {
			if field.value != nil {
				*field.target = strings.TrimSpace(*field.value)
			}
		}
		if in.Body != nil {
			card.Body = *in.Body
		}
		if in.Sources != nil {
			card.Sources = in.Sources
		}
		if in.External != nil && strings.TrimSpace(*in.External) != card.External {
			card.External = strings.TrimSpace(*in.External)
			card.Availability, card.CheckedAt = "", ""
			if card.External != "" {
				card.Availability = "unknown"
			}
		}
	}
	if card.External == "." || card.External == ".." || strings.ContainsAny(card.External, `/\:`) {
		return card, invalid("external file must be a base name, without a path")
	}
	if card.Title == "" || len(card.Sources) == 0 || len(card.Sources) > 32 {
		return card, invalid("provide a title and 1–32 sources")
	}
	for i, s := range card.Sources {
		if strings.TrimSpace(s) == "" {
			return card, invalid("each source must be non-empty")
		}
		card.Sources[i] = strings.TrimSpace(s)
	}
	if err := validateText(2048, card.Title, card.Topic, card.External); err != nil {
		return card, err
	}
	if err := validateText(4096, card.Sources...); err != nil {
		return card, err
	}
	if err := validateText(8192, card.Summary, card.Conditions, card.Limitations); err != nil {
		return card, err
	}
	if err := validateText(256<<10, card.Body); err != nil {
		return card, err
	}
	r := core.PluginRecord{ID: card.ID, Version: card.Version + 1, Actor: e.Actor, Time: e.Time, Tag: card.Topic}
	meta := card
	meta.Revision = Revision{}
	meta.Body = ""
	r, err := indexed(r, meta, card.Body)
	if err != nil {
		return card, err
	}
	card.Revision = revision(r)
	return card, e.Writer.Append(cards, r)
}

func readCards(store core.PluginReader, action string, q Query) (any, error) {
	filter := q.records()
	switch action {
	case "ref.list":
		return list(store, cards, filter, cardFrom)
	case "ref.used":
		return citationsFor(store, filter)
	}
	id, version, err := parseID(q.ID, "R")
	if err != nil {
		return nil, err
	}
	current, err := get(store, cards, id, 0)
	if err != nil {
		return nil, err
	}
	if action == "ref.history" {
		filter.ID = id
		filter.History = true
		return list(store, cards, filter, cardFrom)
	}
	filter.Link = id
	r := current
	if version > 0 {
		r, err = get(store, cards, id, version)
		if err != nil {
			return nil, err
		}
		filter.State = strconv.Itoa(version)
	}
	card, err := cardFrom(r)
	if err != nil {
		return nil, err
	}
	links, err := citationsFor(store, filter)
	return CardDetail{Card: card, CurrentVersion: current.Version, Backlinks: links}, err
}

func cite(e core.PluginEdit, raw json.RawMessage) ([]Citation, error) {
	var in struct {
		Cards []string `json:"cards"`
	}
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	if len(in.Cards) == 0 || len(in.Cards) > 50 || e.Post == nil {
		return nil, invalid("provide 1–50 cards with a post")
	}
	seen := map[string]bool{}
	var out []Citation
	for _, target := range in.Cards {
		id, version, err := parseID(target, "R")
		if err != nil {
			return nil, err
		}
		if seen[id] {
			return nil, invalid("duplicate card %s", id)
		}
		seen[id] = true
		r, err := get(e.Records, cards, id, version)
		if err != nil {
			return nil, err
		}
		card, err := cardFrom(r)
		if err != nil {
			return nil, err
		}
		link := Citation{ID: id, Version: r.Version, PostID: e.Post.ID, Track: e.Post.Track, Title: card.Title}
		row, err := indexed(core.PluginRecord{
			ID: fmt.Sprintf("%s/%s", e.Post.ID, id), Version: 1, Actor: e.Actor, Time: e.Time,
			Track: e.Post.Track, Tag: e.Post.ID, State: strconv.Itoa(r.Version), Link: id,
		}, link, "")
		if err != nil {
			return nil, err
		}
		if err := e.Writer.Append(citations, row); err != nil {
			return nil, err
		}
		out = append(out, link)
	}
	return out, nil
}

func citationsFor(store core.PluginReader, q core.PluginQuery) (Page[Citation], error) {
	current := map[string]int{}
	return list(store, citations, q, func(r core.PluginRecord) (Citation, error) {
		var link Citation
		if err := json.Unmarshal(r.Data, &link); err != nil {
			return link, err
		}
		if _, ok := current[link.ID]; !ok {
			rows, _, err := store.List(cards, core.PluginQuery{ID: link.ID, Limit: 1})
			if err != nil {
				return link, err
			}
			if len(rows) != 1 {
				return link, missing(link.ID)
			}
			current[link.ID] = rows[0].Version
		}
		link.CurrentVersion = current[link.ID]
		return link, nil
	})
}
