package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// mutationFingerprint captures the canonical logical fields of a write request
// used to detect RequestID reuse with conflicting payloads. Pagination, display
// limits, read filters, and RequestID itself are intentionally excluded.
type mutationFingerprint struct {
	Plugin *PluginCall `json:"plugin,omitempty"`

	Op              string   `json:"op"`
	Actor           string   `json:"actor"`
	ReqActor        string   `json:"req_actor"`
	ReqAuthor       string   `json:"req_author"`
	Target          string   `json:"target"`
	Body            string   `json:"body"`
	Title           string   `json:"title"`
	Summary         string   `json:"summary"`
	Kind            string   `json:"kind"`
	Track           string   `json:"track"`
	Relation        string   `json:"relation"`
	Refs            []string `json:"refs"`
	Cites           []string `json:"cites"`
	Supports        []string `json:"supports"`
	Challenges      []string `json:"challenges"`
	To              string   `json:"to"`
	Quote           string   `json:"quote"`
	Anchor          string   `json:"anchor"`
	PostID          string   `json:"post_id"`
	Evidence        string   `json:"evidence"`
	Disposition     string   `json:"disposition"`
	Reason          string   `json:"reason"`
	Note            string   `json:"note"`
	ExpectedVersion int      `json:"expected_version"`
	Release         bool     `json:"release"`
	Headline        string   `json:"headline"`
	NextStep        string   `json:"next_step"`
	State           string   `json:"state"`
	Consumer        string   `json:"consumer"`
	Cursor          string   `json:"cursor"`
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

func computeRequestHash(req Request, resolvedActor string) string {
	fp := mutationFingerprint{
		Plugin:          req.Plugin,
		Op:              req.Op,
		Actor:           resolvedActor,
		ReqActor:        req.Actor,
		ReqAuthor:       req.Author,
		Target:          req.Target,
		Body:            req.Body,
		Title:           req.Title,
		Summary:         req.Summary,
		Kind:            req.Kind,
		Track:           req.Track,
		Relation:        req.Relation,
		Refs:            nilIfEmpty(req.Refs),
		Cites:           nilIfEmpty(req.Cites),
		Supports:        nilIfEmpty(req.Supports),
		Challenges:      nilIfEmpty(req.Challenges),
		To:              req.To,
		Quote:           req.Quote,
		Anchor:          req.Anchor,
		PostID:          req.PostID,
		Evidence:        req.Evidence,
		Disposition:     req.Disposition,
		Reason:          req.Reason,
		Note:            req.Note,
		ExpectedVersion: req.ExpectedVersion,
		Release:         req.Release,
		Headline:        req.Headline,
		NextStep:        req.NextStep,
		State:           req.State,
		Consumer:        req.Consumer,
		Cursor:          req.Cursor,
	}
	b, _ := json.Marshal(fp)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
