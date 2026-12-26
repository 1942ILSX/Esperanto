package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/config/fileconfig"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/access"
	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/filelock"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
	"github.com/1942ILSX/Esperanto/internal/web"
)

type modeSpyConnector struct {
	inner access.Connector
	mu    sync.Mutex
	modes []string
}

func (s *modeSpyConnector) Open(ctx context.Context, ref config.ProjectRef, createIfMissing bool) (access.Session, error) {
	sess, err := s.inner.Open(ctx, ref, createIfMissing)
	if err != nil {
		return sess, err
	}
	s.mu.Lock()
	s.modes = append(s.modes, sess.Mode)
	s.mu.Unlock()
	return sess, nil
}

func (s *modeSpyConnector) lastMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.modes) == 0 {
		return ""
	}
	return s.modes[len(s.modes)-1]
}

func newHybridTestApp(paths config.Paths, stdin io.Reader) (*cli.App, *modeSpyConnector, *bytes.Buffer, *bytes.Buffer) {
	spy := &modeSpyConnector{inner: testConnector(paths)}
	var stdout, stderr bytes.Buffer
	app := cli.NewApp(cli.AppOptions{
		Config:    fileconfig.At(paths),
		Stdin:     stdin,
		Stdout:    &stdout,
		Stderr:    &stderr,
		Connector: spy,
		Lifecycle: testModules().CLIHandlers(nil),
	})
	return app, spy, &stdout, &stderr
}

func mustRunCLIJSON(t *testing.T, paths config.Paths, args ...string) (core.Result, string) {
	t.Helper()
	app, spy, stdout, stderr := newHybridTestApp(paths, nil)
	code := app.Run(context.Background(), args)
	if code != 0 {
		t.Fatalf("cli %v exited %d; stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
	}
	var res core.Result
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("cli %v invalid JSON: %v\nstdout=%s", args, err, stdout.String())
	}
	return res, spy.lastMode()
}

func assertEndpointGoneAndUnlocked(t *testing.T, paths config.Paths, projectName string) {
	t.Helper()
	runDir, err := paths.ProjectRunDir(projectName)
	if err != nil {
		t.Fatalf("ProjectRunDir(%q): %v", projectName, err)
	}
	epPath := filepath.Join(runDir, "endpoint.json")
	if _, err := os.Stat(epPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("endpoint.json still exists or stat failed: %v", err)
	}
	locked, err := filelock.IsLocked(filepath.Join(runDir, "backend.lock"))
	if err != nil || locked {
		t.Fatalf("backend.lock after shutdown: locked=%v err=%v, want (false, nil)", locked, err)
	}
}

