// Package cli implements the Esperanto command-line interface over the shared
// core.Executor contract.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/access"
)

const (
	maxStdinBytes = 256 << 10 // 256 KiB
	maxNoteBytes  = 64 << 10  // 64 KiB
)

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
// operations from a backend adapter without coupling internal/cli to runtime details.
type MaintenanceHandlers struct {
	Backup  func(ctx context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, outPath string) error
	Restore func(ctx context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, fromPath string) error
	Export  func(ctx context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, format, outPath string) error
	Doctor  func(ctx context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions) error
}

// AppOptions configures an App. Omitted streams use the process streams.
type AppOptions struct {
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	Config      config.Provider
	Backend     backend.Provider
	Connector   access.Connector
	Lifecycle   LifecycleHandlers
	Maintenance MaintenanceHandlers
}

// App executes Esperanto CLI invocations against a configured Connector.
type App struct {
	stdin       io.Reader
	stdout      io.Writer
	stderr      io.Writer
	settings    config.Provider
	backend     backend.Provider
	connector   access.Connector
	lifecycle   LifecycleHandlers
	maintenance MaintenanceHandlers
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
	connector := opts.Connector
	if connector == nil && opts.Config != nil && opts.Backend != nil {
		connector = &DirectConnector{Config: opts.Config, Backend: opts.Backend}
	}
	return &App{
		stdin:       stdin,
		stdout:      stdout,
		stderr:      stderr,
		settings:    opts.Config,
		backend:     opts.Backend,
		connector:   connector,
		lifecycle:   opts.Lifecycle,
		maintenance: opts.Maintenance,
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

// Settings returns the configured user profile for lifecycle commands.
func (a *App) Settings() config.Provider {
	if a == nil {
		return nil
	}
	return a.settings
}

// ResolvePaths delegates to the profile without creating any state.
func (a *App) ResolvePaths() (config.Paths, error) {
	if a.Settings() == nil {
		return config.Paths{}, &core.Error{Code: core.ErrUnavailable, Message: "configuration provider is not configured"}
	}
	return a.settings.Paths()
}

// Run parses args, executes the requested command, writes output to Stdout or
// errors to Stderr, and returns the process exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if a.Settings() != nil {
		ctx = core.WithIdentity(ctx, a.settings.Identity())
	}

	jsonMode, err := a.dispatch(ctx, args)
	if err != nil {
		ce := access.NormalizeError(err, "")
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
		if a.settings != nil {
			raw = a.settings.DefaultProject()
		}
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

// DirectConnector opens local projects directly in-process.
// Remote project references fail with core.ErrUnavailable without touching
// local disk.
type DirectConnector struct {
	Config  config.Provider
	Backend backend.Provider
}

var _ access.Connector = (*DirectConnector)(nil)

// Open opens a direct session for a local project reference.
func (c *DirectConnector) Open(ctx context.Context, ref config.ProjectRef, createIfMissing bool) (access.Session, error) {
	if ref.IsRemote() {
		return access.Session{}, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("remote project %q requires a configured server and remote transport (run `esperanto connect %s URL`)", ref.String(), ref.Server),
		}
	}

	if c == nil || c.Config == nil {
		return access.Session{}, &core.Error{Code: core.ErrUnavailable, Message: "configuration provider is not configured"}
	}
	paths, err := c.Config.Paths()
	if err != nil {
		code := core.ErrInternal
		if errors.Is(err, config.ErrInvalidHome) {
			code = core.ErrInvalid
		}
		return access.Session{}, &core.Error{Code: code, Message: err.Error()}
	}

	return access.OpenDirect(ctx, c.Backend, paths, ref.Name, createIfMissing)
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
