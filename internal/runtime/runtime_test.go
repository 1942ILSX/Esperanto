package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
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

func seedLocalProject(t *testing.T, paths config.Paths, name string) core.Project {
	t.Helper()
	dbPath, err := sqlite.ProjectDB(paths.Home, name)
	if err != nil {
		t.Fatalf("ProjectDB(%q): %v", name, err)
	}
	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{
		Name:            name,
		CreateIfMissing: true,
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer store.Close()
	return store.Project()
}

func assertCoreCode(t *testing.T, err error, want string) {
	t.Helper()
	var ce *core.Error
	if !errors.As(err, &ce) || ce == nil {
		t.Fatalf("expected *core.Error(%q), got %T: %v", want, err, err)
	}
	if ce.Code != want {
		t.Fatalf("core.Error.Code = %q, want %q (message: %s)", ce.Code, want, ce.Message)
	}
}

func TestFileLockLifecycle(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "never-created", "backend.lock")

	locked, err := filelock.IsLocked(missing)
	if err != nil || locked {
		t.Fatalf("filelock.IsLocked(missing) = (%v, %v), want (false, nil)", locked, err)
	}
	if _, err := os.Stat(filepath.Dir(missing)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("filelock.IsLocked created directory: err=%v", err)
	}

	lockPath := filepath.Join(dir, "run", "backend.lock")
	lock, ok, err := filelock.TryAcquire(lockPath)
	if err != nil || !ok || lock == nil {
		t.Fatalf("filelock.TryAcquire = (%v, %v, %v), want acquired", lock, ok, err)
	}

	if other, ok2, err2 := filelock.TryAcquire(lockPath); err2 != nil || ok2 || other != nil {
		t.Fatalf("contended filelock.TryAcquire = (%v, %v, %v), want (nil, false, nil)", other, ok2, err2)
	}

	if locked, err = filelock.IsLocked(lockPath); err != nil || !locked {
		t.Fatalf("filelock.IsLocked(held) = (%v, %v), want (true, nil)", locked, err)
	}

	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("second Release: %v", err)
	}

	if locked, err = filelock.IsLocked(lockPath); err != nil || locked {
		t.Fatalf("filelock.IsLocked(released) = (%v, %v), want (false, nil)", locked, err)
	}
}

func TestEndpointAtomicAndRedaction(t *testing.T) {
	dir := t.TempDir()
	epPath := filepath.Join(dir, "run", "endpoint.json")
	want := EndpointInfo{
		Version:   web.APIVersion,
		Mode:      "ui",
		Origin:    "http://127.0.0.1:4321",
		Project:   core.Project{ID: "proj_abc123", Name: "atlas"},
		Token:     "secret-token-value",
		PID:       os.Getpid(),
		StartedAt: "2026-01-01T00:00:00Z",
	}

	if strings.Contains(want.String(), want.Token) || strings.Contains(want.GoString(), want.Token) {
		t.Fatalf("EndpointInfo string formatting leaked token")
	}

	if err := WriteEndpoint(epPath, want); err != nil {
		t.Fatalf("WriteEndpoint: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(epPath)
		if err != nil {
			t.Fatalf("stat endpoint: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("endpoint mode = %o, want 0600", info.Mode().Perm())
		}
	}

	got, err := ReadEndpoint(epPath)
	if err != nil {
		t.Fatalf("ReadEndpoint: %v", err)
	}
	if got != want {
		t.Fatalf("ReadEndpoint mismatch: got %+v want %+v", got, want)
	}

	if err := RemoveEndpoint(epPath); err != nil {
		t.Fatalf("RemoveEndpoint: %v", err)
	}
	if err := RemoveEndpoint(epPath); err != nil {
		t.Fatalf("RemoveEndpoint(missing): %v", err)
	}
}

func TestHybridConnectorLockedRefusesFallback(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	seedLocalProject(t, paths, "atlas")

	runDir, err := paths.ProjectRunDir("atlas")
	if err != nil {
		t.Fatalf("ProjectRunDir: %v", err)
	}
	lock, ok, err := filelock.TryAcquire(filepath.Join(runDir, "backend.lock"))
	if err != nil || !ok {
		t.Fatalf("filelock.TryAcquire: ok=%v err=%v", ok, err)
	}
	defer lock.Release()

	conn := testConnector(paths)
	_, err = conn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
	assertCoreCode(t, err, core.ErrUnavailable)

	// Corrupt/mismatched endpoint while locked must still fail explicitly.
	epPath := filepath.Join(runDir, "endpoint.json")
	if err := WriteEndpoint(epPath, EndpointInfo{
		Version: "999",
		Mode:    "ui",
		Origin:  "http://127.0.0.1:9",
		Project: core.Project{ID: "proj_1", Name: "atlas"},
		Token:   "tok123",
	}); err != nil {
		t.Fatalf("WriteEndpoint: %v", err)
	}
	_, err = conn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
	assertCoreCode(t, err, core.ErrConflict)
}

func TestStartUIWatchdogAndReuse(t *testing.T) {
	t.Run("startup grace ignores bearer CLI calls and cleans up", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		proj := seedLocalProject(t, paths, "atlas")

		h, err := testModules().StartUI(context.Background(), UIOptions{
			Paths:            paths,
			ProjectName:      "atlas",
			Addr:             "127.0.0.1:0",
			StartupGrace:     250 * time.Millisecond,
			HeartbeatTimeout: 200 * time.Millisecond,
			ReconnectGrace:   100 * time.Millisecond,
			TickInterval:     25 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("StartUI: %v", err)
		}

		// CLI reuses the live UI backend.
		conn := testConnector(paths)
		sess, err := conn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
		if err != nil {
			t.Fatalf("HybridConnector.Open: %v", err)
		}
		if sess.Mode != "ui-reuse" {
			t.Fatalf("session mode = %q, want ui-reuse", sess.Mode)
		}
		if _, err := sess.Executor.Execute(context.Background(), core.Request{Op: core.OpBrief}); err != nil {
			t.Fatalf("CLI execute via UI: %v", err)
		}
		_ = sess.Close()

		// Second StartUI attaches without owning lifecycle.
		h2, err := testModules().StartUI(context.Background(), UIOptions{Paths: paths, ProjectName: "atlas"})
		if err != nil {
			t.Fatalf("second StartUI: %v", err)
		}
		if !h2.ReusedExisting || h2.Project != proj || h2.Origin != h.Origin {
			t.Fatalf("unexpected reused handle: %+v", h2)
		}
		if err := h2.Stop(context.Background()); err != nil {
			t.Fatalf("Stop reused handle: %v", err)
		}

		select {
		case <-h.Done:
		case <-time.After(2 * time.Second):
			t.Fatalf("UI did not exit after startup grace despite only CLI bearer traffic")
		}

		runDir, _ := paths.ProjectRunDir("atlas")
		if _, err := os.Stat(filepath.Join(runDir, "endpoint.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("endpoint.json was not removed on UI shutdown: %v", err)
		}
		if locked, err := filelock.IsLocked(filepath.Join(runDir, "backend.lock")); err != nil || locked {
			t.Fatalf("backend.lock still held after shutdown: locked=%v err=%v", locked, err)
		}
	})

	t.Run("quit endpoint shuts down cleanly", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		h, err := testModules().StartUI(context.Background(), UIOptions{
			Paths:        paths,
			ProjectName:  "atlas",
			StartupGrace: 10 * time.Second,
			TickInterval: 25 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("StartUI: %v", err)
		}

		loginBody := `{"token":"` + h.LoginCode + `"}`
		req, _ := http.NewRequest(http.MethodPost, h.Origin+"/api/v1/session", strings.NewReader(loginBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", h.Origin)
		req.Header.Set(web.VersionHeader, web.APIVersion)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("session login: %v", err)
		}
		var s struct {
			Token string `json:"session_token"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
			t.Fatalf("decode session: %v", err)
		}
		_ = resp.Body.Close()

		qReq, _ := http.NewRequest(http.MethodPost, h.Origin+"/api/v1/quit", nil)
		qReq.Header.Set("Origin", h.Origin)
		qReq.Header.Set(web.VersionHeader, web.APIVersion)
		qReq.Header.Set(web.SessionHeader, s.Token)
		qResp, err := http.DefaultClient.Do(qReq)
		if err != nil {
			t.Fatalf("quit request: %v", err)
		}
		_ = qResp.Body.Close()
		if qResp.StatusCode != http.StatusNoContent {
			t.Fatalf("quit status = %d, want 204", qResp.StatusCode)
		}

		select {
		case <-h.Done:
		case <-time.After(2 * time.Second):
			t.Fatalf("UI did not exit after /api/v1/quit")
		}
	})

	t.Run("rejects non-loopback addr", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		_, err := testModules().StartUI(context.Background(), UIOptions{
			Paths:       paths,
			ProjectName: "atlas",
			Addr:        "0.0.0.0:0",
		})
		assertCoreCode(t, err, core.ErrInvalid)
	})
}

func TestStartServeAndConnect(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	proj := seedLocalProject(t, paths, "atlas")

	// Non-loopback without HTTPS origin is rejected.
	_, err := testModules().StartServe(context.Background(), ServeOptions{
		Paths:       paths,
		ProjectName: "atlas",
		Addr:        "0.0.0.0:0",
	})
	assertCoreCode(t, err, core.ErrInvalid)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h, err := testModules().StartServe(ctx, ServeOptions{
		Paths:       paths,
		ProjectName: "atlas",
		Addr:        "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("StartServe: %v", err)
	}
	defer func() { _ = h.Stop(context.Background()) }()

	// Second serve conflicts.
	_, err = testModules().StartServe(ctx, ServeOptions{
		Paths:       paths,
		ProjectName: "atlas",
		Addr:        "127.0.0.1:0",
	})
	assertCoreCode(t, err, core.ErrConflict)

	// /api/v1/quit returns 404 on serve.
	qReq, _ := http.NewRequest(http.MethodPost, h.Origin+"/api/v1/quit", nil)
	qReq.Header.Set("Origin", h.Origin)
	qReq.Header.Set(web.VersionHeader, web.APIVersion)
	qResp, err := http.DefaultClient.Do(qReq)
	if err != nil {
		t.Fatalf("quit probe: %v", err)
	}
	_ = qResp.Body.Close()
	if qResp.StatusCode != http.StatusNotFound {
		t.Fatalf("serve /api/v1/quit status = %d, want 404", qResp.StatusCode)
	}

	// Local CLI reuses serve.
	conn := testConnector(paths)
	sess, err := conn.Open(ctx, config.ProjectRef{Name: "atlas"}, false)
	if err != nil {
		t.Fatalf("HybridConnector local serve reuse: %v", err)
	}
	if sess.Mode != "serve-reuse" {
		t.Fatalf("session mode = %q, want serve-reuse", sess.Mode)
	}

	// Connect rejects bad token without creating config.json.
	clientPaths := config.Paths{Home: t.TempDir()}
	_, err = Connect(ctx, fileconfig.At(clientPaths), "lab", h.Origin, "wrong-token")
	assertCoreCode(t, err, core.ErrUnauthorized)
	if _, statErr := os.Stat(fileconfig.ConfigFile(clientPaths.Home)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("failed Connect modified config.json: err=%v", statErr)
	}

	// Connect succeeds with valid token and saves normalized config.
	gotProj, err := Connect(ctx, fileconfig.At(clientPaths), "lab", h.Origin+"/", h.Token)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if gotProj != proj {
		t.Fatalf("Connect project = %+v, want %+v", gotProj, proj)
	}

	// Remote HybridConnector connects and executes over HTTP.
	remoteConn := testConnector(clientPaths)
	rSess, err := remoteConn.Open(ctx, config.ProjectRef{Server: "lab", Name: "atlas"}, false)
	if err != nil {
		t.Fatalf("remote Open: %v", err)
	}
	if rSess.Mode != "remote" {
		t.Fatalf("remote mode = %q, want remote", rSess.Mode)
	}
	res, err := rSess.Executor.Execute(ctx, core.Request{Op: core.OpPost, Body: "from remote"})
	if err != nil || res.Post == nil {
		t.Fatalf("remote post: res=%+v err=%v", res, err)
	}

	// Remote name mismatch fails with conflict.
	_, err = remoteConn.Open(ctx, config.ProjectRef{Server: "lab", Name: "other"}, false)
	assertCoreCode(t, err, core.ErrConflict)

	// Cancelling context stops serve cleanly.
	cancel()
	select {
	case <-h.Done:
	case <-time.After(2 * time.Second):
		t.Fatalf("serve did not shut down after context cancellation")
	}
}

func TestCLIHandlersRemoteUIAndTokenStdin(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(web.VersionHeader, web.APIVersion)
		if r.Header.Get("Authorization") != "Bearer valid-secret-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"bad token"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"proj_remote1","name":"atlas"}`))
	}))
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	var openedURL string
	app := cli.NewApp(cli.AppOptions{
		Config: fileconfig.At(paths),
		Stdin:  strings.NewReader("valid-secret-tok\n"),
		Stdout: &stdout,
		Stderr: &stderr,
		Lifecycle: testModules().CLIHandlers(func(u string) error {
			openedURL = u
			return nil
		}),
	})

	if code := app.Run(context.Background(), []string{"connect", "lab", ts.URL, "--token-stdin", "--json"}); code != 0 {
		t.Fatalf("connect exited %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), "valid-secret-tok") {
		t.Fatalf("connect echoed token in stdout: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"--project", "lab/atlas", "ui", "--json"}); code != 0 {
		t.Fatalf("remote ui exited %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if openedURL != ts.URL {
		t.Fatalf("openedURL = %q, want %q", openedURL, ts.URL)
	}
	if strings.Contains(stdout.String(), "valid-secret-tok") {
		t.Fatalf("remote ui leaked token in stdout: %s", stdout.String())
	}

	// Oversized token-stdin is rejected.
	stdout.Reset()
	stderr.Reset()
	bigApp := cli.NewApp(cli.AppOptions{
		Config:    fileconfig.At(paths),
		Stdin:     strings.NewReader(strings.Repeat("a", 1025)),
		Stdout:    &stdout,
		Stderr:    &stderr,
		Lifecycle: testModules().CLIHandlers(nil),
	})
	if code := bigApp.Run(context.Background(), []string{"connect", "lab2", ts.URL, "--token-stdin"}); code != 2 {
		t.Fatalf("oversized token-stdin exited %d, want 2; stderr=%s", code, stderr.String())
	}
}

func TestConcurrentDirectAndIsLockedShared(t *testing.T) {
	t.Run("no lock file leaves run dir untouched", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		runDir, _ := paths.ProjectRunDir("atlas")
		runConcurrentDirect(t, paths, 8)
		if _, err := os.Stat(runDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected runDir %q not to exist, err=%v", runDir, err)
		}
	})

	t.Run("existing unlocked lock file without endpoint allows concurrent direct opens", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		runDir, _ := paths.ProjectRunDir("atlas")
		lockPath := filepath.Join(runDir, "backend.lock")
		l, ok, err := filelock.TryAcquire(lockPath)
		if err != nil || !ok {
			t.Fatalf("filelock.TryAcquire: ok=%v err=%v", ok, err)
		}
		_ = l.Release()

		runConcurrentDirect(t, paths, 8)
	})

	t.Run("existing unlocked lock file with stale endpoint cleans up safely under concurrency", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		runDir, _ := paths.ProjectRunDir("atlas")
		lockPath := filepath.Join(runDir, "backend.lock")
		epPath := filepath.Join(runDir, "endpoint.json")
		l, ok, err := filelock.TryAcquire(lockPath)
		if err != nil || !ok {
			t.Fatalf("filelock.TryAcquire: ok=%v err=%v", ok, err)
		}
		_ = l.Release()

		if err := WriteEndpoint(epPath, EndpointInfo{
			Version: web.APIVersion,
			Mode:    "ui",
			Origin:  "http://127.0.0.1:1",
			Project: core.Project{ID: "proj_stale", Name: "atlas"},
			Token:   "stale-tok",
		}); err != nil {
			t.Fatalf("WriteEndpoint: %v", err)
		}

		runConcurrentDirect(t, paths, 8)
		if _, err := os.Stat(epPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected stale endpoint.json to be removed, err=%v", err)
		}
	})
}

func runConcurrentDirect(t *testing.T, paths config.Paths, workers int) {
	t.Helper()
	conn := testConnector(paths)
	errs := make(chan error, workers)
	modes := make(chan string, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			sess, err := conn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
			if err != nil {
				errs <- err
				return
			}
			modes <- sess.Mode
			if err := sess.Close(); err != nil {
				errs <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	close(modes)

	for err := range errs {
		t.Fatalf("concurrent Open failed: %v", err)
	}
	count := 0
	for mode := range modes {
		count++
		if mode != "direct" {
			t.Fatalf("concurrent Open mode = %q, want direct", mode)
		}
	}
	if count != workers {
		t.Fatalf("completed opens = %d, want %d", count, workers)
	}
}

func TestConnectRunningBackendRejectsNonLoopback(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	proj := seedLocalProject(t, paths, "atlas")

	runDir, err := paths.ProjectRunDir("atlas")
	if err != nil {
		t.Fatalf("ProjectRunDir: %v", err)
	}
	lock, ok, err := filelock.TryAcquire(filepath.Join(runDir, "backend.lock"))
	if err != nil || !ok {
		t.Fatalf("filelock.TryAcquire: ok=%v err=%v", ok, err)
	}
	defer lock.Release()

	epPath := filepath.Join(runDir, "endpoint.json")
	conn := testConnector(paths)
	for _, badOrigin := range []string{
		"https://example.com",
		"http://example.com",
		"http://192.0.2.1:8765",
	} {
		if err := WriteEndpoint(epPath, EndpointInfo{
			Version: web.APIVersion,
			Mode:    "serve",
			Origin:  badOrigin,
			Project: proj,
			Token:   "secret-tok",
		}); err != nil {
			t.Fatalf("WriteEndpoint(%q): %v", badOrigin, err)
		}
		_, err := conn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
		assertCoreCode(t, err, core.ErrUnavailable)
	}
}

func TestStartServeDualListenerHostRestriction(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	seedLocalProject(t, paths, "atlas")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h, err := testModules().StartServe(ctx, ServeOptions{
		Paths:        paths,
		ProjectName:  "atlas",
		Addr:         "127.0.0.1:0",
		PublicOrigin: "https://board.example.org",
	})
	if err != nil {
		t.Fatalf("StartServe: %v", err)
	}
	defer func() { _ = h.Stop(context.Background()) }()

	if h.Origin != "https://board.example.org" || h.LocalOrigin == "" {
		t.Fatalf("unexpected origins: origin=%q local=%q", h.Origin, h.LocalOrigin)
	}

	// Host CLI connects over LocalOrigin seamlessly.
	conn := testConnector(paths)
	sess, err := conn.Open(ctx, config.ProjectRef{Name: "atlas"}, false)
	if err != nil {
		t.Fatalf("HybridConnector.Open: %v", err)
	}
	if sess.Mode != "serve-reuse" {
		t.Fatalf("session mode = %q, want serve-reuse", sess.Mode)
	}
	if _, err := sess.Executor.Execute(ctx, core.Request{Op: core.OpBrief}); err != nil {
		t.Fatalf("Execute via serve-reuse: %v", err)
	}

	// Wrong Host header on localLn is rejected with 403.
	badReq, _ := http.NewRequest(http.MethodGet, h.LocalOrigin+"/api/v1/project", nil)
	badReq.Host = "board.example.org"
	badReq.Header.Set("Authorization", "Bearer "+h.Token)
	badReq.Header.Set(web.VersionHeader, web.APIVersion)
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("wrong host probe: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("localLn with public Host status = %d, want 403", badResp.StatusCode)
	}

	// Public host guard rejects mismatched loopback Host.
	guard := requireHostHandler("board.example.org", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rr := httptest.NewRecorder()
	wrongPublicReq := httptest.NewRequest(http.MethodGet, "https://board.example.org/api/v1/project", nil)
	wrongPublicReq.Host = "127.0.0.1:8765"
	guard.ServeHTTP(rr, wrongPublicReq)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("requireHostHandler wrong host status = %d, want 403", rr.Code)
	}
	rrOK := httptest.NewRecorder()
	okPublicReq := httptest.NewRequest(http.MethodGet, "https://board.example.org/api/v1/project", nil)
	okPublicReq.Host = "BOARD.EXAMPLE.ORG"
	guard.ServeHTTP(rrOK, okPublicReq)
	if rrOK.Code != http.StatusOK {
		t.Fatalf("requireHostHandler valid host status = %d, want 200", rrOK.Code)
	}
}

func TestConcurrentConnectPreservesAllAliases(t *testing.T) {
	type target struct {
		alias string
		token string
		proj  core.Project
		srv   *httptest.Server
	}

	const count = 4
	targets := make([]target, count)
	for i := range count {
		alias := fmt.Sprintf("s%d", i+1)
		token := fmt.Sprintf("tok-concurrent-%d", i+1)
		proj := core.Project{
			ID:   fmt.Sprintf("proj_concurrent_%d", i+1),
			Name: fmt.Sprintf("project-%d", i+1),
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(web.VersionHeader, web.APIVersion)
			if r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"bad token"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(proj)
		}))
		t.Cleanup(srv.Close)
		targets[i] = target{alias: alias, token: token, proj: proj, srv: srv}
	}

	paths := config.Paths{Home: t.TempDir()}
	start := make(chan struct{})
	errs := make(chan error, count)
	var wg sync.WaitGroup
	for _, tgt := range targets {
		wg.Add(1)
		go func(tgt target) {
			defer wg.Done()
			<-start
			got, err := Connect(context.Background(), fileconfig.At(paths), tgt.alias, tgt.srv.URL, tgt.token)
			if err != nil {
				errs <- fmt.Errorf("connect %s: %w", tgt.alias, err)
				return
			}
			if got != tgt.proj {
				errs <- fmt.Errorf("connect %s: got project %+v, want %+v", tgt.alias, got, tgt.proj)
			}
		}(tgt)
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatal(err)
	}

	cfg, err := fileconfig.LoadConfig(fileconfig.ConfigFile(paths.Home))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(cfg.Servers) != count {
		t.Fatalf("saved %d servers, want %d: %+v", len(cfg.Servers), count, cfg.Servers)
	}
	for _, tgt := range targets {
		got, ok := cfg.Servers[tgt.alias]
		if !ok {
			t.Fatalf("missing alias %q in config.json", tgt.alias)
		}
		if got.Name != tgt.alias || got.URL != tgt.srv.URL || got.Token != tgt.token || got.ProjectID != tgt.proj.ID {
			t.Fatalf("server %q mismatch: got %+v, want name=%q url=%q token set", tgt.alias, got, tgt.alias, tgt.srv.URL)
		}
	}
}

func TestTryAcquireWithAttemptsRespectsContext(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "backend.lock")
	holder, ok, err := filelock.TryAcquire(lockPath)
	if err != nil || !ok {
		t.Fatalf("filelock.TryAcquire holder: ok=%v err=%v", ok, err)
	}
	defer func() { _ = holder.Release() }()

	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, acq, err := filelock.AcquireWithAttempts(canceledCtx, lockPath, 5, time.Second); acq || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx: acq=%v err=%v, want (false, context.Canceled)", acq, err)
	}

	deadlineCtx, cancelDeadline := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancelDeadline()
	start := time.Now()
	if _, acq, err := filelock.AcquireWithAttempts(deadlineCtx, lockPath, 50, 100*time.Millisecond); acq || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline ctx: acq=%v err=%v, want (false, context.DeadlineExceeded)", acq, err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("filelock.AcquireWithAttempts ignored ctx deadline: took %v", elapsed)
	}
}