func browserLogin(t *testing.T, origin, credential string) string {
	t.Helper()
	body, err := json.Marshal(struct {
		Token string `json:"token"`
	}{Token: credential})
	if err != nil {
		t.Fatalf("marshal login body: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, origin+"/api/v1/session", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new login request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.Header.Set(web.VersionHeader, web.APIVersion)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("login request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("login status = %d, want 200; body=%s", resp.StatusCode, string(raw))
	}
	var sess struct {
		Token string `json:"session_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sess); err != nil {
		t.Fatalf("decode session response: %v", err)
	}
	if sess.Token == "" {
		t.Fatalf("login returned empty session_token")
	}
	return sess.Token
}

func browserSessionRequest(t *testing.T, method, origin, path, sessionToken string) int {
	t.Helper()
	req, err := http.NewRequest(method, origin+path, nil)
	if err != nil {
		t.Fatalf("new %s %s request: %v", method, path, err)
	}
	req.Header.Set("Origin", origin)
	req.Header.Set(web.VersionHeader, web.APIVersion)
	req.Header.Set(web.SessionHeader, sessionToken)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func closedLoopbackOrigin(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	origin := "http://" + ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("ln.Close: %v", err)
	}
	return origin
}

func TestHybridLocalUIReuseAndExit(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}

	postRes, mode := mustRunCLIJSON(t, paths, "--project", "atlas", "--json", "post", "initial local post")
	if mode != "direct" {
		t.Fatalf("initial post mode = %q, want direct", mode)
	}
	if postRes.Post == nil || postRes.Post.ID != "P0001" {
		t.Fatalf("initial post = %+v, want P0001", postRes.Post)
	}

	handle, err := testModules().StartUI(context.Background(), UIOptions{
		Paths:        paths,
		ProjectName:  "atlas",
		Addr:         "127.0.0.1:0",
		StartupGrace: 10 * time.Second,
		TickInterval: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartUI: %v", err)
	}

	replyRes, mode := mustRunCLIJSON(t, paths, "--project", "atlas", "--json", "reply", "P0001", "reply via running ui")
	if mode != "ui-reuse" {
		t.Fatalf("reply mode = %q, want ui-reuse", mode)
	}
	if replyRes.Post == nil || replyRes.Post.ID != "P0002" {
		t.Fatalf("reply post = %+v, want P0002", replyRes.Post)
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := handle.Stop(stopCtx); err != nil {
		t.Fatalf("handle.Stop: %v", err)
	}
	select {
	case <-handle.Done:
	case <-time.After(2 * time.Second):
		t.Fatalf("UI handle.Done did not close after Stop")
	}

	assertEndpointGoneAndUnlocked(t, paths, "atlas")

	showRes, mode := mustRunCLIJSON(t, paths, "--project", "atlas", "--json", "show", "P0001")
	if mode != "direct" {
		t.Fatalf("show after UI exit mode = %q, want direct", mode)
	}
	if showRes.Post == nil || showRes.Post.Replies != 1 {
		t.Fatalf("show P0001 = %+v, want Replies=1", showRes.Post)
	}
	foundP2 := false
	for _, rel := range showRes.Relations {
		if rel.FromID == "P0002" && rel.ToID == "P0001" && rel.Kind == core.RelReply {
			foundP2 = true
			break
		}
	}
	if !foundP2 {
		t.Fatalf("show P0001 relations missing reply P0002 -> P0001: %+v", showRes.Relations)
	}
}

func TestUIReconnectGraceAndCLINonExtension(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	seedLocalProject(t, paths, "atlas")

	handle, err := testModules().StartUI(context.Background(), UIOptions{
		Paths:            paths,
		ProjectName:      "atlas",
		Addr:             "127.0.0.1:0",
		StartupGrace:     1 * time.Second,
		HeartbeatTimeout: 100 * time.Millisecond,
		ReconnectGrace:   120 * time.Millisecond,
		TickInterval:     15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartUI: %v", err)
	}
	t.Cleanup(func() { _ = handle.Stop(context.Background()) })

	sessToken := browserLogin(t, handle.Origin, handle.LoginCode)
	if code := browserSessionRequest(t, http.MethodPost, handle.Origin, "/api/v1/heartbeat", sessToken); code != http.StatusNoContent {
		t.Fatalf("heartbeat status = %d, want 204", code)
	}

	logoutAt := time.Now()
	if code := browserSessionRequest(t, http.MethodDelete, handle.Origin, "/api/v1/session", sessToken); code != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", code)
	}

	conn := testConnector(paths)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	reusedCalls := 0
	deadline := time.After(1500 * time.Millisecond)

loop:
	for {
		select {
		case <-handle.Done:
			break loop
		case <-deadline:
			t.Fatalf("UI stayed alive past reconnect grace (elapsed=%v, reusedCalls=%d); CLI traffic must not extend UI lifetime",
				time.Since(logoutAt), reusedCalls)
		case <-ticker.C:
			sess, err := conn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
			if err != nil {
				continue
			}
			if sess.Mode == "ui-reuse" {
				if _, execErr := sess.Executor.Execute(context.Background(), core.Request{Op: core.OpBrief}); execErr == nil {
					reusedCalls++
				}
			}
			_ = sess.Close()
		}
	}

	elapsed := time.Since(logoutAt)
	if reusedCalls == 0 {
		t.Fatalf("expected at least one CLI ui-reuse brief during reconnect grace window (elapsed=%v)", elapsed)
	}
	if elapsed < 100*time.Millisecond {
		t.Fatalf("UI exited too early after logout: elapsed=%v, want around >=120ms", elapsed)
	}

	assertEndpointGoneAndUnlocked(t, paths, "atlas")

	_, mode := mustRunCLIJSON(t, paths, "--project", "atlas", "--json", "brief")
	if mode != "direct" {
		t.Fatalf("brief after UI reconnect-grace exit mode = %q, want direct", mode)
	}
}

func TestUIQuitAndServeSurvivesBrowserDisconnect(t *testing.T) {
	t.Run("ephemeral UI quits on POST /api/v1/quit", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		handle, err := testModules().StartUI(context.Background(), UIOptions{
			Paths:        paths,
			ProjectName:  "atlas",
			Addr:         "127.0.0.1:0",
			StartupGrace: 10 * time.Second,
			TickInterval: 20 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("StartUI: %v", err)
		}
		t.Cleanup(func() { _ = handle.Stop(context.Background()) })

		sessToken := browserLogin(t, handle.Origin, handle.LoginCode)
		if code := browserSessionRequest(t, http.MethodPost, handle.Origin, "/api/v1/quit", sessToken); code != http.StatusNoContent {
			t.Fatalf("ui /api/v1/quit status = %d, want 204", code)
		}

		select {
		case <-handle.Done:
		case <-time.After(2 * time.Second):
			t.Fatalf("UI did not exit after /api/v1/quit")
		}
		assertEndpointGoneAndUnlocked(t, paths, "atlas")
	})

	t.Run("persistent serve rejects quit and survives browser disconnect", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		handle, err := testModules().StartServe(context.Background(), ServeOptions{
			Paths:       paths,
			ProjectName: "atlas",
			Addr:        "127.0.0.1:0",
		})
		if err != nil {
			t.Fatalf("StartServe: %v", err)
		}
		t.Cleanup(func() { _ = handle.Stop(context.Background()) })

		sessToken := browserLogin(t, handle.Origin, handle.Token)
		if code := browserSessionRequest(t, http.MethodPost, handle.Origin, "/api/v1/heartbeat", sessToken); code != http.StatusNoContent {
			t.Fatalf("serve heartbeat status = %d, want 204", code)
		}
		if code := browserSessionRequest(t, http.MethodPost, handle.Origin, "/api/v1/quit", sessToken); code != http.StatusNotFound {
			t.Fatalf("serve /api/v1/quit status = %d, want 404", code)
		}
		if code := browserSessionRequest(t, http.MethodDelete, handle.Origin, "/api/v1/session", sessToken); code != http.StatusNoContent {
			t.Fatalf("serve logout status = %d, want 204", code)
		}

		time.Sleep(200 * time.Millisecond)

		select {
		case <-handle.Done:
			t.Fatalf("serve exited after browser disconnect")
		default:
		}

		_, mode := mustRunCLIJSON(t, paths, "--project", "atlas", "--json", "brief")
		if mode != "serve-reuse" {
			t.Fatalf("CLI brief after serve browser disconnect mode = %q, want serve-reuse", mode)
		}
	})
}

func TestUIReusesRunningServe(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	proj := seedLocalProject(t, paths, "atlas")

	serveHandle, err := testModules().StartServe(context.Background(), ServeOptions{
		Paths:       paths,
		ProjectName: "atlas",
		Addr:        "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("StartServe: %v", err)
	}
	t.Cleanup(func() { _ = serveHandle.Stop(context.Background()) })

	uiHandle, err := testModules().StartUI(context.Background(), UIOptions{
		Paths:       paths,
		ProjectName: "atlas",
		Addr:        "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("StartUI: %v", err)
	}
	if !uiHandle.ReusedExisting {
		t.Fatalf("uiHandle.ReusedExisting = false, want true")
	}
	if uiHandle.Mode != "serve" || uiHandle.Origin != serveHandle.Origin || uiHandle.Project != proj {
		t.Fatalf("unexpected reused UI handle: %+v (serve origin=%q project=%+v)", uiHandle, serveHandle.Origin, proj)
	}

	if err := uiHandle.Stop(context.Background()); err != nil {
		t.Fatalf("uiHandle.Stop: %v", err)
	}

	select {
	case <-serveHandle.Done:
		t.Fatalf("stopping reused UI handle terminated serve")
	default:
	}

	_, mode := mustRunCLIJSON(t, paths, "--project", "atlas", "--json", "brief")
	if mode != "serve-reuse" {
		t.Fatalf("CLI brief after stopping reused UI handle mode = %q, want serve-reuse", mode)
	}
}

func TestStaleEndpointRecoveryAndLiveLockFailure(t *testing.T) {
	t.Run("unlocked stale endpoint is removed and direct opens cleanly", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		runDir, err := paths.ProjectRunDir("atlas")
		if err != nil {
			t.Fatalf("ProjectRunDir: %v", err)
		}
		epPath := filepath.Join(runDir, "endpoint.json")
		if err := os.MkdirAll(runDir, 0o700); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(epPath, []byte("{bogus-json"), 0o600); err != nil {
			t.Fatalf("WriteFile stale endpoint: %v", err)
		}

		res, mode := mustRunCLIJSON(t, paths, "--project", "atlas", "--json", "brief")
		if mode != "direct" {
			t.Fatalf("mode with stale endpoint = %q, want direct", mode)
		}
		if res.Project.Name != "atlas" {
			t.Fatalf("project name = %q, want atlas", res.Project.Name)
		}
		assertEndpointGoneAndUnlocked(t, paths, "atlas")
	})

	t.Run("live lock with invalid or unreachable endpoint never falls back to sqlite", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		runDir, err := paths.ProjectRunDir("atlas")
		if err != nil {
			t.Fatalf("ProjectRunDir: %v", err)
		}
		lock, acquired, err := filelock.TryAcquire(filepath.Join(runDir, "backend.lock"))
		if err != nil || !acquired {
			t.Fatalf("filelock.TryAcquire: acquired=%v err=%v", acquired, err)
		}

		epPath := filepath.Join(runDir, "endpoint.json")
		conn := testConnector(paths)
		deadOrigin := closedLoopbackOrigin(t)

		cases := []struct {
			name     string
			write    func(t *testing.T)
			wantCode string
		}{
			{
				name:     "missing endpoint",
				write:    func(t *testing.T) { _ = RemoveEndpoint(epPath) },
				wantCode: core.ErrUnavailable,
			},
			{
				name: "corrupt json endpoint",
				write: func(t *testing.T) {
					if err := os.WriteFile(epPath, []byte("{not-json"), 0o600); err != nil {
						t.Fatalf("WriteFile: %v", err)
					}
				},
				wantCode: core.ErrUnavailable,
			},
			{
				name: "wrong project name",
				write: func(t *testing.T) {
					if err := WriteEndpoint(epPath, EndpointInfo{
						Version: web.APIVersion,
						Mode:    "ui",
						Origin:  deadOrigin,
						Project: core.Project{ID: "proj_wrong", Name: "other"},
						Token:   rand.Text(),
					}); err != nil {
						t.Fatalf("WriteEndpoint: %v", err)
					}
				},
				wantCode: core.ErrConflict,
			},
			{
				name: "unreachable loopback endpoint",
				write: func(t *testing.T) {
					if err := WriteEndpoint(epPath, EndpointInfo{
						Version: web.APIVersion,
						Mode:    "ui",
						Origin:  deadOrigin,
						Project: core.Project{ID: "proj_valid", Name: "atlas"},
						Token:   rand.Text(),
					}); err != nil {
						t.Fatalf("WriteEndpoint: %v", err)
					}
				},
				wantCode: core.ErrUnavailable,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tc.write(t)
				_, err := conn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
				assertCoreCode(t, err, tc.wantCode)

				app, _, _, _ := newHybridTestApp(paths, nil)
				if code := app.Run(context.Background(), []string{"--project", "atlas", "post", "must not write directly"}); code == 0 {
					t.Fatalf("CLI post succeeded while backend.lock held with %s", tc.name)
				}
			})
		}

		if err := lock.Release(); err != nil {
			t.Fatalf("lock.Release: %v", err)
		}
		_ = RemoveEndpoint(epPath)

		sess, err := conn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
		if err != nil {
			t.Fatalf("direct Open after releasing lock: %v", err)
		}
		defer sess.Close()
		list, err := sess.Executor.Execute(context.Background(), core.Request{Op: core.OpListPosts})
		if err != nil {
			t.Fatalf("list_posts: %v", err)
		}
		if list.Total != 0 {
			t.Fatalf("found %d posts written during locked failures, want 0", list.Total)
		}
	})
}

type discardResponseWriter struct {
	header http.Header
	status int
}

func (w *discardResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *discardResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return len(p), nil
}

func (w *discardResponseWriter) WriteHeader(code int) {
	w.status = code
}

func TestDroppedResponseIdempotentRetry(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "atlas.db")
	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{
		Name:            "atlas",
		CreateIfMissing: true,
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	origin := "http://" + ln.Addr().String()
	token := rand.Text()

	realHandler, err := web.NewHandler(web.Config{
		Project:   store.Project(),
		Executor:  core.NewService(store),
		Token:     token,
		Principal: "alice",
		Origin:    origin,
	})
	if err != nil {
		_ = ln.Close()
		t.Fatalf("web.NewHandler: %v", err)
	}

	var dropNext atomic.Bool
	dropNext.Store(true)
	var droppedStatus atomic.Int64

	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/execute" && dropNext.CompareAndSwap(true, false) {
			dw := &discardResponseWriter{}
			realHandler.ServeHTTP(dw, r)
			droppedStatus.Store(int64(dw.status))

			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter does not implement http.Hijacker")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		realHandler.ServeHTTP(w, r)
	})

	ts := &httptest.Server{
		Listener: ln,
		Config:   &http.Server{Handler: proxy},
	}
	ts.Start()
	t.Cleanup(ts.Close)

	client, err := web.NewClient(web.ClientConfig{
		Origin:  origin,
		Token:   token,
		Project: store.Project(),
		HTTPClient: &http.Client{
			Timeout:   10 * time.Second,
			Transport: &http.Transport{DisableKeepAlives: true},
		},
	})
	if err != nil {
		t.Fatalf("web.NewClient: %v", err)
	}

	req := core.Request{
		Op:        core.OpPost,
		Actor:     "alice",
		Body:      "commit once even when response drops",
		RequestID: "req-drop-001",
	}

	_, err = client.Execute(context.Background(), req)
	var ce *core.Error
	if !errors.As(err, &ce) || ce == nil {
		t.Fatalf("first Execute error = %T (%v), want *core.Error(unavailable)", err, err)
	}
	if ce.Code != core.ErrUnavailable {
		t.Fatalf("first Execute code = %q, want %q", ce.Code, core.ErrUnavailable)
	}
	if ce.RequestID != req.RequestID {
		t.Fatalf("first Execute RequestID = %q, want %q", ce.RequestID, req.RequestID)
	}
	if droppedStatus.Load() != http.StatusOK {
		t.Fatalf("handler status before drop = %d, want 200 (mutation must have committed)", droppedStatus.Load())
	}

	retryRes, err := client.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("retry Execute failed: %v", err)
	}
	if !retryRes.Replayed {
		t.Fatalf("retry Replayed = false, want true")
	}
	if retryRes.Post == nil || retryRes.Post.ID != "P0001" {
		t.Fatalf("retry Post = %+v, want P0001", retryRes.Post)
	}

	listRes, err := client.Execute(context.Background(), core.Request{Op: core.OpListPosts})
	if err != nil {
		t.Fatalf("list_posts: %v", err)
	}
	if listRes.Total != 1 || len(listRes.Posts) != 1 {
		t.Fatalf("list_posts after retry: total=%d len=%d, want 1", listRes.Total, len(listRes.Posts))
	}
}

func TestRemoteFailureNeverCreatesLocalCopy(t *testing.T) {
	hostPaths := config.Paths{Home: t.TempDir()}
	seedLocalProject(t, hostPaths, "atlas")

	handle, err := testModules().StartServe(context.Background(), ServeOptions{
		Paths:       hostPaths,
		ProjectName: "atlas",
		Addr:        "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("StartServe: %v", err)
	}
	t.Cleanup(func() { _ = handle.Stop(context.Background()) })

	deadOrigin := closedLoopbackOrigin(t)
	clientPaths := config.Paths{Home: t.TempDir()}
	if err := fileconfig.SaveConfig(fileconfig.ConfigFile(clientPaths.Home), fileconfig.Config{
		Version: 1,
		Servers: map[string]config.ServerConfig{
			"badtok": {Name: "badtok", URL: handle.Origin, Token: rand.Text()},
			"lab":    {Name: "lab", URL: handle.Origin, Token: handle.Token},
			"dead":   {Name: "dead", URL: deadOrigin, Token: rand.Text()},
		},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	cases := []struct {
		name     string
		args     []string
		wantExit int
	}{
		{name: "missing alias read", args: []string{"--project", "ghost/atlas", "brief"}, wantExit: 6},
		{name: "missing alias write", args: []string{"--project", "ghost/atlas", "post", "no local copy"}, wantExit: 6},
		{name: "bad token read", args: []string{"--project", "badtok/atlas", "brief"}, wantExit: 5},
		{name: "bad token write", args: []string{"--project", "badtok/atlas", "post", "no local copy"}, wantExit: 5},
		{name: "stopped server read", args: []string{"--project", "dead/atlas", "brief"}, wantExit: 6},
		{name: "stopped server write", args: []string{"--project", "dead/atlas", "post", "no local copy"}, wantExit: 6},
		{name: "mismatched project read", args: []string{"--project", "lab/other", "brief"}, wantExit: 4},
		{name: "mismatched project write", args: []string{"--project", "lab/other", "post", "no local copy"}, wantExit: 4},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, _, stdout, stderr := newHybridTestApp(clientPaths, nil)
			code := app.Run(context.Background(), tc.args)
			if code == 0 {
				t.Fatalf("cli %v unexpectedly succeeded; stdout=%s", tc.args, stdout.String())
			}
			if code != tc.wantExit {
				t.Fatalf("cli %v exit = %d, want %d; stderr=%s", tc.args, code, tc.wantExit, stderr.String())
			}
		})
	}

	for _, name := range []string{"atlas", "other"} {
		dir := filepath.Join(clientPaths.Home, "projects", name)
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("remote failure created local project dir %q: err=%v", dir, err)
		}
	}
	projects, err := (sqlite.Backend{}).List(t.Context(), clientPaths.Home)
	if err != nil || len(projects) != 0 {
		t.Fatalf("client local projects = (%v, %v), want empty", projects, err)
	}
}

func TestEndToEndConnectAndRemoteCLI(t *testing.T) {
	hostPaths := config.Paths{Home: t.TempDir()}
	clientPaths := config.Paths{Home: t.TempDir()}

	// Host creates project atlas with P0001.
	hostPost, mode := mustRunCLIJSON(t, hostPaths, "--project", "atlas", "--json", "post", "中文短词搜索基准提案")
	if mode != "direct" {
		t.Fatalf("host initial post mode = %q, want direct", mode)
	}
	if hostPost.Post == nil || hostPost.Post.ID != "P0001" {
		t.Fatalf("host initial post = %+v, want P0001", hostPost.Post)
	}

	handle, err := testModules().StartServe(context.Background(), ServeOptions{
		Paths:       hostPaths,
		ProjectName: "atlas",
		Addr:        "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("StartServe: %v", err)
	}
	t.Cleanup(func() { _ = handle.Stop(context.Background()) })

	// Client connects using --token-stdin.
	connectApp, _, connectOut, connectErr := newHybridTestApp(clientPaths, strings.NewReader(handle.Token+"\n"))
	if code := connectApp.Run(context.Background(), []string{"connect", "lab", handle.Origin, "--token-stdin", "--json"}); code != 0 {
		t.Fatalf("client connect exited %d; stdout=%s stderr=%s", code, connectOut.String(), connectErr.String())
	}
	if strings.Contains(connectOut.String(), handle.Token) {
		t.Fatalf("client connect echoed token in stdout")
	}

	// Client brief, reply P0002, ask I001.
	clientBrief1, mode := mustRunCLIJSON(t, clientPaths, "--project", "lab/atlas", "--json", "brief")
	if mode != "remote" || clientBrief1.Project.ID != handle.Project.ID {
		t.Fatalf("client brief: mode=%q project=%+v (want remote, %+v)", mode, clientBrief1.Project, handle.Project)
	}

	clientReply, mode := mustRunCLIJSON(t, clientPaths, "--project", "lab/atlas", "--json", "reply", "P0001", "能补一组英文缩写的结果吗？")
	if mode != "remote" || clientReply.Post == nil || clientReply.Post.ID != "P0002" {
		t.Fatalf("client reply: mode=%q post=%+v", mode, clientReply.Post)
	}

	clientAsk, mode := mustRunCLIJSON(t, clientPaths, "--project", "lab/atlas", "--json", "ask", "P0002", "--to", "host-agent", "核对")
	if mode != "remote" || clientAsk.Item == nil || clientAsk.Item.ID != "I001" {
		t.Fatalf("client ask: mode=%q item=%+v", mode, clientAsk.Item)
	}

	// A remote reader and a local CLI reusing this host see the same pages.
	for _, tc := range []struct {
		paths     config.Paths
		ref, mode string
	}{{clientPaths, "lab/atlas", "remote"}, {hostPaths, "atlas", "serve-reuse"}} {
		posts, mode := mustRunCLIJSON(t, tc.paths, "-p", tc.ref, "posts", "--offset", "1", "--limit", "1", "--json")
		if mode != tc.mode || posts.More || posts.Total != 2 || len(posts.Posts) != 1 || posts.Posts[0].ID != "P0001" {
			t.Fatalf("posts via %s: mode=%s, total=%d, posts=%+v", tc.ref, mode, posts.Total, posts.Posts)
		}
		reviews, mode := mustRunCLIJSON(t, tc.paths, "-p", tc.ref, "reviews", "--to", "host-agent", "--filter", "open", "--json")
		if mode != tc.mode || reviews.Total != 1 || len(reviews.Items) != 1 || reviews.Items[0].ID != "I001" {
			t.Fatalf("reviews via %s: mode=%s, items=%+v", tc.ref, mode, reviews.Items)
		}
	}

	// Host alternates: thread P0001, add evidence P0003, respond, verify, resolve.
	hostThread, mode := mustRunCLIJSON(t, hostPaths, "--project", "atlas", "--json", "thread", "P0001")
	if mode != "serve-reuse" {
		t.Fatalf("host thread mode = %q, want serve-reuse", mode)
	}
	if hostThread.Post == nil || hostThread.Post.ID != "P0001" {
		t.Fatalf("host thread root post = %+v, want P0001", hostThread.Post)
	}
	seenP2 := false
	for _, p := range hostThread.Posts {
		if p.ID == "P0002" {
			seenP2 = true
			break
		}
	}
	if !seenP2 {
		t.Fatalf("host thread posts missing P0002: %+v", hostThread.Posts)
	}
	seenI1 := false
	for _, it := range hostThread.Items {
		if it.ID == "I001" {
			seenI1 = true
			break
		}
	}
	if !seenI1 {
		t.Fatalf("host thread items missing I001: %+v", hostThread.Items)
	}

	hostEvidence, mode := mustRunCLIJSON(t, hostPaths, "--project", "atlas", "--json", "reply", "P0002", "--kind", core.KindEvidence, "英文缩写补测精确度 100%")
	if mode != "serve-reuse" || hostEvidence.Post == nil || hostEvidence.Post.ID != "P0003" {
		t.Fatalf("host evidence reply: mode=%q post=%+v", mode, hostEvidence.Post)
	}

	hostResp, mode := mustRunCLIJSON(t, hostPaths, "--project", "atlas", "--json", "respond", "I001", "--post", "P0003", "--note", "已补充基准结果")
	if mode != "serve-reuse" || hostResp.Item == nil || hostResp.Item.Status != core.StatusResponded {
		t.Fatalf("host respond: mode=%q item=%+v", mode, hostResp.Item)
	}

	hostVerify, mode := mustRunCLIJSON(t, hostPaths, "--project", "atlas", "--json", "verify", "I001", "--evidence", "P0003", "--note", "核对一致")
	if mode != "serve-reuse" || hostVerify.Item == nil || !hostVerify.Item.Verified || hostVerify.Item.Status == core.StatusResolved {
		t.Fatalf("host verify: mode=%q item=%+v", mode, hostVerify.Item)
	}

	hostResolve, mode := mustRunCLIJSON(t, hostPaths, "--project", "atlas", "--json", "resolve", "I001", "--disposition", core.DispositionAccept, "--note", "同意结案")
	if mode != "serve-reuse" || hostResolve.Item == nil || hostResolve.Item.Status != core.StatusResolved || hostResolve.Item.Disposition != core.DispositionAccept {
		t.Fatalf("host resolve: mode=%q item=%+v", mode, hostResolve.Item)
	}

	// Both sides must agree on Project.ID, P0001, I001, and Latest event sequence.
	clientShowI1, _ := mustRunCLIJSON(t, clientPaths, "--project", "lab/atlas", "--json", "show", "I001")
	hostShowI1, _ := mustRunCLIJSON(t, hostPaths, "--project", "atlas", "--json", "show", "I001")
	if clientShowI1.Project != hostShowI1.Project || clientShowI1.Project.ID != handle.Project.ID {
		t.Fatalf("project mismatch: client=%+v host=%+v serve=%+v", clientShowI1.Project, hostShowI1.Project, handle.Project)
	}
	if clientShowI1.Item == nil || hostShowI1.Item == nil {
		t.Fatalf("missing item I001: client=%+v host=%+v", clientShowI1.Item, hostShowI1.Item)
	}
	if clientShowI1.Item.Status != hostShowI1.Item.Status ||
		clientShowI1.Item.Verified != hostShowI1.Item.Verified ||
		clientShowI1.Item.Disposition != hostShowI1.Item.Disposition ||
		clientShowI1.Item.ResponseID != hostShowI1.Item.ResponseID ||
		clientShowI1.Item.EvidenceID != hostShowI1.Item.EvidenceID ||
		clientShowI1.Item.Version != hostShowI1.Item.Version {
		t.Fatalf("I001 mismatch:\nclient=%+v\nhost=%+v", clientShowI1.Item, hostShowI1.Item)
	}

	clientShowP1, _ := mustRunCLIJSON(t, clientPaths, "--project", "lab/atlas", "--json", "show", "P0001")
	hostShowP1, _ := mustRunCLIJSON(t, hostPaths, "--project", "atlas", "--json", "show", "P0001")
	if clientShowP1.Post == nil || hostShowP1.Post == nil ||
		clientShowP1.Post.ID != hostShowP1.Post.ID ||
		clientShowP1.Post.Body != hostShowP1.Post.Body ||
		clientShowP1.Post.Replies != hostShowP1.Post.Replies ||
		clientShowP1.Latest != hostShowP1.Latest {
		t.Fatalf("P0001/Latest mismatch:\nclient=%+v (latest=%d)\nhost=%+v (latest=%d)",
			clientShowP1.Post, clientShowP1.Latest, hostShowP1.Post, hostShowP1.Latest)
	}

	// Client projects directory must remain absent or completely empty.
	entries, err := os.ReadDir(filepath.Join(clientPaths.Home, "projects"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadDir(client projects): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("client projects directory is not empty: %v", entries)
	}
}
