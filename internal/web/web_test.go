package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/1942ILSX/Esperanto/core"
)

type stubExecutor struct {
	fn func(ctx context.Context, req core.Request) (core.Result, error)
}

func (s *stubExecutor) Execute(ctx context.Context, req core.Request) (core.Result, error) {
	return s.fn(ctx, req)
}

var testProject = core.Project{ID: "proj-1", Name: "Esperanto Test"}

const (
	testToken     = "tok-admin-secret"
	testAliceTok  = "tok-alice-secret"
	testBobTok    = "tok-bob-secret"
	testLoginCode = "code-one-time-only"
	testOrigin    = "http://127.0.0.1:8787"
)

func assertSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	wantCSP := "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'; " +
		"connect-src 'self'; img-src 'self'; script-src 'self'; font-src 'self'; style-src 'self'; style-src-attr 'unsafe-inline'"
	if got := h.Get("Content-Security-Policy"); got != wantCSP {
		t.Fatalf("unexpected CSP header: got %q, want %q", got, wantCSP)
	}
	checks := map[string]string{
		"Cache-Control":                "no-store",
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Referrer-Policy":              "no-referrer",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Cross-Origin-Opener-Policy":   "same-origin",
	}
	for k, want := range checks {
		if got := h.Get(k); got != want {
			t.Fatalf("header %s = %q, want %q", k, got, want)
		}
	}
}

func newTestHandler(t *testing.T, cfg Config) http.Handler {
	t.Helper()
	if cfg.Project.ID == "" {
		cfg.Project = testProject
	}
	if cfg.Token == "" {
		cfg.Token = testToken
	}
	if cfg.Origin == "" {
		cfg.Origin = testOrigin
	}
	if cfg.Executor == nil {
		cfg.Executor = &stubExecutor{
			fn: func(ctx context.Context, req core.Request) (core.Result, error) {
				return core.Result{
					SchemaVersion: core.SchemaVersion,
					Project:       testProject,
					RequestID:     req.RequestID,
				}, nil
			},
		}
	}
	h, err := NewHandler(cfg)
	if err != nil {
		t.Fatalf("NewHandler failed: %v", err)
	}
	return h
}

func TestParseOriginAndValidToken(t *testing.T) {
	valid := map[string]string{
		"https://example.com":          "https://example.com",
		"https://EXAMPLE.COM:443/":     "https://example.com",
		"https://esp.example.org:8443": "https://esp.example.org:8443",
		"http://127.0.0.1:8080":        "http://127.0.0.1:8080",
		"http://127.0.0.1:80/":         "http://127.0.0.1",
		"http://[::1]:9090":            "http://[::1]:9090",
	}
	for raw, want := range valid {
		u, err := ParseOrigin(raw)
		if err != nil {
			t.Errorf("ParseOrigin(%q) unexpected error: %v", raw, err)
			continue
		}
		if got := u.String(); got != want {
			t.Errorf("ParseOrigin(%q) = %q, want %q", raw, got, want)
		}
	}

	invalid := []string{
		"",
		"http://example.com",
		"http://localhost:8080",
		"ftp://example.com",
		"https://user:pass@example.com",
		"https://example.com/path",
		"https://example.com?q=1",
		"https://example.com?",
		"https://example.com#frag",
		"https://example.com:0",
		"https://example.com:0443",
		"https://example.com:",
		"https://example.com/%2f",
		"https://bad_host.example",
	}
	for _, raw := range invalid {
		if _, err := ParseOrigin(raw); err == nil {
			t.Errorf("ParseOrigin(%q) expected error, got nil", raw)
		}
	}

	if !ValidToken("abc-123_!~") {
		t.Error("expected printable ASCII token to be valid")
	}
	for _, bad := range []string{"", "has space", "line\nbreak", "中文", strings.Repeat("a", 513)} {
		if ValidToken(bad) {
			t.Errorf("ValidToken(%q) = true, want false", bad)
		}
	}
}

func TestNewHandlerValidation(t *testing.T) {
	exec := &stubExecutor{fn: func(context.Context, core.Request) (core.Result, error) { return core.Result{}, nil }}
	cases := []struct {
		name string
		cfg  Config
	}{
		{"nil executor", Config{Project: testProject, Token: testToken, Origin: testOrigin}},
		{"bad token", Config{Project: testProject, Executor: exec, Token: "bad token", Origin: testOrigin}},
		{"empty project name", Config{Project: core.Project{ID: "p1"}, Executor: exec, Token: testToken, Origin: testOrigin}},
		{"blank principal", Config{Project: testProject, Executor: exec, Token: testToken, Principal: "   ", Origin: testOrigin}},
		{"empty principals key", Config{Project: testProject, Executor: exec, Token: testToken, Principals: map[string]string{"": "tok"}, Origin: testOrigin}},
		{"bad principals token", Config{Project: testProject, Executor: exec, Token: testToken, Principals: map[string]string{"alice": "bad tok"}, Origin: testOrigin}},
		{"login code without heartbeat", Config{Project: testProject, Executor: exec, Token: testToken, Origin: testOrigin, LoginCode: testLoginCode}},
		{"login code matching token", Config{Project: testProject, Executor: exec, Token: testToken, Origin: testOrigin, LoginCode: testToken, OnHeartbeat: func(int) {}}},
		{"login code matching principal token", Config{Project: testProject, Executor: exec, Token: testToken, Principals: map[string]string{"alice": testAliceTok}, Origin: testOrigin, LoginCode: testAliceTok, OnHeartbeat: func(int) {}}},
		{"duplicate token with primary", Config{Project: testProject, Executor: exec, Token: testToken, Principals: map[string]string{"alice": testToken}, Origin: testOrigin}},
		{"duplicate token across principals", Config{Project: testProject, Executor: exec, Token: testToken, Principals: map[string]string{"alice": testAliceTok, "bob": testAliceTok}, Origin: testOrigin}},
		{"login code on https", Config{Project: testProject, Executor: exec, Token: testToken, Origin: "https://example.com", LoginCode: testLoginCode, OnHeartbeat: func(int) {}}},
		{"bad local origin", Config{Project: testProject, Executor: exec, Token: testToken, Origin: "https://example.com", LocalOrigin: "https://127.0.0.1:8080"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewHandler(tc.cfg); err == nil {
				t.Fatalf("expected NewHandler error for %s", tc.name)
			}
		})
	}
}

func TestSecurityChecksAndCSP(t *testing.T) {
	h := newTestHandler(t, Config{UI: fstest.MapFS{
		"index.html": {Data: []byte("<title>custom</title>")},
		"mark.svg":   {Data: []byte("<svg/>")},
	}})

	// Static asset headers and MIME types.
	req := httptest.NewRequest(http.MethodGet, testOrigin+"/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	assertSecurityHeaders(t, rec.Header())
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("GET / Content-Type = %q", ct)
	}

	// HEAD static asset returns empty body.
	req = httptest.NewRequest(http.MethodHead, testOrigin+"/mark.svg", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/svg+xml" || rec.Body.Len() != 0 {
		t.Fatalf("HEAD /mark.svg unexpected response: code=%d ct=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	// API response also carries strict CSP and security headers.
	req = httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/project", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/project status = %d", rec.Code)
	}
	assertSecurityHeaders(t, rec.Header())
	if rec.Header().Get(VersionHeader) != APIVersion {
		t.Fatalf("missing %s header", VersionHeader)
	}

	// Host mismatch -> 403.
	req = httptest.NewRequest(http.MethodGet, "http://evil.example/api/v1/project", nil)
	req.Host = "evil.example"
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad host status = %d, want 403", rec.Code)
	}

	// Cross-origin Origin header -> 403.
	req = httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/project", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad Origin status = %d, want 403", rec.Code)
	}

	// Sec-Fetch-Site: cross-site -> 403.
	req = httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/project", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad Sec-Fetch-Site status = %d, want 403", rec.Code)
	}

	// Query parameter -> 400.
	req = httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/project?token="+testToken, nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("query param status = %d, want 400", rec.Code)
	}

	// Wrong X-Esperanto-Version -> 400.
	req = httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/project", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set(VersionHeader, "99")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong version status = %d, want 400", rec.Code)
	}

	// Duplicate X-Esperanto-Version -> 400.
	req = httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/project", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Add(VersionHeader, APIVersion)
	req.Header.Add(VersionHeader, APIVersion)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate version status = %d, want 400", rec.Code)
	}

	// Duplicate Authorization header -> 401.
	req = httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/project", nil)
	req.Header.Add("Authorization", "Bearer "+testToken)
	req.Header.Add("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("duplicate Authorization status = %d, want 401", rec.Code)
	}

	// Both Authorization and X-Session-Token -> 401.
	req = httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", strings.NewReader(`{"op":"brief"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(ProjectHeader, testProject.ID)
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set(SessionHeader, "some-session")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bearer+session status = %d, want 401", rec.Code)
	}
}

func TestExecuteValidation(t *testing.T) {
	h := newTestHandler(t, Config{})

	// Project ID mismatch -> 409.
	req := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", strings.NewReader(`{"op":"brief"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set(ProjectHeader, "wrong-proj")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("mismatched project ID status = %d, want 409", rec.Code)
	}

	badBodies := []struct {
		name string
		body string
		want int
	}{
		{"null", `null`, http.StatusBadRequest},
		{"array", `[]`, http.StatusBadRequest},
		{"trailing garbage", `{"op":"brief"} {}`, http.StatusBadRequest},
		{"unknown field", `{"op":"brief","extra":1}`, http.StatusBadRequest},
		{"invalid utf8", "{\"op\":\"\xff\"}", http.StatusBadRequest},
		{"empty", `   `, http.StatusBadRequest},
		{"oversized", `{"op":"post","body":"` + strings.Repeat("a", maxRequest) + `"}`, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range badBodies {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+testToken)
			r.Header.Set(ProjectHeader, testProject.ID)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("%s: status = %d, want %d (body=%s)", tc.name, w.Code, tc.want, w.Body.String())
			}
		})
	}

	// Wrong Content-Type -> 400.
	req = httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", strings.NewReader(`{"op":"brief"}`))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set(ProjectHeader, testProject.ID)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("text/plain Content-Type status = %d, want 400", rec.Code)
	}

	// Content-Encoding present -> 400.
	req = httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", strings.NewReader(`{"op":"brief"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set(ProjectHeader, testProject.ID)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("Content-Encoding status = %d, want 400", rec.Code)
	}
}