func TestLockAcquireContextMappedToUnavailable(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	seedLocalProject(t, paths, "atlas")

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := testModules().StartUI(canceledCtx, UIOptions{Paths: paths, ProjectName: "atlas"}); err != nil {
		assertCoreCode(t, err, core.ErrUnavailable)
	} else {
		t.Fatal("StartUI with canceled ctx succeeded, want ErrUnavailable")
	}

	if _, err := testModules().StartServe(canceledCtx, ServeOptions{Paths: paths, ProjectName: "atlas", Addr: "127.0.0.1:0"}); err != nil {
		assertCoreCode(t, err, core.ErrUnavailable)
	} else {
		t.Fatal("StartServe with canceled ctx succeeded, want ErrUnavailable")
	}

	// For Connect, cancel ctx inside the mock server right before responding so
	// CheckProject succeeds and filelock.AcquireWithAttempts sees context.Canceled.
	connectCtx, cancelConnect := context.WithCancel(context.Background())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(web.VersionHeader, web.APIVersion)
		cancelConnect()
		_, _ = w.Write([]byte(`{"id":"proj_cancel","name":"atlas"}`))
	}))
	defer ts.Close()

	_, err := Connect(connectCtx, fileconfig.At(config.Paths{Home: t.TempDir()}), "lab", ts.URL, "valid-secret-tok")
	assertCoreCode(t, err, core.ErrUnavailable)

	// Direct check on lockAcquireError for deadline and non-context errors.
	assertCoreCode(t, lockAcquireError("acquire lock", context.DeadlineExceeded), core.ErrUnavailable)
	assertCoreCode(t, lockAcquireError("acquire lock", errors.New("disk full")), core.ErrInternal)
}

func TestOpenBrowserRejectsInvalidOrigins(t *testing.T) {
	for _, bad := range []string{
		"",
		"   ",
		"not-a-url",
		"http://example.com",
		"http://192.0.2.10:8080",
		"http://user:pass@127.0.0.1:8080",
		"https://user:pass@example.com",
		"https://example.com/path",
		"https://example.com?query=1",
		"https://example.com#frag",
		"ftp://example.com",
		"file:///etc/hosts",
		"javascript:alert(1)",
		"data:text/html,hi",
	} {
		if err := OpenBrowser(bad); err == nil {
			t.Errorf("OpenBrowser(%q) succeeded, want error", bad)
		}
	}
}

func TestStartServeAndUIErrorCases(t *testing.T) {
	var nilHandle *ServerHandle
	if err := nilHandle.Stop(nil); err != nil {
		t.Fatalf("nil ServerHandle.Stop: %v", err)
	}

	paths := config.Paths{Home: t.TempDir()}

	// StartUI error paths.
	_, err := testModules().StartUI(context.Background(), UIOptions{Paths: paths, ProjectName: "../bad"})
	assertCoreCode(t, err, core.ErrInvalid)
	_, err = testModules().StartUI(context.Background(), UIOptions{Paths: config.Paths{}, ProjectName: "atlas"})
	assertCoreCode(t, err, core.ErrInvalid)
	_, err = testModules().StartUI(context.Background(), UIOptions{Paths: paths, ProjectName: "missing"})
	assertCoreCode(t, err, core.ErrNotFound)

	// StartServe error paths.
	_, err = testModules().StartServe(context.Background(), ServeOptions{Paths: paths, ProjectName: "../bad"})
	assertCoreCode(t, err, core.ErrInvalid)
	_, err = testModules().StartServe(context.Background(), ServeOptions{Paths: paths, ProjectName: "atlas", Addr: "invalid-addr"})
	assertCoreCode(t, err, core.ErrInvalid)
	_, err = testModules().StartServe(context.Background(), ServeOptions{Paths: paths, ProjectName: "atlas", Addr: "127.0.0.1:0", PublicOrigin: "not-a-url"})
	assertCoreCode(t, err, core.ErrInvalid)
	_, err = testModules().StartServe(context.Background(), ServeOptions{Paths: paths, ProjectName: "atlas", Addr: "127.0.0.1:0", PublicOrigin: "http://example.com"})
	assertCoreCode(t, err, core.ErrInvalid)
	_, err = testModules().StartServe(context.Background(), ServeOptions{Paths: paths, ProjectName: "atlas", Addr: "127.0.0.1:0", Token: "bad token with spaces"})
	assertCoreCode(t, err, core.ErrInvalid)
	_, err = testModules().StartServe(context.Background(), ServeOptions{Paths: config.Paths{}, ProjectName: "atlas", Addr: "127.0.0.1:0"})
	assertCoreCode(t, err, core.ErrInvalid)
	_, err = testModules().StartServe(context.Background(), ServeOptions{Paths: paths, ProjectName: "missing", Addr: "127.0.0.1:0"})
	assertCoreCode(t, err, core.ErrNotFound)

	// Connect error paths.
	_, err = Connect(context.Background(), fileconfig.At(paths), "../bad", "https://example.org", "valid-secret-tok")
	assertCoreCode(t, err, core.ErrInvalid)
	_, err = Connect(context.Background(), fileconfig.At(paths), "lab", "http://example.org", "valid-secret-tok")
	assertCoreCode(t, err, core.ErrInvalid)
	_, err = Connect(context.Background(), fileconfig.At(paths), "lab", "https://example.org", "bad token")
	assertCoreCode(t, err, core.ErrInvalid)
}

