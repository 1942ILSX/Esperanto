package research

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/1942ILSX/Esperanto/core"
)

const profiles = "profiles"

// Profile is optional metadata on an existing core track. ID is the exact
// track name. A show result at version zero means no profile has been set.
type Profile struct {
	Revision
	Track      string   `json:"track"`
	Objective  string   `json:"objective,omitempty"`
	Hypothesis string   `json:"hypothesis,omitempty"`
	Protocol   string   `json:"protocol,omitempty"`
	Cards      []string `json:"cards"`
}

// ProfileEdit is a patch. Omitting Cards keeps all pins, supplying an empty
// array removes them, and a bare card ID resolves once at save time.
type ProfileEdit struct {
	Track           string   `json:"track"`
	ExpectedVersion int      `json:"expected_version"`
	Objective       *string  `json:"objective,omitempty"`
	Hypothesis      *string  `json:"hypothesis,omitempty"`
	Protocol        *string  `json:"protocol,omitempty"`
	Cards           []string `json:"cards"`
}

func profileFrom(row core.PluginRecord) (Profile, error) {
	var p Profile
	if err := json.Unmarshal(row.Data, &p); err != nil {
		return p, err
	}
	p.Revision = revision(row)
	return p, nil
}

func currentProfile(store core.PluginReader, track string) (Profile, error) {
	row, ok, err := store.Get(profiles, track, 0)
	if err != nil {
		return Profile{}, err
	}
	if !ok {
		return Profile{Revision: Revision{ID: track}, Track: track, Cards: []string{}}, nil
	}
	return profileFrom(row)
}

func readProfile(v core.PluginView, action string, q Query) (any, error) {
	track := strings.TrimSpace(q.Track)
	if err := requireResearchTrack(v.Project, track); err != nil {
		return nil, err
	}
	switch action {
	case "profile.show":
		return currentProfile(v.Records, track)
	case "profile.history":
		filter := core.PluginQuery{ID: track, History: true, Limit: q.Limit, Offset: q.Offset}
		return list(v.Records, profiles, filter, profileFrom)
	default:
		return nil, invalid("unknown profile read")
	}
}

func writeProfile(e core.PluginEdit, raw json.RawMessage) (Profile, error) {
	var patch ProfileEdit
	if err := decode(raw, &patch); err != nil {
		return Profile{}, err
	}
	patch.Track = strings.TrimSpace(patch.Track)
	if err := validateText(1024, patch.Track); err != nil {
		return Profile{}, err
	}
	if err := requireResearchTrack(e.Project, patch.Track); err != nil {
		return Profile{}, err
	}
	if patch.ExpectedVersion < 0 {
		return Profile{}, invalid("expected_version must be non-negative")
	}
	p, err := currentProfile(e.Records, patch.Track)
	if err != nil {
		return Profile{}, err
	}
	if patch.ExpectedVersion != p.Version {
		return Profile{}, conflict(p.Version)
	}
	if patch.Objective == nil && patch.Hypothesis == nil && patch.Protocol == nil && patch.Cards == nil {
		return Profile{}, invalid("provide at least one profile field")
	}
	patchText(&p.Objective, patch.Objective)
	patchText(&p.Hypothesis, patch.Hypothesis)
	patchText(&p.Protocol, patch.Protocol)
	if err := validateText(4096, p.Objective, p.Hypothesis, p.Protocol); err != nil {
		return Profile{}, err
	}
	if patch.Cards != nil {
		p.Cards, err = pinCards(e.Records, patch.Cards)
		if err != nil {
			return Profile{}, err
		}
	}
	if p.Version == 0 && p.Objective == "" && p.Hypothesis == "" && p.Protocol == "" && len(p.Cards) == 0 {
		return Profile{}, invalid("cannot create an empty profile")
	}
	row := core.PluginRecord{ID: p.Track, Track: p.Track, Version: p.Version + 1, Actor: e.Actor, Time: e.Time}
	p.Revision = revision(row)
	row, err = indexed(row, p, "")
	if err != nil {
		return Profile{}, err
	}
	if err := e.Writer.Append(profiles, row); err != nil {
		return Profile{}, err
	}
	return p, nil
}

func pinCards(store core.PluginReader, targets []string) ([]string, error) {
	if len(targets) > 50 {
		return nil, invalid("a profile can link at most 50 cards")
	}
	pins := make([]string, 0, len(targets))
	seen := map[string]bool{}
	for _, target := range targets {
		id, version, err := parseID(target, "R")
		if err != nil {
			return nil, err
		}
		if seen[id] {
			return nil, invalid("duplicate profile card %s", id)
		}
		seen[id] = true
		row, err := get(store, cards, id, version)
		if err != nil {
			return nil, err
		}
		pins = append(pins, fmt.Sprintf("%s@v%d", row.ID, row.Version))
	}
	return pins, nil
}

func profileOverview(v core.PluginView, track string) (any, error) {
	if track == "" {
		return nil, nil
	}
	profile, err := currentProfile(v.Records, track)
	if err != nil || profile.Version == 0 {
		return nil, err
	}
	return profile, nil
}
