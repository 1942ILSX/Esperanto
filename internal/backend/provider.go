// Package backend defines what the CLI and HTTP hosts need from a local
// project implementation. Remote projects use the HTTP contract instead.
package backend

import (
	"context"

	"github.com/1942ILSX/Esperanto/internal/core"
)

// Project is one open project. Its identity must be stable for its lifetime.
// A host may call Execute concurrently. Close releases the project's resources.
type Project interface {
	core.Executor
	Project() core.Project
	Close() error
}

// Provider owns project discovery and storage. List and Check must not create
// state. The host passes the selected home directory as a storage namespace.
// A provider with its own namespace can ignore home.
// Check verifies an existing project before a host takes a runtime lock.
// Open must recheck existence and may only create a project when asked.
// Return *core.Error for failures with a specific CLI or HTTP status.
type Provider interface {
	List(ctx context.Context, home string) ([]string, error)
	Check(ctx context.Context, home, name string) error
	Open(ctx context.Context, home, name string, create bool) (Project, error)
}

// Open verifies the selected project before exposing it to a command or host.
// A broken adapter must not silently route requests to a different board.
func Open(ctx context.Context, provider Provider, home, name string, create bool) (Project, error) {
	if provider == nil {
		return nil, Unavailable()
	}
	if err := core.ValidateProjectName(name); err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	project, err := provider.Open(ctx, home, name, create)
	if err != nil {
		return nil, err
	}
	if project == nil {
		return nil, &core.Error{Code: core.ErrUnavailable, Message: "backend returned no project"}
	}
	id := project.Project()
	if id.Name != name || id.ID == "" {
		_ = project.Close()
		return nil, &core.Error{Code: core.ErrConflict, Message: "backend returned a different or unidentified project"}
	}
	return project, nil
}

// Unavailable is returned when the executable did not select a local backend.
func Unavailable() error {
	return &core.Error{Code: core.ErrUnavailable, Message: "local backend is not configured"}
}