func TestHybridConnectorErrorCases(t *testing.T) {
	// nil paths resolves ESPERANTO_HOME lazily.
	envHome := t.TempDir()
	t.Setenv("ESPERANTO_HOME", envHome)
	nilConn := testModules().Connector()
	_, err := nilConn.Open(nil, config.ProjectRef{Name: "missing"}, false)
	assertCoreCode(t, err, core.ErrNotFound)

	// Empty Paths.Home fails with ErrInvalid.
	empty := config.Paths{}
	emptyConn := testConnector(empty)
	_, err = emptyConn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
	assertCoreCode(t, err, core.ErrInvalid)

	paths := config.Paths{Home: t.TempDir()}
	conn := testConnector(paths)

	// Missing local project with createIfMissing=false.
	_, err = conn.Open(context.Background(), config.ProjectRef{Name: "missing"}, false)
	assertCoreCode(t, err, core.ErrNotFound)

	// Unconfigured remote server.
	_, err = conn.Open(context.Background(), config.ProjectRef{Server: "unknown", Name: "atlas"}, false)
	assertCoreCode(t, err, core.ErrUnavailable)

	// Invalid remote server config.
	if err := fileconfig.SaveConfig(fileconfig.ConfigFile(paths.Home), fileconfig.Config{
		Version: fileconfig.ConfigVersion,
		Servers: map[string]config.ServerConfig{
			"bad": {Name: "bad", URL: "http://example.org", Token: "valid-secret-tok"},
		},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	_, err = conn.Open(context.Background(), config.ProjectRef{Server: "bad", Name: "atlas"}, false)
	assertCoreCode(t, err, core.ErrInvalid)
}

type cancelOnWriteBuffer struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelOnWriteBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	cancel := w.cancel
	w.cancel = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return n, err
}

func (w *cancelOnWriteBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestCLIHandlersTextJSONAndErrors(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	seedLocalProject(t, paths, "atlas")

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(web.VersionHeader, web.APIVersion)
		if r.Header.Get("Authorization") != "Bearer valid-secret-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"bad token"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"proj_remote1","name":"atlas"}`))
	}))
	defer ts.Close()

	run := func(stdin string, args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		app := cli.NewApp(cli.AppOptions{
			Config: fileconfig.At(paths),
			Stdin:  strings.NewReader(stdin),
			Stdout: &stdout,
			Stderr: &stderr,
			Lifecycle: testModules().CLIHandlers(func(string) error {
				return errors.New("headless env")
			}),
		})
		code := app.Run(context.Background(), args)
		return code, stdout.String(), stderr.String()
	}

	// Connect validation errors and text output success.
	if code, _, _ := run("", "connect", "only-one"); code == 0 {
		t.Fatal("connect with 1 arg succeeded")
	}
	if code, _, _ := run("", "connect", "--unknown", "lab", ts.URL); code == 0 {
		t.Fatal("connect with unknown flag succeeded")
	}
	if code, _, _ := run("", "connect", "lab", "http://example.org", "--token", "valid-secret-tok"); code == 0 {
		t.Fatal("connect with non-loopback http succeeded")
	}
	if code, _, _ := run("", "connect", "lab", ts.URL); code == 0 {
		t.Fatal("connect without token succeeded")
	}
	if code, _, _ := run("tok\n", "connect", "lab", ts.URL, "--token", "tok", "--token-stdin"); code == 0 {
		t.Fatal("connect with both --token and --token-stdin succeeded")
	}
	if code, _, _ := run("   \n", "connect", "lab", ts.URL, "--token-stdin"); code == 0 {
		t.Fatal("connect with empty token-stdin succeeded")
	}
	if code, _, _ := run("bad token\n", "connect", "lab", ts.URL, "--token-stdin"); code == 0 {
		t.Fatal("connect with invalid token-stdin succeeded")
	}
	if code, _, _ := run("", "connect", "lab", ts.URL, "--token", "bad token"); code == 0 {
		t.Fatal("connect with invalid --token succeeded")
	}
	if code, out, _ := run("", "connect", "lab", ts.URL, "--token", "valid-secret-tok"); code != 0 || !strings.Contains(out, "Connected lab") {
		t.Fatalf("connect text mode: code=%d out=%q", code, out)
	}

	// Remote UI missing server, text mode, and browser warning.
	if code, _, _ := run("", "--project", "missing/atlas", "ui"); code == 0 {
		t.Fatal("remote ui for missing server succeeded")
	}
	if code, out, errOut := run("", "--project", "lab/atlas", "ui"); code != 0 || !strings.Contains(out, "Remote project lab/atlas") || !strings.Contains(errOut, "warning:") {
		t.Fatalf("remote ui text mode: code=%d out=%q err=%q", code, out, errOut)
	}

	// UI validation errors.
	if code, _, _ := run("", "--project", "atlas", "ui", "--unknown"); code == 0 {
		t.Fatal("ui with unknown flag succeeded")
	}
	if code, _, _ := run("", "--project", "atlas", "ui", "extra-arg"); code == 0 {
		t.Fatal("ui with positional arg succeeded")
	}

	// Local UI fresh start in JSON and text mode, canceling right after output.
	for _, jsonMode := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		stdout := &cancelOnWriteBuffer{cancel: cancel}
		var stderr bytes.Buffer
		app := cli.NewApp(cli.AppOptions{
			Config: fileconfig.At(paths),
			Stdin:  strings.NewReader(""),
			Stdout: stdout,
			Stderr: &stderr,
			Lifecycle: testModules().CLIHandlers(func(string) error {
				return errors.New("no browser")
			}),
		})
		args := []string{"--project", "atlas", "ui"}
		if jsonMode {
			args = append(args, "--json")
		}
		if code := app.Run(ctx, args); code != 0 {
			t.Fatalf("local ui (json=%v) exited %d: out=%q err=%q", jsonMode, code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "127.0.0.1") {
			t.Fatalf("local ui (json=%v) missing origin: %q", jsonMode, stdout.String())
		}
	}

	// Serve validation errors.
	if code, _, _ := run("", "--project", "atlas", "serve", "--unknown"); code == 0 {
		t.Fatal("serve with unknown flag succeeded")
	}
	if code, _, _ := run("", "--project", "atlas", "serve", "extra-arg"); code == 0 {
		t.Fatal("serve with positional arg succeeded")
	}
	if code, _, _ := run("", "--project", "atlas", "serve", "--origin", "https://a.example", "--origin", "https://b.example"); code == 0 {
		t.Fatal("serve with multiple --origin succeeded")
	}
	if code, _, _ := run("tok", "--project", "atlas", "serve", "--token", "tok", "--token-stdin"); code == 0 {
		t.Fatal("serve with both token flags succeeded")
	}

	// Local serve fresh start in JSON and text mode (dual listener + generated token).
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "json generated",
			args: []string{"--project", "atlas", "serve", "--addr", "127.0.0.1:0", "--origin", "https://board.example.org", "--json"},
			want: `"local_origin"`,
		},
		{
			name: "text generated",
			args: []string{"--project", "atlas", "serve", "--addr", "127.0.0.1:0", "--origin", "https://board.example.org"},
			want: "Generated bearer token",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			stdout := &cancelOnWriteBuffer{cancel: cancel}
			var stderr bytes.Buffer
			app := cli.NewApp(cli.AppOptions{
				Config:    fileconfig.At(paths),
				Stdin:     strings.NewReader(""),
				Stdout:    stdout,
				Stderr:    &stderr,
				Lifecycle: testModules().CLIHandlers(nil),
			})
			if code := app.Run(ctx, tc.args); code != 0 {
				t.Fatalf("serve %s exited %d: out=%q err=%q", tc.name, code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stdout.String(), tc.want) {
				t.Fatalf("serve %s stdout %q missing %q", tc.name, stdout.String(), tc.want)
			}
		})
	}

	// stringSliceFlag String/Set.
	var sf stringSliceFlag
	_ = sf.Set("a")
	_ = sf.Set("b")
	if sf.String() != "a,b" {
		t.Fatalf("stringSliceFlag.String() = %q, want a,b", sf.String())
	}

	// Local UI reusing an already-running serve backend in text mode.
	sCtx, sCancel := context.WithCancel(context.Background())
	h, err := testModules().StartServe(sCtx, ServeOptions{Paths: paths, ProjectName: "atlas", Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("StartServe for reuse: %v", err)
	}
	defer func() {
		sCancel()
		<-h.Done
	}()
	if code, out, _ := run("", "--project", "atlas", "ui", "--no-open"); code != 0 || !strings.Contains(out, "Reusing running serve backend") {
		t.Fatalf("ui reuse text mode: code=%d out=%q", code, out)
	}
}

func TestUIWatchdogAndEndpointEdgeCases(t *testing.T) {
	start := time.Now()
	w := &uiWatchdog{
		startedAt:        start,
		startupGrace:     100 * time.Millisecond,
		heartbeatTimeout: 200 * time.Millisecond,
		reconnectGrace:   100 * time.Millisecond,
	}
	if w.shouldExit(start.Add(50 * time.Millisecond)) {
		t.Fatal("shouldExit true before startup grace")
	}
	if !w.shouldExit(start.Add(150 * time.Millisecond)) {
		t.Fatal("shouldExit false after startup grace")
	}
	w.onSessionChange(1)
	w.onHeartbeat(0)
	if w.zeroSince.IsZero() {
		t.Fatal("expected zeroSince set when heartbeat reports 0 after session")
	}
	if !w.shouldExit(w.zeroSince.Add(150 * time.Millisecond)) {
		t.Fatal("shouldExit false after reconnect grace")
	}
	w.onHeartbeat(1)
	if !w.zeroSince.IsZero() {
		t.Fatal("expected zeroSince cleared on active heartbeat")
	}
	if !w.shouldExit(w.lastHeartbeat.Add(250 * time.Millisecond)) {
		t.Fatal("shouldExit false after heartbeat timeout")
	}

	if err := WriteEndpoint("", EndpointInfo{}); err == nil {
		t.Fatal("WriteEndpoint empty path succeeded")
	}
	if _, err := ReadEndpoint(""); err == nil {
		t.Fatal("ReadEndpoint empty path succeeded")
	}
	if err := RemoveEndpoint(""); err != nil {
		t.Fatalf("RemoveEndpoint empty path returned unexpected error: %v", err)
	}
}

func TestServerHandleAndServeOptionsRedaction(t *testing.T) {
	const (
		loginSecret  = "synthetic-login-code-secret-111"
		bearerSecret = "synthetic-bearer-token-secret-222"
		aliceSecret  = "synthetic-alice-principal-secret-333"
		bobSecret    = "synthetic-bob-principal-secret-444"
		carolSecret  = "synthetic-carol-principal-secret-555"
	)

	t.Run("nil ServerHandle formats safely", func(t *testing.T) {
		var h *ServerHandle
		for _, verb := range []string{"%v", "%+v", "%#v"} {
			got := fmt.Sprintf(verb, h)
			if got == "" {
				t.Fatalf("fmt.Sprintf(%q, (*ServerHandle)(nil)) returned empty string", verb)
			}
		}
	})

	t.Run("ServerHandle redacts Token and LoginCode for value and pointer", func(t *testing.T) {
		h := &ServerHandle{
			Origin:         "http://127.0.0.1:4321",
			LocalOrigin:    "http://127.0.0.1:4322",
			LoginCode:      loginSecret,
			Token:          bearerSecret,
			Project:        core.Project{ID: "proj_red", Name: "atlas"},
			Mode:           "ui",
			ReusedExisting: false,
		}
		for _, tc := range []struct {
			name string
			val  any
		}{
			{"pointer", h},
			{"value", *h},
		} {
			for _, verb := range []string{"%v", "%+v", "%#v"} {
				got := fmt.Sprintf(verb, tc.val)
				for _, secret := range []string{loginSecret, bearerSecret} {
					if strings.Contains(got, secret) {
						t.Fatalf("ServerHandle (%s) %s leaked secret %q: %s", tc.name, verb, secret, got)
					}
				}
				if !strings.Contains(got, "[REDACTED]") {
					t.Fatalf("ServerHandle (%s) %s missing [REDACTED]: %s", tc.name, verb, got)
				}
			}
		}

		empty := ServerHandle{Origin: "http://127.0.0.1:4321", Mode: "ui"}
		if got := fmt.Sprintf("%v", empty); strings.Contains(got, "[REDACTED]") {
			t.Fatalf("empty ServerHandle secrets should not render as redacted: %s", got)
		}
	})

	t.Run("ServeOptions redacts Token and Principals with sorted names", func(t *testing.T) {
		opts := ServeOptions{
			Paths:        config.Paths{Home: "/synthetic/home"},
			ProjectName:  "atlas",
			Addr:         "127.0.0.1:8765",
			PublicOrigin: "https://board.example.org",
			Token:        bearerSecret,
			Principal:    "remote",
			Principals: map[string]string{
				"carol": carolSecret,
				"alice": aliceSecret,
				"bob":   bobSecret,
			},
		}
		wantPrincipals := `map["alice":"[REDACTED]" "bob":"[REDACTED]" "carol":"[REDACTED]"]`

		for _, target := range []any{opts, &opts} {
			for _, verb := range []string{"%v", "%+v", "%#v"} {
				got := fmt.Sprintf(verb, target)
				for _, secret := range []string{bearerSecret, aliceSecret, bobSecret, carolSecret} {
					if strings.Contains(got, secret) {
						t.Fatalf("ServeOptions (%T) %s leaked secret %q: %s", target, verb, secret, got)
					}
				}
				if !strings.Contains(got, `Token:"[REDACTED]"`) {
					t.Fatalf("ServeOptions (%T) %s missing redacted Token: %s", target, verb, got)
				}
				if !strings.Contains(got, wantPrincipals) {
					t.Fatalf("ServeOptions (%T) %s principals mismatch:\ngot:  %s\nwant substring: %s", target, verb, got, wantPrincipals)
				}
			}
		}

		empty := ServeOptions{ProjectName: "atlas", Principal: "remote"}
		if got := fmt.Sprintf("%v", empty); !strings.Contains(got, "Principals:map[]") || strings.Contains(got, "[REDACTED]") {
			t.Fatalf("unexpected empty ServeOptions formatting: %s", got)
		}
	})
}

