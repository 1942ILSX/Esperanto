// Package esperanto assembles CLI and native clients from independent providers.
// Importing this package does not select a storage engine, load a user profile,
// embed browser assets, or start a listener.
package esperanto

import (
	"context"
	"io"
	"io/fs"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/access"
	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/runtime"
)

// App describes one executable or embedded client. The caller owns its
// providers. Each call releases the handles and listeners that it opens.
type App struct {
	// Config selects the profile, identity and server aliases.
	Config config.Provider
	// Backend opens local projects. A nil Backend allows remote commands only.
	Backend backend.Provider
	// UI holds trusted public assets rooted at index.html. Nil selects API only.
	UI fs.FS

	// Nil streams use the corresponding standard streams.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// OpenBrowser is optional. Without it, ui only prints the address.
	OpenBrowser func(string) error
}

func (app App) modules() runtime.Modules {
	return runtime.Modules{Config: app.Config, Backend: app.Backend, UI: app.UI}
}

// Execute performs one operation without parsing CLI arguments, writing to
// streams or starting a server. Use an explicit project name or "alias/name".
// A local operation reuses a running host when available. A remote operation
// never falls back to a local project.
//
// For a retryable write, set RequestID once and reuse the same request on
// retry. Otherwise Execute generates an ID for each call. Use errors.As with
// *core.Error to inspect operation failures.
func (app App) Execute(ctx context.Context, project string, req core.Request) (core.Result, error) {
	ref, err := config.ParseProjectRef(project)
	if err != nil {
		return core.Result{}, &core.Error{Code: core.ErrInvalid, Message: err.Error(), RequestID: req.RequestID}
	}
	return app.execute(ctx, ref, req)
}

// ReadReference reads a portable UI or CLI reference using the recipient's
// own project selector. It requires a matching name and ID before requesting
// the record. The target stays complete and related records are previews.
func (app App) ReadReference(ctx context.Context, project string, record core.Reference) (core.Result, error) {
	ref, err := config.ParseProjectRef(project)
	if err != nil {
		return core.Result{}, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	ref, err = ref.Bind(record)
	if err != nil {
		return core.Result{}, err
	}
	return app.execute(ctx, ref, core.Request{Op: core.OpShow, Target: record.Target, Compact: true})
}

func (app App) execute(ctx context.Context, ref config.ProjectRef, req core.Request) (core.Result, error) {
	if app.Config == nil {
		return core.Result{}, &core.Error{Code: core.ErrUnavailable, Message: "configuration provider is not configured", RequestID: req.RequestID}
	}
	ctx = core.WithIdentity(ctx, app.Config.Identity())
	return access.Execute(ctx, app.modules().Connector(), ref, req)
}

// Run executes one CLI invocation and returns its exit code. Args excludes
// the executable name. Cancel ctx to stop a foreground ui or serve command.
// Run does not change the process environment or call os.Exit.
func (app App) Run(ctx context.Context, args []string) int {
	options := app.modules().AppOptions(app.OpenBrowser)
	options.Stdin = app.Stdin
	options.Stdout = app.Stdout
	options.Stderr = app.Stderr
	return cli.NewApp(options).Run(ctx, args)
}
