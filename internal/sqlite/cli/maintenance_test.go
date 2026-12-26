package sqlitecli

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/config/fileconfig"
	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/filelock"
	rt "github.com/1942ILSX/Esperanto/internal/runtime"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
	"github.com/1942ILSX/Esperanto/internal/web"
)

func newMaintenanceTestApp(t *testing.T) (*cli.App, config.Paths, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	paths := config.Paths{Home: home}
	var stdout, stderr bytes.Buffer
	app := cli.NewApp(cli.AppOptions{
		Stdout:      &stdout,
		Stderr:      &stderr,
		Config:      fileconfig.At(paths),
		Connector:   testModules(paths).Connector(),
		Maintenance: Backend{}.MaintenanceHandlers(),
	})
	return app, paths, &stdout, &stderr
}

func seedMaintenanceProject(t *testing.T, paths config.Paths, name string) (string, core.Project) {
	t.Helper()
	dbPath, err := sqlite.ProjectDB(paths.Home, name)
	if err != nil {
		t.Fatalf("ProjectDB(%q): %v", name, err)
	}
	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{Name: name, CreateIfMissing: true})
	if err != nil {
		t.Fatalf("sqlite.Open(%q): %v", dbPath, err)
	}
	proj := store.Project()
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close(): %v", err)
	}
	return dbPath, proj
}

func TestDoctorReadOnlyPreservesLoosePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file permission modes are not checked on Windows")
	}

	app, paths, stdout, stderr := newMaintenanceTestApp(t)
	dbPath, _ := seedMaintenanceProject(t, paths, "alpha")

	if err := os.Chmod(dbPath, 0o644); err != nil {
		t.Fatalf("chmod 0644: %v", err)
	}

	code := app.Run(context.Background(), []string{"--project", "alpha", "doctor", "--json"})
	if code != 0 {
		t.Fatalf("doctor exit code = %d, want 0; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	var out struct {
		SchemaVersion int                 `json:"schema_version"`
		Op            string              `json:"op"`
		Report        sqlite.DoctorReport `json:"report"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode doctor json: %v (raw=%s)", err, stdout.String())
	}
	if out.SchemaVersion != core.SchemaVersion || out.Op != "doctor" {
		t.Fatalf("unexpected envelope: schema_version=%d op=%q", out.SchemaVersion, out.Op)
	}
	if !out.Report.OK {
		t.Fatalf("expected report.OK=true for warn-only permissions, got false: %+v", out.Report.Checks)
	}

	var foundPermWarn bool
	for _, c := range out.Report.Checks {
		if c.Name == "file_permissions" && c.Severity == "warn" {
			foundPermWarn = true
			break
		}
	}
	if !foundPermWarn {
		t.Fatalf("expected file_permissions warning check, got %+v", out.Report.Checks)
	}

	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat db after doctor: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Fatalf("doctor mutated db permissions: got %04o, want 0644", got)
	}
}

func TestRestoreConflictWhenBackendLockHeld(t *testing.T) {
	app, paths, stdout, stderr := newMaintenanceTestApp(t)
	_, _ = seedMaintenanceProject(t, paths, "src")

	backupPath := filepath.Join(t.TempDir(), "src-backup.db")
	code := app.Run(context.Background(), []string{"--project", "src", "backup", "--out", backupPath, "--json"})
	if code != 0 {
		t.Fatalf("backup failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()

	runDir, err := paths.ProjectRunDir("dst")
	if err != nil {
		t.Fatalf("ProjectRunDir: %v", err)
	}
	lockPath := filepath.Join(runDir, "backend.lock")
	lock, acquired, err := filelock.TryAcquire(lockPath)
	if err != nil || !acquired {
		t.Fatalf("filelock.TryAcquire(%q): acquired=%v err=%v", lockPath, acquired, err)
	}
	defer func() { _ = lock.Release() }()

	code = app.Run(context.Background(), []string{"--project", "dst", "restore", "--from", backupPath, "--json"})
	if code != 4 {
		t.Fatalf("restore exit code = %d, want 4 (conflict); stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), `"conflict"`) {
		t.Fatalf("expected conflict error in stderr, got %s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "active backend holds this project") {
		t.Fatalf("expected active backend message in stderr, got %s", stderr.String())
	}
}

func TestRestoreCorruptBackupReturnsInvalidWithoutCreatingDB(t *testing.T) {
	app, paths, stdout, stderr := newMaintenanceTestApp(t)
	_, _ = seedMaintenanceProject(t, paths, "src")

	goodBackup := filepath.Join(t.TempDir(), "good.db")
	code := app.Run(context.Background(), []string{"--project", "src", "backup", "--out", goodBackup, "--json"})
	if code != 0 {
		t.Fatalf("backup failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()

	badBackup := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(badBackup, []byte("not a sqlite database"), 0o600); err != nil {
		t.Fatalf("write corrupt backup: %v", err)
	}

	code = app.Run(context.Background(), []string{"--project", "fresh", "restore", "--from", badBackup, "--json"})
	if code != 2 {
		t.Fatalf("restore corrupt backup exit code = %d, want 2 (invalid); stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), `"invalid"`) {
		t.Fatalf("expected invalid error code in stderr, got %s", stderr.String())
	}

	dbPath, err := sqlite.ProjectDB(paths.Home, "fresh")
	if err != nil {
		t.Fatalf("ProjectDB: %v", err)
	}
	if _, statErr := os.Stat(dbPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no DB at %q after failed restore, stat err=%v", dbPath, statErr)
	}

	runDir, err := paths.ProjectRunDir("fresh")
	if err != nil {
		t.Fatalf("ProjectRunDir: %v", err)
	}
	locked, err := filelock.IsLocked(filepath.Join(runDir, "backend.lock"))
	if err != nil || locked {
		t.Fatalf("expected backend.lock released after failed restore, locked=%v err=%v", locked, err)
	}

	projects, err := (sqlite.Backend{}).List(t.Context(), paths.Home)
	if err != nil {
		t.Fatalf("ListLocalProjects: %v", err)
	}
	for _, p := range projects {
		if p == "fresh" {
			t.Fatalf("expected failed restore not to register project %q in %v", "fresh", projects)
		}
	}

	// A subsequent valid restore into "fresh" must succeed cleanly.
	stdout.Reset()
	stderr.Reset()
	code = app.Run(context.Background(), []string{"--project", "fresh", "restore", "--from", goodBackup, "--json"})
	if code != 0 {
		t.Fatalf("subsequent valid restore failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	// Restoring into an already-existing project must return exit 4 (conflict), not exit 2 (invalid).
	stdout.Reset()
	stderr.Reset()
	code = app.Run(context.Background(), []string{"--project", "fresh", "restore", "--from", goodBackup, "--json"})
	if code != 4 {
		t.Fatalf("restore into existing project exit code = %d, want 4 (conflict); stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), `"conflict"`) {
		t.Fatalf("expected conflict error code in stderr, got %s", stderr.String())
	}
}

func TestCheckBackendRuntimeValidation(t *testing.T) {
	paths := config.Paths{Home: filepath.Join(t.TempDir(), "home")}
	runDir, err := paths.ProjectRunDir("alpha")
	if err != nil {
		t.Fatalf("ProjectRunDir: %v", err)
	}
	lockPath := filepath.Join(runDir, "backend.lock")
	epPath := filepath.Join(runDir, "endpoint.json")

	lock, acquired, err := filelock.TryAcquire(lockPath)
	if err != nil || !acquired {
		t.Fatalf("filelock.TryAcquire: acquired=%v err=%v", acquired, err)
	}
	defer func() { _ = lock.Release() }()

	const secretToken = "synthetic-secret-token-value-123456"

	tests := []struct {
		name      string
		ep        rt.EndpointInfo
		projectID string
		wantOK    bool
		wantSev   string
		wantSub   string
	}{
		{
			name: "valid ui loopback endpoint",
			ep: rt.EndpointInfo{
				Version: web.APIVersion,
				Mode:    "ui",
				Origin:  "http://127.0.0.1:41234",
				Project: core.Project{ID: "PROJ1", Name: "alpha"},
				Token:   secretToken,
			},
			projectID: "PROJ1",
			wantOK:    true,
			wantSev:   "ok",
			wantSub:   "live ui backend on http://127.0.0.1:41234",
		},
		{
			name: "project ID mismatch fails",
			ep: rt.EndpointInfo{
				Version: web.APIVersion,
				Mode:    "ui",
				Origin:  "http://127.0.0.1:41234",
				Project: core.Project{ID: "WRONG", Name: "alpha"},
				Token:   secretToken,
			},
			projectID: "PROJ1",
			wantOK:    false,
			wantSev:   "fail",
			wantSub:   "project ID",
		},
		{
			name: "ui non-loopback origin fails",
			ep: rt.EndpointInfo{
				Version: web.APIVersion,
				Mode:    "ui",
				Origin:  "https://example.org",
				Project: core.Project{ID: "PROJ1", Name: "alpha"},
				Token:   secretToken,
			},
			projectID: "PROJ1",
			wantOK:    false,
			wantSev:   "fail",
			wantSub:   "loopback HTTP origin",
		},
		{
			name: "non-loopback local_origin fails",
			ep: rt.EndpointInfo{
				Version:     web.APIVersion,
				Mode:        "serve",
				Origin:      "https://example.org",
				LocalOrigin: "http://10.0.0.1:8080",
				Project:     core.Project{ID: "PROJ1", Name: "alpha"},
				Token:       secretToken,
			},
			projectID: "PROJ1",
			wantOK:    false,
			wantSev:   "fail",
			wantSub:   "local_origin",
		},
		{
			name: "serve remote origin with loopback local_origin ok",
			ep: rt.EndpointInfo{
				Version:     web.APIVersion,
				Mode:        "serve",
				Origin:      "https://example.org",
				LocalOrigin: "http://127.0.0.1:45678",
				Project:     core.Project{ID: "PROJ1", Name: "alpha"},
				Token:       secretToken,
			},
			projectID: "PROJ1",
			wantOK:    true,
			wantSev:   "ok",
			wantSub:   "live serve backend on https://example.org",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := rt.WriteEndpoint(epPath, tc.ep); err != nil {
				t.Fatalf("rt.WriteEndpoint: %v", err)
			}
			got := checkBackendRuntime(paths, "alpha", tc.projectID)
			if got.OK != tc.wantOK || got.Severity != tc.wantSev {
				t.Fatalf("checkBackendRuntime() = %+v, want ok=%v severity=%q", got, tc.wantOK, tc.wantSev)
			}
			if !strings.Contains(got.Detail, tc.wantSub) {
				t.Fatalf("detail %q does not contain %q", got.Detail, tc.wantSub)
			}
			if strings.Contains(got.Detail, secretToken) {
				t.Fatalf("detail leaked endpoint token: %q", got.Detail)
			}
		})
	}
}

func TestBackupAndExportWhileBackendActive(t *testing.T) {
	app, paths, stdout, stderr := newMaintenanceTestApp(t)
	dbPath, proj := seedMaintenanceProject(t, paths, "live")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h, err := testModules(paths).StartServe(ctx, rt.ServeOptions{
		Paths:       paths,
		ProjectName: "live",
		Addr:        "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("StartServe: %v", err)
	}
	defer func() { _ = h.Stop(context.Background()) }()

	var origPerm os.FileMode
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dbPath)
		if err != nil {
			t.Fatalf("stat live db: %v", err)
		}
		origPerm = info.Mode().Perm()
	}

	client, err := web.NewClient(web.ClientConfig{
		Origin:  h.Origin,
		Token:   h.Token,
		Project: proj,
	})
	if err != nil {
		t.Fatalf("web.NewClient: %v", err)
	}

	// Seed an initial post so exports and backup are non-empty before racing.
	postViaHTTP := func(idx int) error {
		_, err := client.Execute(ctx, core.Request{
			Op:    core.OpPost,
			Title: fmt.Sprintf("post-%d", idx),
			Body:  fmt.Sprintf("concurrent write body %d", idx),
			Track: "ops",
			Kind:  core.KindNote,
		})
		return err
	}

	if err := postViaHTTP(0); err != nil {
		t.Fatalf("seed post: %v", err)
	}

	// Drive concurrent writes against the live backend during export and backup.
	var written atomic.Int64
	written.Store(1)
	stopWriters := make(chan struct{})
	writerErr := make(chan error, 1)
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for i := 1; ; i++ {
			select {
			case <-stopWriters:
				return
			default:
			}
			if err := postViaHTTP(i); err != nil {
				select {
				case <-stopWriters:
					return
				default:
				}
				writerErr <- err
				return
			}
			written.Add(1)
			time.Sleep(5 * time.Millisecond)
		}
	}()

	// Wait until several concurrent writes have landed.
	deadline := time.Now().Add(2 * time.Second)
	for written.Load() < 4 && time.Now().Before(deadline) {
		select {
		case err := <-writerErr:
			close(stopWriters)
			<-writerDone
			t.Fatalf("concurrent HTTP writer failed during warmup: %v", err)
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := written.Load(); got < 4 {
		close(stopWriters)
		<-writerDone
		select {
		case err := <-writerErr:
			t.Fatalf("concurrent HTTP writer failed during warmup: %v", err)
		default:
		}
		t.Fatalf("timed out waiting for concurrent writes: got %d, want >= 4", got)
	}

	outDir := t.TempDir()
	jsonlPath := filepath.Join(outDir, "live.jsonl")
	mdPath := filepath.Join(outDir, "live.md")
	backupPath := filepath.Join(outDir, "live.db")

	stdout.Reset()
	stderr.Reset()
	if code := app.Run(ctx, []string{"--project", "live", "export", "--format", "jsonl", "--out", jsonlPath, "--json"}); code != 0 {
		close(stopWriters)
		<-writerDone
		t.Fatalf("live export jsonl failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := app.Run(ctx, []string{"--project", "live", "export", "--format", "markdown", "--out", mdPath, "--json"}); code != 0 {
		close(stopWriters)
		<-writerDone
		t.Fatalf("live export markdown failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := app.Run(ctx, []string{"--project", "live", "backup", "--out", backupPath, "--json"}); code != 0 {
		close(stopWriters)
		<-writerDone
		t.Fatalf("live backup failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	close(stopWriters)
	<-writerDone
	select {
	case err := <-writerErr:
		t.Fatalf("concurrent HTTP writer failed: %v", err)
	default:
	}

	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatalf("read outDir: %v", err)
	}
	wantNames := []string{"live.db", "live.jsonl", "live.md"}
	gotNames := make([]string, 0, len(entries))
	for _, entry := range entries {
		gotNames = append(gotNames, entry.Name())
	}
	if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("outDir entries = %v, want %v", gotNames, wantNames)
	}

	// Verify JSONL export integrity and no cursor_secret leakage.
	params := url.Values{
		"mode":    {"ro"},
		"_pragma": {"query_only(1)", "busy_timeout(5000)"},
	}
	slashPath := filepath.ToSlash(dbPath)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	roDSN := (&url.URL{Scheme: "file", Path: slashPath, RawQuery: params.Encode()}).String()
	roDB, err := sql.Open("sqlite", roDSN)
	if err != nil {
		t.Fatalf("open live db read-only: %v", err)
	}
	defer roDB.Close()
	var liveCursorSecret string
	if err := roDB.QueryRowContext(ctx, `SELECT cursor_secret FROM project_meta WHERE id = 1`).Scan(&liveCursorSecret); err != nil {
		t.Fatalf("query live cursor_secret: %v", err)
	}
	if liveCursorSecret == "" {
		t.Fatal("expected non-empty live cursor_secret")
	}

	jsonlBytes, err := os.ReadFile(jsonlPath)
	if err != nil {
		t.Fatalf("read jsonl export: %v", err)
	}
	if strings.Contains(string(jsonlBytes), "cursor_secret") {
		t.Fatal("live jsonl export leaked cursor_secret")
	}
	if strings.Contains(string(jsonlBytes), liveCursorSecret) {
		t.Fatal("live jsonl export leaked live cursor_secret value")
	}
	var jsonlPosts int
	var lastSeq int64
	sc := bufio.NewScanner(bytes.NewReader(jsonlBytes))
	for sc.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("invalid jsonl line: %v", err)
		}
		switch rec["type"] {
		case "post":
			jsonlPosts++
		case "event":
			seq := int64(rec["seq"].(float64))
			if seq <= lastSeq {
				t.Fatalf("non-monotonic event seq: %d after %d", seq, lastSeq)
			}
			lastSeq = seq
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan jsonl: %v", err)
	}
	if jsonlPosts == 0 {
		t.Fatal("live jsonl export contained 0 posts")
	}

	// Verify Markdown export.
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read markdown export: %v", err)
	}
	if strings.Contains(string(mdBytes), liveCursorSecret) {
		t.Fatal("live markdown export leaked live cursor_secret value")
	}
	if !strings.Contains(string(mdBytes), "post-0") || !strings.Contains(string(mdBytes), proj.ID) {
		t.Fatalf("live markdown export missing expected content:\n%s", string(mdBytes))
	}

	// Permissions on live DB must be unchanged.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dbPath)
		if err != nil {
			t.Fatalf("stat live db after maintenance: %v", err)
		}
		if got := info.Mode().Perm(); got != origPerm {
			t.Fatalf("live maintenance changed db permissions: got %04o, want %04o", got, origPerm)
		}
	}

	// Restore the live backup into a fresh project and verify doctor passes.
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(ctx, []string{"--project", "live-restored", "restore", "--from", backupPath, "--json"}); code != 0 {
		t.Fatalf("restore from live backup failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := app.Run(ctx, []string{"--project", "live-restored", "doctor", "--json"}); code != 0 {
		t.Fatalf("doctor on restored live backup failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	// Doctor on the still-live project must also report healthy.
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(ctx, []string{"--project", "live", "doctor", "--json"}); code != 0 {
		t.Fatalf("doctor on live project failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestMaintenanceMissingProjectReturnsNotFound(t *testing.T) {
	outDir := t.TempDir()
	cases := []struct {
		name string
		args []string
	}{
		{
			name: "backup",
			args: []string{"--project", "missing", "backup", "--out", filepath.Join(outDir, "missing.db"), "--json"},
		},
		{
			name: "export",
			args: []string{"--project", "missing", "export", "--format", "jsonl", "--out", filepath.Join(outDir, "missing.jsonl"), "--json"},
		},
		{
			name: "doctor",
			args: []string{"--project", "missing", "doctor", "--json"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, _, stdout, stderr := newMaintenanceTestApp(t)
			code := app.Run(context.Background(), tc.args)
			if code != 3 {
				t.Fatalf("%s missing project exit code = %d, want 3 (not_found); stdout=%s stderr=%s",
					tc.name, code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), `"not_found"`) {
				t.Fatalf("%s stderr missing not_found code: %s", tc.name, stderr.String())
			}
			if !strings.Contains(stderr.String(), "does not exist") {
				t.Fatalf("%s stderr missing %q: %s", tc.name, "does not exist", stderr.String())
			}
		})
	}
}

func TestMaintenanceTextOutputModes(t *testing.T) {
	app, paths, stdout, stderr := newMaintenanceTestApp(t)
	_, proj := seedMaintenanceProject(t, paths, "textdemo")

	outDir := t.TempDir()
	backupPath := filepath.Join(outDir, "textdemo.db")
	mdPath := filepath.Join(outDir, "textdemo.md")

	// backup (text mode)
	if code := app.Run(context.Background(), []string{"--project", "textdemo", "backup", "--out", backupPath}); code != 0 {
		t.Fatalf("backup text failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	wantBackup := fmt.Sprintf("Backed up project %s (%s) to %s", proj.Name, proj.ID, backupPath)
	if !strings.Contains(stdout.String(), wantBackup) {
		t.Fatalf("backup text output = %q, want substring %q", stdout.String(), wantBackup)
	}

	// export --format markdown (text mode)
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"--project", "textdemo", "export", "--format", "markdown", "--out", mdPath}); code != 0 {
		t.Fatalf("export markdown text failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	wantExport := fmt.Sprintf("Exported project %s (%s) as markdown to %s", proj.Name, proj.ID, mdPath)
	if !strings.Contains(stdout.String(), wantExport) {
		t.Fatalf("export text output = %q, want substring %q", stdout.String(), wantExport)
	}
	if !strings.Contains(stdout.String(), "Counts: posts=0 items=0 relations=0 events=0 tracks=0") {
		t.Fatalf("export text output missing counts line: %q", stdout.String())
	}

	// restore (text mode)
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"--project", "textdemo-restored", "restore", "--from", backupPath}); code != 0 {
		t.Fatalf("restore text failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	for _, want := range []string{
		"Restored project textdemo-restored (",
		"Generation: ",
		" -> ",
		"Verified counts: posts=0 items=0 relations=0 events=0 tracks=0",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("restore text output missing %q:\n%s", want, stdout.String())
		}
	}

	// doctor (healthy text mode)
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"--project", "textdemo-restored", "doctor"}); code != 0 {
		t.Fatalf("doctor healthy text failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	for _, want := range []string{
		"Project: textdemo-restored (",
		"Status: ok",
		"Checks:",
		"[ok  ] integrity_check:",
		"[ok  ] backend_runtime: no active backend (direct mode)",
		"Counts: posts=0 (active=0, superseded=0)",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("doctor healthy text output missing %q:\n%s", want, stdout.String())
		}
	}

	// writeDoctorText formatting with warn and fail checks.
	var docBuf bytes.Buffer
	sample := sqlite.DoctorReport{
		Project:       core.Project{ID: "PROJ-TEST", Name: "sample"},
		Path:          filepath.Join(outDir, "sample.db"),
		SchemaVersion: 2,
		Generation:    "gen-1",
		OK:            false,
		Checks: []sqlite.DoctorCheck{
			{Name: "integrity_check", OK: true, Severity: "ok", Detail: "ok"},
			{Name: "file_permissions", OK: false, Severity: "warn", Detail: "overly permissive mode: sample.db (0644)"},
			{Name: "backend_runtime", OK: false, Severity: "fail", Detail: "endpoint.json unreadable"},
		},
		Stats: sqlite.DoctorStats{
			Posts:           3,
			ActivePosts:     2,
			SupersededPosts: 1,
			Items:           2,
			OpenItems:       1,
			UnverifiedItems: 1,
			Relations:       4,
			Events:          7,
			Tracks:          1,
		},
	}
	if err := writeDoctorText(&docBuf, sample); err != nil {
		t.Fatalf("writeDoctorText: %v", err)
	}
	gotDoc := docBuf.String()
	for _, want := range []string{
		"Project: sample (PROJ-TEST)",
		"Schema: v2  Generation: gen-1",
		"Status: fail",
		"  [ok  ] integrity_check: ok",
		"  [warn] file_permissions: overly permissive mode: sample.db (0644)",
		"  [fail] backend_runtime: endpoint.json unreadable",
		"Counts: posts=3 (active=2, superseded=1) items=2 (open=1, unverified=1) relations=4 events=7 tracks=1",
	} {
		if !strings.Contains(gotDoc, want) {
			t.Fatalf("writeDoctorText output missing %q:\n%s", want, gotDoc)
		}
	}
}

func TestCheckBackendRuntimeCorruptAndMismatchedEndpointMatrix(t *testing.T) {
	app, paths, stdout, stderr := newMaintenanceTestApp(t)
	_, proj := seedMaintenanceProject(t, paths, "atlas")

	runDir, err := paths.ProjectRunDir("atlas")
	if err != nil {
		t.Fatalf("ProjectRunDir: %v", err)
	}
	lockPath := filepath.Join(runDir, "backend.lock")
	epPath := filepath.Join(runDir, "endpoint.json")

	lock, acquired, err := filelock.TryAcquire(lockPath)
	if err != nil || !acquired {
		t.Fatalf("filelock.TryAcquire(%q): acquired=%v err=%v", lockPath, acquired, err)
	}
	locked := true
	defer func() {
		if locked {
			_ = lock.Release()
		}
	}()

	const validToken = "synthetic-valid-token-value-123456"
	validEP := rt.EndpointInfo{
		Version:     web.APIVersion,
		Mode:        "ui",
		Origin:      "http://127.0.0.1:41234",
		LocalOrigin: "http://127.0.0.1:41235",
		Project:     proj,
		Token:       validToken,
	}

	writeEP := func(t *testing.T, ep rt.EndpointInfo) {
		t.Helper()
		if err := rt.WriteEndpoint(epPath, ep); err != nil {
			t.Fatalf("rt.WriteEndpoint: %v", err)
		}
	}

	cases := []struct {
		name    string
		setup   func(t *testing.T)
		wantOK  bool
		wantSev string
		wantSub string
	}{
		{
			name: "missing endpoint.json",
			setup: func(t *testing.T) {
				if err := rt.RemoveEndpoint(epPath); err != nil {
					t.Fatalf("rt.RemoveEndpoint: %v", err)
				}
			},
			wantOK:  false,
			wantSev: "fail",
			wantSub: "endpoint.json unreadable",
		},
		{
			name: "corrupt JSON endpoint.json",
			setup: func(t *testing.T) {
				if err := os.WriteFile(epPath, []byte("{not-json"), 0o600); err != nil {
					t.Fatalf("write corrupt endpoint: %v", err)
				}
			},
			wantOK:  false,
			wantSev: "fail",
			wantSub: "endpoint.json unreadable",
		},
		{
			name: "incompatible version",
			setup: func(t *testing.T) {
				ep := validEP
				ep.Version = "v99"
				writeEP(t, ep)
			},
			wantOK:  false,
			wantSev: "fail",
			wantSub: "incompatible API version",
		},
		{
			name: "invalid mode",
			setup: func(t *testing.T) {
				ep := validEP
				ep.Mode = "invalid"
				writeEP(t, ep)
			},
			wantOK:  false,
			wantSev: "fail",
			wantSub: "invalid mode",
		},
		{
			name: "wrong project name",
			setup: func(t *testing.T) {
				ep := validEP
				ep.Project.Name = "other"
				writeEP(t, ep)
			},
			wantOK:  false,
			wantSev: "fail",
			wantSub: `project "other" does not match "atlas"`,
		},
		{
			name: "wrong project ID",
			setup: func(t *testing.T) {
				ep := validEP
				ep.Project.ID = "PROJ-WRONG"
				writeEP(t, ep)
			},
			wantOK:  false,
			wantSev: "fail",
			wantSub: "project ID",
		},
		{
			name: "invalid token",
			setup: func(t *testing.T) {
				ep := validEP
				ep.Token = "bad token"
				writeEP(t, ep)
			},
			wantOK:  false,
			wantSev: "fail",
			wantSub: "missing a valid token",
		},
		{
			name: "invalid origin",
			setup: func(t *testing.T) {
				ep := validEP
				ep.Origin = "not-a-url"
				writeEP(t, ep)
			},
			wantOK:  false,
			wantSev: "fail",
			wantSub: "invalid origin",
		},
		{
			name: "non-loopback origin for ui mode",
			setup: func(t *testing.T) {
				ep := validEP
				ep.Origin = "https://board.example.org"
				writeEP(t, ep)
			},
			wantOK:  false,
			wantSev: "fail",
			wantSub: "loopback HTTP origin",
		},
		{
			name: "non-loopback local_origin",
			setup: func(t *testing.T) {
				ep := validEP
				ep.LocalOrigin = "https://board.example.org"
				writeEP(t, ep)
			},
			wantOK:  false,
			wantSev: "fail",
			wantSub: "loopback HTTP origin",
		},
		{
			name: "valid ui endpoint with loopback origin and local_origin",
			setup: func(t *testing.T) {
				writeEP(t, validEP)
			},
			wantOK:  true,
			wantSev: "ok",
			wantSub: "live ui backend on http://127.0.0.1:41234",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			got := checkBackendRuntime(paths, "atlas", proj.ID)
			if got.OK != tc.wantOK || got.Severity != tc.wantSev {
				t.Fatalf("checkBackendRuntime() = %+v, want OK=%v Severity=%q", got, tc.wantOK, tc.wantSev)
			}
			if !strings.Contains(got.Detail, tc.wantSub) {
				t.Fatalf("detail %q does not contain %q", got.Detail, tc.wantSub)
			}
			if strings.Contains(got.Detail, validToken) {
				t.Fatalf("detail leaked token: %q", got.Detail)
			}
		})
	}

	// Run doctor through cli.App with a mismatched project ID endpoint in JSON and text modes.
	badIDEP := validEP
	badIDEP.Project.ID = "PROJ-WRONG"
	writeEP(t, badIDEP)

	err = runDoctor(context.Background(), app, config.ProjectRef{Name: "atlas"}, cli.LifecycleOptions{JSON: true})
	var coreErr *core.Error
	if !errors.As(err, &coreErr) || coreErr.Code != core.ErrInternal {
		t.Fatalf("runDoctor(json) err = %v, want *core.Error with Code=%q", err, core.ErrInternal)
	}
	var jsonOut struct {
		SchemaVersion int                 `json:"schema_version"`
		Op            string              `json:"op"`
		Report        sqlite.DoctorReport `json:"report"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &jsonOut); err != nil {
		t.Fatalf("decode doctor json: %v (raw=%s)", err, stdout.String())
	}
	if jsonOut.Report.OK {
		t.Fatalf("expected JSON doctor report.OK=false, got checks=%+v", jsonOut.Report.Checks)
	}

	stdout.Reset()
	stderr.Reset()
	code := app.Run(context.Background(), []string{"--project", "atlas", "doctor"})
	if code != 1 {
		t.Fatalf("doctor text exit code = %d, want 1; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "[fail] backend_runtime") {
		t.Fatalf("doctor text stdout missing %q:\n%s", "[fail] backend_runtime", stdout.String())
	}

	// Release lock while leaving endpoint.json on disk -> stale endpoint warning.
	if err := lock.Release(); err != nil {
		t.Fatalf("lock.Release: %v", err)
	}
	locked = false
	stale := checkBackendRuntime(paths, "atlas", proj.ID)
	if !stale.OK || stale.Severity != "warn" {
		t.Fatalf("stale endpoint check = %+v, want OK=true Severity=warn", stale)
	}
	if !strings.Contains(stale.Detail, "stale endpoint.json") {
		t.Fatalf("stale endpoint detail = %q, want mention of stale endpoint.json", stale.Detail)
	}
}

func assertCoreErrorCode(t *testing.T, err error, want string) {
	t.Helper()
	var ce *core.Error
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v (%T), want *core.Error with Code=%q", err, err, want)
	}
	if ce.Code != want {
		t.Fatalf("core.Error.Code = %q, want %q (message=%q)", ce.Code, want, ce.Message)
	}
}