func remoteUIOrigin(t *testing.T) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(web.VersionHeader, web.APIVersion)
		if r.URL.Path != "/api/v1/project" || r.Method != http.MethodGet {
			t.Error("unexpected remote UI probe")
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"bad token"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"proj_remote1","name":"atlas"}`))
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

func TestRemoteUICommandValidationAndOriginCheck(t *testing.T) {
	origin := remoteUIOrigin(t)
	t.Run("canonical HTTPS", func(t *testing.T) {
		canonical, err := web.ParseOrigin("https://BOARD.EXAMPLE.ORG:443/")
		if err != nil || canonical.String() != "https://board.example.org" {
			t.Fatalf("canonical origin = %v (%v)", canonical, err)
		}
	})
	t.Run("authenticated loopback without creating local DB", func(t *testing.T) {
		cases := []struct{ name, alias, rawURL, wantCanon string }{
			{"without trailing slash", "prod", origin, origin},
			{"with trailing slash", "localtunnel", origin + "/", origin},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				paths := config.Paths{Home: t.TempDir()}
				if err := fileconfig.SaveConfig(fileconfig.ConfigFile(paths.Home), fileconfig.Config{
					Version: fileconfig.ConfigVersion,
					Servers: map[string]config.ServerConfig{
						tc.alias: {Name: tc.alias, URL: tc.rawURL, Token: "synthetic-tok"},
					},
				}); err != nil {
					t.Fatalf("SaveConfig: %v", err)
				}

				for _, jsonMode := range []bool{false, true} {
					var stdout, stderr bytes.Buffer
					var opened []string
					app := cli.NewApp(cli.AppOptions{
						Config: fileconfig.At(paths),
						Stdin:  strings.NewReader(""),
						Stdout: &stdout,
						Stderr: &stderr,
						Lifecycle: testModules().CLIHandlers(func(u string) error {
							opened = append(opened, u)
							return nil
						}),
					})
					args := []string{"--project", tc.alias + "/atlas", "ui"}
					if jsonMode {
						args = append(args, "--json")
					}
					if code := app.Run(context.Background(), args); code != 0 {
						t.Fatalf("remote ui (json=%v) exited %d; stdout=%q stderr=%q", jsonMode, code, stdout.String(), stderr.String())
					}
					if len(opened) != 1 || opened[0] != tc.wantCanon {
						t.Fatalf("openBrowser calls (json=%v) = %v, want [%q]", jsonMode, opened, tc.wantCanon)
					}
					if strings.Contains(stdout.String(), "synthetic-tok") || strings.Contains(stderr.String(), "synthetic-tok") {
						t.Fatalf("remote ui leaked token in output: stdout=%q stderr=%q", stdout.String(), stderr.String())
					}
					if jsonMode {
						var got struct {
							SchemaVersion  int          `json:"schema_version"`
							Mode           string       `json:"mode"`
							Origin         string       `json:"origin"`
							Project        core.Project `json:"project"`
							ReusedExisting bool         `json:"reused_existing"`
						}
						if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
							t.Fatalf("decode JSON output %q: %v", stdout.String(), err)
						}
						if got.SchemaVersion != core.SchemaVersion || got.Mode != "remote" || got.Origin != tc.wantCanon || got.Project.ID != "proj_remote1" || got.Project.Name != "atlas" || !got.ReusedExisting {
							t.Fatalf("unexpected JSON output: %+v", got)
						}
					} else if !strings.Contains(stdout.String(), tc.wantCanon) {
						t.Fatalf("text output %q missing canonical origin %q", stdout.String(), tc.wantCanon)
					}
				}

				dbPath, err := sqlite.ProjectDB(paths.Home, "atlas")
				if err != nil {
					t.Fatalf("ProjectDB: %v", err)
				}
				if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("remote ui created local DB %q (stat err=%v)", dbPath, err)
				}
				if _, err := os.Stat(filepath.Join(paths.Home, "projects")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("remote ui created projects dir %q (stat err=%v)", filepath.Join(paths.Home, "projects"), err)
				}
			})
		}
	})

	t.Run("rejects addr flag with exit code 2 without opening browser or loading config", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		// Write malformed JSON to prove --addr validation runs before fileconfig.LoadConfig.
		if err := os.WriteFile(fileconfig.ConfigFile(paths.Home), []byte("{not valid json"), 0o600); err != nil {
			t.Fatalf("WriteFile(%q): %v", fileconfig.ConfigFile(paths.Home), err)
		}

		for _, tc := range []struct {
			name string
			args []string
		}{
			{
				name: "explicit non-empty addr",
				args: []string{"--project", "lab/atlas", "ui", "--addr", "127.0.0.1:9000"},
			},
			{
				name: "explicit empty addr",
				args: []string{"--project", "lab/atlas", "ui", "--addr", ""},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				opened := false
				app := cli.NewApp(cli.AppOptions{
					Config: fileconfig.At(paths),
					Stdin:  strings.NewReader(""),
					Stdout: &stdout,
					Stderr: &stderr,
					Lifecycle: testModules().CLIHandlers(func(string) error {
						opened = true
						return nil
					}),
				})
				code := app.Run(context.Background(), tc.args)
				if code != 2 {
					t.Fatalf("exit code = %d, want 2; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
				}
				if opened {
					t.Fatal("openBrowser was called despite --addr error")
				}
				if stdout.Len() != 0 {
					t.Fatalf("unexpected stdout: %q", stdout.String())
				}
				if !strings.Contains(stderr.String(), "--addr cannot be used with a remote project") {
					t.Fatalf("stderr = %q, want mention of --addr restriction", stderr.String())
				}
			})
		}
	})

	t.Run("reject mismatched project, invalid credentials and unreachable alias before opening", func(t *testing.T) {
		offline := httptest.NewServer(http.NotFoundHandler())
		offline.Close()
		for _, tc := range []struct {
			project, url, token string
			code                int
		}{
			{"lab/other", origin, "synthetic-tok", 4},
			{"lab/atlas", origin, "wrong-secret", 5},
			{"lab/atlas", offline.URL, "synthetic-tok", 6},
		} {
			profile := fileconfig.At(config.Paths{Home: t.TempDir()})
			if err := profile.PutServer(t.Context(), config.ServerConfig{Name: "lab", URL: tc.url, Token: tc.token}); err != nil {
				t.Fatal(err)
			}
			m := testModules()
			m.Config = profile
			for _, command := range []string{"ui", "brief"} {
				opts := m.AppOptions(func(string) error { t.Fatal("opened unverified project"); return nil })
				var stdout, stderr bytes.Buffer
				opts.Stdout, opts.Stderr = &stdout, &stderr
				code := cli.NewApp(opts).Run(t.Context(), []string{"--project", tc.project, command, "--json"})
				if code != tc.code || stdout.Len() != 0 || strings.Contains(stderr.String(), tc.token) {
					t.Fatalf("%s %s returned %d, want %d without stdout or credentials", tc.project, command, code, tc.code)
				}
			}
			paths, _ := profile.Paths()
			if _, err := os.Stat(filepath.Join(paths.Home, "projects")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed remote invocation created local state: %v", err)
			}
		}
	})
	t.Run("no-open skips openBrowser on remote ui", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		if err := fileconfig.SaveConfig(fileconfig.ConfigFile(paths.Home), fileconfig.Config{
			Version: fileconfig.ConfigVersion,
			Servers: map[string]config.ServerConfig{
				"lab": {Name: "lab", URL: origin, Token: "synthetic-tok"},
			},
		}); err != nil {
			t.Fatalf("SaveConfig: %v", err)
		}

		for _, jsonMode := range []bool{false, true} {
			var stdout, stderr bytes.Buffer
			opened := false
			app := cli.NewApp(cli.AppOptions{
				Config: fileconfig.At(paths),
				Stdin:  strings.NewReader(""),
				Stdout: &stdout,
				Stderr: &stderr,
				Lifecycle: testModules().CLIHandlers(func(string) error {
					opened = true
					return nil
				}),
			})
			args := []string{"--project", "lab/atlas", "ui", "--no-open"}
			if jsonMode {
				args = append(args, "--json")
			}
			if code := app.Run(context.Background(), args); code != 0 {
				t.Fatalf("json=%v exit code = %d, want 0; stdout=%q stderr=%q", jsonMode, code, stdout.String(), stderr.String())
			}
			if opened {
				t.Fatalf("json=%v openBrowser was called despite --no-open", jsonMode)
			}
			if stderr.Len() != 0 {
				t.Fatalf("json=%v unexpected stderr: %q", jsonMode, stderr.String())
			}
			if !strings.Contains(stdout.String(), origin) {
				t.Fatalf("json=%v stdout %q missing canonical origin", jsonMode, stdout.String())
			}
		}
	})

	t.Run("json output remains valid when openBrowser returns an error", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		if err := fileconfig.SaveConfig(fileconfig.ConfigFile(paths.Home), fileconfig.Config{
			Version: fileconfig.ConfigVersion,
			Servers: map[string]config.ServerConfig{
				"lab": {Name: "lab", URL: origin, Token: "synthetic-tok"},
			},
		}); err != nil {
			t.Fatalf("SaveConfig: %v", err)
		}

		var stdout, stderr bytes.Buffer
		opened := false
		app := cli.NewApp(cli.AppOptions{
			Config: fileconfig.At(paths),
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &stderr,
			Lifecycle: testModules().CLIHandlers(func(string) error {
				opened = true
				return errors.New("headless env")
			}),
		})
		if code := app.Run(context.Background(), []string{"--project", "lab/atlas", "ui", "--json"}); code != 0 {
			t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if !opened {
			t.Fatal("expected openBrowser to be called")
		}
		var got struct {
			SchemaVersion  int          `json:"schema_version"`
			Mode           string       `json:"mode"`
			Origin         string       `json:"origin"`
			Project        core.Project `json:"project"`
			ReusedExisting bool         `json:"reused_existing"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("stdout is not valid JSON: %v\nstdout=%q", err, stdout.String())
		}
		if got.SchemaVersion != core.SchemaVersion || got.Mode != "remote" || got.Origin != origin || got.Project.Name != "atlas" || !got.ReusedExisting {
			t.Fatalf("unexpected JSON output: %+v", got)
		}
		if !strings.Contains(stderr.String(), "warning:") {
			t.Fatalf("stderr = %q, want warning about browser open failure", stderr.String())
		}
	})

	t.Run("missing server alias fails with ErrUnavailable exit code 6", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		var stdout, stderr bytes.Buffer
		opened := false
		app := cli.NewApp(cli.AppOptions{
			Config: fileconfig.At(paths),
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &stderr,
			Lifecycle: testModules().CLIHandlers(func(string) error {
				opened = true
				return nil
			}),
		})
		code := app.Run(context.Background(), []string{"--project", "missing/atlas", "ui"})
		if code != 6 {
			t.Fatalf("exit code = %d, want 6 (ErrUnavailable); stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if opened {
			t.Fatal("openBrowser was called for missing server alias")
		}
	})

	t.Run("tampered or invalid configured server URL fails with exit code 2", func(t *testing.T) {
		badURLs := []struct {
			name string
			url  string
		}{
			{name: "non-loopback http", url: "http://evil.example:8080"},
			{name: "file scheme", url: "file:///etc/passwd"},
			{name: "embedded credentials", url: "https://user:secret-pass@board.example.org"},
		}
		for _, tc := range badURLs {
			t.Run(tc.name, func(t *testing.T) {
				paths := config.Paths{Home: t.TempDir()}
				rawCfg, err := json.Marshal(fileconfig.Config{
					Version: fileconfig.ConfigVersion,
					Servers: map[string]config.ServerConfig{
						"lab": {Name: "lab", URL: tc.url, Token: "synthetic-tok"},
					},
				})
				if err != nil {
					t.Fatalf("marshal tampered config: %v", err)
				}
				// Write raw JSON directly to bypass SaveConfig validation and simulate a tampered config.json.
				if err := os.WriteFile(fileconfig.ConfigFile(paths.Home), rawCfg, 0o600); err != nil {
					t.Fatalf("WriteFile(%q): %v", fileconfig.ConfigFile(paths.Home), err)
				}

				for _, jsonMode := range []bool{false, true} {
					var stdout, stderr bytes.Buffer
					opened := false
					app := cli.NewApp(cli.AppOptions{
						Config: fileconfig.At(paths),
						Stdin:  strings.NewReader(""),
						Stdout: &stdout,
						Stderr: &stderr,
						Lifecycle: testModules().CLIHandlers(func(string) error {
							opened = true
							return nil
						}),
					})
					args := []string{"--project", "lab/atlas", "ui"}
					if jsonMode {
						args = append(args, "--json")
					}
					code := app.Run(context.Background(), args)
					if code != 2 {
						t.Fatalf("json=%v exit code = %d, want 2; stdout=%q stderr=%q", jsonMode, code, stdout.String(), stderr.String())
					}
					if opened {
						t.Fatalf("json=%v openBrowser was called for invalid URL %q", jsonMode, tc.url)
					}
					if stdout.Len() != 0 {
						t.Fatalf("json=%v emitted stdout before URL validation: %q", jsonMode, stdout.String())
					}
					if strings.Contains(stderr.String(), "secret-pass") || strings.Contains(stdout.String(), "secret-pass") {
						t.Fatalf("json=%v leaked embedded credential in output: stderr=%q", jsonMode, stderr.String())
					}
				}
			})
		}
	})

	t.Run("OpenBrowser directly rejects unsafe and non-loopback URLs", func(t *testing.T) {
		for _, bad := range []string{
			"javascript:alert(1)",
			"file:///etc/passwd",
			"http://example.com",
		} {
			if err := OpenBrowser(bad); err == nil {
				t.Errorf("OpenBrowser(%q) succeeded, want error", bad)
			}
		}
	})
}

func TestEndpointReadWriteRemoveAndRedaction(t *testing.T) {
	dir := t.TempDir()
	ep := EndpointInfo{
		Version:     web.APIVersion,
		Mode:        "ui",
		Origin:      "http://127.0.0.1:4321",
		LocalOrigin: "http://127.0.0.1:4322",
		Project:     core.Project{ID: "proj_test", Name: "atlas"},
		Token:       "synthetic-endpoint-secret-token",
		PID:         12345,
		StartedAt:   "2026-12-22T00:00:00Z",
	}

	if err := WriteEndpoint("", ep); err == nil {
		t.Error("WriteEndpoint empty path: expected error, got nil")
	}
	if _, err := ReadEndpoint(""); err == nil {
		t.Error("ReadEndpoint empty path: expected error, got nil")
	}

	corruptPath := filepath.Join(dir, "corrupt-endpoint.json")
	if err := os.WriteFile(corruptPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatalf("write corrupt endpoint: %v", err)
	}
	if _, err := ReadEndpoint(corruptPath); err == nil {
		t.Error("ReadEndpoint corrupt JSON: expected error, got nil")
	}

	if err := RemoveEndpoint(""); err != nil {
		t.Errorf("RemoveEndpoint empty path: got %v, want nil", err)
	}
	if err := RemoveEndpoint(filepath.Join(dir, "does-not-exist.json")); err != nil {
		t.Errorf("RemoveEndpoint missing path: got %v, want nil", err)
	}

	if got := ep.String(); strings.Contains(got, ep.Token) {
		t.Errorf("EndpointInfo.String() leaked token: %q", got)
	}
	if got := fmt.Sprintf("%#v", ep); strings.Contains(got, ep.Token) {
		t.Errorf("fmt.Sprintf(%%#v, ep) leaked token: %q", got)
	}
}

type fakeAddr struct {
	network string
	addr    string
}

func (a *fakeAddr) Network() string { return a.network }
func (a *fakeAddr) String() string  { return a.addr }

type stubListener struct {
	addr net.Addr
}

func (l *stubListener) Accept() (net.Conn, error) { return nil, errors.New("not implemented") }
func (l *stubListener) Close() error              { return nil }
func (l *stubListener) Addr() net.Addr            { return l.addr }

