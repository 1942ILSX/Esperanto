// Package ui supplies the default offline Web UI. The HTTP transport accepts
// any trusted fs.FS with an index.html at its root.
package ui

import (
	"embed"
	"io/fs"
)

//go:embed static
var assets embed.FS

// Files returns a read-only view of the embedded public assets.
func Files() fs.FS {
	root, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err) // The path is a compile-time constant checked by go:embed.
	}
	return root
}
