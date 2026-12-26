// Package sqlitecli supplies the default SQLite backend with its optional
// maintenance commands for the Esperanto executable.
package sqlitecli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/filelock"
	rt "github.com/1942ILSX/Esperanto/internal/runtime"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
	"github.com/1942ILSX/Esperanto/internal/web"
)

// Backend adds SQLite-specific commands to the local project provider.
type Backend struct{ sqlite.Backend }

// MaintenanceHandlers returns cli.MaintenanceHandlers wired to local SQLite
// backup, restore, export, and doctor operations plus runtime lock/endpoint
// inspection.
func (Backend) MaintenanceHandlers() cli.MaintenanceHandlers {
	return cli.MaintenanceHandlers{
		Backup:  runBackup,
		Restore: runRestore,
		Export:  runExport,
		Doctor:  runDoctor,
	}
}

func runBackup(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions, outPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if app == nil {
		return &core.Error{Code: core.ErrUnavailable, Message: "cli app is not initialized"}
	}
	if strings.TrimSpace(outPath) == "" {
		return &core.Error{Code: core.ErrInvalid, Message: "backup output path must not be empty"}
	}

	_, dbPath, err := resolveMaintenancePaths(app, ref)
	if err != nil {
		return err
	}

	absOutPath, err := filepath.Abs(outPath)
	if err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("resolve backup path %q: %v", outPath, err)}
	}

	proj, err := sqlite.BackupFromPath(ctx, dbPath, absOutPath)
	if err != nil {
		switch {
		case errors.Is(err, sqlite.ErrDatabaseNotFound):
			return &core.Error{
				Code:    core.ErrNotFound,
				Message: fmt.Sprintf("local project %q does not exist", ref.Name),
			}
		case isAlreadyExistsError(err):
			return &core.Error{Code: core.ErrConflict, Message: err.Error()}
		default:
			return &core.Error{Code: core.ErrInternal, Message: err.Error()}
		}
	}

	if opts.JSON {
		out := struct {
			SchemaVersion int          `json:"schema_version"`
			Op            string       `json:"op"`
			Project       core.Project `json:"project"`
			Path          string       `json:"path"`
		}{
			SchemaVersion: core.SchemaVersion,
			Op:            "backup",
			Project:       proj,
			Path:          absOutPath,
		}
		return writeIndentedJSON(app.Stdout(), out)
	}

	if _, err := fmt.Fprintf(app.Stdout(), "Backed up project %s (%s) to %s\n", proj.Name, proj.ID, absOutPath); err != nil {
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("write output: %v", err)}
	}
	return nil
}

func runRestore(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions, fromPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if app == nil {
		return &core.Error{Code: core.ErrUnavailable, Message: "cli app is not initialized"}
	}
	if strings.TrimSpace(fromPath) == "" {
		return &core.Error{Code: core.ErrInvalid, Message: "restore backup path must not be empty"}
	}

	paths, dbPath, err := resolveMaintenancePaths(app, ref)
	if err != nil {
		return err
	}

	runDir, err := paths.ProjectRunDir(ref.Name)
	if err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	lockPath := filepath.Join(runDir, "backend.lock")

	locked, err := filelock.IsLocked(lockPath)
	if err != nil {
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("check backend lock: %v", err)}
	}
	if locked {
		return &core.Error{Code: core.ErrConflict, Message: "cannot restore while an active backend holds this project"}
	}

	if err := preflightRestorePaths(fromPath, dbPath); err != nil {
		return err
	}

	lock, acquired, err := filelock.TryAcquire(lockPath)
	if err != nil {
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("acquire backend lock: %v", err)}
	}
	if !acquired {
		return &core.Error{Code: core.ErrConflict, Message: "cannot restore while an active backend holds this project"}
	}
	defer func() {
		_ = lock.Release()
	}()

	report, err := sqlite.Restore(ctx, fromPath, dbPath, sqlite.RestoreOptions{ProjectName: ref.Name})
	if err != nil {
		switch {
		case isAlreadyExistsError(err):
			return &core.Error{Code: core.ErrConflict, Message: err.Error()}
		case errors.Is(err, os.ErrNotExist):
			return &core.Error{Code: core.ErrNotFound, Message: err.Error()}
		case isInvalidBackupError(err):
			return &core.Error{Code: core.ErrInvalid, Message: err.Error()}
		default:
			return &core.Error{Code: core.ErrInternal, Message: err.Error()}
		}
	}

	if opts.JSON {
		out := struct {
			SchemaVersion int                  `json:"schema_version"`
			Op            string               `json:"op"`
			Report        sqlite.RestoreReport `json:"report"`
		}{
			SchemaVersion: core.SchemaVersion,
			Op:            "restore",
			Report:        report,
		}
		return writeIndentedJSON(app.Stdout(), out)
	}

	if _, err := fmt.Fprintf(
		app.Stdout(),
		"Restored project %s (%s) to %s\nGeneration: %s -> %s\nVerified counts: posts=%d items=%d relations=%d events=%d tracks=%d\n",
		report.Project.Name,
		report.Project.ID,
		report.TargetPath,
		report.OldGeneration,
		report.NewGeneration,
		report.Stats.Posts,
		report.Stats.Items,
		report.Stats.Relations,
		report.Stats.Events,
		report.Stats.Tracks,
	); err != nil {
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("write output: %v", err)}
	}
	return nil
}

