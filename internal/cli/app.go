// Package cli implements the Esperanto command-line interface over the shared
// core.Executor contract.
package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
)

const (
	maxStdinBytes = 256 << 10 // 256 KiB
	maxNoteBytes  = 64 << 10  // 64 KiB
)

// Session represents an open connection to a single project's Executor.
type Session struct {
	Executor core.Executor
	Close    func() error
	Mode     string // "direct", "ui-reuse", "remote"
}

// Connector opens a Session for a local or remote project reference.
type Connector interface {
	Open(ctx context.Context, ref config.ProjectRef, createIfMissing bool) (Session, error)
}

// LifecycleOptions carries parsed global CLI flags for lifecycle commands
// (ui, serve, connect).
type LifecycleOptions struct {
	JSON      bool
	Actor     string
	RequestID string
}

// LifecycleHandlers plugs in long-running or interactive lifecycle commands
// (ui, serve, connect) without coupling the core CLI package to HTTP or browser
// implementations.
type LifecycleHandlers struct {
	UI      func(ctx context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, args []string) error
	Serve   func(ctx context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, args []string) error
	Connect func(ctx context.Context, app *App, opts LifecycleOptions, args []string) error
}

// MaintenanceHandlers wires local database backup, restore, export, and doctor
// operations from internal/runtime without coupling internal/cli to runtime details.
type MaintenanceHandlers struct {
	Backup  func(ctx context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, outPath string) error
	Restore func(ctx context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, fromPath string) error
	Export  func(ctx context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, format, outPath string) error
	Doctor  func(ctx context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions) error
}

// AppOptions configures an App instance. Zero fields fall back to OS defaults
// and DirectConnector.
type AppOptions struct {
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	Getenv      func(string) string
	Connector   Connector
	Lifecycle   LifecycleHandlers
	Maintenance MaintenanceHandlers
	Paths       *config.Paths
}

// App executes Esperanto CLI invocations against a configured Connector.
type App struct {
	stdin       io.Reader
	stdout      io.Writer
	stderr      io.Writer
	getenv      func(string) string
	connector   Connector
	lifecycle   LifecycleHandlers
	maintenance MaintenanceHandlers
	paths       *config.Paths
}

// NewApp constructs an App with defaults applied for omitted options.
func NewApp(opts AppOptions) *App {
	stdin := opts.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	var pathsCopy *config.Paths
	if opts.Paths != nil {
		cp := *opts.Paths
		pathsCopy = &cp
	}
	connector := opts.Connector
	if connector == nil {
		connector = &DirectConnector{
			Paths:  pathsCopy,
			Getenv: getenv,
		}
	}
	return &App{
		stdin:       stdin,
		stdout:      stdout,
		stderr:      stderr,
		getenv:      getenv,
		connector:   connector,
		lifecycle:   opts.Lifecycle,
		maintenance: opts.Maintenance,
		paths:       pathsCopy,
	}
}

// Stdin returns the configured standard input reader.
func (a *App) Stdin() io.Reader {
	if a == nil || a.stdin == nil {
		return os.Stdin
	}
	return a.stdin
}

// Stdout returns the configured standard output writer.
func (a *App) Stdout() io.Writer {
	if a == nil || a.stdout == nil {
		return os.Stdout
	}
	return a.stdout
}

// Stderr returns the configured standard error writer.
func (a *App) Stderr() io.Writer {
	if a == nil || a.stderr == nil {
		return os.Stderr
	}
	return a.stderr
}

// Getenv looks up an environment variable using the App's configured function.
func (a *App) Getenv(key string) string {
	if a == nil || a.getenv == nil {
		return os.Getenv(key)
	}
	return a.getenv(key)
}

// ResolvePaths lazily resolves Esperanto user paths without creating
// directories on disk.
func (a *App) ResolvePaths() (config.Paths, error) {
	if a != nil && a.paths != nil {
		return *a.paths, nil
	}
	getenv := os.Getenv
	if a != nil && a.getenv != nil {
		getenv = a.getenv
	}
	return config.ResolvePaths(getenv)
}

// Run parses args, executes the requested command, writes output to Stdout or
// errors to Stderr, and returns the process exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	if ctx == nil {
		ctx = context.Background()
	}
	getenv := os.Getenv
	if a != nil && a.getenv != nil {
		getenv = a.getenv
	}
	ctx = core.WithIdentity(ctx, config.CurrentIdentity(getenv))

	jsonMode, err := a.dispatch(ctx, args)
	if err != nil {
		ce := normalizeError(err, "")
		_ = formatError(a.Stderr(), ce, jsonMode)
		return exitCodeForError(ce)
	}
	return 0
}

func (a *App) readTextArg(raw string) (string, error) {
	if raw != "-" {
		return raw, nil
	}
	data, err := io.ReadAll(io.LimitReader(a.Stdin(), maxStdinBytes+1))
	if err != nil {
		return "", &core.Error{
			Code:    core.ErrInternal,
			Message: fmt.Sprintf("read stdin: %v", err),
		}
	}
	if len(data) > maxStdinBytes {
		return "", &core.Error{
			Code:    core.ErrTooLarge,
			Message: "stdin exceeds 256 KiB limit",
		}
	}
	return string(data), nil
}