func TestSessionLifecycleHeartbeatAndQuit(t *testing.T) {
	var mu sync.Mutex
	var heartbeats []int
	var sessionChanges []int
	quitCh := make(chan struct{}, 1)

	h := newTestHandler(t, Config{
		LoginCode:         testLoginCode,
		Ephemeral:         true,
		HeartbeatInterval: 15 * time.Second,
		OnHeartbeat: func(activeCount int) {
			mu.Lock()
			heartbeats = append(heartbeats, activeCount)
			mu.Unlock()
		},
		OnSessionChange: func(activeCount int) {
			mu.Lock()
			sessionChanges = append(sessionChanges, activeCount)
			mu.Unlock()
		},
		OnQuit: func() {
			quitCh <- struct{}{}
		},
	})

	// 1. Login with single-use LoginCode succeeds.
	loginReq := func(tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/session", strings.NewReader(`{"token":"`+tok+`"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", testOrigin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	rec := loginReq(testLoginCode)
	if rec.Code != http.StatusOK {
		t.Fatalf("first LoginCode login status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var sess browserSession
	if err := json.Unmarshal(rec.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if !sess.Capabilities.CanQuit || sess.Capabilities.HeartbeatMS != 15000 ||
		!sess.Capabilities.CompactReads || !sess.Capabilities.ThreadPages || !sess.Capabilities.ReviewQueues {
		t.Fatalf("session capabilities = %+v", sess.Capabilities)
	}
	if !sess.Ephemeral || sess.Token == "" || sess.Project != testProject {
		t.Fatalf("unexpected session payload: %+v", sess)
	}

	// 2. Reusing the same single-use LoginCode fails.
	if rec := loginReq(testLoginCode); rec.Code != http.StatusUnauthorized {
		t.Fatalf("reused LoginCode status = %d, want 401", rec.Code)
	}

	// 3. GET /api/v1/session refreshes and triggers OnHeartbeat.
	r := httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/session", nil)
	r.Header.Set(SessionHeader, sess.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/session status = %d", rec.Code)
	}

	// 4. POST /api/v1/heartbeat triggers OnHeartbeat.
	r = httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/heartbeat", nil)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set(SessionHeader, sess.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST /api/v1/heartbeat status = %d", rec.Code)
	}

	// 5. CLI Bearer calls to /api/v1/project and /api/v1/execute must NOT trigger OnHeartbeat.
	r = httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/project", nil)
	r.Header.Set("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("Bearer GET /api/v1/project status = %d", rec.Code)
	}

	r = httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", strings.NewReader(`{"op":"brief","request_id":"r1"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set(ProjectHeader, testProject.ID)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("Bearer POST /api/v1/execute status = %d", rec.Code)
	}

	mu.Lock()
	hbCopy := append([]int(nil), heartbeats...)
	scCopy := append([]int(nil), sessionChanges...)
	mu.Unlock()
	if len(hbCopy) != 3 || hbCopy[0] != 1 || hbCopy[1] != 1 || hbCopy[2] != 1 {
		t.Fatalf("heartbeats = %v, want [1 1 1] (login, refresh, heartbeat only)", hbCopy)
	}
	if len(scCopy) != 1 || scCopy[0] != 1 {
		t.Fatalf("sessionChanges before logout = %v, want [1]", scCopy)
	}

	// 6. POST /api/v1/quit rejects Bearer token.
	r = httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/quit", nil)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Bearer POST /api/v1/quit status = %d, want 401", rec.Code)
	}

	// 7. POST /api/v1/quit requires same-origin header.
	r = httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/quit", nil)
	r.Header.Set(SessionHeader, sess.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing Origin POST /api/v1/quit status = %d, want 403", rec.Code)
	}

	// 8. POST /api/v1/quit succeeds with browser session + same-origin.
	r = httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/quit", nil)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set(SessionHeader, sess.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST /api/v1/quit status = %d, want 204", rec.Code)
	}
	select {
	case <-quitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnQuit callback")
	}

	// 9. DELETE /api/v1/session revokes session and triggers OnSessionChange(0).
	r = httptest.NewRequest(http.MethodDelete, testOrigin+"/api/v1/session", nil)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set(SessionHeader, sess.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/v1/session status = %d, want 204", rec.Code)
	}

	mu.Lock()
	scCopy = append([]int(nil), sessionChanges...)
	mu.Unlock()
	if len(scCopy) != 2 || scCopy[1] != 0 {
		t.Fatalf("sessionChanges after logout = %v, want [1 0]", scCopy)
	}

	// 10. Revoked session is rejected.
	r = httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/session", nil)
	r.Header.Set(SessionHeader, sess.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET revoked session status = %d, want 401", rec.Code)
	}

	// 11. Persistent handler (OnQuit == nil) returns 404 for POST /api/v1/quit.
	persistent := newTestHandler(t, Config{})
	r = httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/quit", nil)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	persistent.ServeHTTP(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("persistent POST /api/v1/quit status = %d, want 404", rec.Code)
	}
}

func TestSessionExpiryPruneNotifiesWithoutDeadlock(t *testing.T) {
	now := time.Now()
	var mu sync.Mutex
	var events []int

	var h *handler
	raw := newTestHandler(t, Config{
		OnSessionChange: func(activeCount int) {
			// Call activeCount inside callback to verify mutex is not held.
			_, _ = h.sessions.activeCount()
			mu.Lock()
			events = append(events, activeCount)
			mu.Unlock()
		},
	})
	h = raw.(*handler)
	h.sessions.now = func() time.Time { return now }

	res := h.sessions.login(testOrigin, "127.0.0.1", testToken, sha256.Sum256([]byte(testToken)))
	if res.err != nil || !res.changed || res.active != 1 {
		t.Fatalf("login failed: %+v", res)
	}
	key := res.key
	h.notifySessionChange(res.active)

	// Advance past sessionTTL and call check via HTTP.
	now = now.Add(sessionTTL + time.Second)
	r := httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/session", nil)
	r.Header.Set(SessionHeader, key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired session status = %d, want 401", rec.Code)
	}

	mu.Lock()
	got := append([]int(nil), events...)
	mu.Unlock()
	if len(got) != 2 || got[0] != 1 || got[1] != 0 {
		t.Fatalf("session change events = %v, want [1 0]", got)
	}
}

