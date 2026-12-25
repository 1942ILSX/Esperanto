//go:build windows

package sqlite

import "os"

func openReadOnlyNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}

func clearNonblock(*os.File) {}