func (a *App) resolveProjectRef(parsed *parsedArgs) (config.ProjectRef, error) {
	var raw string
	if parsed != nil && parsed.has("project") {
		raw = parsed.stringVal("project")
	} else {
		raw = a.Getenv("ESPERANTO_PROJECT")
	}
	if raw == "" {
		return config.ProjectRef{}, &core.Error{
			Code:    core.ErrInvalid,
			Message: "no project selected; pass --project NAME or set ESPERANTO_PROJECT",
		}
	}
	ref, err := config.ParseProjectRef(raw)
	if err != nil {
		return config.ProjectRef{}, &core.Error{
			Code:    core.ErrInvalid,
			Message: err.Error(),
		}
	}
	return ref, nil
}

func (a *App) executeOp(ctx context.Context, ref config.ProjectRef, req core.Request, isWrite, createIfMissing bool) (core.Result, error) {
	if isWrite && req.RequestID == "" {
		req.RequestID = "req_" + rand.Text()
	}
	reqID := ""
	if isWrite {
		reqID = req.RequestID
	}

	if a == nil || a.connector == nil {
		return core.Result{}, normalizeError(&core.Error{
			Code:    core.ErrUnavailable,
			Message: "project connector is not configured",
		}, reqID)
	}

	if createIfMissing && !ref.IsRemote() {
		if err := core.ValidateLocalCreateRequest(req); err != nil {
			return core.Result{}, normalizeError(err, reqID)
		}
		if !utf8.ValidString(core.IdentityFromContext(ctx)) {
			return core.Result{}, normalizeError(&core.Error{
				Code:    core.ErrInvalid,
				Message: "identity must be valid UTF-8",
			}, reqID)
		}
	}

	sess, err := a.connector.Open(ctx, ref, createIfMissing)
	if err != nil {
		return core.Result{}, normalizeError(err, reqID)
	}

	closed := false
	closeSess := func() error {
		if closed || sess.Close == nil {
			return nil
		}
		closed = true
		return sess.Close()
	}
	defer func() {
		_ = closeSess()
	}()

	if sess.Executor == nil {
		_ = closeSess()
		return core.Result{}, normalizeError(&core.Error{
			Code:    core.ErrUnavailable,
			Message: "project connector returned nil executor",
		}, reqID)
	}

	res, err := sess.Executor.Execute(ctx, req)
	closeErr := closeSess()
	if err != nil {
		return core.Result{}, normalizeError(err, reqID)
	}
	if closeErr != nil {
		return core.Result{}, normalizeError(closeErr, reqID)
	}
	return res, nil
}

// DirectConnector opens local SQLite project databases directly in-process.
// Remote project references fail with core.ErrUnavailable without touching
// local disk.
type DirectConnector struct {
	Paths  *config.Paths
	Getenv func(string) string
}

var _ Connector = (*DirectConnector)(nil)

// Open opens a direct core.Service session for a local project reference.
func (c *DirectConnector) Open(_ context.Context, ref config.ProjectRef, createIfMissing bool) (Session, error) {
	if ref.IsRemote() {
		return Session{}, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("remote project %q requires a configured server and remote transport (run `esperanto connect %s URL`)", ref.String(), ref.Server),
		}
	}

	var (
		paths config.Paths
		err   error
	)
	if c != nil && c.Paths != nil {
		paths = *c.Paths
	} else {
		var getenv func(string) string
		if c != nil {
			getenv = c.Getenv
		}
		paths, err = config.ResolvePaths(getenv)
		if err != nil {
			code := core.ErrInternal
			if errors.Is(err, config.ErrInvalidHome) {
				code = core.ErrInvalid
			}
			return Session{}, &core.Error{
				Code:    code,
				Message: err.Error(),
			}
		}
	}

	dbPath, err := paths.ProjectDB(ref.Name)
	if err != nil {
		return Session{}, &core.Error{
			Code:    core.ErrInvalid,
			Message: err.Error(),
		}
	}

	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{
		Name:            ref.Name,
		CreateIfMissing: createIfMissing,
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Session{}, &core.Error{
				Code:    core.ErrNotFound,
				Message: fmt.Sprintf("local project %q does not exist (create it with: esperanto --project %s post \"...\")", ref.Name, ref.Name),
			}
		}
		if errors.Is(err, os.ErrExist) {
			return Session{}, &core.Error{
				Code:    core.ErrConflict,
				Message: fmt.Sprintf("open local project %q: %v", ref.Name, err),
			}
		}
		return Session{}, &core.Error{
			Code:    core.ErrInternal,
			Message: fmt.Sprintf("open local project %q: %v", ref.Name, err),
		}
	}

	svc := core.NewService(store)
	return Session{
		Executor: svc,
		Close:    store.Close,
		Mode:     "direct",
	}, nil
}

func normalizeError(err error, requestID string) *core.Error {
	if err == nil {
		return nil
	}
	var ce *core.Error
	if errors.As(err, &ce) && ce != nil {
		cp := *ce
		if cp.Code == "" {
			cp.Code = core.ErrInternal
		}
		if cp.Message == "" {
			cp.Message = err.Error()
		}
		if cp.RequestID == "" && requestID != "" {
			cp.RequestID = requestID
		}
		return &cp
	}
	return &core.Error{
		Code:      core.ErrInternal,
		Message:   err.Error(),
		RequestID: requestID,
	}
}

func exitCodeForError(err error) int {
	if err == nil {
		return 0
	}
	var ce *core.Error
	if errors.As(err, &ce) && ce != nil {
		switch ce.Code {
		case core.ErrInvalid, core.ErrTooLarge:
			return 2
		case core.ErrNotFound:
			return 3
		case core.ErrConflict:
			return 4
		case core.ErrUnauthorized, core.ErrForbidden:
			return 5
		case core.ErrUnavailable:
			return 6
		case core.ErrInternal:
			return 1
		default:
			return 1
		}
	}
	return 1
}