func TestMultiPrincipalIdentityIsolation(t *testing.T) {
	principals := map[string]string{
		"alice": testAliceTok,
		"bob":   testBobTok,
	}
	var lastIdentity atomic.Value
	var lastActor atomic.Value

	h := newTestHandler(t, Config{
		Principal:  "admin",
		Principals: principals,
		Executor: &stubExecutor{
			fn: func(ctx context.Context, req core.Request) (core.Result, error) {
				lastIdentity.Store(core.IdentityFromContext(ctx))
				lastActor.Store(req.Actor)
				return core.Result{
					SchemaVersion: core.SchemaVersion,
					Project:       testProject,
					RequestID:     req.RequestID,
				}, nil
			},
		},
	})

	// Mutating caller's map after NewHandler must have no effect.
	principals["alice"] = "mutated-token"
	principals["mallory"] = "tok-mallory"

	call := func(authHeader string, actor string) int {
		body, _ := json.Marshal(core.Request{Op: core.OpBrief, Actor: actor, RequestID: "id-1"})
		r := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(ProjectHeader, testProject.ID)
		if authHeader != "" {
			r.Header.Set("Authorization", authHeader)
		}
		// Attempt to spoof identity via client headers.
		r.Header.Set("X-User", "spoofed")
		r.Header.Set("X-Principal", "spoofed")
		r.Header.Set("X-Identity", "spoofed")
		r.Header.Set("X-Actor", "spoofed")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}

	if code := call("Bearer "+testAliceTok, "display-bob"); code != http.StatusOK {
		t.Fatalf("alice status = %d, want 200", code)
	}
	if got := lastIdentity.Load().(string); got != "alice" {
		t.Fatalf("alice identity = %q, want alice", got)
	}
	if got := lastActor.Load().(string); got != "display-bob" {
		t.Fatalf("actor = %q, want display-bob", got)
	}

	if code := call("Bearer "+testBobTok, "anything"); code != http.StatusOK {
		t.Fatalf("bob status = %d, want 200", code)
	}
	if got := lastIdentity.Load().(string); got != "bob" {
		t.Fatalf("bob identity = %q, want bob", got)
	}

	if code := call("Bearer "+testToken, ""); code != http.StatusOK {
		t.Fatalf("admin status = %d, want 200", code)
	}
	if got := lastIdentity.Load().(string); got != "admin" {
		t.Fatalf("admin identity = %q, want admin", got)
	}

	// Mutated/added map entries must not authenticate.
	if code := call("Bearer mutated-token", ""); code != http.StatusUnauthorized {
		t.Fatalf("mutated alice token status = %d, want 401", code)
	}
	if code := call("Bearer tok-mallory", ""); code != http.StatusUnauthorized {
		t.Fatalf("added mallory token status = %d, want 401", code)
	}

	// Browser session uses Config.Principal ("admin").
	lr := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/session", strings.NewReader(`{"token":"`+testToken+`"}`))
	lr.Header.Set("Content-Type", "application/json")
	lr.Header.Set("Origin", testOrigin)
	lw := httptest.NewRecorder()
	h.ServeHTTP(lw, lr)
	var sess browserSession
	if err := json.Unmarshal(lw.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	er := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", strings.NewReader(`{"op":"brief","request_id":"id-2"}`))
	er.Header.Set("Content-Type", "application/json")
	er.Header.Set("Origin", testOrigin)
	er.Header.Set(ProjectHeader, testProject.ID)
	er.Header.Set(SessionHeader, sess.Token)
	er.Header.Set("X-Identity", "spoofed")
	ew := httptest.NewRecorder()
	h.ServeHTTP(ew, er)
	if ew.Code != http.StatusOK {
		t.Fatalf("session execute status = %d, want 200", ew.Code)
	}
	if got := lastIdentity.Load().(string); got != "admin" {
		t.Fatalf("session identity = %q, want admin", got)
	}
}

func TestClientConflictErrorRoundTripAndCheckProject(t *testing.T) {
	conflictPost := &core.Post{
		ID:      "p-42",
		Title:   "Latest revision",
		Version: 7,
	}
	conflictItem := &core.Item{
		ID:      "i-99",
		PostID:  "p-42",
		Status:  core.StatusClaimed,
		Version: 4,
	}
	wantErr := &core.Error{
		Code:           core.ErrConflict,
		Message:        "version mismatch",
		CurrentVersion: 7,
		CurrentPost:    conflictPost,
		CurrentItem:    conflictItem,
		RequestID:      "req-conflict-1",
	}

	srv := httptest.NewUnstartedServer(nil)
	origin := "http://" + srv.Listener.Addr().String()
	handler, err := NewHandler(Config{
		Project: testProject,
		Token:   testToken,
		Origin:  origin,
		Executor: &stubExecutor{
			fn: func(ctx context.Context, req core.Request) (core.Result, error) {
				if req.Op == core.OpRevise {
					return core.Result{}, wantErr
				}
				return core.Result{
					SchemaVersion: core.SchemaVersion,
					Project:       testProject,
					RequestID:     req.RequestID,
					Post:          conflictPost,
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv.Config.Handler = handler
	srv.Start()
	defer srv.Close()

	client, err := NewClient(ClientConfig{Origin: origin, Token: testToken})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// Execute without project ID fails locally with ErrInvalid.
	_, err = client.Execute(context.Background(), core.Request{Op: core.OpBrief, RequestID: "no-proj"})
	var ce *core.Error
	if !errors.As(err, &ce) || ce.Code != core.ErrInvalid || ce.RequestID != "no-proj" {
		t.Fatalf("expected ErrInvalid for empty project, got %#v", err)
	}

	proj, err := client.CheckProject(context.Background())
	if err != nil || proj != testProject {
		t.Fatalf("CheckProject = (%+v, %v), want (%+v, nil)", proj, err, testProject)
	}

	client, err = NewClient(ClientConfig{Origin: origin, Token: testToken, Project: testProject})
	if err != nil {
		t.Fatalf("NewClient with project: %v", err)
	}

	res, err := client.Execute(context.Background(), core.Request{Op: core.OpShow, Target: "p-42", RequestID: "req-ok"})
	if err != nil {
		t.Fatalf("Execute show unexpected error: %v", err)
	}
	if res.Post == nil || res.Post.ID != "p-42" || res.RequestID != "req-ok" {
		t.Fatalf("unexpected Execute result: %+v", res)
	}

	_, err = client.Execute(context.Background(), core.Request{Op: core.OpRevise, Target: "p-42", RequestID: "req-conflict-1"})
	ce = nil
	if !errors.As(err, &ce) {
		t.Fatalf("expected *core.Error, got %T: %v", err, err)
	}
	if ce.Code != core.ErrConflict || ce.Message != wantErr.Message || ce.CurrentVersion != 7 || ce.RequestID != "req-conflict-1" {
		t.Fatalf("conflict error mismatch: got %+v, want %+v", ce, wantErr)
	}
	if ce.CurrentPost == nil || ce.CurrentPost.ID != "p-42" || ce.CurrentPost.Version != 7 {
		t.Fatalf("CurrentPost not preserved: %+v", ce.CurrentPost)
	}
	if ce.CurrentItem == nil || ce.CurrentItem.ID != "i-99" || ce.CurrentItem.Version != 4 {
		t.Fatalf("CurrentItem not preserved: %+v", ce.CurrentItem)
	}
}

func TestClientBlocksRedirectsAndNeverLeaksAuth(t *testing.T) {
	var targetHit atomic.Bool
	var leakedAuth atomic.Value

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHit.Store(true)
		leakedAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusFound)
	}))
	defer redirector.Close()

	// Even if caller passes a custom HTTPClient that tries to follow redirects,
	// NewClient must override CheckRedirect.
	customHC := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return nil
		},
	}
	client, err := NewClient(ClientConfig{
		Origin:     redirector.URL,
		Token:      testToken,
		Project:    testProject,
		HTTPClient: customHC,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	if _, err := client.CheckProject(context.Background()); err == nil {
		t.Fatal("expected CheckProject to fail on redirect")
	}
	var ce *core.Error
	_, err = client.Execute(context.Background(), core.Request{Op: core.OpBrief, RequestID: "req-redir"})
	if !errors.As(err, &ce) || ce.Code != core.ErrUnavailable || ce.RequestID != "req-redir" {
		t.Fatalf("expected ErrUnavailable on redirect, got %#v", err)
	}
	if targetHit.Load() {
		t.Fatalf("redirect target was hit; leaked Authorization=%v", leakedAuth.Load())
	}
}

type failingReadCloser struct {
	data []byte
	read bool
	err  error
}

func (f *failingReadCloser) Read(p []byte) (int, error) {
	if !f.read && len(f.data) > 0 {
		f.read = true
		n := copy(p, f.data)
		return n, f.err
	}
	return 0, f.err
}

func (f *failingReadCloser) Close() error { return nil }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientDroppedAndTruncatedResponses(t *testing.T) {
	cases := []struct {
		name string
		rt   roundTripFunc
	}{
		{
			name: "unexpected EOF mid-body",
			rt: func(r *http.Request) (*http.Response, error) {
				hdr := make(http.Header)
				hdr.Set("Content-Type", "application/json")
				hdr.Set(VersionHeader, APIVersion)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     hdr,
					Body:       &failingReadCloser{data: []byte(`{"schema_version":1,`), err: io.ErrUnexpectedEOF},
				}, nil
			},
		},
		{
			name: "truncated JSON ending in clean EOF",
			rt: func(r *http.Request) (*http.Response, error) {
				hdr := make(http.Header)
				hdr.Set("Content-Type", "application/json")
				hdr.Set(VersionHeader, APIVersion)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     hdr,
					Body:       io.NopCloser(strings.NewReader(`{"schema_version":1,`)),
				}, nil
			},
		},
		{
			name: "transport error",
			rt: func(r *http.Request) (*http.Response, error) {
				return nil, errors.New("connection reset by peer")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewClient(ClientConfig{
				Origin:     testOrigin,
				Token:      testToken,
				Project:    testProject,
				HTTPClient: &http.Client{Transport: tc.rt},
			})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			_, err = client.Execute(context.Background(), core.Request{Op: core.OpPost, RequestID: "req-drop-1"})
			var ce *core.Error
			if !errors.As(err, &ce) {
				t.Fatalf("expected *core.Error, got %T: %v", err, err)
			}
			if ce.Code != core.ErrUnavailable || ce.RequestID != "req-drop-1" {
				t.Fatalf("got %+v, want code=unavailable request_id=req-drop-1", ce)
			}
			if !strings.Contains(ce.Message, "--request-id") {
				t.Fatalf("expected retry hint in message, got %q", ce.Message)
			}
		})
	}
}