func runExport(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions, format, outPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if app == nil {
		return &core.Error{Code: core.ErrUnavailable, Message: "cli app is not initialized"}
	}
	if strings.TrimSpace(outPath) == "" {
		return &core.Error{Code: core.ErrInvalid, Message: "export output path must not be empty"}
	}

	_, dbPath, err := resolveMaintenancePaths(app, ref)
	if err != nil {
		return err
	}

	// Live project paths must never use immutable=1 because direct-mode CLI
	// writes do not hold backend.lock and a concurrent writer could start after
	// any lock probe.
	report, err := sqlite.ExportFromPath(ctx, dbPath, format, outPath, sqlite.InspectOptions{
		AllowImmutable: false,
	})
	if err != nil {
		switch {
		case errors.Is(err, sqlite.ErrDatabaseNotFound):
			return &core.Error{
				Code:    core.ErrNotFound,
				Message: fmt.Sprintf("local project %q does not exist", ref.Name),
			}
		case isAlreadyExistsError(err):
			return &core.Error{Code: core.ErrConflict, Message: err.Error()}
		case errors.Is(err, sqlite.ErrUnsupportedExportFormat):
			return &core.Error{Code: core.ErrInvalid, Message: err.Error()}
		default:
			return &core.Error{Code: core.ErrInternal, Message: err.Error()}
		}
	}

	if opts.JSON {
		out := struct {
			SchemaVersion int                 `json:"schema_version"`
			Op            string              `json:"op"`
			Report        sqlite.ExportReport `json:"report"`
		}{
			SchemaVersion: core.SchemaVersion,
			Op:            "export",
			Report:        report,
		}
		return writeIndentedJSON(app.Stdout(), out)
	}

	if _, err := fmt.Fprintf(
		app.Stdout(),
		"Exported project %s (%s) as %s to %s (%d bytes)\nCounts: posts=%d items=%d relations=%d events=%d tracks=%d\n",
		report.Project.Name,
		report.Project.ID,
		report.Format,
		report.Path,
		report.Bytes,
		report.Stats.Posts,
		report.Stats.Items,
		report.Stats.Relations,
		report.Stats.Events,
		report.Stats.Tracks,
	); err != nil {
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("write output: %v", err)}
	}
	return nil
}