func TestMaintenanceHandlerInputValidation(t *testing.T) {
	app, _, _, _ := newMaintenanceTestApp(t)
	remoteRef := config.ProjectRef{Server: "origin", Name: "alpha"}
	localRef := config.ProjectRef{Name: "alpha"}
	badLocalRef := config.ProjectRef{Name: "../escape"}
	outPath := filepath.Join(t.TempDir(), "out.db")

	invalidHomeApp := cli.NewApp(cli.AppOptions{
		Stdout: &bytes.Buffer{},
		Stderr: &bytes.Buffer{},
		Config: fileconfig.Provider{Getenv: func(key string) string {
			if key == "ESPERANTO_HOME" {
				return "bad\x00home"
			}
			return ""
		}},
		Maintenance: Backend{}.MaintenanceHandlers(),
	})

	cases := []struct {
		name string
		call func() error
		want string
	}{
		{
			name: "runBackup nil app",
			call: func() error { return runBackup(nil, nil, localRef, cli.LifecycleOptions{}, outPath) }, //nolint:staticcheck // testing nil ctx fallback
			want: core.ErrUnavailable,
		},
		{
			name: "runBackup blank outPath",
			call: func() error {
				return runBackup(context.Background(), app, localRef, cli.LifecycleOptions{}, "   ")
			},
			want: core.ErrInvalid,
		},
		{
			name: "runBackup remote ref",
			call: func() error {
				return runBackup(context.Background(), app, remoteRef, cli.LifecycleOptions{}, outPath)
			},
			want: core.ErrInvalid,
		},
		{
			name: "runBackup invalid project name",
			call: func() error {
				return runBackup(context.Background(), app, badLocalRef, cli.LifecycleOptions{}, outPath)
			},
			want: core.ErrInvalid,
		},
		{
			name: "runBackup invalid home",
			call: func() error {
				return runBackup(context.Background(), invalidHomeApp, localRef, cli.LifecycleOptions{}, outPath)
			},
			want: core.ErrInvalid,
		},
		{
			name: "runRestore nil app",
			call: func() error { return runRestore(nil, nil, localRef, cli.LifecycleOptions{}, outPath) }, //nolint:staticcheck // testing nil ctx fallback
			want: core.ErrUnavailable,
		},
		{
			name: "runRestore blank fromPath",
			call: func() error {
				return runRestore(context.Background(), app, localRef, cli.LifecycleOptions{}, "  ")
			},
			want: core.ErrInvalid,
		},
		{
			name: "runRestore remote ref",
			call: func() error {
				return runRestore(context.Background(), app, remoteRef, cli.LifecycleOptions{}, outPath)
			},
			want: core.ErrInvalid,
		},
		{
			name: "runExport nil app",
			call: func() error {
				return runExport(nil, nil, localRef, cli.LifecycleOptions{}, "jsonl", outPath) //nolint:staticcheck // testing nil ctx fallback
			},
			want: core.ErrUnavailable,
		},
		{
			name: "runExport blank outPath",
			call: func() error {
				return runExport(context.Background(), app, localRef, cli.LifecycleOptions{}, "jsonl", "")
			},
			want: core.ErrInvalid,
		},
		{
			name: "runExport remote ref",
			call: func() error {
				return runExport(context.Background(), app, remoteRef, cli.LifecycleOptions{}, "jsonl", outPath)
			},
			want: core.ErrInvalid,
		},
		{
			name: "runDoctor nil app",
			call: func() error { return runDoctor(nil, nil, localRef, cli.LifecycleOptions{}) }, //nolint:staticcheck // testing nil ctx fallback
			want: core.ErrUnavailable,
		},
		{
			name: "runDoctor remote ref",
			call: func() error {
				return runDoctor(context.Background(), app, remoteRef, cli.LifecycleOptions{})
			},
			want: core.ErrInvalid,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertCoreErrorCode(t, tc.call(), tc.want)
		})
	}
}