func TestClientMismatchedResponsesAndVersion(t *testing.T) {
	// CheckProject rejects missing/incompatible X-Esperanto-Version.
	badVer := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/json")
		hdr.Set(VersionHeader, "2")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     hdr,
			Body:       io.NopCloser(strings.NewReader(`{"id":"proj-1","name":"Esperanto Test"}`)),
		}, nil
	})
	c, err := NewClient(ClientConfig{Origin: testOrigin, Token: testToken, Project: testProject, HTTPClient: &http.Client{Transport: badVer}})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	var ce *core.Error
	if _, err := c.CheckProject(context.Background()); !errors.As(err, &ce) || ce.Code != core.ErrInvalid {
		t.Fatalf("expected ErrInvalid on version mismatch, got %#v", err)
	}

	// Execute rejects mismatched Project.ID / SchemaVersion / RequestID.
	mismatchRT := func(res core.Result) roundTripFunc {
		data, _ := json.Marshal(res)
		return func(r *http.Request) (*http.Response, error) {
			hdr := make(http.Header)
			hdr.Set("Content-Type", "application/json")
			hdr.Set(VersionHeader, APIVersion)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(data)),
			}, nil
		}
	}
	cases := []struct {
		name string
		res  core.Result
	}{
		{"wrong schema", core.Result{SchemaVersion: 99, Project: testProject, RequestID: "r1"}},
		{"wrong project", core.Result{SchemaVersion: core.SchemaVersion, Project: core.Project{ID: "other", Name: "X"}, RequestID: "r1"}},
		{"same ID, wrong name", core.Result{SchemaVersion: core.SchemaVersion, Project: core.Project{ID: testProject.ID, Name: "Elsewhere"}, RequestID: "r1"}},
		{"wrong request_id", core.Result{SchemaVersion: core.SchemaVersion, Project: testProject, RequestID: "r2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cl, err := NewClient(ClientConfig{Origin: testOrigin, Token: testToken, Project: testProject, HTTPClient: &http.Client{Transport: mismatchRT(tc.res)}})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			_, err = cl.Execute(context.Background(), core.Request{Op: core.OpBrief, RequestID: "r1"})
			var e *core.Error
			if !errors.As(err, &e) || e.Code != core.ErrConflict || e.RequestID != "r1" {
				t.Fatalf("%s: got %#v, want ErrConflict with RequestID=r1", tc.name, err)
			}
		})
	}
	t.Run("old server ignored thread offset", func(t *testing.T) {
		first := core.Result{SchemaVersion: core.SchemaVersion, Project: testProject}
		cl, err := NewClient(ClientConfig{Origin: testOrigin, Token: testToken, Project: testProject,
			HTTPClient: &http.Client{Transport: mismatchRT(first)}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = cl.Execute(t.Context(), core.Request{Op: core.OpThread, Target: "P0001", Offset: 30})
		var ce *core.Error
		if !errors.As(err, &ce) || ce.Code != core.ErrConflict {
			t.Fatalf("expected an offset conflict, got %v", err)
		}
	})
}

func TestClientPreservesRequestIDStripsJarAndChecksProjectID(t *testing.T) {
	// 1. decodeServerError fills RequestID when server omits error.request_id,
	//    and keeps server's RequestID when present.
	hdr := make(http.Header)
	hdr.Set("Content-Type", "application/json")
	errNoID := decodeServerError(http.StatusConflict, hdr, []byte(`{"error":{"code":"conflict","message":"stale"}}`), "req-fallback")
	if errNoID.Code != core.ErrConflict || errNoID.RequestID != "req-fallback" {
		t.Fatalf("expected RequestID=req-fallback, got %+v", errNoID)
	}
	errWithID := decodeServerError(http.StatusConflict, hdr, []byte(`{"error":{"code":"conflict","message":"stale","request_id":"req-server"}}`), "req-fallback")
	if errWithID.RequestID != "req-server" {
		t.Fatalf("expected server RequestID=req-server preserved, got %+v", errWithID)
	}

	// 2. Client strips CookieJar so ambient cookies are never sent, and
	//    CheckProject rejects a mismatched proj.ID when client project is pre-set.
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	var sawCookie atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Cookies()) > 0 || r.Header.Get("Cookie") != "" {
			sawCookie.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(VersionHeader, APIVersion)
		w.Write([]byte(`{"id":"other-project","name":"Other"}`))
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "ambient-secret"}})

	cl, err := NewClient(ClientConfig{
		Origin:     srv.URL,
		Token:      testToken,
		Project:    testProject,
		HTTPClient: &http.Client{Jar: jar},
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	var ce *core.Error
	if _, err := cl.CheckProject(context.Background()); !errors.As(err, &ce) || ce.Code != core.ErrConflict {
		t.Fatalf("expected ErrConflict for mismatched project ID in CheckProject, got %#v", err)
	}
	if sawCookie.Load() {
		t.Fatal("client leaked Cookie header from caller HTTPClient.Jar")
	}
}

func TestConcurrentSessionNotificationOrdering(t *testing.T) {
	var mu sync.Mutex
	var changes []int
	var heartbeats []int

	h := newTestHandler(t, Config{
		OnSessionChange: func(activeCount int) {
			mu.Lock()
			changes = append(changes, activeCount)
			mu.Unlock()
		},
		OnHeartbeat: func(activeCount int) {
			mu.Lock()
			heartbeats = append(heartbeats, activeCount)
			mu.Unlock()
		},
	})

	const workers = 16
	const rounds = 4
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				lr := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/session", strings.NewReader(`{"token":"`+testToken+`"}`))
				lr.Header.Set("Content-Type", "application/json")
				lr.Header.Set("Origin", testOrigin)
				lw := httptest.NewRecorder()
				h.ServeHTTP(lw, lr)
				if lw.Code != http.StatusOK {
					t.Errorf("concurrent login status = %d, body = %s", lw.Code, lw.Body.String())
					return
				}
				var sess browserSession
				if err := json.Unmarshal(lw.Body.Bytes(), &sess); err != nil {
					t.Errorf("decode session: %v", err)
					return
				}

				hr := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/heartbeat", nil)
				hr.Header.Set("Origin", testOrigin)
				hr.Header.Set(SessionHeader, sess.Token)
				hw := httptest.NewRecorder()
				h.ServeHTTP(hw, hr)
				if hw.Code != http.StatusNoContent {
					t.Errorf("concurrent heartbeat status = %d", hw.Code)
					return
				}

				dr := httptest.NewRequest(http.MethodDelete, testOrigin+"/api/v1/session", nil)
				dr.Header.Set("Origin", testOrigin)
				dr.Header.Set(SessionHeader, sess.Token)
				dw := httptest.NewRecorder()
				h.ServeHTTP(dw, dr)
				if dw.Code != http.StatusNoContent {
					t.Errorf("concurrent logout status = %d", dw.Code)
					return
				}
			}
		}()
	}
	wg.Wait()

	mu.Lock()
	sc := append([]int(nil), changes...)
	hb := append([]int(nil), heartbeats...)
	mu.Unlock()

	wantLen := workers * rounds * 2
	if len(sc) != wantLen {
		t.Fatalf("len(OnSessionChange) = %d, want %d", len(sc), wantLen)
	}
	prev := 0
	for i, got := range sc {
		diff := got - prev
		if diff != 1 && diff != -1 {
			t.Fatalf("out-of-order OnSessionChange at %d: %d -> %d (diff=%d)", i, prev, got, diff)
		}
		if got < 0 || got > workers {
			t.Fatalf("invalid activeCount %d at index %d", got, i)
		}
		prev = got
	}
	if prev != 0 {
		t.Fatalf("final OnSessionChange count = %d, want 0", prev)
	}
	if len(hb) != workers*rounds*2 {
		t.Fatalf("len(OnHeartbeat) = %d, want %d", len(hb), workers*rounds*2)
	}
	for i, got := range hb {
		if got < 1 || got > workers {
			t.Fatalf("invalid heartbeat activeCount %d at index %d", got, i)
		}
	}
}

