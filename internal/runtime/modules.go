package runtime

import (
	"io/fs"

	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/config"
)

// Modules holds the implementations selected by the executable. Each host
// receives its own set so parallel projects never share mutable defaults.
type Modules struct {
	Config config.Provider
	// UI is rooted at index.html. A nil UI serves only the HTTP API.
	UI fs.FS
}

// AppOptions wires all command paths to the same profile.
func (m Modules) AppOptions(openBrowser func(string) error) cli.AppOptions {
	return cli.AppOptions{
		Config:      m.Config,
		Connector:   m.Connector(),
		Lifecycle:   m.CLIHandlers(openBrowser),
		Maintenance: MaintenanceHandlers(),
	}
}