func TestMaintenanceBackupRestoreExportEdgeErrors(t *testing.T) {
	app, paths, _, _ := newMaintenanceTestApp(t)
	_, _ = seedMaintenanceProject(t, paths, "edges")
	dir := t.TempDir()
	ref := config.ProjectRef{Name: "edges"}

	existingFile := filepath.Join(dir, "exists.out")
	if err := os.WriteFile(existingFile, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write existing sentinel: %v", err)
	}

	t.Run("runBackup existing destination conflict", func(t *testing.T) {
		err := runBackup(context.Background(), app, ref, cli.LifecycleOptions{}, existingFile)
		assertCoreErrorCode(t, err, core.ErrConflict)
	})

	t.Run("runRestore missing backup not found", func(t *testing.T) {
		missing := filepath.Join(dir, "no-such-backup.db")
		err := runRestore(context.Background(), app, config.ProjectRef{Name: "edges-new"}, cli.LifecycleOptions{}, missing)
		assertCoreErrorCode(t, err, core.ErrNotFound)
	})

	t.Run("runExport unsupported format invalid", func(t *testing.T) {
		err := runExport(context.Background(), app, ref, cli.LifecycleOptions{}, "xml", filepath.Join(dir, "out.xml"))
		assertCoreErrorCode(t, err, core.ErrInvalid)
	})

	t.Run("runExport existing destination conflict", func(t *testing.T) {
		err := runExport(context.Background(), app, ref, cli.LifecycleOptions{}, "jsonl", existingFile)
		assertCoreErrorCode(t, err, core.ErrConflict)
	})
}