func TestSessionLoginThrottle(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := newTestHandler(t, Config{}).(*handler)
	h.sessions.now = func() time.Time { return now }

	if got := errorCodeForStatus(http.StatusTooManyRequests); got != core.ErrUnavailable {
		t.Fatalf("errorCodeForStatus(429) = %q, want %q", got, core.ErrUnavailable)
	}

	postLogin := func(remoteAddr, tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/session", strings.NewReader(`{"token":"`+tok+`"}`))
		r.RemoteAddr = remoteAddr
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", testOrigin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	const (
		clientA = "198.51.100.1:40001"
		clientB = "198.51.100.2:40002"
	)

	for i := 0; i < maxFailedLogins; i++ {
		rec := postLogin(clientA, "wrong-token")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401 (body=%s)", i+1, rec.Code, rec.Body.String())
		}
		if i == 5 {
			// Valid login still succeeds before the throttle threshold is hit.
			if okRec := postLogin(clientA, testToken); okRec.Code != http.StatusOK {
				t.Fatalf("valid login before threshold status = %d, want 200", okRec.Code)
			}
		}
		now = now.Add(time.Second)
	}

	// 16th attempt from client A (both bad and valid tokens) is throttled with 429 and Retry-After in [1..60].
	for _, tok := range []string{"wrong-token", testToken} {
		rec := postLogin(clientA, tok)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("throttled login (%q): status = %d, want 429 (body=%s)", tok, rec.Code, rec.Body.String())
		}
		retryAfter, err := strconv.Atoi(rec.Header().Get("Retry-After"))
		if err != nil || retryAfter < 1 || retryAfter > int(failedLoginWindow/time.Second) {
			t.Fatalf("Retry-After = %q, want integer in [1..60]", rec.Header().Get("Retry-After"))
		}
		var fail failure
		if err := json.Unmarshal(rec.Body.Bytes(), &fail); err != nil {
			t.Fatalf("decode failure: %v", err)
		}
		if fail.Error == nil || fail.Error.Code != core.ErrUnavailable {
			t.Fatalf("unexpected throttle error payload: %+v", fail.Error)
		}
	}

	// Client B from a different IP must NOT be locked out by client A's failures.
	if rec := postLogin(clientB, testToken); rec.Code != http.StatusOK {
		t.Fatalf("client B login while client A throttled: status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// Once client A's 60s sliding window elapses, valid login succeeds again.
	now = now.Add(failedLoginWindow)
	if rec := postLogin(clientA, testToken); rec.Code != http.StatusOK {
		t.Fatalf("client A login after cooldown status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// Tracked source map stays strictly bounded by maxTrackedSources.
	for i := 0; i < maxTrackedSources+20; i++ {
		addr := "203.0.113." + strconv.Itoa(i%250) + ":" + strconv.Itoa(50000+i)
		if i >= 250 {
			addr = "192.0.2." + strconv.Itoa(i-250) + ":50000"
		}
		_ = postLogin(addr, "wrong-token")
		now = now.Add(time.Millisecond)
	}
	h.sessions.mu.Lock()
	tracked := len(h.sessions.failedLogins)
	h.sessions.mu.Unlock()
	if tracked > maxTrackedSources {
		t.Fatalf("tracked sources = %d, exceeds maxTrackedSources = %d", tracked, maxTrackedSources)
	}

	t.Run("partial sliding window expiry", func(t *testing.T) {
		base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
		cur := base
		ph := newTestHandler(t, Config{}).(*handler)
		ph.sessions.now = func() time.Time { return cur }

		const clientC = "198.51.100.3:40003"
		send := func(tok string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/session", strings.NewReader(`{"token":"`+tok+`"}`))
			r.RemoteAddr = clientC
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", testOrigin)
			w := httptest.NewRecorder()
			ph.ServeHTTP(w, r)
			return w
		}

		// Record 15 staggered failures at T+0s..T+14s.
		for i := 0; i < maxFailedLogins; i++ {
			cur = base.Add(time.Duration(i) * time.Second)
			if rec := send("wrong-token"); rec.Code != http.StatusUnauthorized {
				t.Fatalf("staggered failure %d at T+%ds: status = %d, want 401", i+1, i, rec.Code)
			}
		}

		// At T+60s only the T+0s entry has expired, freeing exactly 1 slot.
		cur = base.Add(failedLoginWindow)
		if rec := send("wrong-token"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("first attempt at T+60s: status = %d, want 401 (1 freed slot)", rec.Code)
		}
		rec := send(testToken)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("second attempt at T+60s: status = %d, want 429 (back to 15)", rec.Code)
		}
		if got := rec.Header().Get("Retry-After"); got != "1" {
			t.Fatalf("Retry-After at T+60s = %q, want 1", got)
		}
	})
}

func TestSessionLoginThrottleRecoveryAndSourceEviction(t *testing.T) {
	var nowNano atomic.Int64
	nowNano.Store(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC).UnixNano())
	h := newTestHandler(t, Config{}).(*handler)
	h.sessions.now = func() time.Time { return time.Unix(0, nowNano.Load()).UTC() }

	postLogin := func(target *handler, remoteAddr, tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/session", strings.NewReader(`{"token":"`+tok+`"}`))
		r.RemoteAddr = remoteAddr
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", testOrigin)
		w := httptest.NewRecorder()
		target.ServeHTTP(w, r)
		return w
	}

	const (
		sourceA = "198.51.100.10:1234"
		sourceB = "198.51.100.11:1234"
	)

	// 15 bad logins from sourceA -> 16th returns 429 with Retry-After in [1, 60].
	for i := range maxFailedLogins {
		rec := postLogin(h, sourceA, "wrong-token")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("bad login %d: status = %d, want 401 (body=%s)", i+1, rec.Code, rec.Body.String())
		}
	}
	throttled := postLogin(h, sourceA, "wrong-token")
	if throttled.Code != http.StatusTooManyRequests {
		t.Fatalf("16th login from %s: status = %d, want 429 (body=%s)", sourceA, throttled.Code, throttled.Body.String())
	}
	retryAfter, err := strconv.Atoi(throttled.Header().Get("Retry-After"))
	if err != nil || retryAfter < 1 || retryAfter > int(failedLoginWindow/time.Second) {
		t.Fatalf("Retry-After = %q, want integer in [1, 60]", throttled.Header().Get("Retry-After"))
	}

	// Per-source isolation: sourceB signs in immediately with 200 OK.
	if rec := postLogin(h, sourceB, testToken); rec.Code != http.StatusOK {
		t.Fatalf("login from %s while %s throttled: status = %d, want 200 (body=%s)", sourceB, sourceA, rec.Code, rec.Body.String())
	}

	// Window recovery: advancing fake clock past failedLoginWindow lets sourceA sign in again.
	recoveryWait := failedLoginWindow + time.Second
	nowNano.Add(int64(recoveryWait))
	if rec := postLogin(h, sourceA, testToken); rec.Code != http.StatusOK {
		t.Fatalf("login from %s after %s: status = %d, want 200 (body=%s)", sourceA, recoveryWait, rec.Code, rec.Body.String())
	}

	// Flood 280 distinct sources (1ms apart) and verify eviction of earliest sources.
	const floodCount = 280
	floodIPs := make([]string, floodCount)
	for i := range floodCount {
		var ip string
		if i < 200 {
			ip = fmt.Sprintf("198.51.100.%d", i+20)
		} else {
			ip = fmt.Sprintf("203.0.113.%d", i-200)
		}
		floodIPs[i] = ip
		nowNano.Add(int64(time.Millisecond))
		if rec := postLogin(h, ip+":1234", "wrong-token"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("flood login %d (%s): status = %d, want 401 (body=%s)", i, ip, rec.Code, rec.Body.String())
		}
	}
	evictCount := floodCount - maxTrackedSources
	h.sessions.mu.Lock()
	trackedCount := len(h.sessions.failedLogins)
	var evictedPresent []string
	for _, ip := range floodIPs[:evictCount] {
		if _, ok := h.sessions.failedLogins[ip]; ok {
			evictedPresent = append(evictedPresent, ip)
		}
	}
	var recentMissing []string
	for _, ip := range floodIPs[evictCount:] {
		if _, ok := h.sessions.failedLogins[ip]; !ok {
			recentMissing = append(recentMissing, ip)
		}
	}
	h.sessions.mu.Unlock()
	if trackedCount != maxTrackedSources {
		t.Fatalf("len(failedLogins) = %d, want %d", trackedCount, maxTrackedSources)
	}
	if len(evictedPresent) != 0 {
		t.Fatalf("earliest sources were not evicted: %v", evictedPresent)
	}
	if len(recentMissing) != 0 {
		t.Fatalf("recent sources were unexpectedly evicted: %v", recentMissing)
	}

	t.Run("max sessions saturation", func(t *testing.T) {
		var satNowNano atomic.Int64
		satNowNano.Store(time.Date(2026, 3, 5, 6, 7, 8, 0, time.UTC).UnixNano())
		sh := newTestHandler(t, Config{}).(*handler)
		sh.sessions.now = func() time.Time { return time.Unix(0, satNowNano.Load()).UTC() }

		var firstToken string
		for i := range maxSessions {
			rec := postLogin(sh, "198.51.100.50:1234", testToken)
			if rec.Code != http.StatusOK {
				t.Fatalf("session %d: status = %d, want 200 (body=%s)", i+1, rec.Code, rec.Body.String())
			}
			if i == 0 {
				var sess browserSession
				if err := json.Unmarshal(rec.Body.Bytes(), &sess); err != nil {
					t.Fatalf("decode session 1: %v", err)
				}
				firstToken = sess.Token
			}
		}

		// Session maxSessions+1 returns 503 ErrUnavailable.
		overflow := postLogin(sh, "198.51.100.50:1234", testToken)
		if overflow.Code != http.StatusServiceUnavailable {
			t.Fatalf("login %d: status = %d, want 503 (body=%s)", maxSessions+1, overflow.Code, overflow.Body.String())
		}
		var fail failure
		if err := json.Unmarshal(overflow.Body.Bytes(), &fail); err != nil {
			t.Fatalf("decode overflow failure: %v", err)
		}
		if fail.Error == nil || fail.Error.Code != core.ErrUnavailable {
			t.Fatalf("login %d error = %+v, want %q", maxSessions+1, fail.Error, core.ErrUnavailable)
		}

		// Revoke 1 session via DELETE /api/v1/session -> revoked token is rejected (401).
		delReq := httptest.NewRequest(http.MethodDelete, testOrigin+"/api/v1/session", nil)
		delReq.Header.Set("Origin", testOrigin)
		delReq.Header.Set(SessionHeader, firstToken)
		delRec := httptest.NewRecorder()
		sh.ServeHTTP(delRec, delReq)
		if delRec.Code != http.StatusNoContent {
			t.Fatalf("DELETE /api/v1/session: status = %d, want 204 (body=%s)", delRec.Code, delRec.Body.String())
		}

		getReq := httptest.NewRequest(http.MethodGet, testOrigin+"/api/v1/session", nil)
		getReq.Header.Set(SessionHeader, firstToken)
		getRec := httptest.NewRecorder()
		sh.ServeHTTP(getRec, getReq)
		if getRec.Code != http.StatusUnauthorized {
			t.Fatalf("GET /api/v1/session with revoked token: status = %d, want 401 (body=%s)", getRec.Code, getRec.Body.String())
		}

		// Replacing the revoked session succeeds (127 -> 128), then the next login fails with 503 again.
		if rec := postLogin(sh, "198.51.100.50:1234", testToken); rec.Code != http.StatusOK {
			t.Fatalf("login after revoke: status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		resaturated := postLogin(sh, "198.51.100.50:1234", testToken)
		if resaturated.Code != http.StatusServiceUnavailable {
			t.Fatalf("login %d after replacement: status = %d, want 503 (body=%s)", maxSessions+1, resaturated.Code, resaturated.Body.String())
		}
	})
}

func TestSecretRedaction(t *testing.T) {
	secrets := []string{testToken, testAliceTok, testBobTok, testLoginCode}
	checkNoSecrets := func(t *testing.T, label, out string) {
		t.Helper()
		for _, secret := range secrets {
			if strings.Contains(out, secret) {
				t.Errorf("%s leaked secret %q in %q", label, secret, out)
			}
		}
	}

	clientCfg := ClientConfig{
		Origin:  testOrigin,
		Token:   testToken,
		Project: testProject,
	}
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		out := fmt.Sprintf(verb, clientCfg)
		checkNoSecrets(t, "ClientConfig("+verb+")", out)
		if !strings.Contains(out, "HasToken:true") {
			t.Errorf("ClientConfig(%s) = %q, want HasToken:true", verb, out)
		}
	}

	client, err := NewClient(clientCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		outPtr := fmt.Sprintf(verb, client)
		checkNoSecrets(t, "*Client("+verb+")", outPtr)
		if !strings.Contains(outPtr, "HasToken:true") {
			t.Errorf("*Client(%s) = %q, want HasToken:true", verb, outPtr)
		}
		outVal := fmt.Sprintf(verb, *client)
		checkNoSecrets(t, "Client("+verb+")", outVal)
		if !strings.Contains(outVal, "HasToken:true") {
			t.Errorf("Client(%s) = %q, want HasToken:true", verb, outVal)
		}
	}
	var nilClient *Client
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		out := fmt.Sprintf(verb, nilClient)
		if strings.Contains(out, "PANIC") {
			t.Errorf("nil *Client(%s) panicked: %q", verb, out)
		}
	}

	cfg := Config{
		Project:   testProject,
		Token:     testToken,
		Principal: "admin",
		Principals: map[string]string{
			"bob":   testBobTok,
			"alice": testAliceTok,
		},
		Origin:    testOrigin,
		LoginCode: testLoginCode,
	}
	wantPrincipals := `Principals:map["alice":"[REDACTED]" "bob":"[REDACTED]"]`
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		out := fmt.Sprintf(verb, cfg)
		checkNoSecrets(t, "Config("+verb+")", out)
		if !strings.Contains(out, wantPrincipals) {
			t.Errorf("Config(%s) = %q, want substring %q", verb, out, wantPrincipals)
		}
		if !strings.Contains(out, "HasToken:true") || !strings.Contains(out, "HasLoginCode:true") {
			t.Errorf("Config(%s) = %q, want HasToken:true and HasLoginCode:true", verb, out)
		}
	}

	emptyCfg := Config{Project: testProject, Principals: map[string]string{}}
	if out := fmt.Sprintf("%#v", emptyCfg); !strings.Contains(out, "Principals:map[]") {
		t.Errorf("empty Principals Config = %q, want Principals:map[]", out)
	}
}

