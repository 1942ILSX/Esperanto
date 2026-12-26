package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/core"
)

var (
	_ backend.BackupProvider  = Backend{}
	_ backend.DoctorProvider  = Backend{}
	_ backend.ExportProvider  = Backend{}
	_ backend.RestoreProvider = Backend{}
)

func maintenancePath(ctx context.Context, home, name string) (string, error) {
	if err := contextError(ctx); err != nil {
		return "", err
	}
	dbPath, err := ProjectDB(home, name)
	if err != nil {
		return "", &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	if err := CheckName(home, name); err != nil {
		return "", err
	}
	return dbPath, nil
}

func maintenanceError(name string, err error) error {
	if err == nil {
		return nil
	}
	code := core.ErrInternal
	switch {
	case errors.Is(err, ErrDatabaseNotFound):
		return &core.Error{
			Code: core.ErrNotFound, Message: fmt.Sprintf("local project %q does not exist", name),
		}
	case errors.Is(err, os.ErrExist):
		code = core.ErrConflict
	case errors.Is(err, ErrInvalidBackup), errors.Is(err, ErrUnsupportedExportFormat):
		code = core.ErrInvalid
	}
	return &core.Error{Code: code, Message: err.Error()}
}

func (Backend) Backup(ctx context.Context, home, name, outPath string) (core.Project, error) {
	path, err := maintenancePath(ctx, home, name)
	if err != nil {
		return core.Project{}, err
	}
	project, err := BackupFromPath(ctx, path, outPath)
	return project, maintenanceError(name, err)
}

func (Backend) CheckRestore(ctx context.Context, home, name, fromPath string) error {
	path, err := maintenancePath(ctx, home, name)
	if err != nil {
		return err
	}
	return preflightRestorePaths(fromPath, path)
}

func (Backend) Restore(ctx context.Context, home, name, fromPath string) (backend.RestoreReport, error) {
	path, err := maintenancePath(ctx, home, name)
	if err != nil {
		return backend.RestoreReport{}, err
	}
	report, err := Restore(ctx, fromPath, path, RestoreOptions{ProjectName: name})
	if errors.Is(err, os.ErrNotExist) {
		return backend.RestoreReport{}, &core.Error{Code: core.ErrNotFound, Message: err.Error()}
	}
	return report, maintenanceError(name, err)
}

// A direct CLI writer can start even when no host holds the lock. Both export
// and doctor must use a live snapshot, never SQLite's immutable file mode.
func (Backend) Export(ctx context.Context, home, name, format, outPath string) (backend.ExportReport, error) {
	path, err := maintenancePath(ctx, home, name)
	if err != nil {
		return backend.ExportReport{}, err
	}
	report, err := ExportFromPath(ctx, path, format, outPath, InspectOptions{AllowImmutable: false})
	return report, maintenanceError(name, err)
}

func (Backend) Doctor(ctx context.Context, home, name string) (backend.DoctorReport, error) {
	path, err := maintenancePath(ctx, home, name)
	if err != nil {
		return backend.DoctorReport{}, err
	}
	report, err := InspectWithOptions(ctx, path, InspectOptions{AllowImmutable: false})
	return report, maintenanceError(name, err)
}

func preflightRestorePaths(fromPath, dbPath string) error {
	absFrom, err := filepath.Abs(fromPath)
	if err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("resolve backup path %q: %v", fromPath, err)}
	}
	absTarget, err := filepath.Abs(dbPath)
	if err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("resolve target path %q: %v", dbPath, err)}
	}

	if _, err := os.Lstat(absTarget); err == nil {
		return &core.Error{Code: core.ErrConflict, Message: "target database already exists; restore into a clean project"}
	} else if !errors.Is(err, os.ErrNotExist) {
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("stat target database %q: %v", absTarget, err)}
	}
	for _, sidecar := range []string{absTarget + "-wal", absTarget + "-shm"} {
		if _, err := os.Lstat(sidecar); err == nil {
			return &core.Error{Code: core.ErrConflict, Message: fmt.Sprintf("target database sidecar %q already exists; restore into a clean project", sidecar)}
		} else if !errors.Is(err, os.ErrNotExist) {
			return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("stat target sidecar %q: %v", sidecar, err)}
		}
	}

	info, err := os.Stat(absFrom)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &core.Error{Code: core.ErrNotFound, Message: fmt.Sprintf("stat backup %q: %v", absFrom, err)}
		}
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("stat backup %q: %v", absFrom, err)}
	}
	if !info.Mode().IsRegular() {
		return &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("backup %q is not a regular file", absFrom)}
	}
	walPath := absFrom + "-wal"
	walInfo, err := os.Stat(walPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("stat backup WAL sidecar %q: %v", walPath, err)}
	}
	if err == nil && !walInfo.Mode().IsRegular() {
		return &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("backup WAL sidecar %q is not a regular file", walPath)}
	}
	return nil
}
