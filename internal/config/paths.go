// Package config defines project references, user paths and the settings contract.
package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/1942ILSX/Esperanto/internal/core"
)

// ErrInvalidHome indicates that the selected home directory is invalid.
var ErrInvalidHome = errors.New("invalid ESPERANTO_HOME")

// Paths locates user-scoped Esperanto state without touching project repos.
type Paths struct {
	Home string
}

// RunDir returns the directory holding active local backend endpoint files.
func (p Paths) RunDir() string {
	return filepath.Join(p.Home, "run")
}

// ProjectRunDir returns the runtime directory for a validated local project.
func (p Paths) ProjectRunDir(name string) (string, error) {
	if strings.TrimSpace(p.Home) == "" || strings.ContainsRune(p.Home, 0) {
		return "", fmt.Errorf("%w: invalid home directory", ErrInvalidHome)
	}
	if err := core.ValidateProjectName(name); err != nil {
		return "", fmt.Errorf("invalid project name: %w", err)
	}
	return filepath.Join(p.RunDir(), name), nil
}