func TestMethodNotAllowedErrorCodesAndAssets(t *testing.T) {
	h := newTestHandler(t, Config{
		UI:     fstest.MapFS{"index.html": {Data: []byte("<title>custom</title>")}},
		OnQuit: func() {},
	})

	methodCases := []struct {
		name      string
		method    string
		path      string
		wantAllow string
	}{
		{name: "project POST", method: http.MethodPost, path: "/api/v1/project", wantAllow: "GET"},
		{name: "session PUT", method: http.MethodPut, path: "/api/v1/session", wantAllow: "GET, POST, DELETE"},
		{name: "heartbeat GET", method: http.MethodGet, path: "/api/v1/heartbeat", wantAllow: "POST"},
		{name: "quit GET", method: http.MethodGet, path: "/api/v1/quit", wantAllow: "POST"},
		{name: "execute GET", method: http.MethodGet, path: "/api/v1/execute", wantAllow: "POST"},
	}
	for _, tc := range methodCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, testOrigin+tc.path, nil)
			if tc.method != http.MethodGet {
				req.Header.Set("Origin", testOrigin)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s status = %d, want 405 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Allow"); got != tc.wantAllow {
				t.Fatalf("%s %s Allow = %q, want %q", tc.method, tc.path, got, tc.wantAllow)
			}
			assertSecurityHeaders(t, rec.Header())
			var fail failure
			if err := json.Unmarshal(rec.Body.Bytes(), &fail); err != nil {
				t.Fatalf("%s %s decode JSON error: %v (body=%s)", tc.method, tc.path, err, rec.Body.String())
			}
			if fail.Error == nil || fail.Error.Code != core.ErrInvalid || fail.Error.Message == "" {
				t.Fatalf("%s %s unexpected JSON error: %+v", tc.method, tc.path, fail.Error)
			}
		})
	}

	statusCases := []struct {
		httpStatus int
		wantCode   string
	}{
		{http.StatusBadRequest, core.ErrInvalid},
		{http.StatusUnauthorized, core.ErrUnauthorized},
		{http.StatusForbidden, core.ErrForbidden},
		{http.StatusNotFound, core.ErrNotFound},
		{http.StatusMethodNotAllowed, core.ErrInvalid},
		{http.StatusConflict, core.ErrConflict},
		{http.StatusRequestEntityTooLarge, core.ErrTooLarge},
		{http.StatusTooManyRequests, core.ErrUnavailable},
		{http.StatusServiceUnavailable, core.ErrUnavailable},
		{http.StatusInternalServerError, core.ErrInternal},
	}
	for _, tc := range statusCases {
		if got := errorCodeForStatus(tc.httpStatus); got != tc.wantCode {
			t.Errorf("errorCodeForStatus(%d) = %q, want %q", tc.httpStatus, got, tc.wantCode)
		}
	}

	t.Run("HEAD /", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodHead, testOrigin+"/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("HEAD / status = %d, want 200", rec.Code)
		}
		assertSecurityHeaders(t, rec.Header())
		if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Fatalf("HEAD / Content-Type = %q, want text/html; charset=utf-8", ct)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("HEAD / body len = %d, want 0", rec.Body.Len())
		}
	})

	t.Run("POST /mark.svg", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, testOrigin+"/mark.svg", nil)
		req.Header.Set("Origin", testOrigin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST /mark.svg status = %d, want 405", rec.Code)
		}
		if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
			t.Fatalf("POST /mark.svg Allow = %q, want %q", got, "GET, HEAD")
		}
		assertSecurityHeaders(t, rec.Header())
		var fail failure
		if err := json.Unmarshal(rec.Body.Bytes(), &fail); err != nil {
			t.Fatalf("POST /mark.svg decode JSON error: %v (body=%s)", err, rec.Body.String())
		}
		if fail.Error == nil || fail.Error.Code != core.ErrInvalid || fail.Error.Message == "" {
			t.Fatalf("POST /mark.svg unexpected JSON error: %+v", fail.Error)
		}
	})

	t.Run("GET missing asset", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, testOrigin+"/does-not-exist.js", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET /does-not-exist.js status = %d, want 404", rec.Code)
		}
		assertSecurityHeaders(t, rec.Header())
	})
}

func TestNewClientValidation(t *testing.T) {
	cases := []struct {
		name string
		cfg  ClientConfig
	}{
		{name: "empty origin", cfg: ClientConfig{Origin: "", Token: testToken, Project: testProject}},
		{name: "insecure non-loopback origin", cfg: ClientConfig{Origin: "http://example.com", Token: testToken, Project: testProject}},
		{name: "origin with path", cfg: ClientConfig{Origin: "https://example.com/api", Token: testToken, Project: testProject}},
		{name: "empty token", cfg: ClientConfig{Origin: testOrigin, Token: "", Project: testProject}},
		{name: "token with space", cfg: ClientConfig{Origin: testOrigin, Token: "bad token", Project: testProject}},
		{name: "oversized token", cfg: ClientConfig{Origin: testOrigin, Token: strings.Repeat("a", 513), Project: testProject}},
		{name: "project ID with space", cfg: ClientConfig{Origin: testOrigin, Token: testToken, Project: core.Project{ID: "bad id", Name: "Bad"}}},
		{name: "project ID with newline", cfg: ClientConfig{Origin: testOrigin, Token: testToken, Project: core.Project{ID: "bad\nid", Name: "Bad"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewClient(tc.cfg); err == nil {
				t.Fatalf("NewClient(%s) expected error, got nil", tc.name)
			}
		})
	}
	if _, err := NewClient(ClientConfig{Origin: testOrigin, Token: testToken}); err != nil {
		t.Fatalf("NewClient with empty Project.ID unexpected error: %v", err)
	}
}

func TestClientCheckProjectAndExecuteEdgeErrors(t *testing.T) {
	makeResp := func(statusCode int, contentType, version string, body io.Reader) *http.Response {
		hdr := make(http.Header)
		if contentType != "" {
			hdr.Set("Content-Type", contentType)
		}
		if version != "" {
			hdr.Set(VersionHeader, version)
		}
		return &http.Response{
			StatusCode: statusCode,
			Header:     hdr,
			Body:       io.NopCloser(body),
		}
	}
	newStubClient := func(t *testing.T, proj core.Project, rt roundTripFunc) *Client {
		t.Helper()
		cl, err := NewClient(ClientConfig{
			Origin:     testOrigin,
			Token:      testToken,
			Project:    proj,
			HTTPClient: &http.Client{Transport: rt},
		})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		return cl
	}
	oversized := bytes.Repeat([]byte("a"), maxResponse+1)

	t.Run("CheckProject error paths", func(t *testing.T) {
		cases := []struct {
			name     string
			resp     func() *http.Response
			wantCode string
			wantMsg  string
		}{
			{
				name: "non-JSON 200",
				resp: func() *http.Response {
					return makeResp(http.StatusOK, "text/plain", APIVersion, strings.NewReader("ok"))
				},
				wantCode: core.ErrUnavailable,
			},
			{
				name: "malformed JSON 200",
				resp: func() *http.Response {
					return makeResp(http.StatusOK, "application/json", APIVersion, strings.NewReader("{bad"))
				},
				wantCode: core.ErrUnavailable,
			},
			{
				name: "oversized 200",
				resp: func() *http.Response {
					return makeResp(http.StatusOK, "application/json", APIVersion, bytes.NewReader(oversized))
				},
				wantCode: core.ErrTooLarge,
			},
			{
				name: "incomplete project identity empty name",
				resp: func() *http.Response {
					return makeResp(http.StatusOK, "application/json", APIVersion, strings.NewReader(`{"id":"proj_1","name":""}`))
				},
				wantCode: core.ErrInternal,
			},
			{
				name: "incomplete project identity invalid id",
				resp: func() *http.Response {
					return makeResp(http.StatusOK, "application/json", APIVersion, strings.NewReader(`{"id":"bad id","name":"Bad"}`))
				},
				wantCode: core.ErrInternal,
			},
			{
				name: "non-200 non-JSON fallback",
				resp: func() *http.Response {
					return makeResp(http.StatusBadGateway, "text/plain", APIVersion, strings.NewReader("upstream down"))
				},
				wantCode: core.ErrInternal,
				wantMsg:  http.StatusText(http.StatusBadGateway),
			},
			{
				name: "non-200 JSON missing error code fallback",
				resp: func() *http.Response {
					return makeResp(http.StatusNotFound, "application/json", APIVersion, strings.NewReader(`{"detail":"missing"}`))
				},
				wantCode: core.ErrNotFound,
				wantMsg:  http.StatusText(http.StatusNotFound),
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cl := newStubClient(t, core.Project{}, func(*http.Request) (*http.Response, error) {
					return tc.resp(), nil
				})
				_, err := cl.CheckProject(context.Background())
				var ce *core.Error
				if !errors.As(err, &ce) {
					t.Fatalf("expected *core.Error, got %T: %v", err, err)
				}
				if ce.Code != tc.wantCode {
					t.Fatalf("code = %q, want %q (msg=%q)", ce.Code, tc.wantCode, ce.Message)
				}
				if tc.wantMsg != "" && ce.Message != tc.wantMsg {
					t.Fatalf("message = %q, want %q", ce.Message, tc.wantMsg)
				}
			})
		}
	})

	t.Run("Execute error paths", func(t *testing.T) {
		const reqID = "req-edge-1"
		cases := []struct {
			name     string
			proj     core.Project
			req      core.Request
			resp     func() *http.Response
			wantCode string
		}{
			{
				name:     "empty project ID",
				proj:     core.Project{},
				req:      core.Request{Op: core.OpBrief, RequestID: reqID},
				wantCode: core.ErrInvalid,
			},
			{
				name:     "oversized request",
				proj:     testProject,
				req:      core.Request{Op: core.OpPost, Body: strings.Repeat("x", maxRequest), RequestID: reqID},
				wantCode: core.ErrTooLarge,
			},
			{
				name: "oversized 200 response",
				proj: testProject,
				req:  core.Request{Op: core.OpBrief, RequestID: reqID},
				resp: func() *http.Response {
					return makeResp(http.StatusOK, "application/json", APIVersion, bytes.NewReader(oversized))
				},
				wantCode: core.ErrTooLarge,
			},
			{
				name: "incompatible version header on 200",
				proj: testProject,
				req:  core.Request{Op: core.OpBrief, RequestID: reqID},
				resp: func() *http.Response {
					return makeResp(http.StatusOK, "application/json", "99", strings.NewReader(`{}`))
				},
				wantCode: core.ErrInvalid,
			},
			{
				name: "missing version header on 200",
				proj: testProject,
				req:  core.Request{Op: core.OpBrief, RequestID: reqID},
				resp: func() *http.Response {
					return makeResp(http.StatusOK, "application/json", "", strings.NewReader(`{}`))
				},
				wantCode: core.ErrInvalid,
			},
			{
				name: "non-JSON 200",
				proj: testProject,
				req:  core.Request{Op: core.OpBrief, RequestID: reqID},
				resp: func() *http.Response {
					return makeResp(http.StatusOK, "text/plain", APIVersion, strings.NewReader("plain"))
				},
				wantCode: core.ErrUnavailable,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cl := newStubClient(t, tc.proj, func(*http.Request) (*http.Response, error) {
					if tc.resp == nil {
						t.Fatal("unexpected HTTP call")
					}
					return tc.resp(), nil
				})
				_, err := cl.Execute(context.Background(), tc.req)
				var ce *core.Error
				if !errors.As(err, &ce) {
					t.Fatalf("expected *core.Error, got %T: %v", err, err)
				}
				if ce.Code != tc.wantCode || ce.RequestID != reqID {
					t.Fatalf("got code=%q request_id=%q, want code=%q request_id=%q",
						ce.Code, ce.RequestID, tc.wantCode, reqID)
				}
			})
		}
	})
}

