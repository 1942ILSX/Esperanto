// Package esperanto assembles an Esperanto command from independent providers.
// Importing this package does not select a storage engine, load a user profile,
// embed browser assets, or start a listener.
package esperanto

import (
	"context"
	"io"
	"io/fs"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/runtime"
)

// App describes one executable or embedded client. The caller owns its
// providers. Run closes project handles and listeners opened by that command.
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

// Run executes one CLI invocation and returns its exit code. Args excludes
// the executable name. Cancel ctx to stop a foreground ui or serve command.
// Run does not change the process environment or call os.Exit.
func (app App) Run(ctx context.Context, args []string) int {
	modules := runtime.Modules{
		Config:  app.Config,
		Backend: app.Backend,
		UI:      app.UI,
	}
	options := modules.AppOptions(app.OpenBrowser)
	options.Stdin = app.Stdin
	options.Stdout = app.Stdout
	options.Stderr = app.Stderr
	return cli.NewApp(options).Run(ctx, args)
}
