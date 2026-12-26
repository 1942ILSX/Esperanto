package runtime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/1942ILSX/Esperanto"
	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/runtime"
)

// None of the three default implementations are imported by this test.
type memoryProfile struct {
	home  string
	alias config.ServerConfig
}

func (p *memoryProfile) Paths() (config.Paths, error) { return config.Paths{Home: p.home}, nil }
func (*memoryProfile) Identity() string               { return "local-reader" }
func (*memoryProfile) DefaultProject() string         { return "Example" }
func (p *memoryProfile) Servers(context.Context) (map[string]string, error) {
	if p.alias.Name == "" {
		return nil, nil
	}
	return map[string]string{p.alias.Name: p.alias.URL}, nil
}
func (p *memoryProfile) LookupServer(_ context.Context, name string) (config.ServerConfig, bool, error) {
	return p.alias, name == p.alias.Name, nil
}
func (p *memoryProfile) PutServer(_ context.Context, alias config.ServerConfig) error {
	p.alias = alias
	return nil
}

// memoryBoard implements only the operations used here. There is no Store,
// sqlite driver or board.db. Access through HTTP can run on a different goroutine.
type memoryBoard struct {
	mu            sync.Mutex
	post          *core.Post
	opens, closes atomic.Int32
}

func (*memoryBoard) List(context.Context, string) ([]string, error) {
	return []string{"Example"}, nil
}
func (*memoryBoard) Check(_ context.Context, _ string, name string) error {
	if name != "Example" {
		return &core.Error{Code: core.ErrNotFound, Message: "missing"}
	}
	return nil
}
func (b *memoryBoard) Open(ctx context.Context, home, name string, create bool) (backend.Project, error) {
	if err := b.Check(ctx, home, name); err != nil {
		return nil, err
	}
	if b.opens.Add(1) == 1 && !create {
		return nil, &core.Error{Code: core.ErrNotFound, Message: "expected explicit first write"}
	}
	return b, nil
}
func (*memoryBoard) Project() core.Project { return core.Project{ID: "mem-1", Name: "Example"} }
func (b *memoryBoard) Close() error        { b.closes.Add(1); return nil }
func (b *memoryBoard) Execute(ctx context.Context, r core.Request) (core.Result, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := core.Result{Project: b.Project(), SchemaVersion: core.SchemaVersion, RequestID: r.RequestID}
	switch r.Op {
	case core.OpPost:
		b.post = &core.Post{ID: "P0001", Body: r.Body, Author: core.IdentityFromContext(ctx)}
		out.Post = b.post
	case core.OpShow:
		if r.Target != b.post.ID {
			return core.Result{}, &core.Error{Code: core.ErrNotFound, Message: "unexpected target"}
		}
		out.Post = b.post
	case core.OpBrief:
		out.Posts = []core.Post{*b.post}
		out.Generation = core.IdentityFromContext(ctx)
	default:
		return core.Result{}, &core.Error{Code: core.ErrInvalid, Message: "unexpected request"}
	}
	return out, nil
}

// An API client with an in-memory profile needs no local state directory.
type remoteProfile struct{ *memoryProfile }

func (remoteProfile) Paths() (config.Paths, error) {
	return config.Paths{}, config.ErrInvalidHome
}

