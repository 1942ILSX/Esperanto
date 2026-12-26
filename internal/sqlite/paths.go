package sqlite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/1942ILSX/Esperanto/internal/core"
)

const dbFile = "board.db"

func checkHome(home string) error {
	if strings.TrimSpace(home) == "" || strings.ContainsRune(home, 0) {
		return &core.Error{Code: core.ErrInvalid, Message: "invalid SQLite home directory"}
	}
	return nil
}

// projectsDir returns the directory containing local project databases.
func projectsDir(home string) string {
	return filepath.Join(home, "projects")
}

// projectDir returns the directory for a validated local project name.
func projectDir(home, name string) (string, error) {
	if err := checkHome(home); err != nil {
		return "", err
	}
	if err := core.ValidateProjectName(name); err != nil {
		return "", fmt.Errorf("invalid project name: %w", err)
	}
	return filepath.Join(projectsDir(home), name), nil
}

// ProjectDB returns the SQLite database path for a validated local project.
func ProjectDB(home, name string) (string, error) {
	dir, err := projectDir(home, name)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, dbFile), nil
}

// listLocalProjects returns sorted local project names that contain board.db.
// It never creates directories.
func listLocalProjects(home string) ([]string, error) {
	if err := checkHome(home); err != nil {
		return nil, err
	}
	dir := projectsDir(home)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// On Windows, reading under a regular file ancestor can return
			// ERROR_PATH_NOT_FOUND, which os classifies as os.ErrNotExist.
			if ancErr := checkNotDirAncestor(dir); ancErr != nil {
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
		if core.ValidateProjectName(name) != nil {
			continue
		}
		dbPath := filepath.Join(dir, name, dbFile)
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

// checkProjectNameCase verifies that projectsDir does not already contain an
// entry whose name differs from name only in case. A missing projectsDir is
// ignored so callers can validate before the first local project is created.
func checkProjectNameCase(projectsDir, name string) error {
	if projectsDir == "" || name == "" {
		return nil
	}
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// On Windows, reading under a regular file ancestor can return
			// ERROR_PATH_NOT_FOUND, which os classifies as os.ErrNotExist.
			if ancErr := checkNotDirAncestor(projectsDir); ancErr != nil {
				return fmt.Errorf("read projects directory %q: %w", projectsDir, ancErr)
			}
			return nil
		}
		return fmt.Errorf("read projects directory %q: %w", projectsDir, err)
	}
	for _, entry := range entries {
		entryName := entry.Name()
		if entryName != name && strings.EqualFold(entryName, name) {
			return fmt.Errorf("project %q conflicts with existing entry %q (case mismatch): %w", name, entryName, os.ErrExist)
		}
	}
	return nil
}