func TestLoopbackOriginAndShutdownHTTPServerFallback(t *testing.T) {
	if _, err := parseLoopbackAddr("192.0.2.1:8080"); err == nil {
		t.Error("parseLoopbackAddr(non-loopback): expected error, got nil")
	}
	if _, err := parseLoopbackAddr("bad"); err == nil {
		t.Error("parseLoopbackAddr(invalid): expected error, got nil")
	}

	if _, err := loopbackOriginFromListener(&stubListener{addr: &fakeAddr{network: "unix", addr: "/tmp/x.sock"}}); err == nil {
		t.Error("loopbackOriginFromListener(non-TCP): expected error, got nil")
	}
	if _, err := loopbackOriginFromListener(&stubListener{addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 8080}}); err == nil {
		t.Error("loopbackOriginFromListener(non-loopback TCPAddr): expected error, got nil")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	reqStarted := make(chan struct{})
	handlerDone := make(chan struct{})
	release := make(chan struct{})
	var closeRelease sync.Once
	releaseOnce := func() {
		closeRelease.Do(func() {
			close(release)
		})
	}
	defer releaseOnce()

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			defer close(handlerDone)
			close(reqStarted)
			<-release
			w.WriteHeader(http.StatusOK)
		}),
	}

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(ln)
	}()

	clientDone := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/slow")
		if err != nil {
			clientDone <- err
			return
		}
		_ = resp.Body.Close()
		clientDone <- nil
	}()

	select {
	case <-reqStarted:
	case <-time.After(2 * time.Second):
		releaseOnce()
		_ = srv.Close()
		t.Fatal("timed out waiting for in-flight request to reach handler")
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	shutdownHTTPServer(canceledCtx, srv)

	select {
	case err := <-clientDone:
		if err == nil {
			t.Fatal("expected client error from forced Close() while handler was blocked, got nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("client goroutine did not exit after shutdownHTTPServer fallback")
	}

	releaseOnce()

	select {
	case <-handlerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handler goroutine did not exit after releasing block")
	}
	select {
	case <-serveDone:
	case <-time.After(2 * time.Second):
		t.Fatal("server goroutine did not exit after shutdownHTTPServer fallback")
	}
}

func TestUIWatchdogEdgeTransitions(t *testing.T) {
	const (
		startupGrace     = 100 * time.Millisecond
		heartbeatTimeout = 200 * time.Millisecond
		reconnectGrace   = 120 * time.Millisecond
	)
	start := time.Date(2026, 12, 24, 19, 0, 0, 0, time.UTC)
	readState := func(w *uiWatchdog) (hadSession bool, lastHeartbeat, zeroSince time.Time) {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.hadSession, w.lastHeartbeat, w.zeroSince
	}

	t.Run("startup grace before any session", func(t *testing.T) {
		w := &uiWatchdog{
			startedAt:        start,
			startupGrace:     startupGrace,
			heartbeatTimeout: heartbeatTimeout,
			reconnectGrace:   reconnectGrace,
		}
		if hadSession, _, _ := readState(w); hadSession {
			t.Fatal("hadSession = true before any session")
		}
		if w.shouldExit(start.Add(startupGrace - time.Nanosecond)) {
			t.Fatal("shouldExit = true before startupGrace")
		}
		if !w.shouldExit(start.Add(startupGrace)) {
			t.Fatal("shouldExit = false at startupGrace")
		}
		if !w.shouldExit(start.Add(startupGrace + time.Millisecond)) {
			t.Fatal("shouldExit = false after startupGrace")
		}
	})

	t.Run("session start heartbeat timeout and refresh", func(t *testing.T) {
		w := &uiWatchdog{
			startedAt:        start,
			startupGrace:     startupGrace,
			heartbeatTimeout: heartbeatTimeout,
			reconnectGrace:   reconnectGrace,
		}

		w.onSessionChange(1)
		hadSession, hb1, _ := readState(w)
		if !hadSession {
			t.Fatal("hadSession = false after onSessionChange(1)")
		}
		if hb1.IsZero() {
			t.Fatal("lastHeartbeat not initialized by onSessionChange(1)")
		}
		if w.shouldExit(hb1.Add(heartbeatTimeout - time.Nanosecond)) {
			t.Fatal("shouldExit = true before heartbeatTimeout")
		}
		if !w.shouldExit(hb1.Add(heartbeatTimeout)) {
			t.Fatal("shouldExit = false at heartbeatTimeout")
		}
		if !w.shouldExit(hb1.Add(heartbeatTimeout + time.Millisecond)) {
			t.Fatal("shouldExit = false after heartbeatTimeout")
		}

		// Simulate an aged heartbeat so refresh is verified deterministically.
		w.mu.Lock()
		w.lastHeartbeat = time.Now().Add(-2 * heartbeatTimeout)
		stale := w.lastHeartbeat
		w.mu.Unlock()

		w.onHeartbeat(1)
		_, hb2, _ := readState(w)
		if !hb2.After(stale) {
			t.Fatalf("onHeartbeat(1) did not advance lastHeartbeat: got %v, stale %v", hb2, stale)
		}
		if w.shouldExit(hb2.Add(heartbeatTimeout - time.Nanosecond)) {
			t.Fatal("shouldExit = true right after refreshed heartbeat")
		}
		if !w.shouldExit(hb2.Add(heartbeatTimeout)) {
			t.Fatal("shouldExit = false at heartbeatTimeout after refreshed heartbeat")
		}
	})

	t.Run("zero session reconnect grace and recovery", func(t *testing.T) {
		w := &uiWatchdog{
			startedAt:        start,
			startupGrace:     startupGrace,
			heartbeatTimeout: heartbeatTimeout,
			reconnectGrace:   reconnectGrace,
		}

		w.onSessionChange(1)
		w.onSessionChange(0)
		_, _, zeroAt := readState(w)
		if zeroAt.IsZero() {
			t.Fatal("zeroSince not set by onSessionChange(0) after hadSession")
		}
		// Calling onSessionChange(0) again must preserve the original zeroSince.
		// Backdate deterministically so the assertion does not depend on clock granularity.
		w.mu.Lock()
		w.zeroSince = zeroAt.Add(-time.Second)
		origZero := w.zeroSince
		w.mu.Unlock()
		w.onSessionChange(0)
		if _, _, gotZero := readState(w); !gotZero.Equal(origZero) {
			t.Fatalf("second onSessionChange(0) changed zeroSince: got %v, want %v", gotZero, origZero)
		}
		zeroAt = origZero
		if w.shouldExit(zeroAt.Add(reconnectGrace - time.Nanosecond)) {
			t.Fatal("shouldExit = true before reconnectGrace")
		}
		if !w.shouldExit(zeroAt.Add(reconnectGrace)) {
			t.Fatal("shouldExit = false at reconnectGrace")
		}
		if !w.shouldExit(zeroAt.Add(reconnectGrace + time.Millisecond)) {
			t.Fatal("shouldExit = false after reconnectGrace")
		}

		// Reconnecting during grace clears zeroSince and prevents exit.
		w.onSessionChange(1)
		if _, _, gotZero := readState(w); !gotZero.IsZero() {
			t.Fatalf("zeroSince = %v after reconnect, want zero", gotZero)
		}
		if w.shouldExit(zeroAt.Add(reconnectGrace)) {
			t.Fatal("shouldExit = true after reconnect cleared zeroSince")
		}
	})

	t.Run("heartbeat zero after session triggers reconnect grace exit", func(t *testing.T) {
		w := &uiWatchdog{
			startedAt:        start,
			startupGrace:     startupGrace,
			heartbeatTimeout: heartbeatTimeout,
			reconnectGrace:   reconnectGrace,
		}

		w.onSessionChange(1)
		w.onHeartbeat(0)
		_, _, zeroAt := readState(w)
		if zeroAt.IsZero() {
			t.Fatal("zeroSince not set by onHeartbeat(0) after hadSession")
		}
		if w.shouldExit(zeroAt.Add(reconnectGrace - time.Nanosecond)) {
			t.Fatal("shouldExit = true before reconnectGrace after heartbeat(0)")
		}
		if !w.shouldExit(zeroAt.Add(reconnectGrace)) {
			t.Fatal("shouldExit = false at reconnectGrace after heartbeat(0)")
		}
		if !w.shouldExit(zeroAt.Add(reconnectGrace + time.Millisecond)) {
			t.Fatal("shouldExit = false after reconnectGrace after heartbeat(0)")
		}
	})

	t.Run("heartbeat zero before any session does not set zeroSince", func(t *testing.T) {
		w := &uiWatchdog{
			startedAt:        start,
			startupGrace:     startupGrace,
			heartbeatTimeout: heartbeatTimeout,
			reconnectGrace:   reconnectGrace,
		}

		w.onHeartbeat(0)
		hadSession, _, zeroAt := readState(w)
		if hadSession {
			t.Fatal("hadSession = true after onHeartbeat(0) before any session")
		}
		if !zeroAt.IsZero() {
			t.Fatalf("zeroSince = %v after onHeartbeat(0) before any session, want zero", zeroAt)
		}
		if w.shouldExit(start.Add(startupGrace - time.Nanosecond)) {
			t.Fatal("shouldExit = true before startupGrace after onHeartbeat(0)")
		}
		if !w.shouldExit(start.Add(startupGrace)) {
			t.Fatal("shouldExit = false at startupGrace after onHeartbeat(0)")
		}
	})
}

func TestHybridConnectorErrorAndStaleCleanupPaths(t *testing.T) {
	t.Run("nil paths resolvePaths failure when home env is unset", func(t *testing.T) {
		// POSIX forbids NUL bytes in environment variables (os.Setenv returns EINVAL),
		// so fileconfig tests exercise the invalid-home case via an injected lookup.
		t.Setenv("ESPERANTO_HOME", "")
		t.Setenv("HOME", "")
		t.Setenv("XDG_CONFIG_HOME", "")
		if runtime.GOOS == "windows" {
			t.Setenv("AppData", "")
		}

		conn := testModules().Connector()
		_, err := conn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
		assertCoreCode(t, err, core.ErrInternal)
	})

	t.Run("openRemoteSession unconfigured and project mismatch never create local DB", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}

		_, err := resolveRemote(context.Background(), fileconfig.At(paths), config.ProjectRef{Server: "missing", Name: "atlas"}, false)
		assertCoreCode(t, err, core.ErrUnavailable)

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(web.VersionHeader, web.APIVersion)
			w.Header().Set("X-Esperanto-UI", "none")
			_ = json.NewEncoder(w).Encode(core.Project{ID: "proj_other", Name: "other-project"})
		}))
		defer ts.Close()

		if err := fileconfig.SaveConfig(fileconfig.ConfigFile(paths.Home), fileconfig.Config{
			Version: fileconfig.ConfigVersion,
			Servers: map[string]config.ServerConfig{
				"lab": {Name: "lab", URL: ts.URL, Token: "valid-secret-tok"},
			},
		}); err != nil {
			t.Fatalf("SaveConfig: %v", err)
		}

		for _, needUI := range []bool{false, true} {
			_, err = resolveRemote(t.Context(), fileconfig.At(paths), config.ProjectRef{Server: "lab", Name: "atlas"}, needUI)
			assertCoreCode(t, err, core.ErrConflict)
		}

		dbPath, err := sqlite.ProjectDB(paths.Home, "atlas")
		if err != nil {
			t.Fatalf("ProjectDB: %v", err)
		}
		if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("openRemoteSession created local DB %q (stat err=%v)", dbPath, err)
		}
	})

	t.Run("checkOrReuseLocalBackend cleans stale unlocked endpoint and falls through to direct", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			createLock bool
		}{
			{name: "no lock file", createLock: false},
			{name: "unlocked lock file", createLock: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				paths := config.Paths{Home: t.TempDir()}
				seedLocalProject(t, paths, "atlas")

				runDir, err := paths.ProjectRunDir("atlas")
				if err != nil {
					t.Fatalf("ProjectRunDir: %v", err)
				}
				lockPath := filepath.Join(runDir, "backend.lock")
				epPath := filepath.Join(runDir, "endpoint.json")

				if tc.createLock {
					lock, ok, err := filelock.TryAcquire(lockPath)
					if err != nil || !ok {
						t.Fatalf("filelock.TryAcquire: ok=%v err=%v", ok, err)
					}
					if err := lock.Release(); err != nil {
						t.Fatalf("Release: %v", err)
					}
				}

				if err := WriteEndpoint(epPath, EndpointInfo{
					Version: web.APIVersion,
					Mode:    "ui",
					Origin:  "http://127.0.0.1:9",
					Project: core.Project{ID: "proj_stale", Name: "atlas"},
					Token:   "stale-tok-123",
				}); err != nil {
					t.Fatalf("WriteEndpoint: %v", err)
				}

				_, useDirect, err := checkOrReuseLocalBackend(context.Background(), "atlas", lockPath, epPath)
				if err != nil {
					t.Fatalf("checkOrReuseLocalBackend: %v", err)
				}
				if !useDirect {
					t.Fatal("useDirect = false, want true")
				}
				if _, err := os.Stat(epPath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("stale endpoint.json still exists: err=%v", err)
				}
				if locked, err := filelock.IsLocked(lockPath); err != nil || locked {
					t.Fatalf("backend.lock still locked after cleanup: locked=%v err=%v", locked, err)
				}

				conn := testConnector(paths)
				sess, err := conn.Open(context.Background(), config.ProjectRef{Name: "atlas"}, false)
				if err != nil {
					t.Fatalf("HybridConnector.Open after cleanup: %v", err)
				}
				defer func() { _ = sess.Close() }()
				if sess.Mode != "direct" {
					t.Fatalf("session mode = %q, want direct", sess.Mode)
				}
				if _, err := sess.Executor.Execute(context.Background(), core.Request{Op: core.OpBrief}); err != nil {
					t.Fatalf("direct brief failed: %v", err)
				}
			})
		}
	})

	t.Run("connectRunningBackend rejects invalid endpoints", func(t *testing.T) {
		dir := t.TempDir()
		cases := []struct {
			name     string
			ep       EndpointInfo
			wantCode string
		}{
			{
				name: "incompatible API version",
				ep: EndpointInfo{
					Version: "999",
					Mode:    "ui",
					Origin:  "http://127.0.0.1:9",
					Project: core.Project{ID: "proj_ok", Name: "atlas"},
					Token:   "valid-secret-tok",
				},
				wantCode: core.ErrConflict,
			},
			{
				name: "mismatched project name",
				ep: EndpointInfo{
					Version: web.APIVersion,
					Mode:    "ui",
					Origin:  "http://127.0.0.1:9",
					Project: core.Project{ID: "proj_ok", Name: "other"},
					Token:   "valid-secret-tok",
				},
				wantCode: core.ErrConflict,
			},
			{
				name: "missing token",
				ep: EndpointInfo{
					Version: web.APIVersion,
					Mode:    "ui",
					Origin:  "http://127.0.0.1:9",
					Project: core.Project{ID: "proj_ok", Name: "atlas"},
					Token:   "",
				},
				wantCode: core.ErrUnavailable,
			},
			{
				name: "invalid token",
				ep: EndpointInfo{
					Version: web.APIVersion,
					Mode:    "ui",
					Origin:  "http://127.0.0.1:9",
					Project: core.Project{ID: "proj_ok", Name: "atlas"},
					Token:   "bad token with spaces",
				},
				wantCode: core.ErrUnavailable,
			},
			{
				name: "non-loopback HTTPS origin",
				ep: EndpointInfo{
					Version: web.APIVersion,
					Mode:    "serve",
					Origin:  "https://board.example.org",
					Project: core.Project{ID: "proj_ok", Name: "atlas"},
					Token:   "valid-secret-tok",
				},
				wantCode: core.ErrUnavailable,
			},
		}

		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				epPath := filepath.Join(dir, fmt.Sprintf("endpoint-%d.json", i))
				if err := WriteEndpoint(epPath, tc.ep); err != nil {
					t.Fatalf("WriteEndpoint: %v", err)
				}
				_, _, err := connectRunningBackend(context.Background(), "atlas", epPath, false)
				assertCoreCode(t, err, tc.wantCode)
			})
		}
	})
}

type errWriter struct {
	err error
}

func (w errWriter) Write([]byte) (int, error) {
	return 0, w.err
}

type failAfterWriter struct {
	remaining int
	err       error
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.remaining <= 0 {
		return 0, w.err
	}
	w.remaining--
	return len(p), nil
}

func TestCLIHandlersServeRejectsRemote(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	app := cli.NewApp(cli.AppOptions{
		Config: fileconfig.At(paths),
		Stdout: &bytes.Buffer{},
		Stderr: &bytes.Buffer{},
	})
	err := testModules().CLIHandlers(nil).Serve(context.Background(), app, config.ProjectRef{Server: "lab", Name: "atlas"}, cli.LifecycleOptions{}, nil)
	assertCoreCode(t, err, core.ErrInvalid)
	if !strings.Contains(err.Error(), "lab/atlas") {
		t.Fatalf("error = %q, want remote project name lab/atlas", err.Error())
	}
	if _, statErr := os.Stat(filepath.Join(paths.Home, "projects")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("remote serve created projects dir: stat err=%v", statErr)
	}
}

