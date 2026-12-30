// Package sqlite provides Esperanto's default local backend.
package sqlite

import (
	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
)

// New returns a provider with SQLite storage and local maintenance commands.
// It opens no files until an operation needs them.
func New() backend.Provider {
	return sqlite.Backend{}
}

// WithPlugins installs trusted plugins on local projects. Each plugin stays
// disabled until explicitly enabled on a project.
func WithPlugins(plugins ...core.Plugin) backend.Provider {
	return sqlite.Backend{Plugins: append([]core.Plugin(nil), plugins...)}
}
