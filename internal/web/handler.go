package web

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/1942ILSX/Esperanto/core"
)

// Older servers do not send this header and always served a browser UI.
const uiHeader = "X-Esperanto-UI"

// Config describes one authenticated project. Origin is the browser-facing
// origin. A reverse proxy must preserve Host. LocalOrigin optionally adds the
// private loopback listener used by the host CLI.
type Config struct {
	// UI contains public, trusted assets only. A nil UI disables static routes.
	UI          fs.FS
	Project     core.Project
	Executor    core.Executor
	Token       string            // primary admin/default Bearer token
	Principal   string            // principal name for Token & browser sessions (default "local")
	Principals  map[string]string // optional additional principal -> Bearer token mappings
	Origin      string
	LocalOrigin string
	LoginCode   string
	// Only these public lifecycle hints cross the session boundary.
	Ephemeral         bool
	HeartbeatInterval time.Duration
	// OnHeartbeat and OnSessionChange are invoked serialized in state-update
	// order and must not re-enter the handler synchronously.
	OnHeartbeat     func(activeCount int)
	OnSessionChange func(activeCount int)
	OnQuit          func()
}

// String redacts Token, Principals secret values, and LoginCode so logging
// Config never exposes secrets.
func (c Config) String() string {
	principals := "nil"
	if c.Principals != nil {
		names := make([]string, 0, len(c.Principals))
		for name := range c.Principals {
			names = append(names, name)
		}
		sort.Strings(names)
		entries := make([]string, len(names))
		for i, name := range names {
			entries[i] = fmt.Sprintf("%q:%q", name, "[REDACTED]")
		}
		principals = "map[" + strings.Join(entries, " ") + "]"
	}
	return fmt.Sprintf(
		"Config{Project:%+v, HasExecutor:%v, HasToken:%v, Principal:%q, Principals:%s, Origin:%q, LocalOrigin:%q, HasLoginCode:%v}",
		c.Project, c.Executor != nil, c.Token != "", c.Principal, principals, c.Origin, c.LocalOrigin, c.LoginCode != "",
	)
}

// GoString redacts secrets for %#v formatting.
func (c Config) GoString() string {
	return c.String()
}

type principalToken struct {
	name   string
	digest [sha256.Size]byte
}

type authInfo struct {
	principal string
}

type handler struct {
	config             Config
	origins            map[string]string
	primaryPrincipal   string
	primaryDigest      [sha256.Size]byte
	primaryTokenDigest [sha256.Size]byte
	principals         []principalToken
	notifyMu           sync.Mutex
	quitOnce           sync.Once
	sessions           sessions
}

// SetSecurityHeaders applies the strict CSP and browser security headers used
// by Esperanto HTTP responses.
func SetSecurityHeaders(h http.Header) {
	securityHeaders(h)
}