func TestSessionHelpersAndUnexpectedCredentials(t *testing.T) {
	t.Run("clientSource normalization", func(t *testing.T) {
		cases := []struct {
			addr string
			want string
		}{
			{addr: "", want: "unknown"},
			{addr: "   ", want: "unknown"},
			{addr: "127.0.0.1", want: "127.0.0.1"},
			{addr: "[::1]:12345", want: "::1"},
		}
		for _, tc := range cases {
			if got := clientSource(tc.addr); got != tc.want {
				t.Errorf("clientSource(%q) = %q, want %q", tc.addr, got, tc.want)
			}
		}
	})

	t.Run("timeNow falls back to time.Now when nil", func(t *testing.T) {
		var s sessions
		before := time.Now()
		got := s.timeNow()
		after := time.Now()
		if got.Before(before) || got.After(after) {
			t.Fatalf("timeNow() = %v, want between %v and %v", got, before, after)
		}
	})

	h := newTestHandler(t, Config{})

	t.Run("POST /api/v1/session rejects existing Authorization or X-Session-Token", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			header string
			value  string
		}{
			{name: "Authorization present", header: "Authorization", value: "Bearer " + testToken},
			{name: "X-Session-Token present", header: SessionHeader, value: "existing-session"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/session", strings.NewReader(`{"token":"`+testToken+`"}`))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Origin", testOrigin)
				req.Header.Set(tc.header, tc.value)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("%s: status = %d, want 401 (body=%s)", tc.name, rec.Code, rec.Body.String())
				}
			})
		}
	})
}

func TestQuitCalledOnce(t *testing.T) {
	var calls atomic.Int32
	called := make(chan struct{}, 4)
	h := newTestHandler(t, Config{
		OnHeartbeat: func(int) {},
		OnQuit: func() {
			calls.Add(1)
			called <- struct{}{}
		},
	})
	login := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/session", strings.NewReader(`{"token":"`+testToken+`"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("Origin", testOrigin)
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, login)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", loginRec.Code, loginRec.Body.String())
	}
	var sess browserSession
	if err := json.Unmarshal(loginRec.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode session: %v", err)
	}

	const attempts = 8
	var wg sync.WaitGroup
	wg.Add(attempts)
	for range attempts {
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/quit", nil)
			req.Header.Set("Origin", testOrigin)
			req.Header.Set(SessionHeader, sess.Token)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNoContent {
				t.Errorf("quit status = %d, want 204", rec.Code)
			}
		}()
	}
	wg.Wait()

	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("OnQuit was not called")
	}
	select {
	case <-called:
		t.Fatalf("OnQuit was called more than once (count=%d)", calls.Load())
	case <-time.After(50 * time.Millisecond):
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("OnQuit call count = %d, want 1", got)
	}
}

func TestMaxRequestAllowsHeavilyEscaped256KiBBody(t *testing.T) {
	if maxRequest != 1<<20 {
		t.Fatalf("maxRequest = %d, want %d", maxRequest, 1<<20)
	}
	// 256 KiB of quotes encodes to > 512 KiB of JSON (each " becomes \").
	rawBody := strings.Repeat(`"`, 256*1024)
	payload, err := json.Marshal(core.Request{
		Op:        core.OpPost,
		Body:      rawBody,
		RequestID: "req-escaped-256k",
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if len(payload) <= 512<<10 {
		t.Fatalf("expected encoded payload > 512 KiB, got %d", len(payload))
	}
	if len(payload) > maxRequest {
		t.Fatalf("expected encoded payload <= maxRequest (%d), got %d", maxRequest, len(payload))
	}

	var gotBody string
	h := newTestHandler(t, Config{
		Executor: &stubExecutor{fn: func(_ context.Context, req core.Request) (core.Result, error) {
			gotBody = req.Body
			return core.Result{
				SchemaVersion: core.SchemaVersion,
				Project:       testProject,
				RequestID:     req.RequestID,
			}, nil
		}},
	})
	req := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set(ProjectHeader, testProject.ID)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if gotBody != rawBody {
		t.Fatalf("decoded body length = %d, want %d", len(gotBody), len(rawBody))
	}
}

func TestHandlerClearsPlaintextToken(t *testing.T) {
	h := newTestHandler(t, Config{Token: testToken}).(*handler)
	if h.config.Token != "" {
		t.Fatalf("h.config.Token = %q, want empty string", h.config.Token)
	}
	wantDigest := sha256.Sum256([]byte(testToken))
	if h.primaryTokenDigest != wantDigest {
		t.Fatalf("primaryTokenDigest mismatch")
	}
}

func TestSessionLoginThrottleEvictionProtection(t *testing.T) {
	postLogin := func(target *handler, remoteAddr, tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/session", strings.NewReader(`{"token":"`+tok+`"}`))
		r.RemoteAddr = remoteAddr
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", testOrigin)
		w := httptest.NewRecorder()
		target.ServeHTTP(w, r)
		return w
	}

	t.Run("throttled source survives 300 distinct 1-failure flood IPs", func(t *testing.T) {
		now := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
		h := newTestHandler(t, Config{}).(*handler)
		h.sessions.now = func() time.Time { return now }

		const sourceA = "198.51.100.1:40001"
		for i := range maxFailedLogins {
			rec := postLogin(h, sourceA, "wrong-token")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("attempt %d: status = %d, want 401", i+1, rec.Code)
			}
		}
		if rec := postLogin(h, sourceA, "wrong-token"); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("sourceA before flood: status = %d, want 429", rec.Code)
		}

		for i := range 300 {
			now = now.Add(time.Millisecond)
			ip := fmt.Sprintf("203.0.%d.%d:50000", i/250, i%250)
			if rec := postLogin(h, ip, "wrong-token"); rec.Code != http.StatusUnauthorized {
				t.Fatalf("flood %d (%s): status = %d, want 401", i, ip, rec.Code)
			}
		}

		if rec := postLogin(h, sourceA, testToken); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("sourceA after flood: status = %d, want 429 (body=%s)", rec.Code, rec.Body.String())
		}
		h.sessions.mu.Lock()
		tracked := len(h.sessions.failedLogins)
		h.sessions.mu.Unlock()
		if tracked != maxTrackedSources {
			t.Fatalf("tracked sources = %d, want %d", tracked, maxTrackedSources)
		}
	})

	t.Run("all maxTrackedSources throttled rejects 257th source with 429 and recovers", func(t *testing.T) {
		now := time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)
		h := newTestHandler(t, Config{}).(*handler)
		h.sessions.now = func() time.Time { return now }

		sources := make([]string, maxTrackedSources)
		for i := range maxTrackedSources {
			ip := fmt.Sprintf("198.51.%d.%d", i/250, i%250)
			sources[i] = ip
			for range maxFailedLogins {
				rec := postLogin(h, ip+":40000", "wrong-token")
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("source %s failure status = %d, want 401", ip, rec.Code)
				}
			}
			now = now.Add(10 * time.Millisecond)
		}

		// 257th source receives 429 with valid Retry-After in [1, 60].
		const source257 = "192.0.2.250:40000"
		rec := postLogin(h, source257, testToken)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("257th source status = %d, want 429 (body=%s)", rec.Code, rec.Body.String())
		}
		retryAfter, err := strconv.Atoi(rec.Header().Get("Retry-After"))
		if err != nil || retryAfter < 1 || retryAfter > int(failedLoginWindow/time.Second) {
			t.Fatalf("Retry-After = %q, want integer in [1, 60]", rec.Header().Get("Retry-After"))
		}

		// Also verify a failed attempt from 257th source doesn't evict any throttled source.
		h.sessions.mu.Lock()
		h.sessions.recordFailedLoginLocked("192.0.2.250", now)
		if len(h.sessions.failedLogins) != maxTrackedSources {
			h.sessions.mu.Unlock()
			t.Fatalf("len(failedLogins) = %d, want %d", len(h.sessions.failedLogins), maxTrackedSources)
		}
		for _, ip := range sources {
			if len(h.sessions.failedLogins[ip]) < maxFailedLogins {
				h.sessions.mu.Unlock()
				t.Fatalf("throttled source %s was evicted or altered", ip)
			}
		}
		h.sessions.mu.Unlock()

		// All 256 original sources stay throttled.
		if rec := postLogin(h, sources[0]+":40000", testToken); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("sources[0] status = %d, want 429", rec.Code)
		}

		// After advancing past failedLoginWindow, both source 257 and original sources recover.
		now = now.Add(failedLoginWindow + time.Second)
		if rec := postLogin(h, source257, testToken); rec.Code != http.StatusOK {
			t.Fatalf("257th source after recovery: status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if rec := postLogin(h, sources[0]+":40000", testToken); rec.Code != http.StatusOK {
			t.Fatalf("sources[0] after recovery: status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
	})
}