func runDoctor(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if app == nil {
		return &core.Error{Code: core.ErrUnavailable, Message: "cli app is not initialized"}
	}

	paths, dbPath, err := resolveMaintenancePaths(app, ref)
	if err != nil {
		return err
	}

	// Live project paths must never use immutable=1 because direct-mode CLI
	// writes do not hold backend.lock and a concurrent writer could start after
	// any lock probe.
	report, err := sqlite.InspectWithOptions(ctx, dbPath, sqlite.InspectOptions{
		AllowImmutable: false,
	})
	if err != nil {
		if errors.Is(err, sqlite.ErrDatabaseNotFound) {
			return &core.Error{
				Code:    core.ErrNotFound,
				Message: fmt.Sprintf("local project %q does not exist", ref.Name),
			}
		}
		return &core.Error{Code: core.ErrInternal, Message: err.Error()}
	}

	rtCheck := checkBackendRuntime(paths, ref.Name, report.Project.ID)
	report.Checks = append(report.Checks, rtCheck)
	if rtCheck.Severity == "fail" {
		report.OK = false
	}

	if opts.JSON {
		out := struct {
			SchemaVersion int                 `json:"schema_version"`
			Op            string              `json:"op"`
			Report        sqlite.DoctorReport `json:"report"`
		}{
			SchemaVersion: core.SchemaVersion,
			Op:            "doctor",
			Report:        report,
		}
		if err := writeIndentedJSON(app.Stdout(), out); err != nil {
			return err
		}
	} else {
		if err := writeDoctorText(app.Stdout(), report); err != nil {
			return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("write output: %v", err)}
		}
	}

	if !report.OK {
		return &core.Error{Code: core.ErrInternal, Message: "doctor reported one or more failed checks"}
	}
	return nil
}

func checkBackendRuntime(paths config.Paths, projectName, projectID string) sqlite.DoctorCheck {
	runDir, err := paths.ProjectRunDir(projectName)
	if err != nil {
		return sqlite.DoctorCheck{
			Name:     "backend_runtime",
			OK:       false,
			Severity: "fail",
			Detail:   fmt.Sprintf("resolve runtime directory: %v", err),
		}
	}
	lockPath := filepath.Join(runDir, "backend.lock")
	epPath := filepath.Join(runDir, "endpoint.json")

	locked, err := filelock.IsLocked(lockPath)
	if err != nil {
		return sqlite.DoctorCheck{
			Name:     "backend_runtime",
			OK:       false,
			Severity: "fail",
			Detail:   fmt.Sprintf("check backend lock: %v", err),
		}
	}

	if locked {
		ep, err := rt.ReadEndpoint(epPath)
		if err != nil {
			return sqlite.DoctorCheck{
				Name:     "backend_runtime",
				OK:       false,
				Severity: "fail",
				Detail:   fmt.Sprintf("backend lock held but endpoint.json unreadable: %v", err),
			}
		}
		if ep.Version != web.APIVersion {
			return sqlite.DoctorCheck{
				Name:     "backend_runtime",
				OK:       false,
				Severity: "fail",
				Detail:   fmt.Sprintf("backend lock held but endpoint.json has incompatible API version %q (expected %q)", ep.Version, web.APIVersion),
			}
		}
		if ep.Mode != "ui" && ep.Mode != "serve" {
			return sqlite.DoctorCheck{
				Name:     "backend_runtime",
				OK:       false,
				Severity: "fail",
				Detail:   fmt.Sprintf("backend lock held but endpoint.json has invalid mode %q", ep.Mode),
			}
		}
		if ep.Project.Name != projectName {
			return sqlite.DoctorCheck{
				Name:     "backend_runtime",
				OK:       false,
				Severity: "fail",
				Detail:   fmt.Sprintf("backend lock held but endpoint.json project %q does not match %q", ep.Project.Name, projectName),
			}
		}
		if projectID != "" && ep.Project.ID != projectID {
			return sqlite.DoctorCheck{
				Name:     "backend_runtime",
				OK:       false,
				Severity: "fail",
				Detail:   fmt.Sprintf("backend lock held but endpoint.json project ID %q does not match database project ID %q", ep.Project.ID, projectID),
			}
		}
		if !web.ValidToken(ep.Token) {
			return sqlite.DoctorCheck{
				Name:     "backend_runtime",
				OK:       false,
				Severity: "fail",
				Detail:   "backend lock held but endpoint.json is missing a valid token",
			}
		}
		parsedOrigin, err := web.ParseOrigin(ep.Origin)
		if err != nil {
			return sqlite.DoctorCheck{
				Name:     "backend_runtime",
				OK:       false,
				Severity: "fail",
				Detail:   fmt.Sprintf("backend lock held but endpoint.json has invalid origin: %v", err),
			}
		}
		if ep.Mode == "ui" && !isLoopbackHTTPOrigin(parsedOrigin) {
			return sqlite.DoctorCheck{
				Name:     "backend_runtime",
				OK:       false,
				Severity: "fail",
				Detail:   "backend lock held but ui endpoint.json origin must be a loopback HTTP origin",
			}
		}
		if ep.LocalOrigin != "" {
			parsedLocal, err := web.ParseOrigin(ep.LocalOrigin)
			if err != nil || !isLoopbackHTTPOrigin(parsedLocal) {
				return sqlite.DoctorCheck{
					Name:     "backend_runtime",
					OK:       false,
					Severity: "fail",
					Detail:   "backend lock held but endpoint.json local_origin must be a loopback HTTP origin",
				}
			}
		}
		return sqlite.DoctorCheck{
			Name:     "backend_runtime",
			OK:       true,
			Severity: "ok",
			Detail:   fmt.Sprintf("live %s backend on %s", ep.Mode, parsedOrigin.String()),
		}
	}

	_, statErr := os.Stat(epPath)
	switch {
	case statErr == nil:
		return sqlite.DoctorCheck{
			Name:     "backend_runtime",
			OK:       true,
			Severity: "warn",
			Detail:   "stale endpoint.json present (will be cleaned on next command)",
		}
	case errors.Is(statErr, os.ErrNotExist):
		return sqlite.DoctorCheck{
			Name:     "backend_runtime",
			OK:       true,
			Severity: "ok",
			Detail:   "no active backend (direct mode)",
		}
	default:
		return sqlite.DoctorCheck{
			Name:     "backend_runtime",
			OK:       false,
			Severity: "fail",
			Detail:   fmt.Sprintf("stat endpoint.json: %v", statErr),
		}
	}
}

