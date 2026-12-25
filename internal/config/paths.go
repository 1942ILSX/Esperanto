// Package config resolves Esperanto user-level paths, validates project
// references, and persists server aliases safely outside project repositories.
package config

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strings"
)

// ErrInvalidHome indicates that ESPERANTO_HOME is malformed or empty.
var ErrInvalidHome = errors.New("invalid ESPERANTO_HOME")

// Paths locates user-scoped Esperanto state without touching project repos.
type Paths struct {
	Home string
}

// ResolvePaths determines the user-scoped Esperanto home directory.
// ESPERANTO_HOME takes precedence over os.UserConfigDir()/esperanto.
// It never creates directories.
func ResolvePaths(getenv func(string) string) (Paths, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if raw := strings.TrimSpace(getenv("ESPERANTO_HOME")); raw != "" {
		if strings.ContainsRune(raw, 0) {
			return Paths{}, fmt.Errorf("%w: contains a NUL byte", ErrInvalidHome)
		}
		abs, err := filepath.Abs(filepath.Clean(raw))
		if err != nil {
			return Paths{}, fmt.Errorf("resolve home path: %w", err)
		}
		return Paths{Home: abs}, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return Paths{}, fmt.Errorf("resolve user config dir: %w", err)
	}
	return Paths{Home: filepath.Join(base, "esperanto")}, nil
}

// ConfigFile returns the path to the user config JSON file.
func (p Paths) ConfigFile() string {
	return filepath.Join(p.Home, "config.json")
}

// ProjectsDir returns the directory containing local project databases.
func (p Paths) ProjectsDir() string {
	return filepath.Join(p.Home, "projects")
}

// RunDir returns the directory holding active local backend endpoint files.
func (p Paths) RunDir() string {
	return filepath.Join(p.Home, "run")
}

// ProjectDir returns the directory for a validated local project name.
func (p Paths) ProjectDir(name string) (string, error) {
	if strings.TrimSpace(p.Home) == "" {
		return "", fmt.Errorf("%w: home directory is empty", ErrInvalidHome)
	}
	if err := ValidateName(name); err != nil {
		return "", fmt.Errorf("invalid project name: %w", err)
	}
	return filepath.Join(p.ProjectsDir(), name), nil
}

// ProjectDB returns the SQLite database path for a validated local project.
func (p Paths) ProjectDB(name string) (string, error) {
	dir, err := p.ProjectDir(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "board.db"), nil
}

// ProjectRunDir returns the runtime directory for a validated local project.
func (p Paths) ProjectRunDir(name string) (string, error) {
	if strings.TrimSpace(p.Home) == "" {
		return "", fmt.Errorf("%w: home directory is empty", ErrInvalidHome)
	}
	if err := ValidateName(name); err != nil {
		return "", fmt.Errorf("invalid project name: %w", err)
	}
	return filepath.Join(p.RunDir(), name), nil
}

// ListLocalProjects returns sorted local project names that contain board.db.
// It never creates directories.
func (p Paths) ListLocalProjects() ([]string, error) {
	projectsDir := p.ProjectsDir()
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// On Windows, reading under a regular file ancestor can return
			// ERROR_PATH_NOT_FOUND, which os classifies as os.ErrNotExist.
			if ancErr := checkNotDirAncestor(projectsDir); ancErr != nil {
				return nil, fmt.Errorf("list local projects: %w", ancErr)
			}
			return nil, nil
		}
		return nil, fmt.Errorf("list local projects: %w", err)
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if ValidateName(name) != nil {
			continue
		}
		dbPath := filepath.Join(p.ProjectsDir(), name, "board.db")
		info, err := os.Stat(dbPath)
		if err != nil || info.IsDir() {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func checkNotDirAncestor(start string) error {
	var prev string
	for cur := start; cur != "" && cur != prev; prev, cur = cur, filepath.Dir(cur) {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("%q is not a directory", cur)
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// CurrentIdentity returns the OS username for receipt and consumer scoping.
func CurrentIdentity(getenv func(string) string) string {
	return currentIdentityWithLookup(getenv, func() (string, error) {
		u, err := user.Current()
		if err != nil {
			return "", err
		}
		return u.Username, nil
	})
}

func currentIdentityWithLookup(getenv func(string) string, lookupUser func() (string, error)) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if lookupUser != nil {
		if raw, err := lookupUser(); err == nil && strings.TrimSpace(raw) != "" {
			name := strings.TrimSpace(raw)
			// Preserve DOMAIN\user on Windows to avoid collapsing distinct principals.
			if !strings.ContainsRune(name, 0) {
				return name
			}
		}
	}
	for _, key := range []string{"USER", "USERNAME"} {
		if v := strings.TrimSpace(getenv(key)); v != "" && !strings.ContainsRune(v, 0) {
			return v
		}
	}
	return "local"
}
