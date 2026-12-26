//go:build headless

package main

import "io/fs"

// The host can still mount --ui-dir or attach to a running project's UI.
func bundledUI() fs.FS {
	return nil
}