func TestCLIHandlersStdoutWriteErrors(t *testing.T) {
	writeErr := errors.New("broken pipe")
	handlers := testModules().CLIHandlers(nil)

	t.Run("local ui stops cleanly on stdout failure", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")
		runDir, err := paths.ProjectRunDir("atlas")
		if err != nil {
			t.Fatalf("ProjectRunDir: %v", err)
		}
		lockPath := filepath.Join(runDir, "backend.lock")
		epPath := filepath.Join(runDir, "endpoint.json")

		cases := []struct {
			name      string
			jsonMode  bool
			failAfter int
		}{
			{name: "json", jsonMode: true, failAfter: 0},
			{name: "text first line", jsonMode: false, failAfter: 0},
			{name: "text login code line", jsonMode: false, failAfter: 1},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				app := cli.NewApp(cli.AppOptions{
					Config: fileconfig.At(paths),
					Stdout: &failAfterWriter{remaining: tc.failAfter, err: writeErr},
					Stderr: &bytes.Buffer{},
				})
				err := handlers.UI(ctx, app, config.ProjectRef{Name: "atlas"}, cli.LifecycleOptions{JSON: tc.jsonMode}, []string{"--no-open", "--addr", "127.0.0.1:0"})
				assertCoreCode(t, err, core.ErrInternal)
				if !strings.Contains(err.Error(), "broken pipe") {
					t.Fatalf("error = %q, want broken pipe", err.Error())
				}
				if locked, lockErr := filelock.IsLocked(lockPath); lockErr != nil || locked {
					t.Fatalf("backend.lock still held after UI stdout failure: locked=%v err=%v", locked, lockErr)
				}
				if _, statErr := os.Stat(epPath); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("endpoint.json leaked after UI stdout failure: stat err=%v", statErr)
				}
			})
		}
	})

	t.Run("serve stops cleanly on stdout failure", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")
		runDir, err := paths.ProjectRunDir("atlas")
		if err != nil {
			t.Fatalf("ProjectRunDir: %v", err)
		}
		lockPath := filepath.Join(runDir, "backend.lock")
		epPath := filepath.Join(runDir, "endpoint.json")

		cases := []struct {
			name      string
			jsonMode  bool
			failAfter int
		}{
			{name: "json", jsonMode: true, failAfter: 0},
			{name: "text serving line", jsonMode: false, failAfter: 0},
			{name: "text local origin line", jsonMode: false, failAfter: 1},
			{name: "text generated token line", jsonMode: false, failAfter: 2},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				app := cli.NewApp(cli.AppOptions{
					Config: fileconfig.At(paths),
					Stdout: &failAfterWriter{remaining: tc.failAfter, err: writeErr},
					Stderr: &bytes.Buffer{},
				})
				err := handlers.Serve(ctx, app, config.ProjectRef{Name: "atlas"}, cli.LifecycleOptions{JSON: tc.jsonMode}, []string{"--addr", "127.0.0.1:0", "--origin", "https://board.example.org"})
				assertCoreCode(t, err, core.ErrInternal)
				if !strings.Contains(err.Error(), "broken pipe") {
					t.Fatalf("error = %q, want broken pipe", err.Error())
				}
				if locked, lockErr := filelock.IsLocked(lockPath); lockErr != nil || locked {
					t.Fatalf("backend.lock still held after serve stdout failure: locked=%v err=%v", locked, lockErr)
				}
				if _, statErr := os.Stat(epPath); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("endpoint.json leaked after serve stdout failure: stat err=%v", statErr)
				}
			})
		}
	})

	t.Run("remote ui returns ErrInternal on stdout failure", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		if err := fileconfig.SaveConfig(fileconfig.ConfigFile(paths.Home), fileconfig.Config{
			Version: fileconfig.ConfigVersion,
			Servers: map[string]config.ServerConfig{
				"lab": {Name: "lab", URL: remoteUIOrigin(t), Token: "synthetic-tok"},
			},
		}); err != nil {
			t.Fatalf("SaveConfig: %v", err)
		}
		for _, jsonMode := range []bool{true, false} {
			opened := false
			h := testModules().CLIHandlers(func(string) error {
				opened = true
				return nil
			})
			app := cli.NewApp(cli.AppOptions{
				Config: fileconfig.At(paths),
				Stdout: errWriter{err: writeErr},
				Stderr: &bytes.Buffer{},
			})
			err := h.UI(context.Background(), app, config.ProjectRef{Server: "lab", Name: "atlas"}, cli.LifecycleOptions{JSON: jsonMode}, nil)
			assertCoreCode(t, err, core.ErrInternal)
			if !strings.Contains(err.Error(), "broken pipe") {
				t.Fatalf("json=%v error = %q, want broken pipe", jsonMode, err.Error())
			}
			if opened {
				t.Fatalf("json=%v openBrowser called after stdout write error", jsonMode)
			}
		}
	})

	t.Run("connect returns ErrInternal on stdout failure", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(web.VersionHeader, web.APIVersion)
			_, _ = w.Write([]byte(`{"id":"proj_remote1","name":"atlas"}`))
		}))
		defer ts.Close()

		for _, jsonMode := range []bool{true, false} {
			paths := config.Paths{Home: t.TempDir()}
			app := cli.NewApp(cli.AppOptions{
				Config: fileconfig.At(paths),
				Stdout: errWriter{err: writeErr},
				Stderr: &bytes.Buffer{},
			})
			err := handlers.Connect(context.Background(), app, cli.LifecycleOptions{JSON: jsonMode}, []string{"--token", "valid-secret-tok", "lab", ts.URL})
			assertCoreCode(t, err, core.ErrInternal)
			if !strings.Contains(err.Error(), "broken pipe") {
				t.Fatalf("json=%v error = %q, want broken pipe", jsonMode, err.Error())
			}
		}
	})
}

func TestWithDefaultTimeoutAndReusedStopNilCtx(t *testing.T) {
	t.Run("nil context gets default timeout", func(t *testing.T) {
		before := time.Now()
		ctx, cancel := withDefaultTimeout(nil, 2*time.Second) //nolint:staticcheck // testing nil ctx fallback
		defer cancel()
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("expected deadline on context derived from nil")
		}
		if deadline.Before(before.Add(time.Second)) || deadline.After(before.Add(5*time.Second)) {
			t.Fatalf("unexpected deadline %v (before=%v)", deadline, before)
		}
	})

	t.Run("existing deadline is preserved", func(t *testing.T) {
		wantDeadline := time.Now().Add(500 * time.Millisecond)
		baseCtx, baseCancel := context.WithDeadline(context.Background(), wantDeadline)
		defer baseCancel()

		gotCtx, cancel := withDefaultTimeout(baseCtx, 10*time.Second)
		defer cancel()
		gotDeadline, ok := gotCtx.Deadline()
		if !ok {
			t.Fatal("expected deadline on returned context")
		}
		if !gotDeadline.Equal(wantDeadline) {
			t.Fatalf("deadline = %v, want preserved %v", gotDeadline, wantDeadline)
		}
	})

	t.Run("reused ServerHandle Stop accepts nil context", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		h, err := testModules().StartUI(context.Background(), UIOptions{
			Paths:        paths,
			ProjectName:  "atlas",
			Addr:         "127.0.0.1:0",
			StartupGrace: 10 * time.Second,
			TickInterval: 25 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("StartUI: %v", err)
		}
		defer func() {
			if err := h.Stop(nil); err != nil { //nolint:staticcheck // testing nil ctx fallback
				t.Errorf("owner Stop(nil): %v", err)
			}
		}()

		reused, err := testModules().StartUI(context.Background(), UIOptions{Paths: paths, ProjectName: "atlas"})
		if err != nil {
			t.Fatalf("second StartUI: %v", err)
		}
		if !reused.ReusedExisting {
			t.Fatal("expected ReusedExisting=true")
		}
		if err := reused.Stop(nil); err != nil { //nolint:staticcheck // testing nil ctx fallback
			t.Fatalf("reused Stop(nil): %v", err)
		}
		select {
		case <-h.Done:
			t.Fatal("reused Stop(nil) unexpectedly stopped the owning server")
		default:
		}
	})
}

