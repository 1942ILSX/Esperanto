//go:build windows

package runtime

import "os"

func openReadOnlyNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}

func clearNonblock(*os.File) {}
