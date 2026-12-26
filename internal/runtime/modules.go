package runtime

import (
	"io/fs"

	"github.com/1942ILSX/Esperanto/internal/backend"
	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/config"
)

// Modules holds the implementations selected by the executable. Each host
// receives its own set so parallel projects never share mutable defaults.
type Modules struct {
	Config  config.Provider
	Backend backend.Provider
	// UI is rooted at index.html. A nil UI serves only the HTTP API.
	UI fs.FS
}

// Maintainer is optional. Storage-specific commands are available only when
// the selected backend supplies them.
type Maintainer interface {
	MaintenanceHandlers() cli.MaintenanceHandlers
}

// AppOptions wires all command paths to the same profile.
func (m Modules) AppOptions(openBrowser func(string) error) cli.AppOptions {
	opts := cli.AppOptions{
		Backend:   m.Backend,
		Config:    m.Config,
		Connector: m.Connector(),
		Lifecycle: m.CLIHandlers(openBrowser),
	}
	if b, ok := m.Backend.(Maintainer); ok {
		opts.Maintenance = b.MaintenanceHandlers()
	}
	return opts
}