func TestRunDoctorFTSDriftEmitsReportAndReturnsInternal(t *testing.T) {
	app, paths, stdout, _ := newMaintenanceTestApp(t)
	dbPath, _ := seedMaintenanceProject(t, paths, "drifted")

	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{CreateIfMissing: false})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if err := store.Write(context.Background(), func(tx core.WriteTx) error {
		return tx.InsertPost(core.Post{
			ID:        "P0001",
			Author:    "alice",
			CreatedAt: "2026-12-24T12:00:00Z",
			Title:     "Indexed post",
			Kind:      core.KindNote,
			Track:     "ops",
			Body:      "body",
			RootID:    "P0001",
			CurrentID: "P0001",
			Version:   1,
		})
	}); err != nil {
		_ = store.Close()
		t.Fatalf("InsertPost: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}

	slashPath := filepath.ToSlash(dbPath)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	dsn := (&url.URL{Scheme: "file", Path: slashPath, RawQuery: url.Values{"_pragma": {"busy_timeout(5000)"}}.Encode()}).String()
	rawDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	if _, err := rawDB.Exec(`DELETE FROM posts_fts WHERE post_id = 'P0001'`); err != nil {
		_ = rawDB.Close()
		t.Fatalf("delete fts row: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	// JSON mode must emit the report AND return ErrInternal.
	err = runDoctor(context.Background(), app, config.ProjectRef{Name: "drifted"}, cli.LifecycleOptions{JSON: true})
	assertCoreErrorCode(t, err, core.ErrInternal)

	var out struct {
		SchemaVersion int                 `json:"schema_version"`
		Op            string              `json:"op"`
		Report        sqlite.DoctorReport `json:"report"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode doctor json: %v (raw=%s)", err, stdout.String())
	}
	if out.Report.OK {
		t.Fatalf("expected report.OK=false on FTS drift: %+v", out.Report.Checks)
	}
	var foundFTS bool
	for _, c := range out.Report.Checks {
		if c.Name == "fts_sync" {
			foundFTS = true
			if c.OK || c.Severity != "fail" || !strings.Contains(c.Detail, "missing=1") {
				t.Fatalf("fts_sync = %+v, want fail containing missing=1", c)
			}
		}
	}
	if !foundFTS {
		t.Fatalf("missing fts_sync check in %+v", out.Report.Checks)
	}

	// Text mode must emit the report AND return ErrInternal.
	stdout.Reset()
	err = runDoctor(context.Background(), app, config.ProjectRef{Name: "drifted"}, cli.LifecycleOptions{JSON: false})
	assertCoreErrorCode(t, err, core.ErrInternal)
	for _, want := range []string{"Status: fail", "[fail] fts_sync:", "missing=1"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("doctor text output missing %q:\n%s", want, stdout.String())
		}
	}
}

func TestIsInvalidBackupError(t *testing.T) {
	if isInvalidBackupError(nil) {
		t.Fatal("isInvalidBackupError(nil) = true, want false")
	}
	if isInvalidBackupError(errors.New("permission denied")) {
		t.Fatal("isInvalidBackupError(unknown) = true, want false")
	}
	if isInvalidBackupError(os.ErrNotExist) {
		t.Fatal("isInvalidBackupError(os.ErrNotExist) = true, want false")
	}
	if isInvalidBackupError(os.ErrExist) {
		t.Fatal("isInvalidBackupError(os.ErrExist) = true, want false")
	}
	if isInvalidBackupError(errors.New("failed integrity_check")) {
		t.Fatal("isInvalidBackupError(unwrapped string) = true, want false")
	}
	if !isInvalidBackupError(sqlite.ErrInvalidBackup) {
		t.Fatal("isInvalidBackupError(sqlite.ErrInvalidBackup) = false, want true")
	}
	if !isInvalidBackupError(fmt.Errorf("wrapped: %w", sqlite.ErrInvalidBackup)) {
		t.Fatal("isInvalidBackupError(wrapped sqlite.ErrInvalidBackup) = false, want true")
	}
}

func TestWriteIndentedJSONAndDoctorTextErrors(t *testing.T) {
	writeErr := errors.New("synthetic write failure")

	t.Run("writeIndentedJSON failing writer", func(t *testing.T) {
		w := &failAfterWriter{remaining: 0, err: writeErr}
		err := writeIndentedJSON(w, map[string]string{"key": "value"})
		assertCoreErrorCode(t, err, core.ErrInternal)
	})

	sample := sqlite.DoctorReport{
		Project:       core.Project{ID: "PROJ-ERR", Name: "sample"},
		Path:          "/synthetic/sample.db",
		SchemaVersion: 2,
		Generation:    "gen-err",
		OK:            false,
		Checks: []sqlite.DoctorCheck{
			{Name: "integrity_check", OK: true, Severity: "ok", Detail: "ok"},
			{Name: "file_permissions", OK: false, Severity: "warn", Detail: "mode 0644"},
			{Name: "fts_sync", OK: false, Severity: "fail", Detail: "missing=1"},
		},
		Stats: sqlite.DoctorStats{
			Posts: 1, ActivePosts: 1, Items: 2, OpenItems: 1, UnverifiedItems: 1,
		},
	}

	t.Run("writeDoctorText renders fail warn and ok checks", func(t *testing.T) {
		var buf bytes.Buffer
		if err := writeDoctorText(&buf, sample); err != nil {
			t.Fatalf("writeDoctorText: %v", err)
		}
		got := buf.String()
		for _, want := range []string{
			"Status: fail",
			"  [ok  ] integrity_check: ok",
			"  [warn] file_permissions: mode 0644",
			"  [fail] fts_sync: missing=1",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("writeDoctorText output missing %q:\n%s", want, got)
			}
		}
	})

	for _, tc := range []struct {
		name      string
		remaining int
	}{
		{name: "header write fails", remaining: 0},
		{name: "check line write fails", remaining: 1},
		{name: "counts line write fails", remaining: 4},
	} {
		t.Run("writeDoctorText "+tc.name, func(t *testing.T) {
			w := &failAfterWriter{remaining: tc.remaining, err: writeErr}
			err := writeDoctorText(w, sample)
			if !errors.Is(err, writeErr) {
				t.Fatalf("writeDoctorText(remaining=%d) err = %v, want %v", tc.remaining, err, writeErr)
			}
		})
	}
}

func TestMaintenanceRejectsProjectCaseMismatch(t *testing.T) {
	app, paths, stdout, stderr := newMaintenanceTestApp(t)
	_, _ = seedMaintenanceProject(t, paths, "atlas")

	tmpDir := t.TempDir()
	backupOut := filepath.Join(tmpDir, "atlas.db")
	exportOut := filepath.Join(tmpDir, "atlas.jsonl")

	// Seed a valid backup for the restore test.
	if code := app.Run(context.Background(), []string{"--project", "atlas", "backup", "--out", backupOut, "--json"}); code != 0 {
		t.Fatalf("seed backup failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	caseMismatchBackup := filepath.Join(tmpDir, "mismatch.db")
	cases := []struct {
		name string
		args []string
	}{
		{name: "backup", args: []string{"--project", "Atlas", "backup", "--out", caseMismatchBackup, "--json"}},
		{name: "restore", args: []string{"--project", "Atlas", "restore", "--from", backupOut, "--json"}},
		{name: "export", args: []string{"--project", "Atlas", "export", "--format", "jsonl", "--out", exportOut, "--json"}},
		{name: "doctor", args: []string{"--project", "Atlas", "doctor", "--json"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout.Reset()
			stderr.Reset()
			code := app.Run(context.Background(), tc.args)
			if code != 4 {
				t.Fatalf("%s exit code = %d, want 4 (conflict); stdout=%s stderr=%s", tc.name, code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), `"conflict"`) {
				t.Fatalf("%s stderr missing conflict code: %s", tc.name, stderr.String())
			}
		})
	}

	for _, p := range []string{caseMismatchBackup, exportOut} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no output file at %q, stat err=%v", p, err)
		}
	}
	runDir, err := paths.ProjectRunDir("Atlas")
	if err != nil {
		t.Fatalf("ProjectRunDir: %v", err)
	}
	if _, err := os.Stat(runDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no run dir at %q, stat err=%v", runDir, err)
	}
}

func TestRestorePreflightFailsBeforeAcquiringLock(t *testing.T) {
	t.Run("missing backup returns not_found without creating lock", func(t *testing.T) {
		app, paths, stdout, stderr := newMaintenanceTestApp(t)
		missing := filepath.Join(t.TempDir(), "does-not-exist.db")

		code := app.Run(context.Background(), []string{"--project", "fresh", "restore", "--from", missing, "--json"})
		if code != 3 {
			t.Fatalf("exit code = %d, want 3 (not_found); stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), `"not_found"`) {
			t.Fatalf("stderr missing not_found: %s", stderr.String())
		}
		runDir, err := paths.ProjectRunDir("fresh")
		if err != nil {
			t.Fatalf("ProjectRunDir: %v", err)
		}
		lockPath := filepath.Join(runDir, "backend.lock")
		if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no backend.lock at %q, stat err=%v", lockPath, err)
		}
	})

	t.Run("non-regular backup returns invalid without creating lock", func(t *testing.T) {
		app, paths, stdout, stderr := newMaintenanceTestApp(t)
		dirPath := t.TempDir()

		code := app.Run(context.Background(), []string{"--project", "fresh", "restore", "--from", dirPath, "--json"})
		if code != 2 {
			t.Fatalf("exit code = %d, want 2 (invalid); stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), `"invalid"`) {
			t.Fatalf("stderr missing invalid: %s", stderr.String())
		}
		runDir, err := paths.ProjectRunDir("fresh")
		if err != nil {
			t.Fatalf("ProjectRunDir: %v", err)
		}
		lockPath := filepath.Join(runDir, "backend.lock")
		if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no backend.lock at %q, stat err=%v", lockPath, err)
		}
	})

	t.Run("non-regular backup WAL sidecar returns invalid without creating lock", func(t *testing.T) {
		app, paths, stdout, stderr := newMaintenanceTestApp(t)
		backupPath := filepath.Join(t.TempDir(), "backup.db")
		if err := os.WriteFile(backupPath, []byte("placeholder"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if err := os.Mkdir(backupPath+"-wal", 0o700); err != nil {
			t.Fatalf("Mkdir: %v", err)
		}

		code := app.Run(context.Background(), []string{"--project", "fresh", "restore", "--from", backupPath, "--json"})
		if code != 2 {
			t.Fatalf("exit code = %d, want 2 (invalid); stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), `"invalid"`) {
			t.Fatalf("stderr missing invalid: %s", stderr.String())
		}
		runDir, err := paths.ProjectRunDir("fresh")
		if err != nil {
			t.Fatalf("ProjectRunDir: %v", err)
		}
		lockPath := filepath.Join(runDir, "backend.lock")
		if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no backend.lock at %q, stat err=%v", lockPath, err)
		}
	})

	t.Run("existing target db and sidecars return conflict without creating lock", func(t *testing.T) {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			name := "db" + suffix
			t.Run(name, func(t *testing.T) {
				app, paths, stdout, stderr := newMaintenanceTestApp(t)
				dbPath, err := sqlite.ProjectDB(paths.Home, "occupied")
				if err != nil {
					t.Fatalf("ProjectDB: %v", err)
				}
				if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
					t.Fatalf("MkdirAll: %v", err)
				}
				if err := os.WriteFile(dbPath+suffix, []byte("x"), 0o600); err != nil {
					t.Fatalf("WriteFile: %v", err)
				}
				// Even with a missing backup, existing target conflict fires first without creating backend.lock.
				missing := filepath.Join(t.TempDir(), "missing.db")
				code := app.Run(context.Background(), []string{"--project", "occupied", "restore", "--from", missing, "--json"})
				if code != 4 {
					t.Fatalf("exit code = %d, want 4 (conflict); stdout=%s stderr=%s", code, stdout.String(), stderr.String())
				}
				if !strings.Contains(stderr.String(), `"conflict"`) {
					t.Fatalf("stderr missing conflict: %s", stderr.String())
				}
				runDir, err := paths.ProjectRunDir("occupied")
				if err != nil {
					t.Fatalf("ProjectRunDir: %v", err)
				}
				lockPath := filepath.Join(runDir, "backend.lock")
				if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected no backend.lock at %q, stat err=%v", lockPath, err)
				}
			})
		}
	})
}

func TestDoctorTextOutput(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	seedMaintenanceProject(t, paths, "atlas")

	var stdout, stderr bytes.Buffer
	app := cli.NewApp(cli.AppOptions{
		Config:      fileconfig.At(paths),
		Stdout:      &stdout,
		Stderr:      &stderr,
		Maintenance: Backend{}.MaintenanceHandlers(),
	})
	if code := app.Run(context.Background(), []string{"--project", "atlas", "doctor"}); code != 0 {
		t.Fatalf("doctor text exited %d: stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "atlas") || !strings.Contains(stdout.String(), "backend_runtime") {
		t.Fatalf("doctor text output missing expected details:\n%s", stdout.String())
	}

	// Missing project errors cleanly for doctor/backup/export, and remote ref is rejected.
	for _, args := range [][]string{
		{"--project", "missing", "doctor"},
		{"--project", "missing", "backup", filepath.Join(t.TempDir(), "out.db")},
		{"--project", "missing", "export", filepath.Join(t.TempDir(), "out.md")},
		{"--project", "lab/atlas", "doctor"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := app.Run(context.Background(), args); code == 0 {
			t.Fatalf("expected non-zero exit for %v", args)
		}
	}
}

func testModules(paths config.Paths) rt.Modules {
	return rt.Modules{Config: fileconfig.At(paths), Backend: Backend{}}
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