func TestReplaceableModules(t *testing.T) {
	profile := &memoryProfile{home: filepath.Join(t.TempDir(), "profile")}
	board := &memoryBoard{}
	const page = "<title>Independent UI</title>"
	modules := runtime.Modules{
		Config:  profile,
		Backend: board,
		UI:      fstest.MapFS{"index.html": {Data: []byte(page)}},
	}
	paths, _ := profile.Paths()
	t.Setenv("ESPERANTO_HOME", filepath.Join(profile.home, "wrong"))
	t.Setenv("ESPERANTO_PROJECT", "wrong")
	run := func(want int, input string, args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		app := esperanto.App{
			Config:  modules.Config,
			Backend: modules.Backend,
			UI:      modules.UI,
			Stdin:   strings.NewReader(input),
			Stdout:  &out,
			Stderr:  &errOut,
		}
		code := app.Run(t.Context(), append(args, "--json"))
		if code != want {
			t.Fatalf("%v: exit %d, want %d. %s", args, code, want, errOut.String())
		}
		if input != "" && strings.Contains(out.String()+errOut.String(), strings.TrimSpace(input)) {
			t.Fatal("secret exposed by command")
		}
		return out.String()
	}
	assertBrief := func(principal, project string) {
		t.Helper()
		var args []string
		if project == "" {
			project = profile.DefaultProject()
		} else {
			args = []string{"--project", project}
		}
		var got core.Result
		if err := json.Unmarshal([]byte(run(0, "", append(args, "brief")...)), &got); err != nil {
			t.Fatal(err)
		}
		if got.Project != board.Project() || len(got.Posts) != 1 || got.Posts[0].Body != "first" || got.Posts[0].Author != profile.Identity() || got.Generation != principal {
			t.Fatalf("wrong project, state or identity: %+v", got)
		}

		// A native view selects a project directly and never touches stdio.
		app := esperanto.App{Config: modules.Config, Backend: modules.Backend}
		native, err := app.Execute(t.Context(), project, core.Request{Op: core.OpBrief})
		if err != nil || native.Project != got.Project || native.Generation != principal || len(native.Posts) != 1 || native.Posts[0].Body != got.Posts[0].Body {
			t.Fatalf("native read disagrees with CLI: %+v, %v", native, err)
		}
		record := core.Reference{Project: got.Project, Target: got.Posts[0].ID}
		read, err := app.ReadReference(t.Context(), project, record)
		if err != nil || read.Post == nil || read.Post.Body != "first" {
			t.Fatalf("portable reference failed for %s: %+v, %v", project, read, err)
		}
		record.Project.ID = "another-board"
		var opErr *core.Error
		if _, err := app.ReadReference(t.Context(), project, record); !errors.As(err, &opErr) || opErr.Code != core.ErrConflict {
			t.Fatalf("different project should fail, got %v", err)
		}
	}
	run(0, "", "post", "first")
	assertBrief("local-reader", "")
	run(6, "", "doctor")
	if _, err := os.Stat(profile.home); !os.IsNotExist(err) {
		t.Fatalf("direct commands touched the filesystem: %v", err)
	}

	checkRoot := func(h *runtime.ServerHandle, want int) {
		t.Helper()
		t.Cleanup(func() { _ = h.Stop(context.Background()) })
		client := http.Client{Timeout: 3 * time.Second}
		resp, err := client.Get(h.Origin + "/")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want || want == 200 && string(body) != page {
			t.Fatalf("root returned %d, err %v", resp.StatusCode, err)
		}
	}
	ui, err := modules.StartUI(t.Context(), runtime.UIOptions{Paths: paths, ProjectName: "Example"})
	if err != nil {
		t.Fatal(err)
	}
	checkRoot(ui, http.StatusOK)
	assertBrief("local-reader", "")
	if err := ui.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}

	modules.UI = nil
	host, err := modules.StartServe(t.Context(), runtime.ServeOptions{Paths: paths, ProjectName: "Example", Addr: "127.0.0.1:0", Principal: "remote-reader"})
	if err != nil {
		t.Fatal(err)
	}
	checkRoot(host, http.StatusNotFound)
	assertBrief("local-reader", "")
	// Remove the local backend while its host is still running. The external
	// client must never attach to that host through local discovery.
	modules.Backend = nil
	run(6, "", "brief")
	run(6, "", "ui", "--no-open")
	run(6, "", "serve", "--addr", "127.0.0.1:0")
	modules.Config = remoteProfile{profile}
	run(0, host.Token+"\n", "connect", "peer", host.Origin, "--token-stdin")
	if profile.alias.ProjectID != board.Project().ID {
		t.Fatal("connected alias lost its project ID")
	}
	assertBrief("remote-reader", "peer/Example")
	run(6, "", "--project", "peer/Example", "ui", "--no-open")
	var list cli.ProjectsResult
	if err := json.Unmarshal([]byte(run(0, "", "projects")), &list); err != nil {
		t.Fatal(err)
	}
	if list.Projects == nil || len(list.Projects) != 0 || len(list.Servers) != 1 || list.Servers[0].Name != "peer" || list.Servers[0].URL != host.Origin {
		t.Fatalf("wrong catalog: %+v", list)
	}
	modules.Config = profile
	modules.Backend = board
	if err := json.Unmarshal([]byte(run(0, "", "projects")), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Projects) != 1 || list.Projects[0] != "Example" {
		t.Fatalf("restored backend missing: %+v", list)
	}
	if err := host.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if board.opens.Load() != 7 || board.closes.Load() != 7 {
		t.Fatalf("direct, UI and serve opened %d, closed %d", board.opens.Load(), board.closes.Load())
	}
	for _, path := range []string{filepath.Join(paths.Home, "projects"), filepath.Join(paths.Home, "config.json"), os.Getenv("ESPERANTO_HOME")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected default adapter state at %q", path)
		}
	}
}

// A backend can support one maintenance command without pulling in the other
// three or accessing the host's own CLI and lock management.
type diagnosticBoard struct {
	*memoryBoard
	project core.Project
}

func (b diagnosticBoard) Doctor(ctx context.Context, home, name string) (backend.DoctorReport, error) {
	if name != "Example" || home == "" || core.IdentityFromContext(ctx) != "local-reader" {
		return backend.DoctorReport{}, &core.Error{Code: core.ErrInvalid, Message: "unexpected request"}
	}
	return backend.DoctorReport{
		Project: b.project,
		OK:      true,
		Checks:  []backend.DoctorCheck{{Name: "memory", Severity: "ok", OK: true}},
	}, nil
}

func TestOptionalMaintenance(t *testing.T) {
	b := &diagnosticBoard{memoryBoard: &memoryBoard{}}
	b.project = b.Project()
	profile := &memoryProfile{home: t.TempDir()}
	var out, errOut bytes.Buffer
	app := esperanto.App{Config: profile, Backend: b, Stdout: &out, Stderr: &errOut}
	run := func(want int, args ...string) {
		t.Helper()
		out.Reset()
		errOut.Reset()
		if code := app.Run(t.Context(), append(args, "--json")); code != want {
			t.Fatalf("%v: exit %d, want %d. %s", args, code, want, errOut.String())
		}
	}
	run(0, "doctor")
	var got struct {
		Report backend.DoctorReport `json:"report"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	checks := got.Report.Checks
	if !got.Report.OK || got.Report.Project != b.project || len(checks) != 2 ||
		checks[0].Name != "memory" || checks[1].Name != "backend_runtime" {
		t.Fatalf("expected provider and runtime checks, got %+v", got.Report)
	}
	for _, cmd := range []string{"backup", "export", "restore"} {
		run(6, cmd, filepath.Join(profile.home, "absent"))
	}
	b.project.Name = "wrong"
	run(4, "doctor")
	if out.Len() != 0 {
		t.Fatalf("reported success for a different project: %s", out.String())
	}
	if entries, err := os.ReadDir(profile.home); err != nil || len(entries) != 0 {
		t.Fatalf("inspection or unsupported operation created files: %v, %v", entries, err)
	}
}
