package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/core"
)

// Backend serves board.db projects through the shared core service.
type Backend struct{ Plugins []core.Plugin }

var _ backend.Provider = Backend{}

func (Backend) List(ctx context.Context, home string) ([]string, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	return listLocalProjects(home)
}

// CheckName protects case-insensitive filesystems from aliasing projects,
// including when restoring a project that does not yet exist.
func CheckName(home, name string) error {
	if err := checkHome(home); err != nil {
		return err
	}
	if err := checkProjectNameCase(projectsDir(home), name); err != nil {
		return projectError(name, err)
	}
	return nil
}

func (Backend) Check(ctx context.Context, home, name string) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	path, err := ProjectDB(home, name)
	if err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	if err := CheckName(home, name); err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return projectError(name, err)
	}
	return nil
}

func (b Backend) Open(ctx context.Context, home, name string, create bool) (backend.Project, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	path, err := ProjectDB(home, name)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	store, err := Open(path, OpenOptions{Name: name, CreateIfMissing: create})
	if err != nil {
		return nil, projectError(name, err)
	}
	service, err := core.NewServiceWithPlugins(store, b.Plugins...)
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	return service, nil
}

func contextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return &core.Error{Code: core.ErrUnavailable, Message: err.Error()}
	}
	return nil
}

func projectError(name string, err error) error {
	code := core.ErrInternal
	msg := fmt.Sprintf("open local project %q: %v", name, err)
	switch {
	case errors.Is(err, os.ErrNotExist):
		code = core.ErrNotFound
		msg = fmt.Sprintf("local project %q does not exist (create it with: esperanto --project %s post \"...\")", name, name)
	case errors.Is(err, os.ErrExist):
		code = core.ErrConflict
	}
	// Keep the filesystem sentinel for callers and the stable code for the CLI.
	return errors.Join(&core.Error{Code: code, Message: msg}, err)
}