func TestStartServeLocalIdentityAndDistinctToken(t *testing.T) {
	cases := []struct {
		name         string
		publicOrigin string
		principals   map[string]string
	}{
		{
			name:         "single loopback listener",
			publicOrigin: "",
		},
		{
			name:         "single loopback listener with colliding principal name",
			publicOrigin: "",
			principals: map[string]string{
				"alice-host": "tok-remote-alice-collision",
			},
		},
		{
			name:         "dual listener with public origin",
			publicOrigin: "https://board.example.org",
			principals: map[string]string{
				"alice-host": "tok-remote-alice-collision",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const localID = "alice-host"
			const remotePrincipal = "remote-agent"
			const reqID = "req-direct-post-1"

			paths := config.Paths{Home: t.TempDir()}
			seedLocalProject(t, paths, "atlas")

			dbPath, err := sqlite.ProjectDB(paths.Home, "atlas")
			if err != nil {
				t.Fatalf("ProjectDB: %v", err)
			}
			store, err := sqlite.Open(dbPath, sqlite.OpenOptions{Name: "atlas", CreateIfMissing: false})
			if err != nil {
				t.Fatalf("sqlite.Open: %v", err)
			}
			svc := core.NewService(store)
			localCtx := core.WithIdentity(context.Background(), localID)

			origPost, err := svc.Execute(localCtx, core.Request{
				Op:        core.OpPost,
				Title:     "direct-title",
				Body:      "direct-body",
				RequestID: reqID,
			})
			if err != nil {
				_ = store.Close()
				t.Fatalf("direct post: %v", err)
			}
			catch1, err := svc.Execute(localCtx, core.Request{
				Op:       core.OpCatchup,
				Consumer: "cli-reader",
			})
			if err != nil {
				_ = store.Close()
				t.Fatalf("direct catchup: %v", err)
			}
			ackRes, err := svc.Execute(localCtx, core.Request{
				Op:       core.OpAck,
				Consumer: "cli-reader",
				Cursor:   catch1.Cursor,
			})
			if err != nil {
				_ = store.Close()
				t.Fatalf("direct ack: %v", err)
			}
			wantAcked := ackRes.AckedSeq
			if wantAcked <= 0 {
				_ = store.Close()
				t.Fatalf("expected positive acked_seq, got %d", wantAcked)
			}
			if err := store.Close(); err != nil {
				t.Fatalf("store.Close: %v", err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			h, err := testModules().StartServe(ctx, ServeOptions{
				Paths:         paths,
				ProjectName:   "atlas",
				Addr:          "127.0.0.1:0",
				PublicOrigin:  tc.publicOrigin,
				Principal:     remotePrincipal,
				LocalIdentity: localID,
				Principals:    tc.principals,
			})
			if err != nil {
				t.Fatalf("StartServe: %v", err)
			}
			defer func() { _ = h.Stop(context.Background()) }()

			runDir, err := paths.ProjectRunDir("atlas")
			if err != nil {
				t.Fatalf("ProjectRunDir: %v", err)
			}
			ep, err := ReadEndpoint(filepath.Join(runDir, "endpoint.json"))
			if err != nil {
				t.Fatalf("ReadEndpoint: %v", err)
			}
			if ep.Token == "" || ep.Token == h.Token {
				t.Fatalf("endpoint local token must be non-empty and distinct from remote token")
			}

			// Local CLI via serve-reuse preserves local identity: replays receipt and acked_seq.
			conn := testConnector(paths)
			sess, err := conn.Open(ctx, config.ProjectRef{Name: "atlas"}, false)
			if err != nil {
				t.Fatalf("HybridConnector.Open: %v", err)
			}
			defer func() { _ = sess.Close() }()
			if sess.Mode != "serve-reuse" {
				t.Fatalf("session mode = %q, want serve-reuse", sess.Mode)
			}

			replayed, err := sess.Executor.Execute(ctx, core.Request{
				Op:        core.OpPost,
				Title:     "direct-title",
				Body:      "direct-body",
				RequestID: reqID,
			})
			if err != nil {
				t.Fatalf("serve-reuse retry post: %v", err)
			}
			if !replayed.Replayed || replayed.Post == nil || origPost.Post == nil || replayed.Post.ID != origPost.Post.ID {
				t.Fatalf("serve-reuse retry did not replay receipt: replayed=%v got=%+v want=%+v", replayed.Replayed, replayed.Post, origPost.Post)
			}

			catchLocal, err := sess.Executor.Execute(ctx, core.Request{
				Op:       core.OpCatchup,
				Consumer: "cli-reader",
			})
			if err != nil {
				t.Fatalf("serve-reuse catchup: %v", err)
			}
			if catchLocal.AckedSeq != wantAcked {
				t.Fatalf("serve-reuse acked_seq = %d, want %d", catchLocal.AckedSeq, wantAcked)
			}

			// In single-listener mode, verify remote token uses remotePrincipal (not localID).
			if tc.publicOrigin == "" {
				remoteClient, err := web.NewClient(web.ClientConfig{
					Origin:  h.Origin,
					Token:   h.Token,
					Project: h.Project,
				})
				if err != nil {
					t.Fatalf("web.NewClient(remote): %v", err)
				}
				remotePost, err := remoteClient.Execute(ctx, core.Request{
					Op:        core.OpPost,
					Title:     "remote-title",
					Body:      "remote-body",
					RequestID: reqID,
				})
				if err != nil {
					t.Fatalf("remote post with same RequestID: %v", err)
				}
				if remotePost.Replayed || remotePost.Post == nil || remotePost.Post.ID == origPost.Post.ID {
					t.Fatalf("remote token unexpectedly inherited local idempotency receipt: replayed=%v got=%+v orig=%+v", remotePost.Replayed, remotePost.Post, origPost.Post)
				}
				catchRemote, err := remoteClient.Execute(ctx, core.Request{
					Op:       core.OpCatchup,
					Consumer: "cli-reader",
				})
				if err != nil {
					t.Fatalf("remote catchup: %v", err)
				}
				if catchRemote.AckedSeq != 0 {
					t.Fatalf("remote acked_seq = %d, want 0 (independent from local identity)", catchRemote.AckedSeq)
				}

				// Colliding remote principal token in opts.Principals must not inherit localToken's state either.
				if tok, ok := tc.principals[localID]; ok {
					collidingClient, err := web.NewClient(web.ClientConfig{
						Origin:  h.Origin,
						Token:   tok,
						Project: h.Project,
					})
					if err != nil {
						t.Fatalf("web.NewClient(colliding): %v", err)
					}
					collidingCatch, err := collidingClient.Execute(ctx, core.Request{
						Op:       core.OpCatchup,
						Consumer: "cli-reader",
					})
					if err != nil {
						t.Fatalf("colliding principal catchup: %v", err)
					}
					if collidingCatch.AckedSeq != wantAcked {
						t.Fatalf("colliding principal acked_seq = %d, want %d", collidingCatch.AckedSeq, wantAcked)
					}
				}
			} else {
				// In dual-listener mode, remote token must NOT be accepted on localSrv.
				req, _ := http.NewRequest(http.MethodGet, h.LocalOrigin+"/api/v1/project", nil)
				req.Header.Set("Authorization", "Bearer "+h.Token)
				req.Header.Set(web.VersionHeader, web.APIVersion)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("remote token probe on localSrv: %v", err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusUnauthorized {
					t.Fatalf("remote token on localSrv status = %d, want 401", resp.StatusCode)
				}
			}
		})
	}
}

func TestTokenFlagEmitsWarningWithoutLeakingSecret(t *testing.T) {
	const secret = "tok-super-secret-value-98765"

	t.Run("connect --token warns without leaking secret", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(web.VersionHeader, web.APIVersion)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"proj-123","name":"atlas"}`))
		}))
		defer ts.Close()

		var stdout, stderr bytes.Buffer
		app := cli.NewApp(cli.AppOptions{
			Config:    fileconfig.At(paths),
			Stdin:     strings.NewReader(""),
			Stdout:    &stdout,
			Stderr:    &stderr,
			Lifecycle: testModules().CLIHandlers(nil),
		})
		if code := app.Run(context.Background(), []string{"connect", "lab", ts.URL, "--token", secret}); code != 0 {
			t.Fatalf("connect exited %d, stderr=%q", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "--token-stdin") {
			t.Fatalf("expected --token-stdin warning on stderr, got %q", stderr.String())
		}
		if strings.Contains(stderr.String(), secret) || strings.Contains(stdout.String(), secret) {
			t.Fatalf("secret leaked in output: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})

	t.Run("serve --token warns without leaking secret", func(t *testing.T) {
		paths := config.Paths{Home: t.TempDir()}
		seedLocalProject(t, paths, "atlas")

		ctx, cancel := context.WithCancel(context.Background())
		var stdout, stderr bytes.Buffer
		app := cli.NewApp(cli.AppOptions{
			Config:    fileconfig.At(paths),
			Stdin:     strings.NewReader(""),
			Stdout:    &stdout,
			Stderr:    &stderr,
			Lifecycle: testModules().CLIHandlers(nil),
		})
		done := make(chan int, 1)
		go func() {
			done <- app.Run(ctx, []string{"--project", "atlas", "serve", "--addr", "127.0.0.1:0", "--token", secret})
		}()

		deadline := time.Now().Add(5 * time.Second)
		runDir, err := paths.ProjectRunDir("atlas")
		if err != nil {
			cancel()
			t.Fatalf("ProjectRunDir: %v", err)
		}
		epPath := filepath.Join(runDir, "endpoint.json")
		for time.Now().Before(deadline) {
			if _, statErr := os.Stat(epPath); statErr == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		if code := <-done; code != 0 {
			t.Fatalf("serve exited %d, stderr=%q", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "--token-stdin") {
			t.Fatalf("expected --token-stdin warning on stderr, got %q", stderr.String())
		}
		if strings.Contains(stderr.String(), secret) || strings.Contains(stdout.String(), secret) {
			t.Fatalf("secret leaked in output: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})
}

func TestStartUIAndStartServeRejectCaseMismatchBeforeLock(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	seedLocalProject(t, paths, "atlas")

	assertRunDirEntries := func(t *testing.T, wantEntries []string) {
		t.Helper()
		entries, err := os.ReadDir(paths.RunDir())
		if errors.Is(err, os.ErrNotExist) {
			if len(wantEntries) != 0 {
				t.Fatalf("run dir missing, want entries %v", wantEntries)
			}
			return
		}
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", paths.RunDir(), err)
		}
		got := make([]string, len(entries))
		for i, e := range entries {
			got[i] = e.Name()
		}
		if len(got) != len(wantEntries) {
			t.Fatalf("run dir entries = %v, want %v", got, wantEntries)
		}
		for i := range wantEntries {
			if got[i] != wantEntries[i] {
				t.Fatalf("run dir entries = %v, want %v", got, wantEntries)
			}
		}
	}

	t.Run("no running backend", func(t *testing.T) {
		_, err := testModules().StartUI(context.Background(), UIOptions{
			Paths:       paths,
			ProjectName: "Atlas",
			Addr:        "127.0.0.1:0",
		})
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("StartUI(Atlas) err = %v, want os.ErrExist", err)
		}
		assertCoreCode(t, err, core.ErrConflict)
		assertRunDirEntries(t, nil)

		_, err = testModules().StartServe(context.Background(), ServeOptions{
			Paths:       paths,
			ProjectName: "Atlas",
			Addr:        "127.0.0.1:0",
		})
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("StartServe(Atlas) err = %v, want os.ErrExist", err)
		}
		assertCoreCode(t, err, core.ErrConflict)
		assertRunDirEntries(t, nil)
	})

	t.Run("existing running backend for canonical name", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		h, err := testModules().StartServe(ctx, ServeOptions{
			Paths:       paths,
			ProjectName: "atlas",
			Addr:        "127.0.0.1:0",
		})
		if err != nil {
			t.Fatalf("StartServe(atlas): %v", err)
		}
		defer func() { _ = h.Stop(context.Background()) }()

		_, err = testModules().StartUI(ctx, UIOptions{
			Paths:       paths,
			ProjectName: "Atlas",
			Addr:        "127.0.0.1:0",
		})
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("StartUI(Atlas) with running atlas err = %v, want os.ErrExist", err)
		}
		assertCoreCode(t, err, core.ErrConflict)
		assertRunDirEntries(t, []string{"atlas"})

		_, err = testModules().StartServe(ctx, ServeOptions{
			Paths:       paths,
			ProjectName: "Atlas",
			Addr:        "127.0.0.1:0",
		})
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("StartServe(Atlas) with running atlas err = %v, want os.ErrExist", err)
		}
		assertCoreCode(t, err, core.ErrConflict)
		assertRunDirEntries(t, []string{"atlas"})
	})
}

func TestWrappedCoreError(t *testing.T) {
	sentinel := errors.New("case conflict on project name")
	coreErr := &core.Error{Code: core.ErrConflict, Message: sentinel.Error()}
	wrapped := wrappedCoreError{core: coreErr, err: sentinel}

	if got := wrapped.Error(); got != sentinel.Error() {
		t.Fatalf("Error() = %q, want %q", got, sentinel.Error())
	}
	if !errors.Is(wrapped, sentinel) {
		t.Fatalf("errors.Is(wrapped, sentinel) = false, want true")
	}
	var gotCore *core.Error
	if !errors.As(wrapped, &gotCore) || gotCore != coreErr {
		t.Fatalf("errors.As(wrapped, *core.Error) = (%v, %+v), want %+v", gotCore != nil, gotCore, coreErr)
	}
	assertCoreCode(t, wrapped, core.ErrConflict)
}

func TestGenerateDistinctToken(t *testing.T) {
	primary := "primary-token-value-123456"
	others := map[string]string{
		"alice": "other-token-alice-123456",
		"bob":   "other-token-bob-789012",
	}

	seen := map[string]bool{
		primary:         true,
		others["alice"]: true,
		others["bob"]:   true,
	}
	for range 16 {
		tok := generateDistinctToken(primary, others)
		if !web.ValidToken(tok) {
			t.Fatalf("generateDistinctToken returned invalid token %q", tok)
		}
		if seen[tok] {
			t.Fatalf("generateDistinctToken returned non-distinct token %q", tok)
		}
		seen[tok] = true
	}

	if tok := generateDistinctToken(primary, nil); !web.ValidToken(tok) || tok == primary {
		t.Fatalf("generateDistinctToken(primary, nil) = %q, want distinct valid token", tok)
	}
}

func TestEndpointWriteAndRemoveErrors(t *testing.T) {
	dir := t.TempDir()
	ep := EndpointInfo{
		Version: web.APIVersion,
		Mode:    "ui",
		Origin:  "http://127.0.0.1:4321",
		Project: core.Project{ID: "proj_err", Name: "atlas"},
		Token:   "synthetic-endpoint-token",
	}

	// Empty path rejected by WriteEndpoint.
	if err := WriteEndpoint("   ", ep); err == nil {
		t.Fatal("WriteEndpoint(whitespace) succeeded, want error")
	}

	// Parent path is a regular file so os.MkdirAll fails.
	fileAsParent := filepath.Join(dir, "file-parent")
	if err := os.WriteFile(fileAsParent, []byte("x"), 0o600); err != nil {
		t.Fatalf("write fileAsParent: %v", err)
	}
	if err := WriteEndpoint(filepath.Join(fileAsParent, "endpoint.json"), ep); err == nil {
		t.Fatal("WriteEndpoint(file parent) succeeded, want error")
	}

	// Target path is an existing non-empty directory so os.Rename fails and temp file is cleaned up.
	nonEmptyDir := filepath.Join(dir, "non-empty-dir")
	if err := os.MkdirAll(nonEmptyDir, 0o700); err != nil {
		t.Fatalf("mkdir nonEmptyDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nonEmptyDir, "child"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write child: %v", err)
	}
	if err := WriteEndpoint(nonEmptyDir, ep); err == nil {
		t.Fatal("WriteEndpoint(non-empty dir) succeeded, want error")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dir, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".endpoint-") {
			t.Fatalf("WriteEndpoint leaked temp file %q after rename failure", entry.Name())
		}
	}

	// RemoveEndpoint fails on a non-empty directory (not os.ErrNotExist).
	if err := RemoveEndpoint(nonEmptyDir); err == nil {
		t.Fatal("RemoveEndpoint(non-empty dir) succeeded, want error")
	}

	// RemoveEndpoint succeeds for missing and existing files.
	epPath := filepath.Join(dir, "endpoint.json")
	if err := RemoveEndpoint(epPath); err != nil {
		t.Fatalf("RemoveEndpoint(missing): %v", err)
	}
	if err := WriteEndpoint(epPath, ep); err != nil {
		t.Fatalf("WriteEndpoint(valid): %v", err)
	}
	if err := RemoveEndpoint(epPath); err != nil {
		t.Fatalf("RemoveEndpoint(existing): %v", err)
	}
	if _, err := os.Stat(epPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected endpoint file removed, stat err = %v", err)
	}
}

func TestStopOwnedHandle(t *testing.T) {
	// Nil handle is a safe no-op.
	stopOwnedHandle(nil)

	// Reused handles must never invoke stop.
	reusedCalled := false
	stopOwnedHandle(&ServerHandle{
		ReusedExisting: true,
		stop: func(context.Context) error {
			reusedCalled = true
			return nil
		},
	})
	if reusedCalled {
		t.Fatal("stopOwnedHandle called stop on reused handle")
	}

	// Owned handles invoke stop with a bounded deadline context.
	ownedCalled := false
	hasDeadline := false
	stopOwnedHandle(&ServerHandle{
		ReusedExisting: false,
		stop: func(ctx context.Context) error {
			ownedCalled = true
			_, hasDeadline = ctx.Deadline()
			return nil
		},
	})
	if !ownedCalled {
		t.Fatal("stopOwnedHandle did not call stop on owned handle")
	}
	if !hasDeadline {
		t.Fatal("stopOwnedHandle passed context without deadline")
	}
}

func TestCheckOrReuseLocalBackendErrors(t *testing.T) {
	t.Run("lock missing and endpoint parent is file", func(t *testing.T) {
		dir := t.TempDir()
		fileParent := filepath.Join(dir, "file-parent")
		if err := os.WriteFile(fileParent, []byte("x"), 0o600); err != nil {
			t.Fatalf("write fileParent: %v", err)
		}
		_, _, err := checkOrReuseLocalBackend(
			context.Background(),
			"atlas",
			filepath.Join(dir, "missing", "backend.lock"),
			filepath.Join(fileParent, "endpoint.json"),
		)
		assertCoreCode(t, err, core.ErrInternal)
	})

	t.Run("lock parent is file", func(t *testing.T) {
		dir := t.TempDir()
		fileParent := filepath.Join(dir, "file-parent")
		if err := os.WriteFile(fileParent, []byte("x"), 0o600); err != nil {
			t.Fatalf("write fileParent: %v", err)
		}
		_, _, err := checkOrReuseLocalBackend(
			context.Background(),
			"atlas",
			filepath.Join(fileParent, "backend.lock"),
			filepath.Join(dir, "endpoint.json"),
		)
		assertCoreCode(t, err, core.ErrInternal)
	})

	t.Run("lock path is directory", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX EISDIR behavior for O_RDWR on directory differs on Windows")
		}
		dir := t.TempDir()
		lockDir := filepath.Join(dir, "backend.lock")
		if err := os.MkdirAll(lockDir, 0o700); err != nil {
			t.Fatalf("mkdir lockDir: %v", err)
		}
		_, _, err := checkOrReuseLocalBackend(
			context.Background(),
			"atlas",
			lockDir,
			filepath.Join(dir, "endpoint.json"),
		)
		assertCoreCode(t, err, core.ErrInternal)
	})

	t.Run("unlocked lock exists and endpoint parent is file", func(t *testing.T) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "backend.lock")
		if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
			t.Fatalf("write lockPath: %v", err)
		}
		fileParent := filepath.Join(dir, "file-parent")
		if err := os.WriteFile(fileParent, []byte("x"), 0o600); err != nil {
			t.Fatalf("write fileParent: %v", err)
		}
		_, _, err := checkOrReuseLocalBackend(
			context.Background(),
			"atlas",
			lockPath,
			filepath.Join(fileParent, "endpoint.json"),
		)
		assertCoreCode(t, err, core.ErrInternal)
	})

	t.Run("higher ancestor run dir is file", func(t *testing.T) {
		dir := t.TempDir()
		runFile := filepath.Join(dir, "run")
		if err := os.WriteFile(runFile, []byte("x"), 0o600); err != nil {
			t.Fatalf("write runFile: %v", err)
		}
		_, _, err := checkOrReuseLocalBackend(
			context.Background(),
			"atlas",
			filepath.Join(runFile, "atlas", "backend.lock"),
			filepath.Join(runFile, "atlas", "endpoint.json"),
		)
		assertCoreCode(t, err, core.ErrInternal)
	})

	t.Run("lock missing and endpoint higher ancestor is file", func(t *testing.T) {
		dir := t.TempDir()
		runFile := filepath.Join(dir, "run")
		if err := os.WriteFile(runFile, []byte("x"), 0o600); err != nil {
			t.Fatalf("write runFile: %v", err)
		}
		_, _, err := checkOrReuseLocalBackend(
			context.Background(),
			"atlas",
			filepath.Join(dir, "missing", "backend.lock"),
			filepath.Join(runFile, "atlas", "endpoint.json"),
		)
		assertCoreCode(t, err, core.ErrInternal)
	})
}

func TestIsLockedNonDirAncestor(t *testing.T) {
	dir := t.TempDir()
	fileNode := filepath.Join(dir, "run")
	if err := os.WriteFile(fileNode, []byte("x"), 0o600); err != nil {
		t.Fatalf("write fileNode: %v", err)
	}

	t.Run("immediate parent is file", func(t *testing.T) {
		if locked, err := filelock.IsLocked(filepath.Join(fileNode, "backend.lock")); err == nil || locked {
			t.Fatalf("filelock.IsLocked(file parent) = (%v, %v), want (false, error)", locked, err)
		}
	})

	t.Run("higher ancestor is file", func(t *testing.T) {
		if locked, err := filelock.IsLocked(filepath.Join(fileNode, "atlas", "backend.lock")); err == nil || locked {
			t.Fatalf("filelock.IsLocked(file ancestor) = (%v, %v), want (false, error)", locked, err)
		}
	})
}

func TestCLIHandlerErrorPaths(t *testing.T) {
	newApp := func(t *testing.T, paths *config.Paths, getenv func(string) string) *cli.App {
		t.Helper()
		var stdout, stderr bytes.Buffer
		settings := fileconfig.Provider{Getenv: getenv}
		if paths != nil {
			settings = fileconfig.At(*paths)
		}
		return cli.NewApp(cli.AppOptions{
			Stdout: &stdout,
			Stderr: &stderr,
			Config: settings,
		})
	}

	badHomeEnv := func(key string) string {
		if key == "ESPERANTO_HOME" {
			return "bad\x00home"
		}
		return ""
	}

	t.Run("runConnectCommand invalid flag", func(t *testing.T) {
		app := newApp(t, &config.Paths{Home: t.TempDir()}, nil)
		err := runConnectCommand(context.Background(), app, cli.LifecycleOptions{}, []string{"--bogus"})
		assertCoreCode(t, err, core.ErrInvalid)
	})

	t.Run("runConnectCommand invalid home", func(t *testing.T) {
		app := newApp(t, nil, badHomeEnv)
		err := runConnectCommand(
			context.Background(),
			app,
			cli.LifecycleOptions{},
			[]string{"--token", "synthetic-valid-token-1234", "lab", "https://example.org"},
		)
		assertCoreCode(t, err, core.ErrInvalid)
	})

	t.Run("runConnectCommand unreachable loopback origin", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		addr := ln.Addr().String()
		if err := ln.Close(); err != nil {
			t.Fatalf("ln.Close: %v", err)
		}
		app := newApp(t, &config.Paths{Home: t.TempDir()}, nil)
		err = runConnectCommand(
			context.Background(),
			app,
			cli.LifecycleOptions{},
			[]string{"--token", "synthetic-valid-token-1234", "lab", "http://" + addr},
		)
		assertCoreCode(t, err, core.ErrUnavailable)
	})

	t.Run("runUICommand invalid flag, invalid home, corrupt remote config", func(t *testing.T) {
		app := newApp(t, &config.Paths{Home: t.TempDir()}, nil)
		err := testModules().runUICommand(context.Background(), app, config.ProjectRef{Name: "atlas"}, cli.LifecycleOptions{}, []string{"--bogus"}, nil)
		assertCoreCode(t, err, core.ErrInvalid)

		badHomeApp := newApp(t, nil, badHomeEnv)
		err = testModules().runUICommand(context.Background(), badHomeApp, config.ProjectRef{Name: "atlas"}, cli.LifecycleOptions{}, nil, nil)
		assertCoreCode(t, err, core.ErrInvalid)

		home := t.TempDir()
		paths := config.Paths{Home: home}
		if err := os.WriteFile(fileconfig.ConfigFile(paths.Home), []byte("{not-json"), 0o600); err != nil {
			t.Fatalf("write corrupt config: %v", err)
		}
		corruptApp := newApp(t, &paths, nil)
		err = testModules().runUICommand(context.Background(), corruptApp, config.ProjectRef{Server: "lab", Name: "atlas"}, cli.LifecycleOptions{}, nil, nil)
		assertCoreCode(t, err, core.ErrInternal)
	})

	t.Run("runServeCommand invalid flag, invalid home, invalid addr", func(t *testing.T) {
		app := newApp(t, &config.Paths{Home: t.TempDir()}, nil)
		err := testModules().runServeCommand(context.Background(), app, config.ProjectRef{Name: "atlas"}, cli.LifecycleOptions{}, []string{"--bogus"})
		assertCoreCode(t, err, core.ErrInvalid)

		badHomeApp := newApp(t, nil, badHomeEnv)
		err = testModules().runServeCommand(context.Background(), badHomeApp, config.ProjectRef{Name: "atlas"}, cli.LifecycleOptions{}, nil)
		assertCoreCode(t, err, core.ErrInvalid)

		err = testModules().runServeCommand(context.Background(), app, config.ProjectRef{Name: "atlas"}, cli.LifecycleOptions{}, []string{"--addr", "0.0.0.0:9999"})
		assertCoreCode(t, err, core.ErrInvalid)
	})

	t.Run("readBoundedToken reader error", func(t *testing.T) {
		_, err := readBoundedToken(iotest.ErrReader(errors.New("stdin boom")))
		assertCoreCode(t, err, core.ErrInternal)
	})
}

func TestConnectValidationErrorTypes(t *testing.T) {
	validPaths := config.Paths{Home: t.TempDir()}
	validToken := "synthetic-valid-token-1234"
	validOrigin := "https://example.org"

	t.Run("empty and whitespace home", func(t *testing.T) {
		for _, home := range []string{"", "   \t\n  "} {
			_, err := Connect(context.Background(), fileconfig.At(config.Paths{Home: home}), "lab", validOrigin, validToken)
			if !errors.Is(err, config.ErrInvalidHome) {
				t.Fatalf("Connect(home=%q) err = %v, want errors.Is(config.ErrInvalidHome)", home, err)
			}
			assertCoreCode(t, err, core.ErrInvalid)
		}
	})

	t.Run("invalid server alias", func(t *testing.T) {
		for _, alias := range []string{"", "../bad", "bad alias", "bad/alias"} {
			_, err := Connect(context.Background(), fileconfig.At(validPaths), alias, validOrigin, validToken)
			assertCoreCode(t, err, core.ErrInvalid)
		}
	})

	t.Run("invalid origin", func(t *testing.T) {
		for _, rawURL := range []string{"", "not-a-url", "http://example.org", "https://example.org/path"} {
			_, err := Connect(context.Background(), fileconfig.At(validPaths), "lab", rawURL, validToken)
			assertCoreCode(t, err, core.ErrInvalid)
		}
	})

	t.Run("invalid and blank token", func(t *testing.T) {
		for _, token := range []string{"", "   ", "bad token"} {
			_, err := Connect(context.Background(), fileconfig.At(validPaths), "lab", validOrigin, token)
			assertCoreCode(t, err, core.ErrInvalid)
		}
	})

	t.Run("nil ctx safety", func(t *testing.T) {
		wantProj := core.Project{ID: "proj_nil_ctx", Name: "atlas"}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set(web.VersionHeader, web.APIVersion)
			_ = json.NewEncoder(w).Encode(wantProj)
		}))
		t.Cleanup(srv.Close)

		// Validation path with nil ctx must not panic.
		var nilCtx context.Context
		_, err := Connect(nilCtx, fileconfig.At(config.Paths{Home: ""}), "lab", validOrigin, validToken)
		if !errors.Is(err, config.ErrInvalidHome) {
			t.Fatalf("Connect(nil, empty home) err = %v, want errors.Is(config.ErrInvalidHome)", err)
		}
		assertCoreCode(t, err, core.ErrInvalid)

		// Live check + config save path with nil ctx must not panic.
		gotProj, err := Connect(nilCtx, fileconfig.At(config.Paths{Home: t.TempDir()}), "lab", srv.URL, validToken)
		if err != nil {
			t.Fatalf("Connect(nil, valid): %v", err)
		}
		if gotProj != wantProj {
			t.Fatalf("Connect(nil, valid) project = %+v, want %+v", gotProj, wantProj)
		}
	})
}

func TestHybridConnectorCaseCollisionReturnsConflict(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	dbPath, err := sqlite.ProjectDB(paths.Home, "atlas")
	if err != nil {
		t.Fatalf("ProjectDB: %v", err)
	}
	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{Name: "atlas", CreateIfMissing: true})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}

	conn := testConnector(paths)
	for _, createIfMissing := range []bool{false, true} {
		_, err := conn.Open(context.Background(), config.ProjectRef{Name: "Atlas"}, createIfMissing)
		assertCoreCode(t, err, core.ErrConflict)
	}
}

func TestExplicitEmptyTokenRejected(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		stdin       string
		wantContain string
	}{
		{
			name:        "serve explicit empty token",
			args:        []string{"--project", "atlas", "serve", "--token", "", "--json"},
			wantContain: "invalid token format",
		},
		{
			name:        "serve explicit empty token with token-stdin",
			args:        []string{"--project", "atlas", "serve", "--token", "", "--token-stdin", "--json"},
			stdin:       "valid-secret-token\n",
			wantContain: "cannot use both --token and --token-stdin",
		},
		{
			name:        "connect explicit empty token",
			args:        []string{"connect", "lab", "https://example.org", "--token", "", "--json"},
			wantContain: "invalid token format",
		},
		{
			name:        "connect explicit empty token with token-stdin",
			args:        []string{"connect", "lab", "https://example.org", "--token", "", "--token-stdin", "--json"},
			stdin:       "valid-secret-token\n",
			wantContain: "cannot use both --token and --token-stdin",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			paths := config.Paths{Home: t.TempDir()}
			var stdout, stderr bytes.Buffer
			app := cli.NewApp(cli.AppOptions{
				Config:    fileconfig.At(paths),
				Stdin:     strings.NewReader(tc.stdin),
				Stdout:    &stdout,
				Stderr:    &stderr,
				Lifecycle: testModules().CLIHandlers(nil),
			})
			code := app.Run(context.Background(), tc.args)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), `"invalid"`) {
				t.Fatalf("stderr missing invalid error code: %s", stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantContain) {
				t.Fatalf("stderr missing %q: %s", tc.wantContain, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Fatalf("expected empty stdout on error, got %q", stdout.String())
			}
			// Ensure serve did not auto-generate a token or create a DB/lock.
			entries, err := os.ReadDir(paths.Home)
			if err != nil {
				t.Fatalf("ReadDir(home): %v", err)
			}
			if len(entries) != 0 {
				t.Fatalf("expected home untouched, got entries: %v", entries)
			}
		})
	}
}

func TestFileLockRejectsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX O_NOFOLLOW semantics only")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	// Ensure exact 0644 regardless of umask.
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatalf("chmod target: %v", err)
	}
	lockPath := filepath.Join(dir, "backend.lock")
	if err := os.Symlink(target, lockPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if lock, ok, err := filelock.TryAcquire(lockPath); err == nil || ok || lock != nil {
		if lock != nil {
			_ = lock.Release()
		}
		t.Fatalf("filelock.TryAcquire(symlink) = (%v, %v, %v), want error", lock, ok, err)
	}
	if locked, err := filelock.IsLocked(lockPath); err == nil || locked {
		t.Fatalf("filelock.IsLocked(symlink) = (%v, %v), want error", locked, err)
	}

	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Fatalf("symlink target mode changed to %o, want 0644", perm)
	}
}

func TestReadEndpointBoundsAndSymlink(t *testing.T) {
	dir := t.TempDir()

	// Missing file preserves os.ErrNotExist.
	if _, err := ReadEndpoint(filepath.Join(dir, "missing.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadEndpoint(missing) err = %v, want os.ErrNotExist", err)
	}

	// Oversized file is rejected.
	bigPath := filepath.Join(dir, "big.json")
	if err := os.WriteFile(bigPath, bytes.Repeat([]byte("a"), maxEndpointBytes+1), 0o600); err != nil {
		t.Fatalf("write big endpoint: %v", err)
	}
	if _, err := ReadEndpoint(bigPath); err == nil {
		t.Fatal("ReadEndpoint(oversized) succeeded, want error")
	}

	// Directory is rejected as non-regular.
	if _, err := ReadEndpoint(dir); err == nil {
		t.Fatal("ReadEndpoint(dir) succeeded, want error")
	}

	if runtime.GOOS != "windows" {
		target := filepath.Join(dir, "target.json")
		if err := os.WriteFile(target, []byte(`{"version":"1"}`), 0o600); err != nil {
			t.Fatalf("write target: %v", err)
		}
		linkPath := filepath.Join(dir, "endpoint.json")
		if err := os.Symlink(target, linkPath); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if _, err := ReadEndpoint(linkPath); err == nil {
			t.Fatal("ReadEndpoint(symlink) succeeded, want error")
		}
	}
}

func TestRequireHostHandlerSecurityHeaders(t *testing.T) {
	guard := requireHostHandler("board.example.org", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		path        string
		wantVersion string
	}{
		{path: "/", wantVersion: ""},
		{path: "/api/v1/op", wantVersion: web.APIVersion},
	}

	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "https://evil.example"+tc.path, nil)
			req.Host = "evil.example"
			rec := httptest.NewRecorder()
			guard.ServeHTTP(rec, req)

			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", rec.Code)
			}
			for _, hdr := range []string{
				"Content-Security-Policy",
				"Cache-Control",
				"X-Content-Type-Options",
				"X-Frame-Options",
				"Referrer-Policy",
				"Cross-Origin-Resource-Policy",
				"Cross-Origin-Opener-Policy",
			} {
				if rec.Header().Get(hdr) == "" {
					t.Errorf("missing security header %s on 403 for %s", hdr, tc.path)
				}
			}
			if got := rec.Header().Get(web.VersionHeader); got != tc.wantVersion {
				t.Errorf("%s = %q, want %q", web.VersionHeader, got, tc.wantVersion)
			}
		})
	}
}

type incorrectAlias struct{ config.Provider }

func (incorrectAlias) LookupServer(context.Context, string) (config.ServerConfig, bool, error) {
	// An invalid origin also detects validation in the wrong order.
	return config.ServerConfig{Name: "different", URL: "invalid", Token: "synthetic-secret"}, true, nil
}

func TestRejectUnexpectedProfileAliasBeforeDial(t *testing.T) {
	for _, needUI := range []bool{false, true} {
		_, err := resolveRemote(t.Context(), incorrectAlias{}, config.ProjectRef{Server: "lab", Name: "atlas"}, needUI)
		assertCoreCode(t, err, core.ErrConflict)
		if strings.Contains(err.Error(), "synthetic-secret") {
			t.Fatal("alias conflict included a credential")
		}
	}
}

func TestConnectAliasRemembersProjectID(t *testing.T) {
	// A tunnel can be repointed to another server with the same project
	// name and token. Only a new explicit connect should trust its ID.
	var replaced atomic.Bool
	var dispatched atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/project" {
			dispatched.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(web.VersionHeader, web.APIVersion)
		p := core.Project{Name: "atlas", ID: "original"}
		if replaced.Load() {
			p.ID = "replacement"
		}
		_ = json.NewEncoder(w).Encode(p)
	}))
	t.Cleanup(srv.Close)

	profile := fileconfig.At(config.Paths{Home: t.TempDir()})
	ctx := t.Context()
	ref := config.ProjectRef{Server: "lab", Name: "atlas"}
	connect := func(want string) {
		t.Helper()
		p, err := Connect(ctx, profile, ref.Server, srv.URL, "test-token")
		if err != nil || p.ID != want {
			t.Fatalf("connect got %+v, %v", p, err)
		}
	}
	connect("original")
	replaced.Store(true)
	_, err := resolveRemote(ctx, profile, ref, true)
	assertCoreCode(t, err, core.ErrConflict)
	connector := (Modules{Config: profile}).Connector()
	_, err = access.Execute(ctx, connector, ref, core.Request{Op: core.OpPost, Body: "Keep private"})
	assertCoreCode(t, err, core.ErrConflict)
	if dispatched.Load() != 0 {
		t.Error("sent an operation to the wrong project")
	}
	connect("replacement")
	client, err := resolveRemote(ctx, profile, ref, false)
	if err != nil || client.Project.ID != "replacement" {
		t.Fatalf("explicit reconnect got %+v, %v", client.Project, err)
	}

	legacy := config.ServerConfig{Name: "old", URL: srv.URL, Token: "test-token"}
	if err := profile.PutServer(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	ref.Server = legacy.Name
	if _, err := resolveRemote(ctx, profile, ref, false); err != nil {
		t.Fatalf("old alias: %v", err)
	}
	ref.Name = "other"
	_, err = resolveRemote(ctx, profile, ref, false)
	assertCoreCode(t, err, core.ErrConflict)
}
