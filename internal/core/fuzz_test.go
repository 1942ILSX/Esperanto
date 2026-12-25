package core

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func FuzzDecodeCursor(f *testing.F) {
	fh := computeFilterHash("auth", "alice")
	valid, err := encodeCursor(cursorPayload{
		ProjectID:  "proj-1",
		Generation: "gen-1",
		Consumer:   encodeConsumerKey("alice", "s1"),
		FilterHash: fh,
		Seq:        42,
	}, testCursorSecret)
	if err != nil {
		f.Fatalf("encodeCursor failed: %v", err)
	}
	parts := strings.Split(valid, ".")
	tamperedSeq := base64.RawURLEncoding.EncodeToString(
		[]byte(`{"v":1,"project_id":"proj-1","generation":"gen-1","consumer":"[\"alice\",\"s1\"]","filter_hash":"`+fh+`","seq":99}`),
	) + "." + parts[1]

	const b64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	sig := parts[1]
	idx := strings.IndexByte(b64Alphabet, sig[len(sig)-1])
	nonCanonicalSig := parts[0] + "." + sig[:len(sig)-1] + string(b64Alphabet[idx^1])

	seeds := []string{
		valid,
		"",
		parts[0],
		tamperedSeq,
		valid + ".extra",
		"a.b.c",
		parts[0] + ".",
		"." + parts[1],
		valid + "\n",
		valid + "\r",
		parts[0] + "\n." + parts[1],
		parts[0] + "\r\n." + parts[1],
		nonCanonicalSig,
		parts[0] + "=" + "." + parts[1] + "=",
		"!!!not-base64!!!.!!!also-bad!!!",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		c, cerr := decodeCursor(raw, testCursorSecret)
		if cerr != nil {
			return
		}
		if strings.ContainsAny(raw, "\r\n") {
			t.Fatalf("decodeCursor accepted cursor containing CR/LF: %q", raw)
		}
		segs := strings.Split(raw, ".")
		if len(segs) != 2 || segs[0] == "" || segs[1] == "" {
			t.Fatalf("decodeCursor accepted malformed segment layout: %q", raw)
		}
		data, err := base64.RawURLEncoding.Strict().DecodeString(segs[0])
		if err != nil {
			t.Fatalf("decodeCursor accepted non-canonical payload base64: %q (%v)", raw, err)
		}
		gotSig, err := base64.RawURLEncoding.Strict().DecodeString(segs[1])
		if err != nil {
			t.Fatalf("decodeCursor accepted non-canonical signature base64: %q (%v)", raw, err)
		}
		expectedSig := signCursorBytes(data, testCursorSecret)
		if !hmac.Equal(expectedSig, gotSig) {
			t.Fatalf("decodeCursor accepted cursor with invalid HMAC: %q", raw)
		}
		if c.Version != cursorVersion || c.ProjectID == "" || c.Generation == "" || c.Consumer == "" || c.FilterHash == "" || c.Seq < 0 {
			t.Fatalf("decodeCursor accepted invalid cursor payload: %+v", c)
		}
		if _, werr := decodeCursor(raw, "wrong-secret"); !hasCode(werr, ErrInvalid) {
			t.Fatalf("decodeCursor accepted cursor with wrong secret: %v", werr)
		}
	})
}

func FuzzValidateRequest(f *testing.F) {
	f.Add(OpPost, "alice", "", "hello body", "Title", "req-1", "", "")
	f.Add("  REPLY ", " bob ", "p0001", "reply\nline", "", "req_2", "", "")
	f.Add(OpSearch, "", "", "", "", "", "alpha beta", "")
	f.Add(OpAck, "alice", "", "", "", "ack-1", "", "bad.cursor")
	f.Add(OpRevise, "alice", "P0001", "revised", "", "", "", "")
	f.Add(OpAsk, "alice", "P0001", "question", "", "", "", "")
	f.Add(OpShow, "", "I001", "", "", "", "", "")
	f.Add(OpThread, "", "P0001", "", "", "", "", "")
	f.Add(OpCatchup, "alice", "", "", "", "", "", "")
	f.Add(OpBrief, "alice", "", "", "", "", "", "")
	f.Add(OpListPosts, "", "", "", "", "", "", "")
	f.Add(OpListItems, "", "", "", "", "", "", "")
	f.Add(OpListTracks, "", "", "", "", "", "", "")
	f.Add(OpSetTrack, "alice", "", "", "", "", "", "")
	f.Add("unknown", "\x00bad", "P\x001", "", "", "bad id\n", "q\x00uery", "c\x00ur")
	f.Add(OpPost, strings.Repeat("a", maxShortFieldLen+5), "", "x", strings.Repeat("t", maxTitleRunes+5), strings.Repeat("r", maxRequestIDLen+5), "", "")

	f.Fuzz(func(t *testing.T, op, actor, target, body, title, requestID, query, cursor string) {
		req := Request{
			Op:        op,
			Actor:     actor,
			Target:    target,
			Body:      body,
			Title:     title,
			RequestID: requestID,
			Query:     query,
			Cursor:    cursor,
		}
		norm := normalizeRequest(req)
		if err := validateBounds(norm); err == nil {
			if err := validateRequestID(norm.RequestID); err != nil {
				t.Fatalf("validateBounds allowed invalid request_id %q: %v", norm.RequestID, err)
			}
			if len(norm.Body) > maxBodyBytes {
				t.Fatalf("validateBounds allowed oversized body: %d", len(norm.Body))
			}
			if len(norm.Query) > maxQueryBytes || strings.IndexByte(norm.Query, 0) >= 0 {
				t.Fatalf("validateBounds allowed invalid query")
			}
			if len(norm.Cursor) > maxCursorBytes || strings.IndexByte(norm.Cursor, 0) >= 0 {
				t.Fatalf("validateBounds allowed invalid cursor")
			}
			if len(norm.Target) > maxIDBytes || strings.IndexByte(norm.Target, 0) >= 0 {
				t.Fatalf("validateBounds allowed invalid target")
			}
			if len(norm.RequestID) > maxRequestIDLen {
				t.Fatalf("validateBounds allowed oversized request_id: %d", len(norm.RequestID))
			}
		}

		store := newMemStore(Project{ID: "proj-fuzz", Name: "Fuzz"}, "gen-1")
		svc := NewService(store)
		res, err := svc.Execute(WithIdentity(context.Background(), "alice"), req)
		if err != nil {
			var ce *Error
			if !errors.As(err, &ce) || ce.Code == "" {
				t.Fatalf("Execute returned non-*Error or empty code: %T %v", err, err)
			}
			return
		}
		if res.SchemaVersion != SchemaVersion {
			t.Fatalf("Execute returned schema_version=%d, want %d", res.SchemaVersion, SchemaVersion)
		}
		if res.Project.ID == "" {
			t.Fatalf("Execute returned empty project.id")
		}
		if res.RequestID != norm.RequestID {
			t.Fatalf("Execute returned request_id=%q, want %q", res.RequestID, norm.RequestID)
		}
	})
}
