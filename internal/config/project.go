package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/1942ILSX/Esperanto/internal/core"
)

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
		if err := core.ValidateProjectName(parts[0]); err != nil {
			return ProjectRef{}, fmt.Errorf("invalid project name: %w", err)
		}
		return ProjectRef{Name: parts[0]}, nil
	case 2:
		if err := core.ValidateProjectName(parts[0]); err != nil {
			return ProjectRef{}, fmt.Errorf("invalid server alias: %w", err)
		}
		if err := core.ValidateProjectName(parts[1]); err != nil {
			return ProjectRef{}, fmt.Errorf("invalid project name: %w", err)
		}
		return ProjectRef{Server: parts[0], Name: parts[1]}, nil
	default:
		return ProjectRef{}, fmt.Errorf("invalid project reference %q: expected NAME or SERVER/NAME", raw)
	}
}
