package web

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/core"
)

// HTTP protocol constants shared by the server handler and remote client.
const (
	APIVersion          = "1"
	VersionHeader       = "X-Esperanto-Version"
	ProjectHeader       = "X-Project-ID"
	SessionHeader       = "X-Session-Token"
	pageInfoHeader      = "X-Esperanto-Page-Info"
	historyHeader       = "X-Esperanto-History"
	reviewContextHeader = "X-Esperanto-Review-Context"
	pluginHeader        = "X-Esperanto-Plugins"

	api         = "/api/v1/"
	maxRequest  = 1 << 20
	maxResponse = 16 << 20
)

type failure struct {
	Error *core.Error `json:"error"`
}

func status(code string) int {
	switch code {
	case core.ErrInvalid:
		return http.StatusBadRequest
	case core.ErrUnauthorized:
		return http.StatusUnauthorized
	case core.ErrForbidden:
		return http.StatusForbidden
	case core.ErrNotFound:
		return http.StatusNotFound
	case core.ErrConflict:
		return http.StatusConflict
	case core.ErrTooLarge:
		return http.StatusRequestEntityTooLarge
	case core.ErrUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func errorCodeForStatus(httpStatus int) string {
	switch httpStatus {
	case http.StatusBadRequest:
		return core.ErrInvalid
	case http.StatusUnauthorized:
		return core.ErrUnauthorized
	case http.StatusForbidden:
		return core.ErrForbidden
	case http.StatusNotFound:
		return core.ErrNotFound
	case http.StatusMethodNotAllowed:
		return core.ErrInvalid
	case http.StatusConflict:
		return core.ErrConflict
	case http.StatusRequestEntityTooLarge:
		return core.ErrTooLarge
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return core.ErrUnavailable
	default:
		return core.ErrInternal
	}
}

// single rejects ambiguous repeated headers, including duplicate credentials.
func single(h http.Header, name string) string {
	if values := h.Values(name); len(values) == 1 {
		return values[0]
	}
	return ""
}

func isJSON(h http.Header) bool {
	kind, params, err := mime.ParseMediaType(single(h, "Content-Type"))
	return err == nil && kind == "application/json" && len(h.Values("Content-Encoding")) == 0 &&
		(len(params) == 0 || len(params) == 1 && strings.EqualFold(params["charset"], "utf-8"))
}

func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// decode requires a single, bounded JSON object. In particular, a valid
// prefix followed by a second object, null, or an oversized suffix fails.
func decode(r io.Reader, limit int64, dst any) *core.Error {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: "Expected a single valid JSON object."}
	}
	return decodeBytes(data, limit, dst)
}

func decodeBytes(data []byte, limit int64, dst any) *core.Error {
	if int64(len(data)) > limit {
		return &core.Error{Code: core.ErrTooLarge, Message: "JSON body exceeds the size limit."}
	}
	bad := &core.Error{Code: core.ErrInvalid, Message: "Expected a single valid JSON object."}
	data = bytes.Trim(data, " \t\r\n")
	if len(data) == 0 || data[0] != '{' || !utf8.Valid(data) {
		return bad
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.InputOffset() != int64(len(data)) {
		return bad
	}
	return nil
}