func resolveMaintenancePaths(app *cli.App, ref config.ProjectRef) (config.Paths, string, error) {
	if ref.IsRemote() {
		return config.Paths{}, "", &core.Error{
			Code:    core.ErrInvalid,
			Message: fmt.Sprintf("maintenance operations only support local projects (got remote project %q)", ref.String()),
		}
	}
	paths, err := app.ResolvePaths()
	if err != nil {
		code := core.ErrInternal
		if errors.Is(err, config.ErrInvalidHome) {
			code = core.ErrInvalid
		}
		return config.Paths{}, "", &core.Error{Code: code, Message: err.Error()}
	}
	dbPath, err := sqlite.ProjectDB(paths.Home, ref.Name)
	if err != nil {
		return config.Paths{}, "", &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	if err := sqlite.CheckName(paths.Home, ref.Name); err != nil {
		return config.Paths{}, "", err
	}
	return paths, dbPath, nil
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

func isAlreadyExistsError(err error) bool {
	return errors.Is(err, os.ErrExist)
}

func isInvalidBackupError(err error) bool {
	return errors.Is(err, sqlite.ErrInvalidBackup)
}

func isLoopbackHTTPOrigin(u *url.URL) bool {
	if u == nil || u.Scheme != "http" {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err == nil && ip.IsLoopback()
}

func writeIndentedJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("encode json output: %v", err)}
	}
	return nil
}

func writeDoctorText(w io.Writer, report sqlite.DoctorReport) error {
	status := "ok"
	if !report.OK {
		status = "fail"
	}
	if _, err := fmt.Fprintf(
		w,
		"Project: %s (%s)\nPath: %s\nSchema: v%d  Generation: %s\nStatus: %s\nChecks:\n",
		report.Project.Name,
		report.Project.ID,
		report.Path,
		report.SchemaVersion,
		report.Generation,
		status,
	); err != nil {
		return err
	}
	for _, c := range report.Checks {
		if _, err := fmt.Fprintf(w, "  [%-4s] %s: %s\n", c.Severity, c.Name, c.Detail); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(
		w,
		"Counts: posts=%d (active=%d, superseded=%d) items=%d (open=%d, unverified=%d) relations=%d events=%d tracks=%d\n",
		report.Stats.Posts,
		report.Stats.ActivePosts,
		report.Stats.SupersededPosts,
		report.Stats.Items,
		report.Stats.OpenItems,
		report.Stats.UnverifiedItems,
		report.Stats.Relations,
		report.Stats.Events,
		report.Stats.Tracks,
	)
	return err
}
