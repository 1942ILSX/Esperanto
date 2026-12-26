package core

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
)

const cursorVersion = 1

type cursorPayload struct {
	Version    int    `json:"v"`
	ProjectID  string `json:"project_id"`
	Generation string `json:"generation"`
	Consumer   string `json:"consumer"`
	FilterHash string `json:"filter_hash"`
	Seq        int64  `json:"seq"`
}

func computeFilterHash(track, actor string) string {
	b, _ := json.Marshal(struct {
		Track string `json:"track"`
		Actor string `json:"actor"`
	}{
		Track: track,
		Actor: actor,
	})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func signCursorBytes(payloadBytes []byte, secret string) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payloadBytes)
	return mac.Sum(nil)
}

func invalidCursorError() *Error {
	return &Error{Code: ErrInvalid, Message: "invalid or tampered cursor"}
}

func encodeCursor(c cursorPayload, secret string) (string, error) {
	if secret == "" {
		return "", &Error{Code: ErrInternal, Message: "cursor signing secret is not configured"}
	}
	c.Version = cursorVersion
	b, err := json.Marshal(c)
	if err != nil {
		return "", &Error{Code: ErrInternal, Message: "failed to encode cursor"}
	}
	sig := signCursorBytes(b, secret)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func decodeCursor(raw, secret string) (cursorPayload, *Error) {
	if secret == "" {
		return cursorPayload{}, &Error{Code: ErrInternal, Message: "cursor signing secret is not configured"}
	}
	if len(raw) > maxCursorBytes || strings.ContainsAny(raw, "\r\n") {
		return cursorPayload{}, invalidCursorError()
	}
	payloadPart, sigPart, ok := strings.Cut(raw, ".")
	if !ok || payloadPart == "" || len(sigPart) != base64.RawURLEncoding.EncodedLen(sha256.Size) || strings.IndexByte(sigPart, '.') >= 0 {
		return cursorPayload{}, invalidCursorError()
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(payloadPart)
	if err != nil {
		return cursorPayload{}, invalidCursorError()
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(sigPart)
	if err != nil {
		return cursorPayload{}, invalidCursorError()
	}
	expected := signCursorBytes(data, secret)
	if !hmac.Equal(expected, sig) {
		return cursorPayload{}, invalidCursorError()
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var c cursorPayload
	if err := dec.Decode(&c); err != nil {
		return cursorPayload{}, invalidCursorError()
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return cursorPayload{}, invalidCursorError()
	}
	if c.Version != cursorVersion {
		return cursorPayload{}, invalidCursorError()
	}
	if c.ProjectID == "" || c.Generation == "" || c.Consumer == "" || c.FilterHash == "" {
		return cursorPayload{}, invalidCursorError()
	}
	if c.Seq < 0 {
		return cursorPayload{}, invalidCursorError()
	}
	return c, nil
}

func verifyCursor(c cursorPayload, projectID, generation, consumer, filterHash string) error {
	switch {
	case c.ProjectID != projectID:
		return &Error{Code: ErrConflict, Message: "cursor belongs to a different project"}
	case c.Generation != generation:
		return &Error{Code: ErrConflict, Message: "cursor generation does not match current project generation"}
	case c.Consumer != consumer:
		return &Error{Code: ErrConflict, Message: "cursor belongs to a different consumer"}
	case c.FilterHash != filterHash:
		return &Error{Code: ErrConflict, Message: "cursor filter does not match request filter"}
	default:
		return nil
	}
}
