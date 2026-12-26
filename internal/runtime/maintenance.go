package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/filelock"
	"github.com/1942ILSX/Esperanto/internal/web"
)

// The runtime coordinates project selection, host locking and presentation.
// Storage providers supply the individual operations they support.
func (m Modules) maintenanceHandlers() cli.MaintenanceHandlers {
	return cli.MaintenanceHandlers{
		Backup:  m.runBackup,
		Restore: m.runRestore,
		Export:  m.runExport,
		Doctor:  m.runDoctor,
	}
}

func (m Modules) runBackup(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions, outPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if app == nil {
		return &core.Error{Code: core.ErrUnavailable, Message: "cli app is not initialized"}
	}
	if strings.TrimSpace(outPath) == "" {
		return &core.Error{Code: core.ErrInvalid, Message: "backup output path must not be empty"}
	}

	provider, ok := m.Backend.(backend.BackupProvider)
	if !ok {
		return &core.Error{Code: core.ErrUnavailable, Message: "backend does not support backup"}
	}
	paths, err := resolveMaintenancePaths(app, ref)
	if err != nil {
		return err
	}

	absOutPath, err := filepath.Abs(outPath)
	if err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("resolve backup path %q: %v", outPath, err)}
	}

	proj, err := provider.Backup(ctx, paths.Home, ref.Name, absOutPath)
	if err != nil {
		return err
	}
	if err := checkMaintenanceProject(ref.Name, proj); err != nil {
		return err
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

func (m Modules) runRestore(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions, fromPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if app == nil {
		return &core.Error{Code: core.ErrUnavailable, Message: "cli app is not initialized"}
	}
	if strings.TrimSpace(fromPath) == "" {
		return &core.Error{Code: core.ErrInvalid, Message: "restore backup path must not be empty"}
	}

	provider, ok := m.Backend.(backend.RestoreProvider)
	if !ok {
		return &core.Error{Code: core.ErrUnavailable, Message: "backend does not support restore"}
	}
	paths, err := resolveMaintenancePaths(app, ref)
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

	if err := provider.CheckRestore(ctx, paths.Home, ref.Name, fromPath); err != nil {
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

	report, err := provider.Restore(ctx, paths.Home, ref.Name, fromPath)
	if err != nil {
		return err
	}
	if err := checkMaintenanceProject(ref.Name, report.Project); err != nil {
		return err
	}

	if opts.JSON {
		return writeMaintenanceReport(app.Stdout(), "restore", report)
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

func (m Modules) runExport(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions, format, outPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if app == nil {
		return &core.Error{Code: core.ErrUnavailable, Message: "cli app is not initialized"}
	}
	if strings.TrimSpace(outPath) == "" {
		return &core.Error{Code: core.ErrInvalid, Message: "export output path must not be empty"}
	}

	provider, ok := m.Backend.(backend.ExportProvider)
	if !ok {
		return &core.Error{Code: core.ErrUnavailable, Message: "backend does not support export"}
	}
	paths, err := resolveMaintenancePaths(app, ref)
	if err != nil {
		return err
	}

	report, err := provider.Export(ctx, paths.Home, ref.Name, format, outPath)
	if err != nil {
		return err
	}
	if err := checkMaintenanceProject(ref.Name, report.Project); err != nil {
		return err
	}

	if opts.JSON {
		return writeMaintenanceReport(app.Stdout(), "export", report)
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

func (m Modules) runDoctor(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if app == nil {
		return &core.Error{Code: core.ErrUnavailable, Message: "cli app is not initialized"}
	}

	provider, ok := m.Backend.(backend.DoctorProvider)
	if !ok {
		return &core.Error{Code: core.ErrUnavailable, Message: "backend does not support doctor"}
	}
	paths, err := resolveMaintenancePaths(app, ref)
	if err != nil {
		return err
	}

	report, err := provider.Doctor(ctx, paths.Home, ref.Name)
	if err != nil {
		return err
	}
	// Keep failure reports readable even when corrupt storage lost its identity.
	if err := checkMaintenanceProject(ref.Name, report.Project); report.OK && err != nil {
		return err
	}

	rtCheck := checkBackendRuntime(paths, ref.Name, report.Project.ID)
	report.Checks = append(report.Checks, rtCheck)
	if rtCheck.Severity == "fail" {
		report.OK = false
	}

	if opts.JSON {
		if err := writeMaintenanceReport(app.Stdout(), "doctor", report); err != nil {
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

func checkBackendRuntime(paths config.Paths, projectName, projectID string) backend.DoctorCheck {
	check := func(severity, detail string) backend.DoctorCheck {
		return backend.DoctorCheck{Name: "backend_runtime", OK: severity != "fail", Severity: severity, Detail: detail}
	}

	runDir, err := paths.ProjectRunDir(projectName)
	if err != nil {
		return check("fail", fmt.Sprintf("resolve runtime directory: %v", err))
	}
	lockPath := filepath.Join(runDir, "backend.lock")
	epPath := filepath.Join(runDir, "endpoint.json")

	locked, err := filelock.IsLocked(lockPath)
	if err != nil {
		return check("fail", fmt.Sprintf("check backend lock: %v", err))
	}

	if locked {
		ep, err := ReadEndpoint(epPath)
		if err != nil {
			return check("fail", fmt.Sprintf("backend lock held but endpoint.json unreadable: %v", err))
		}
		if ep.Version != web.APIVersion {
			return check("fail", fmt.Sprintf("backend lock held but endpoint.json has incompatible API version %q (expected %q)", ep.Version, web.APIVersion))
		}
		if ep.Mode != "ui" && ep.Mode != "serve" {
			return check("fail", fmt.Sprintf("backend lock held but endpoint.json has invalid mode %q", ep.Mode))
		}
		if ep.Project.Name != projectName {
			return check("fail", fmt.Sprintf("backend lock held but endpoint.json project %q does not match %q", ep.Project.Name, projectName))
		}
		if projectID != "" && ep.Project.ID != projectID {
			return check("fail", fmt.Sprintf("backend lock held but endpoint.json project ID %q does not match database project ID %q", ep.Project.ID, projectID))
		}
		if !web.ValidToken(ep.Token) {
			return check("fail", "backend lock held but endpoint.json is missing a valid token")
		}
		parsedOrigin, err := web.ParseOrigin(ep.Origin)
		if err != nil {
			return check("fail", fmt.Sprintf("backend lock held but endpoint.json has invalid origin: %v", err))
		}
		if ep.Mode == "ui" && !isLoopbackHTTPOrigin(parsedOrigin) {
			return check("fail", "backend lock held but ui endpoint.json origin must be a loopback HTTP origin")
		}
		if ep.LocalOrigin != "" {
			parsedLocal, err := web.ParseOrigin(ep.LocalOrigin)
			if err != nil || !isLoopbackHTTPOrigin(parsedLocal) {
				return check("fail", "backend lock held but endpoint.json local_origin must be a loopback HTTP origin")
			}
		}
		return check("ok", fmt.Sprintf("live %s backend on %s", ep.Mode, parsedOrigin.String()))
	}

	_, statErr := os.Stat(epPath)
	switch {
	case statErr == nil:
		return check("warn", "stale endpoint.json present (will be cleaned on next command)")
	case errors.Is(statErr, os.ErrNotExist):
		return check("ok", "no active backend (direct mode)")
	default:
		return check("fail", fmt.Sprintf("stat endpoint.json: %v", statErr))
	}
}

func checkMaintenanceProject(name string, project core.Project) error {
	if project.ID == "" || project.Name != name {
		return &core.Error{Code: core.ErrConflict, Message: "backend returned a different or unidentified project"}
	}
	return nil
}

func resolveMaintenancePaths(app *cli.App, ref config.ProjectRef) (config.Paths, error) {
	if ref.IsRemote() {
		return config.Paths{}, &core.Error{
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
		return config.Paths{}, &core.Error{Code: code, Message: err.Error()}
	}
	if err := core.ValidateProjectName(ref.Name); err != nil {
		return config.Paths{}, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	return paths, nil
}

func writeMaintenanceReport(w io.Writer, op string, report any) error {
	return writeIndentedJSON(w, struct {
		SchemaVersion int    `json:"schema_version"`
		Op            string `json:"op"`
		Report        any    `json:"report"`
	}{SchemaVersion: core.SchemaVersion, Op: op, Report: report})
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

func writeDoctorText(w io.Writer, report backend.DoctorReport) error {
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