// NewHandler creates a project API and serves the optional UI. The caller owns the HTTP
// listener, its timeouts and shutdown. No goroutines are started here.
func NewHandler(cfg Config) (http.Handler, error) {
	if cfg.Executor == nil || !ValidToken(cfg.Token) || !ValidToken(cfg.Project.ID) || cfg.Project.Name == "" {
		return nil, errors.New("a project, executor and authentication token are required")
	}
	primaryPrincipal := cfg.Principal
	if primaryPrincipal == "" {
		primaryPrincipal = "local"
	} else if strings.TrimSpace(primaryPrincipal) == "" {
		return nil, errors.New("principal name must not be blank")
	}
	seenTokens := map[string]struct{}{cfg.Token: {}}
	principals := make([]principalToken, 0, len(cfg.Principals))
	for name, tok := range cfg.Principals {
		if strings.TrimSpace(name) == "" || !ValidToken(tok) {
			return nil, errors.New("invalid principal credential mapping")
		}
		if _, dup := seenTokens[tok]; dup {
			return nil, errors.New("duplicate bearer token across principals")
		}
		seenTokens[tok] = struct{}{}
		principals = append(principals, principalToken{
			name:   name,
			digest: sha256.Sum256([]byte("Bearer " + tok)),
		})
	}
	sort.Slice(principals, func(i, j int) bool {
		return principals[i].name < principals[j].name
	})

	origin, err := ParseOrigin(cfg.Origin)
	if err != nil {
		return nil, err
	}
	origins := map[string]string{origin.Host: origin.String()}
	if cfg.LocalOrigin != "" {
		local, err := ParseOrigin(cfg.LocalOrigin)
		if err != nil || local.Scheme != "http" || local.Host == origin.Host && local.Scheme != origin.Scheme {
			return nil, errors.New("invalid local HTTP origin")
		}
		origins[local.Host] = local.String()
	}
	if cfg.HeartbeatInterval < 0 || (cfg.HeartbeatInterval > 0 && cfg.OnHeartbeat == nil) {
		return nil, errors.New("heartbeat interval requires a heartbeat handler")
	}
	if cfg.LoginCode != "" {
		if !ValidToken(cfg.LoginCode) || cfg.OnHeartbeat == nil || origin.Scheme != "http" {
			return nil, errors.New("a separate login code is available only for a local UI")
		}
		if _, dup := seenTokens[cfg.LoginCode]; dup {
			return nil, errors.New("login code must be distinct from bearer tokens")
		}
	}

	h := &handler{
		origins:            origins,
		primaryPrincipal:   primaryPrincipal,
		primaryDigest:      sha256.Sum256([]byte("Bearer " + cfg.Token)),
		primaryTokenDigest: sha256.Sum256([]byte(cfg.Token)),
		principals:         principals,
	}
	h.sessions.init(cfg.LoginCode)
	cfg.Token = ""
	cfg.LoginCode = ""
	cfg.Principals = nil
	h.config = cfg
	return h, nil
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	securityHeaders(w.Header())
	origin := h.origins[strings.ToLower(r.Host)]
	if origin == "" || len(r.Header.Values("Origin")) != 0 && single(r.Header, "Origin") != origin {
		reject(w, core.ErrForbidden, "Unrecognized host or origin.")
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.User != nil || r.URL.RawPath != "" {
		reject(w, core.ErrInvalid, "Unexpected URL parameters or encoding.")
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		serveAsset(w, r, h.config.UI)
		return
	}
	w.Header().Set(VersionHeader, APIVersion)
	if len(r.Header.Values(VersionHeader)) > 0 && single(r.Header, VersionHeader) != APIVersion {
		reject(w, core.ErrInvalid, "Unsupported API version.")
		return
	}
	// Browsers never use ambient credentials. The custom session header
	// cannot be sent by an HTML form and cross-origin preflight is denied.
	bearer := len(r.Header.Values("Authorization")) > 0
	if len(r.Header.Values("Sec-Fetch-Site")) > 0 && single(r.Header, "Sec-Fetch-Site") != "same-origin" ||
		!bearer && r.Method != http.MethodGet && single(r.Header, "Origin") != origin {
		reject(w, core.ErrForbidden, "A same-origin request is required.")
		return
	}
	switch r.URL.Path {
	case api + "project":
		if r.Method != http.MethodGet {
			methodError(w, "GET")
		} else if _, ok := h.authorize(w, r, origin, true, false, false, false); ok {
			if h.config.UI == nil {
				w.Header().Set(uiHeader, "none")
			} else {
				w.Header().Set(uiHeader, "available")
			}
			respond(w, http.StatusOK, h.config.Project)
		}
	case api + "session":
		h.session(w, r, origin)
	case api + "heartbeat":
		if r.Method != http.MethodPost {
			methodError(w, "POST")
		} else if _, ok := h.authorize(w, r, origin, false, true, false, true); ok {
			w.WriteHeader(http.StatusNoContent)
		}
	case api + "quit":
		if h.config.OnQuit == nil {
			reject(w, core.ErrNotFound, "Unknown API endpoint.")
			return
		}
		if r.Method != http.MethodPost {
			methodError(w, "POST")
			return
		}
		if _, ok := h.authorize(w, r, origin, false, true, false, false); ok {
			w.WriteHeader(http.StatusNoContent)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			h.quitOnce.Do(func() {
				go h.config.OnQuit()
			})
		}
	case api + "execute":
		if r.Method != http.MethodPost {
			methodError(w, "POST")
		} else if auth, ok := h.authorize(w, r, origin, true, true, false, false); ok {
			h.execute(w, r, auth.principal)
		}
	default:
		reject(w, core.ErrNotFound, "Unknown API endpoint.")
	}
}

func (h *handler) authenticateBearer(authHeader string) (string, bool) {
	got := sha256.Sum256([]byte(authHeader))
	matched := ""
	ok := false
	if subtle.ConstantTimeCompare(got[:], h.primaryDigest[:]) == 1 {
		matched = h.primaryPrincipal
		ok = true
	}
	for _, p := range h.principals {
		if subtle.ConstantTimeCompare(got[:], p.digest[:]) == 1 && !ok {
			matched = p.name
			ok = true
		}
	}
	return matched, ok
}

func (h *handler) authorize(w http.ResponseWriter, r *http.Request, origin string, allowBearer, allowSession, revoke, heartbeat bool) (authInfo, bool) {
	if len(r.Header.Values("Authorization")) > 0 {
		if allowBearer && len(r.Header.Values(SessionHeader)) == 0 {
			if principal, ok := h.authenticateBearer(single(r.Header, "Authorization")); ok {
				return authInfo{principal: principal}, true
			}
		}
		reject(w, core.ErrUnauthorized, "Invalid authorization.")
		return authInfo{}, false
	}
	if allowSession {
		key := single(r.Header, SessionHeader)
		h.notifyMu.Lock()
		valid, count, changed := h.sessions.check(key, origin, revoke)
		if changed {
			h.notifySessionChange(count)
		}
		if valid && heartbeat {
			h.notifyHeartbeat(count)
		}
		h.notifyMu.Unlock()
		if valid {
			return authInfo{principal: h.primaryPrincipal}, true
		}
	}
	reject(w, core.ErrUnauthorized, "Session missing or expired. Sign in again.")
	return authInfo{}, false
}

func (h *handler) execute(w http.ResponseWriter, r *http.Request, principal string) {
	if single(r.Header, ProjectHeader) != h.config.Project.ID {
		reject(w, core.ErrConflict, "Project ID does not match this server.")
		return
	}
	var req core.Request
	if !readJSON(w, r, maxRequest, &req) {
		return
	}
	ctx := core.WithIdentity(r.Context(), principal)
	result, err := h.config.Executor.Execute(ctx, req)
	withReviewContext := single(r.Header, reviewContextHeader) == "1"
	if err != nil {
		var e *core.Error
		if errors.As(err, &e) && e != nil {
			if !withReviewContext && e.CurrentItem != nil {
				cp := *e
				item := legacyItem(*e.CurrentItem)
				cp.CurrentItem = &item
				e = &cp
			}
			respond(w, status(e.Code), failure{Error: e})
		} else {
			reject(w, core.ErrInternal, "Could not complete the operation.")
		}
		return
	}
	if !result.Matches(h.config.Project, req.RequestID) {
		reject(w, core.ErrInternal, "Unexpected operation result.")
		return
	}
	// Original v1 clients reject unknown JSON fields, even on success.
	// Extended readers opt in without changing the persisted result or
	// the body that identifies a retried operation.
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if single(r.Header, pluginHeader) != "1" && (op == core.OpBrief || op == core.OpShow || op == core.OpPost || op == core.OpReply || op == core.OpRevise) {
		result.Extensions = nil
		result.PluginWarnings = nil
	}
	if !withReviewContext {
		omitReviewContext(&result)
	}
	if single(r.Header, historyHeader) != "1" && op != core.OpHistory {
		if op == core.OpShow && result.Item != nil {
			result.Events, result.Total, result.More = nil, 0, false
		} else if op == core.OpThread {
			result.Events, result.Truncated = nil, false
		} else if len(result.Events) > 0 {
			result.Events = slices.Clone(result.Events)
			for i := range result.Events {
				result.Events[i].Change = nil
			}
		}
	}
	if single(r.Header, pageInfoHeader) != "1" && !req.Compact && !req.FoldByTrack && op != core.OpHistory {
		result.ItemTotal = 0
		result.NeedsYouTotal = 0
		result.WaitingTotal = 0
		result.Offset = 0
	}
	respond(w, http.StatusOK, result)
}

func readJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	if !isJSON(r.Header) {
		reject(w, core.ErrInvalid, "Expected Content-Type application/json.")
		return false
	}
	if err := decode(r.Body, limit, dst); err != nil {
		reject(w, err.Code, err.Message)
		return false
	}
	return true
}

func methodError(w http.ResponseWriter, allowed string) {
	w.Header().Set("Allow", allowed)
	respond(w, http.StatusMethodNotAllowed, failure{Error: &core.Error{Code: core.ErrInvalid, Message: "Method not allowed."}})
}

func reject(w http.ResponseWriter, code, message string) {
	respond(w, status(code), failure{Error: &core.Error{Code: code, Message: message}})
}

func respond(w http.ResponseWriter, code int, v any) {
	data, err := encode(v)
	if err == nil && len(data) > maxResponse && code == http.StatusOK {
		// A valid page can exceed the wire budget after JSON escaping. Let
		// readers reduce their limit without retrying unrelated server errors.
		reject(w, core.ErrTooLarge, "The encoded response is too large. For lists, request a smaller limit.")
		return
	}
	if err != nil || len(data) > maxResponse {
		code = http.StatusInternalServerError
		data = []byte(`{"error":{"code":"internal","message":"Could not encode the result."}}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	w.Write(data)
}