func TestReplaceableUIAndAPIOnly(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
	}{
		{"none", nil},
		{"alternate", fstest.MapFS{
			"index.html":   {Data: []byte("Replacement workspace")},
			"api/mock.js":  {Data: []byte("should not be reachable")},
			"private.json": {Data: []byte("private")},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{}
			if tc.files != nil {
				cfg.UI = tc.files
			}
			h := newTestHandler(t, cfg)
			get := func(path string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodGet, testOrigin+path, nil)
				r.Header.Set("Authorization", "Bearer "+testToken)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				assertSecurityHeaders(t, w.Header())
				return w
			}
			home := get("/")
			if tc.files == nil {
				if home.Code != http.StatusNotFound {
					t.Errorf("API-only / = %d", home.Code)
				}
			} else if home.Code != http.StatusOK || home.Body.String() != "Replacement workspace" {
				t.Errorf("unexpected alternate UI: %d %q", home.Code, home.Body)
			}
			for _, path := range []string{"/mark.svg", "/api/mock.js", "/private.json", "/../index.html"} {
				if actual := get(path); actual.Code != http.StatusNotFound {
					t.Errorf("GET %s = %d, want 404", path, actual.Code)
				}
			}
			if project := get("/api/v1/project"); project.Code != http.StatusOK || !strings.Contains(project.Body.String(), testProject.ID) {
				t.Fatalf("project response = %d %s", project.Code, project.Body)
			}
		})
	}
}

func TestSessionMetadataIsIndependentOfCallbacks(t *testing.T) {
	h := newTestHandler(t, Config{OnHeartbeat: func(int) {}})
	r := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/session", strings.NewReader(`{"token":"`+testToken+`"}`))
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	var meta browserSession
	if err := json.Unmarshal(w.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Ephemeral || meta.Capabilities.CanQuit || meta.Capabilities.HeartbeatMS != 0 {
		t.Fatalf("unexpected host behavior: %+v", meta.Capabilities)
	}
	if strings.Contains(w.Body.String(), testToken) {
		t.Fatal("session disclosed bearer credential")
	}
}

func TestOversizedPageReturnsTooLarge(t *testing.T) {
	// The JSON representation of a control character uses six bytes. Keep
	// each body within the per-post limit and exceed the aggregate limit.
	body := strings.Repeat("\x01", 256<<10)
	posts := make([]core.Post, 11)
	for i := range posts {
		posts[i].Body = body
	}
	w := httptest.NewRecorder()
	respond(w, http.StatusOK, core.Result{Posts: posts})
	var problem failure
	if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusRequestEntityTooLarge || problem.Error == nil || problem.Error.Code != core.ErrTooLarge {
		t.Fatalf("oversized result produced status %d, error %v", w.Code, problem.Error)
	}
}

// encoding/json replaces invalid UTF-8 with U+FFFD. Reject it before sending
// the request so hosted and direct writes preserve the same user content.
func TestClientPreservesText(t *testing.T) {
	var requests atomic.Int32
	const text = "协作、é、🌍 and a literal replacement character \uFFFD"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req core.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Body != text {
			t.Errorf("unexpected request body: %q, %v", req.Body, err)
		}
		w.Header().Set(VersionHeader, APIVersion)
		respond(w, http.StatusOK, core.Result{Project: testProject, SchemaVersion: core.SchemaVersion, RequestID: req.RequestID})
	}))
	defer server.Close()
	client, err := NewClient(ClientConfig{Project: testProject, Token: testToken, Origin: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	req := core.Request{Op: core.OpPost, Body: "a\xffb", RequestID: "note-1"}
	_, err = client.Execute(t.Context(), req)
	var ce *core.Error
	if !errors.As(err, &ce) || ce.Code != core.ErrInvalid || ce.RequestID != req.RequestID || requests.Load() != 0 {
		t.Fatalf("malformed text: requests=%d, err=%+v", requests.Load(), ce)
	}
	req.Body = text
	if _, err := client.Execute(t.Context(), req); err != nil || requests.Load() != 1 {
		t.Fatalf("valid UTF-8: requests=%d, err=%v", requests.Load(), err)
	}
}

func TestHistoryNegotiation(t *testing.T) {
	events := []core.Event{{Op: core.OpRespond, Target: "I001", Change: &core.Change{Note: "Earlier"}}}
	h := newTestHandler(t, Config{Executor: &stubExecutor{
		fn: func(_ context.Context, req core.Request) (core.Result, error) {
			result := core.Result{SchemaVersion: core.SchemaVersion, Project: testProject, Total: 2, More: true, Events: events}
			if req.Op == core.OpShow {
				result.Item = &core.Item{ID: "I001"}
			}
			return result, nil
		},
	}})
	for _, op := range []string{core.OpShow, core.OpThread, core.OpCatchup, core.OpHistory} {
		for _, header := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute",
				strings.NewReader(`{"op":"`+op+`","target":"I001","compact":true}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+testToken)
			req.Header.Set(ProjectHeader, testProject.ID)
			req.Header.Set(VersionHeader, APIVersion)
			req.Header.Set(pageInfoHeader, "1")
			if header {
				req.Header.Set(historyHeader, "1")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			var got core.Result
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
				t.Fatalf("unexpected response: %d %s", rec.Code, rec.Body)
			}
			if op == core.OpShow && !header {
				if len(got.Events) != 0 || got.Total != 0 || got.More {
					t.Errorf("legacy show included history: %s", rec.Body)
				}
			} else if op == core.OpThread && !header {
				if len(got.Events) != 0 || got.Total != 2 || !got.More {
					t.Errorf("unexpected legacy thread: %s", rec.Body)
				}
			} else if len(got.Events) != 1 || (got.Events[0].Change != nil) != (header || op == core.OpHistory) {
				t.Errorf("op=%s header=%t response=%s", op, header, rec.Body)
			}
			if events[0].Change == nil {
				t.Fatal("compatibility filter mutated the executor's events")
			}
		}
	}
}

func TestExecuteOptionalPageMetadata(t *testing.T) {
	result := core.Result{
		SchemaVersion: core.SchemaVersion, Project: testProject, Total: 9,
		Offset: 1, NeedsYouTotal: 2, WaitingTotal: 3, ItemTotal: 4,
	}
	h := newTestHandler(t, Config{Executor: &stubExecutor{
		fn: func(context.Context, core.Request) (core.Result, error) {
			return result, nil
		},
	}})
	for _, tc := range []struct {
		name, header, body string
		extended           bool
	}{
		{"original v1", "", `{"op":"brief"}`, false},
		{"page metadata", "1", `{"op":"brief"}`, true},
		{"compact", "", `{"op":"brief","compact":true}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+testToken)
			req.Header.Set(ProjectHeader, testProject.ID)
			req.Header.Set(VersionHeader, APIVersion)
			if tc.header != "" {
				req.Header.Set(pageInfoHeader, tc.header)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			var got map[string]any
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got["total"] != float64(9) {
				t.Fatalf("unexpected response: %d %s", rec.Code, rec.Body)
			}
			for i, name := range []string{"offset", "needs_you_total", "waiting_total", "item_total"} {
				value, sent := got[name]
				if sent != tc.extended || sent && value != float64(i+1) {
					t.Errorf("%s = %v, present = %t", name, value, sent)
				}
			}
		})
	}
}
