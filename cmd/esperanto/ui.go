//go:build !headless

package main

import (
	"io/fs"

	"github.com/1942ILSX/Esperanto/internal/ui"
)

func bundledUI() fs.FS {
	return ui.Files()
}
