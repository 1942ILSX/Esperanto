//go:build windows

package fileconfig

import "os"

func openReadOnlyNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}

func clearNonblock(*os.File) {}
