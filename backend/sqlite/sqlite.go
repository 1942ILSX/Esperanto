// Package sqlite provides Esperanto's default local backend.
package sqlite

import (
	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
)

// New returns a provider with SQLite storage and local maintenance commands.
// It opens no files until an operation needs them.
func New() backend.Provider {
	return sqlite.Backend{}
}
