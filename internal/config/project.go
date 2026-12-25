package config

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

var validNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// ProjectRef identifies either a local project ("atlas") or a remote project
// hosted on a configured server alias ("lab/atlas").
type ProjectRef struct {
	Server string
	Name   string
}

// IsRemote reports whether the reference targets a remote server alias.
func (r ProjectRef) IsRemote() bool {
	return r.Server != ""
}

// String formats the project reference canonically.
func (r ProjectRef) String() string {
	if r.IsRemote() {
		return r.Server + "/" + r.Name
	}
	return r.Name
}

// ValidateName checks that a project or server alias name is safe for use as
// a single path segment on POSIX and Windows filesystems.
func ValidateName(s string) error {
	if s == "" {
		return errors.New("name must not be empty")
	}
	if strings.ContainsRune(s, 0) {
		return errors.New("name must not contain NUL bytes")
	}
	if strings.Contains(s, "..") {
		return fmt.Errorf("%q must not contain \"..\"", s)
	}
	if strings.HasSuffix(s, ".") {
		return fmt.Errorf("%q must not end with \".\"", s)
	}
	if !validNameRe.MatchString(s) {
		return fmt.Errorf("%q must match %s", s, validNameRe.String())
	}
	base := s
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		base = s[:dot]
	}
	if _, reserved := windowsReservedNames[strings.ToUpper(base)]; reserved {
		return fmt.Errorf("%q is a reserved device name", s)
	}
	return nil
}

// CheckProjectNameCase verifies that projectsDir does not already contain an
// entry whose name differs from name only in case. A missing projectsDir is
// ignored so callers can validate before the first local project is created.
func CheckProjectNameCase(projectsDir, name string) error {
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

// ParseProjectRef parses "NAME" (local) or "SERVER/NAME" (remote).
func ParseProjectRef(raw string) (ProjectRef, error) {
	if raw == "" {
		return ProjectRef{}, errors.New("project name must not be empty")
	}
	if strings.TrimSpace(raw) != raw {
		return ProjectRef{}, fmt.Errorf("project %q must not have leading or trailing whitespace", raw)
	}
	parts := strings.Split(raw, "/")
	switch len(parts) {
	case 1:
		if err := ValidateName(parts[0]); err != nil {
			return ProjectRef{}, fmt.Errorf("invalid project name: %w", err)
		}
		return ProjectRef{Name: parts[0]}, nil
	case 2:
		if err := ValidateName(parts[0]); err != nil {
			return ProjectRef{}, fmt.Errorf("invalid server alias: %w", err)
		}
		if err := ValidateName(parts[1]); err != nil {
			return ProjectRef{}, fmt.Errorf("invalid project name: %w", err)
		}
		return ProjectRef{Server: parts[0], Name: parts[1]}, nil
	default:
		return ProjectRef{}, fmt.Errorf("invalid project reference %q: expected NAME or SERVER/NAME", raw)
	}
}
