package sqlite

import (
	"bufio"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/core"
	moderncsqlite "modernc.org/sqlite"
	sqliteLib "modernc.org/sqlite/lib"
)

// ErrDatabaseNotFound is returned when a requested existing database file does
// not exist on disk. Errors wrapping it also wrap os.ErrNotExist.
var ErrDatabaseNotFound = errors.New("database not found")

// ErrInvalidBackup is returned by Restore when a supplied backup path or file
// is invalid, corrupt, has an unsupported schema or metadata, or fails
// post-restore verification.
var ErrInvalidBackup = errors.New("invalid backup")

// ErrUnsupportedExportFormat is returned by Export and ExportFromPath when the
// requested export format is not "jsonl" or "markdown".
var ErrUnsupportedExportFormat = errors.New("unsupported export format")

// RestoreOptions configures Restore behavior.
type RestoreOptions struct {
	ProjectName string
}

// Doctor runs read-only integrity, schema, FTS5 sync, journal mode, and file
// permission checks against the open store without exposing cursor_secret.
func (s *Store) Doctor(ctx context.Context) (backend.DoctorReport, error) {
	if s == nil {
		return backend.DoctorReport{}, errors.New("sqlite store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// Open a fresh read-only connection instead of reusing s.reader so SQLite
	// 3.54.1's FTS5 integrity_check cannot hit a stale connection-level
	// structure cache after writes on s.writer.
	db, err := openReadOnlyDB(s.path, InspectOptions{AllowImmutable: false})
	if err != nil {
		return backend.DoctorReport{}, err
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return backend.DoctorReport{}, fmt.Errorf("begin doctor snapshot: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	return runDoctorChecks(ctx, tx, s.path, s.project, checkFilePermissions(s.path))
}

// InspectOptions controls read-only Doctor inspection behavior.
type InspectOptions struct {
	// AllowImmutable permits opening a database without a -wal sidecar using
	// SQLite's immutable=1 flag. Set false whenever another process may hold a
	// live writer handle (for example, when backend.lock is held or unknown).
	AllowImmutable bool
}

// Inspect runs read-only Doctor checks directly against dbPath without calling
// Open, changing journal mode, migrating schemas, or altering file permissions.
// Callers inspecting a possibly live project database should use
// InspectWithOptions with AllowImmutable set to false while locked.
func Inspect(ctx context.Context, dbPath string) (backend.DoctorReport, error) {
	return InspectWithOptions(ctx, dbPath, InspectOptions{AllowImmutable: true})
}

// InspectWithOptions runs read-only Doctor checks with explicit options.
func InspectWithOptions(ctx context.Context, dbPath string, opts InspectOptions) (backend.DoctorReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	absPath, err := validateExistingDBPath(dbPath)
	if err != nil {
		return backend.DoctorReport{}, err
	}

	// Capture permissions BEFORE opening SQLite so checks reflect on-disk state.
	permCheck := checkFilePermissions(absPath)

	db, err := openReadOnlyDB(absPath, opts)
	if err != nil {
		return backend.DoctorReport{}, err
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return backend.DoctorReport{}, fmt.Errorf("begin inspect snapshot: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	return runDoctorChecks(ctx, tx, absPath, core.Project{}, permCheck)
}

func validateExistingDBPath(dbPath string) (string, error) {
	if strings.TrimSpace(dbPath) == "" {
		return "", errors.New("database path must not be empty")
	}
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return "", fmt.Errorf("resolve database path %q: %w", dbPath, err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("stat database %q: %w: %w", absPath, ErrDatabaseNotFound, err)
		}
		return "", fmt.Errorf("stat database %q: %w", absPath, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("database path %q is a directory", absPath)
	}
	return absPath, nil
}

func openReadOnlyDB(absPath string, opts InspectOptions) (*sql.DB, error) {
	params := url.Values{
		"mode":    {"ro"},
		"_pragma": {"query_only(1)", "busy_timeout(5000)"},
	}
	if opts.AllowImmutable {
		_, walErr := os.Stat(absPath + "-wal")
		if walErr != nil && !errors.Is(walErr, os.ErrNotExist) {
			return nil, fmt.Errorf("stat WAL sidecar %q: %w", absPath+"-wal", walErr)
		}
		if errors.Is(walErr, os.ErrNotExist) {
			params.Set("immutable", "1")
		}
	}

	db, err := sql.Open("sqlite", buildDSN(absPath, params))
	if err != nil {
		return nil, fmt.Errorf("open database %q read-only: %w", absPath, err)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// BackupFromPath writes a consistent snapshot of dbPath to destPath using
// VACUUM INTO a private temporary directory, verifies it with PRAGMA
// integrity_check in read-only mode, applies 0o600 permissions, and publishes
// it without following symlinks or overwriting an existing destination. Unlike
// Open+Store.Backup, it does not run migrate(), PRAGMA journal_mode=WAL, or
// chmodSidecars on dbPath.
func BackupFromPath(ctx context.Context, dbPath, destPath string) (core.Project, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	absDB, err := validateExistingDBPath(dbPath)
	if err != nil {
		return core.Project{}, err
	}
	absDest, err := validateBackupDest(destPath)
	if err != nil {
		return core.Project{}, err
	}

	// Note: SQLite rejects VACUUM INTO on mode=ro or query_only(1) connections,
	// so open with busy_timeout(5000) only and issue no write statements.
	db, err := sql.Open("sqlite", buildDSN(absDB, url.Values{
		"_pragma": {"busy_timeout(5000)"},
	}))
	if err != nil {
		return core.Project{}, fmt.Errorf("open database %q for backup: %w", absDB, err)
	}
	db.SetMaxOpenConns(1)
	defer func() {
		_ = db.Close()
	}()

	return backupDB(ctx, db, absDest)
}

func validateBackupDest(destPath string) (string, error) {
	if strings.TrimSpace(destPath) == "" {
		return "", errors.New("backup destination path must not be empty")
	}
	absDest, err := filepath.Abs(destPath)
	if err != nil {
		return "", fmt.Errorf("resolve backup path %q: %w", destPath, err)
	}
	if _, err := os.Lstat(absDest); err == nil {
		return "", fmt.Errorf("backup destination %q already exists: %w", absDest, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stat backup destination %q: %w", absDest, err)
	}
	return absDest, nil
}

// backupDB snapshots db into absDest via VACUUM INTO, verifies integrity, and
// publishes the snapshot without clobbering. Blank project_id or project_name
// values are intentionally tolerated when reading project_meta so callers can
// take raw snapshots for negative Restore tests; Restore enforces non-blank
// metadata in verifyBackupReadOnly.
func backupDB(ctx context.Context, db *sql.DB, absDest string) (core.Project, error) {
	destDir := filepath.Dir(absDest)
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return core.Project{}, fmt.Errorf("create backup directory for %q: %w", absDest, err)
	}

	tmpDir, err := os.MkdirTemp(destDir, ".esperanto-backup-*")
	if err != nil {
		return core.Project{}, fmt.Errorf("create temporary backup directory for %q: %w", absDest, err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return core.Project{}, fmt.Errorf("chmod temporary backup directory for %q: %w", absDest, err)
	}
	tmpPath := filepath.Join(tmpDir, "backup.db")

	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", tmpPath); err != nil {
		return core.Project{}, fmt.Errorf("vacuum into %q: %w", absDest, err)
	}

	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return core.Project{}, fmt.Errorf("chmod temporary backup %q: %w", absDest, err)
	}

	verifyQuery := url.Values{
		"_pragma": {"query_only(1)"},
		"mode":    {"ro"},
	}
	cp, err := sql.Open("sqlite", buildDSN(tmpPath, verifyQuery))
	if err != nil {
		return core.Project{}, fmt.Errorf("open backup %q for verification: %w", absDest, err)
	}
	var check string
	checkErr := cp.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check)
	var proj core.Project
	var metaErr error
	if checkErr == nil && check == "ok" {
		metaErr = cp.QueryRowContext(
			ctx,
			`SELECT project_id, project_name FROM project_meta WHERE id = 1`,
		).Scan(&proj.ID, &proj.Name)
	}
	closeErr := cp.Close()
	if checkErr != nil {
		return core.Project{}, fmt.Errorf("integrity_check on backup %q: %w", absDest, checkErr)
	}
	if check != "ok" {
		return core.Project{}, fmt.Errorf("backup %q failed integrity_check: %q", absDest, check)
	}
	if metaErr != nil {
		return core.Project{}, fmt.Errorf("read backup project_meta: %w", metaErr)
	}
	if closeErr != nil {
		return core.Project{}, fmt.Errorf("close backup %q after verification: %w", absDest, closeErr)
	}

	if err := publishNoClobber(tmpPath, absDest); err != nil {
		return core.Project{}, fmt.Errorf("publish backup %q: %w", absDest, err)
	}
	return proj, nil
}

func runDoctorChecks(ctx context.Context, tx *sql.Tx, dbPath string, fallbackProject core.Project, permCheck backend.DoctorCheck) (backend.DoctorReport, error) {
	report := backend.DoctorReport{
		Project: fallbackProject,
		Path:    dbPath,
		Checks:  make([]backend.DoctorCheck, 0, 6),
	}

	report.Checks = append(report.Checks, checkIntegrity(ctx, tx))
	report.Checks = append(report.Checks, checkForeignKeys(ctx, tx))
	report.Checks = append(report.Checks, checkJournalMode(ctx, tx))

	schemaCheck, proj, gen, ver := checkSchemaVersion(ctx, tx)
	report.Checks = append(report.Checks, schemaCheck)
	if proj.ID != "" || proj.Name != "" {
		report.Project = proj
	}
	report.Generation = gen
	report.SchemaVersion = ver

	report.Checks = append(report.Checks, checkFTSSync(ctx, tx))
	report.Checks = append(report.Checks, permCheck)

	stats, err := collectDoctorStats(ctx, tx)
	if err != nil {
		return backend.DoctorReport{}, fmt.Errorf("collect doctor stats: %w", err)
	}
	report.Stats = stats

	report.OK = true
	for _, c := range report.Checks {
		if c.Severity == "fail" {
			report.OK = false
			break
		}
	}
	return report, nil
}

// Restore validates backupPath read-only, copies it into a new targetDBPath
// (refusing to overwrite an existing database), migrates it to the current
// schema, rotates generation and cursor_secret, optionally renames the project,
// and verifies the restored store with Doctor and exact row-count matching.
func Restore(ctx context.Context, backupPath, targetDBPath string, opts RestoreOptions) (backend.RestoreReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return backend.RestoreReport{}, err
	}
	if strings.TrimSpace(backupPath) == "" {
		return backend.RestoreReport{}, fmt.Errorf("%w: backup path must not be empty", ErrInvalidBackup)
	}
	if strings.TrimSpace(targetDBPath) == "" {
		return backend.RestoreReport{}, errors.New("target database path must not be empty")
	}

	absBackup, err := filepath.Abs(backupPath)
	if err != nil {
		return backend.RestoreReport{}, fmt.Errorf("resolve backup path %q: %w", backupPath, err)
	}
	absTarget, err := filepath.Abs(targetDBPath)
	if err != nil {
		return backend.RestoreReport{}, fmt.Errorf("resolve target path %q: %w", targetDBPath, err)
	}

	if _, err := os.Lstat(absTarget); err == nil {
		return backend.RestoreReport{}, fmt.Errorf("target database already exists; restore into a clean project: %w", os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return backend.RestoreReport{}, fmt.Errorf("stat target database %q: %w", absTarget, err)
	}
	for _, sidecar := range []string{absTarget + "-wal", absTarget + "-shm"} {
		if _, err := os.Lstat(sidecar); err == nil {
			return backend.RestoreReport{}, fmt.Errorf("target database sidecar %q already exists; restore into a clean project: %w", sidecar, os.ErrExist)
		} else if !errors.Is(err, os.ErrNotExist) {
			return backend.RestoreReport{}, fmt.Errorf("stat target sidecar %q: %w", sidecar, err)
		}
	}

	bInfo, err := os.Stat(absBackup)
	if err != nil {
		return backend.RestoreReport{}, fmt.Errorf("stat backup %q: %w", absBackup, err)
	}
	if !bInfo.Mode().IsRegular() {
		return backend.RestoreReport{}, fmt.Errorf("%w: backup %q is not a regular file", ErrInvalidBackup, absBackup)
	}

	walInfo, walErr := os.Stat(absBackup + "-wal")
	hasWAL := walErr == nil
	if walErr != nil && !errors.Is(walErr, os.ErrNotExist) {
		return backend.RestoreReport{}, fmt.Errorf("stat backup WAL sidecar %q: %w", absBackup+"-wal", walErr)
	}
	if hasWAL && !walInfo.Mode().IsRegular() {
		return backend.RestoreReport{}, fmt.Errorf("%w: backup WAL sidecar %q is not a regular file", ErrInvalidBackup, absBackup+"-wal")
	}

	targetDir := filepath.Dir(absTarget)
	_, dirErr := os.Stat(targetDir)
	createdTargetDir := errors.Is(dirErr, os.ErrNotExist)
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return backend.RestoreReport{}, fmt.Errorf("create target directory for %q: %w", absTarget, err)
	}

	published := false
	defer func() {
		if !published && createdTargetDir {
			_ = os.Remove(targetDir)
		}
	}()

	// Stage inside targetDir so verification, WAL replay, migration, and
	// rotation never touch absTarget or backup's directory, and so final
	// publication via os.Link stays on the same filesystem/volume.
	stageDir, err := os.MkdirTemp(targetDir, ".esperanto-restore-*")
	if err != nil {
		return backend.RestoreReport{}, fmt.Errorf("create restore staging directory: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()
	if err := os.Chmod(stageDir, 0o700); err != nil {
		return backend.RestoreReport{}, fmt.Errorf("chmod restore staging directory: %w", err)
	}

	stagedBackup := filepath.Join(stageDir, "backup.db")
	if err := copyFileToPath(absBackup, stagedBackup); err != nil {
		return backend.RestoreReport{}, fmt.Errorf("stage backup %q: %w", absBackup, err)
	}
	stagedWAL := filepath.Join(stageDir, "backup.db-wal")
	if hasWAL {
		if err := copyFileToPath(absBackup+"-wal", stagedWAL); err != nil {
			return backend.RestoreReport{}, fmt.Errorf("stage backup WAL %q: %w", absBackup+"-wal", err)
		}
	}

	srcProj, oldGen, srcStats, err := verifyBackupReadOnly(ctx, stagedBackup, absBackup, hasWAL)
	if err != nil {
		return backend.RestoreReport{}, err
	}

	restored, err := Open(stagedBackup, OpenOptions{CreateIfMissing: false})
	if err != nil {
		if isSQLiteInvalidBackupError(err) {
			return backend.RestoreReport{}, fmt.Errorf("%w: open restored database %q: %w", ErrInvalidBackup, absTarget, err)
		}
		return backend.RestoreReport{}, fmt.Errorf("open restored database %q: %w", absTarget, err)
	}
	restoredClosed := false
	defer func() {
		if !restoredClosed {
			_ = restored.Close()
		}
	}()

	newGen := rand.Text()
	newSecret := rand.Text()
	for newGen == oldGen {
		newGen = rand.Text()
	}
	newName := strings.TrimSpace(opts.ProjectName)
	if newName == "" {
		newName = srcProj.Name
	}

	if err := restored.Write(ctx, func(wtx core.WriteTx) error {
		wt := wtx.(*writeTx)
		if _, err := wt.tx.ExecContext(
			ctx,
			`UPDATE project_meta
			 SET generation = ?, cursor_secret = ?, project_name = ?
			 WHERE id = 1`,
			newGen, newSecret, newName,
		); err != nil {
			return fmt.Errorf("rotate restored metadata: %w", err)
		}
		return nil
	}); err != nil {
		if isSQLiteInvalidBackupError(err) {
			return backend.RestoreReport{}, fmt.Errorf("%w: update restored metadata: %w", ErrInvalidBackup, err)
		}
		return backend.RestoreReport{}, fmt.Errorf("update restored metadata: %w", err)
	}

	if err := upgradeLegacyFTSRefs(ctx, restored); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return backend.RestoreReport{}, ctxErr
		}
		if isSQLiteInvalidBackupError(err) {
			return backend.RestoreReport{}, fmt.Errorf("%w: upgrade legacy FTS refs: %w", ErrInvalidBackup, err)
		}
		return backend.RestoreReport{}, fmt.Errorf("upgrade legacy FTS refs: %w", err)
	}

	docReport, err := restored.Doctor(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return backend.RestoreReport{}, ctxErr
		}
		if isSQLiteInvalidBackupError(err) {
			return backend.RestoreReport{}, fmt.Errorf("%w: doctor on restored database: %w", ErrInvalidBackup, err)
		}
		return backend.RestoreReport{}, fmt.Errorf("doctor on restored database: %w", err)
	}
	if !docReport.OK {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return backend.RestoreReport{}, ctxErr
		}
		return backend.RestoreReport{}, fmt.Errorf("%w: restored database failed doctor checks: %s", ErrInvalidBackup, formatFailedChecks(docReport.Checks))
	}
	if err := verifyRestoredCounts(srcStats, docReport.Stats); err != nil {
		return backend.RestoreReport{}, err
	}

	restoredClosed = true
	if err := restored.Close(); err != nil {
		return backend.RestoreReport{}, fmt.Errorf("close restored database: %w", err)
	}

	if err := ensureWALCheckpointed(ctx, stagedBackup, absTarget); err != nil {
		return backend.RestoreReport{}, err
	}

	_ = os.Chmod(stagedBackup, 0o600)

	if err := publishNoClobber(stagedBackup, absTarget); err != nil {
		if errors.Is(err, os.ErrExist) {
			return backend.RestoreReport{}, fmt.Errorf("target database already exists; restore into a clean project: %w", os.ErrExist)
		}
		return backend.RestoreReport{}, fmt.Errorf("publish restored database to %q: %w", absTarget, err)
	}
	published = true

	return backend.RestoreReport{
		SourcePath:    absBackup,
		TargetPath:    absTarget,
		Project:       docReport.Project,
		OldGeneration: oldGen,
		NewGeneration: docReport.Generation,
		Stats:         docReport.Stats,
	}, nil
}

// Export writes a consistent snapshot of the store to destPath in "jsonl" or
// "markdown" format, never overwriting an existing file and never including
// cursor_secret.
func (s *Store) Export(ctx context.Context, format, destPath string) (backend.ExportReport, error) {
	if s == nil {
		return backend.ExportReport{}, errors.New("sqlite store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	normFormat, absDest, err := validateExportArgs(format, destPath)
	if err != nil {
		return backend.ExportReport{}, err
	}

	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return backend.ExportReport{}, fmt.Errorf("begin export snapshot: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	return exportTxToFile(ctx, tx, nil, normFormat, absDest)
}

// ExportFromPath opens dbPath strictly read-only without calling Open, never
// mutating journal mode, permissions, or schema, and writes a consistent
// snapshot to outPath in "jsonl" or "markdown" format. It works on both schema
// v1 and v2 databases and never selects cursor_secret.
func ExportFromPath(ctx context.Context, dbPath, format, outPath string, opts InspectOptions) (backend.ExportReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normFormat, absDest, err := validateExportArgs(format, outPath)
	if err != nil {
		return backend.ExportReport{}, err
	}
	absDB, err := validateExistingDBPath(dbPath)
	if err != nil {
		return backend.ExportReport{}, err
	}

	db, err := openReadOnlyDB(absDB, opts)
	if err != nil {
		return backend.ExportReport{}, err
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return backend.ExportReport{}, fmt.Errorf("begin export snapshot: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	closeDB := func() error {
		if err := db.Close(); err != nil {
			return fmt.Errorf("close database %q after export snapshot: %w", absDB, err)
		}
		return nil
	}
	return exportTxToFile(ctx, tx, closeDB, normFormat, absDest)
}

func validateExportArgs(format, destPath string) (string, string, error) {
	format = strings.ToLower(strings.TrimSpace(format))
	if format != "jsonl" && format != "markdown" {
		return "", "", fmt.Errorf("%w %q (expected \"jsonl\" or \"markdown\")", ErrUnsupportedExportFormat, format)
	}
	if strings.TrimSpace(destPath) == "" {
		return "", "", errors.New("export destination path must not be empty")
	}
	absDest, err := filepath.Abs(destPath)
	if err != nil {
		return "", "", fmt.Errorf("resolve export path %q: %w", destPath, err)
	}
	if _, err := os.Lstat(absDest); err == nil {
		return "", "", fmt.Errorf("export destination %q already exists: %w", absDest, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("stat export destination %q: %w", absDest, err)
	}
	return format, absDest, nil
}

func exportTxToFile(ctx context.Context, tx *sql.Tx, closeDB func() error, format, absDest string) (backend.ExportReport, error) {
	destDir := filepath.Dir(absDest)
	_, statErr := os.Stat(destDir)
	createdDestDir := errors.Is(statErr, os.ErrNotExist)
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return backend.ExportReport{}, fmt.Errorf("create export directory for %q: %w", absDest, err)
	}
	published := false
	defer func() {
		if !published && createdDestDir {
			_ = os.Remove(destDir)
		}
	}()
	tmpDir, err := os.MkdirTemp(destDir, ".esperanto-export-*")
	if err != nil {
		return backend.ExportReport{}, fmt.Errorf("create temporary export directory for %q: %w", absDest, err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return backend.ExportReport{}, fmt.Errorf("chmod temporary export directory for %q: %w", absDest, err)
	}

	tmpPath := filepath.Join(tmpDir, "export.tmp")
	tmp, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return backend.ExportReport{}, fmt.Errorf("create temp export file: %w", err)
	}
	tmpClosed := false
	defer func() {
		if !tmpClosed {
			_ = tmp.Close()
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		return backend.ExportReport{}, fmt.Errorf("chmod temp export file: %w", err)
	}

	hdr, err := readExportHeader(ctx, tx)
	if err != nil {
		return backend.ExportReport{}, err
	}

	cw := &countingWriter{w: tmp}
	bw := bufio.NewWriter(cw)
	switch format {
	case "jsonl":
		err = streamJSONLExport(ctx, tx, bw, hdr)
	case "markdown":
		err = streamMarkdownExport(ctx, tx, bw, hdr)
	}
	if err != nil {
		return backend.ExportReport{}, fmt.Errorf("write %s export: %w", format, err)
	}
	if err := bw.Flush(); err != nil {
		return backend.ExportReport{}, fmt.Errorf("flush %s export: %w", format, err)
	}
	if err := tmp.Sync(); err != nil {
		return backend.ExportReport{}, fmt.Errorf("sync temp export file: %w", err)
	}
	tmpClosed = true
	if err := tmp.Close(); err != nil {
		return backend.ExportReport{}, fmt.Errorf("close temp export file: %w", err)
	}
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return backend.ExportReport{}, fmt.Errorf("close export snapshot: %w", err)
	}
	if closeDB != nil {
		if err := closeDB(); err != nil {
			return backend.ExportReport{}, err
		}
	}
	if err := publishNoClobber(tmpPath, absDest); err != nil {
		if errors.Is(err, os.ErrExist) {
			return backend.ExportReport{}, fmt.Errorf("export destination %q already exists: %w", absDest, os.ErrExist)
		}
		return backend.ExportReport{}, fmt.Errorf("publish export file to %q: %w", absDest, err)
	}
	published = true

	return backend.ExportReport{
		Project: hdr.meta.Project,
		Format:  format,
		Path:    absDest,
		Stats:   hdr.stats,
		Bytes:   cw.n,
	}, nil
}

func checkIntegrity(ctx context.Context, tx *sql.Tx) backend.DoctorCheck {
	check, _ := checkIntegrityResult(ctx, tx)
	return check
}

func checkIntegrityResult(ctx context.Context, tx *sql.Tx) (backend.DoctorCheck, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return backend.DoctorCheck{Name: "integrity_check", OK: false, Severity: "fail", Detail: err.Error()}, err
	}
	defer rows.Close()

	var msgs []string
	for rows.Next() {
		var msg string
		if err := rows.Scan(&msg); err != nil {
			return backend.DoctorCheck{Name: "integrity_check", OK: false, Severity: "fail", Detail: err.Error()}, err
		}
		msgs = append(msgs, msg)
	}
	if err := rows.Err(); err != nil {
		return backend.DoctorCheck{Name: "integrity_check", OK: false, Severity: "fail", Detail: err.Error()}, err
	}
	if len(msgs) == 1 && msgs[0] == "ok" {
		return backend.DoctorCheck{Name: "integrity_check", OK: true, Severity: "ok", Detail: "ok"}, nil
	}
	return backend.DoctorCheck{
		Name:     "integrity_check",
		OK:       false,
		Severity: "fail",
		Detail:   strings.Join(msgs, "; "),
	}, nil
}

func checkForeignKeys(ctx context.Context, tx *sql.Tx) backend.DoctorCheck {
	check, _ := checkForeignKeysResult(ctx, tx)
	return check
}

func checkForeignKeysResult(ctx context.Context, tx *sql.Tx) (backend.DoctorCheck, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return backend.DoctorCheck{Name: "foreign_key_check", OK: false, Severity: "fail", Detail: err.Error()}, err
	}
	defer rows.Close()

	count := 0
	var first string
	for rows.Next() {
		var tbl, parent string
		var rowid sql.NullInt64
		var fkid int64
		if err := rows.Scan(&tbl, &rowid, &parent, &fkid); err != nil {
			return backend.DoctorCheck{Name: "foreign_key_check", OK: false, Severity: "fail", Detail: err.Error()}, err
		}
		if count == 0 {
			first = fmt.Sprintf("%s rowid=%d -> %s (fk=%d)", tbl, rowid.Int64, parent, fkid)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return backend.DoctorCheck{Name: "foreign_key_check", OK: false, Severity: "fail", Detail: err.Error()}, err
	}
	if count == 0 {
		return backend.DoctorCheck{Name: "foreign_key_check", OK: true, Severity: "ok", Detail: "0 violations"}, nil
	}
	return backend.DoctorCheck{
		Name:     "foreign_key_check",
		OK:       false,
		Severity: "fail",
		Detail:   fmt.Sprintf("%d violation(s); first: %s", count, first),
	}, nil
}

func checkJournalMode(ctx context.Context, tx *sql.Tx) backend.DoctorCheck {
	var mode string
	if err := tx.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return backend.DoctorCheck{Name: "journal_mode", OK: false, Severity: "warn", Detail: err.Error()}
	}
	if strings.EqualFold(mode, "wal") {
		return backend.DoctorCheck{Name: "journal_mode", OK: true, Severity: "ok", Detail: "wal"}
	}
	return backend.DoctorCheck{
		Name:     "journal_mode",
		OK:       false,
		Severity: "warn",
		Detail:   fmt.Sprintf("expected wal, got %q", mode),
	}
}

func checkSchemaVersion(ctx context.Context, tx *sql.Tx) (backend.DoctorCheck, core.Project, string, int) {
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return backend.DoctorCheck{Name: "schema_version", OK: false, Severity: "fail", Detail: err.Error()}, core.Project{}, "", 0
	}

	var proj core.Project
	var gen, secret string
	if version != currentSchemaVersion {
		// Read v1-compatible metadata columns when available so Inspect can
		// report project identity without failing on missing cursor_secret.
		if err := tx.QueryRowContext(
			ctx,
			`SELECT project_id, project_name, generation FROM project_meta WHERE id = 1`,
		).Scan(&proj.ID, &proj.Name, &gen); err != nil {
			return backend.DoctorCheck{
				Name:     "schema_version",
				OK:       false,
				Severity: "fail",
				Detail:   fmt.Sprintf("schema version %d (expected %d); read project_meta: %v", version, currentSchemaVersion, err),
			}, proj, gen, version
		}
		return backend.DoctorCheck{
			Name:     "schema_version",
			OK:       false,
			Severity: "fail",
			Detail:   fmt.Sprintf("schema version %d (expected %d)", version, currentSchemaVersion),
		}, proj, gen, version
	}

	if err := tx.QueryRowContext(
		ctx,
		`SELECT project_id, project_name, generation, cursor_secret FROM project_meta WHERE id = 1`,
	).Scan(&proj.ID, &proj.Name, &gen, &secret); err != nil {
		return backend.DoctorCheck{
			Name:     "schema_version",
			OK:       false,
			Severity: "fail",
			Detail:   fmt.Sprintf("schema version %d; read project_meta: %v", version, err),
		}, proj, gen, version
	}

	var issues []string
	if strings.TrimSpace(proj.ID) == "" {
		issues = append(issues, "missing project_id")
	}
	if strings.TrimSpace(proj.Name) == "" {
		issues = append(issues, "missing project_name")
	}
	if strings.TrimSpace(gen) == "" {
		issues = append(issues, "missing generation")
	}
	if strings.TrimSpace(secret) == "" {
		issues = append(issues, "missing cursor_secret")
	}
	if len(issues) > 0 {
		return backend.DoctorCheck{
			Name:     "schema_version",
			OK:       false,
			Severity: "fail",
			Detail:   strings.Join(issues, "; "),
		}, proj, gen, version
	}
	return backend.DoctorCheck{
		Name:     "schema_version",
		OK:       true,
		Severity: "ok",
		Detail:   fmt.Sprintf("v%d", version),
	}, proj, gen, version
}

func checkFTSSync(ctx context.Context, tx *sql.Tx) backend.DoctorCheck {
	var postCount, ftsCount, orphanCount, missingCount int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts`).Scan(&postCount); err != nil {
		return backend.DoctorCheck{Name: "fts_sync", OK: false, Severity: "fail", Detail: err.Error()}
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts_fts`).Scan(&ftsCount); err != nil {
		return backend.DoctorCheck{Name: "fts_sync", OK: false, Severity: "fail", Detail: err.Error()}
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts_fts f WHERE NOT EXISTS (SELECT 1 FROM posts p WHERE p.id = f.post_id)`).Scan(&orphanCount); err != nil {
		return backend.DoctorCheck{Name: "fts_sync", OK: false, Severity: "fail", Detail: err.Error()}
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts p WHERE NOT EXISTS (SELECT 1 FROM posts_fts f WHERE f.post_id = p.id)`).Scan(&missingCount); err != nil {
		return backend.DoctorCheck{Name: "fts_sync", OK: false, Severity: "fail", Detail: err.Error()}
	}
	if postCount != ftsCount || orphanCount != 0 || missingCount != 0 {
		return backend.DoctorCheck{
			Name:     "fts_sync",
			OK:       false,
			Severity: "fail",
			Detail:   fmt.Sprintf("posts=%d posts_fts=%d orphans=%d missing=%d", postCount, ftsCount, orphanCount, missingCount),
		}
	}

	rows, err := tx.QueryContext(
		ctx,
		`SELECT p.refs_json, f.refs
		 FROM posts p
		 JOIN posts_fts f ON f.post_id = p.id`,
	)
	if err != nil {
		return backend.DoctorCheck{Name: "fts_sync", OK: false, Severity: "fail", Detail: err.Error()}
	}
	defer rows.Close()

	var legacyCount, driftCount int
	for rows.Next() {
		var refsJSON string
		var ftsRefs sql.NullString
		if err := rows.Scan(&refsJSON, &ftsRefs); err != nil {
			return backend.DoctorCheck{Name: "fts_sync", OK: false, Severity: "fail", Detail: err.Error()}
		}
		if !ftsRefs.Valid {
			driftCount++
			continue
		}
		refs, err := decodeStringSlice(refsJSON)
		if err != nil {
			driftCount++
			continue
		}
		expectedNewline := strings.Join(refs, "\n")
		if ftsRefs.String != expectedNewline {
			if len(refs) > 1 && ftsRefs.String == strings.Join(refs, " ") {
				legacyCount++
			} else {
				driftCount++
			}
		}
	}
	if err := rows.Err(); err != nil {
		return backend.DoctorCheck{Name: "fts_sync", OK: false, Severity: "fail", Detail: err.Error()}
	}
	if err := rows.Close(); err != nil {
		return backend.DoctorCheck{Name: "fts_sync", OK: false, Severity: "fail", Detail: err.Error()}
	}

	if driftCount > 0 {
		detail := fmt.Sprintf("%d post(s) have mismatched posts_fts.refs content", driftCount)
		if legacyCount > 0 {
			detail = fmt.Sprintf("%s; %d post(s) use legacy space-joined posts_fts.refs", detail, legacyCount)
		}
		return backend.DoctorCheck{
			Name:     "fts_sync",
			OK:       false,
			Severity: "fail",
			Detail:   detail,
		}
	}
	if legacyCount > 0 {
		return backend.DoctorCheck{
			Name:     "fts_sync",
			OK:       false,
			Severity: "warn",
			Detail:   fmt.Sprintf("%d post(s) use legacy space-joined posts_fts.refs; run backup and restore into a clean project to upgrade", legacyCount),
		}
	}
	return backend.DoctorCheck{
		Name:     "fts_sync",
		OK:       true,
		Severity: "ok",
		Detail:   fmt.Sprintf("%d posts indexed", postCount),
	}
}

// RebuildFTS rebuilds posts_fts from posts using newline-joined refs and
// returns the number of indexed posts.
func (s *Store) RebuildFTS(ctx context.Context) (int, error) {
	if s == nil {
		return 0, errors.New("sqlite store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	type ftsRow struct {
		id      string
		title   string
		summary string
		body    string
		refs    string
	}

	var count int
	if err := s.Write(ctx, func(wtx core.WriteTx) error {
		tx := wtx.(*writeTx).tx
		rows, err := tx.QueryContext(ctx, `SELECT id, title, summary, body, refs_json FROM posts ORDER BY id`)
		if err != nil {
			return fmt.Errorf("query posts for FTS rebuild: %w", err)
		}
		var pending []ftsRow
		for rows.Next() {
			var r ftsRow
			var refsJSON string
			if err := rows.Scan(&r.id, &r.title, &r.summary, &r.body, &refsJSON); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan post for FTS rebuild: %w", err)
			}
			refs, err := decodeStringSlice(refsJSON)
			if err != nil {
				_ = rows.Close()
				return fmt.Errorf("decode refs for post %q: %w", r.id, err)
			}
			r.refs = strings.Join(refs, "\n")
			pending = append(pending, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate posts for FTS rebuild: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close post rows for FTS rebuild: %w", err)
		}

		if _, err := tx.ExecContext(ctx, `DELETE FROM posts_fts`); err != nil {
			return fmt.Errorf("clear posts_fts: %w", err)
		}
		if len(pending) > 0 {
			stmt, err := tx.PrepareContext(
				ctx,
				`INSERT INTO posts_fts (post_id, title, summary, body, refs)
				 VALUES (?, ?, ?, ?, ?)`,
			)
			if err != nil {
				return fmt.Errorf("prepare FTS insert: %w", err)
			}
			defer func() {
				_ = stmt.Close()
			}()
			for _, r := range pending {
				if _, err := stmt.ExecContext(ctx, r.id, r.title, r.summary, r.body, r.refs); err != nil {
					return fmt.Errorf("index post %q in FTS: %w", r.id, err)
				}
			}
		}
		count = len(pending)
		return nil
	}); err != nil {
		return 0, err
	}
	return count, nil
}

func upgradeLegacyFTSRefs(ctx context.Context, s *Store) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	type refsUpdate struct {
		rowID int64
		refs  string
	}
	return s.Write(ctx, func(wtx core.WriteTx) error {
		tx := wtx.(*writeTx).tx
		var postCount, ftsCount, orphanCount, missingCount int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts`).Scan(&postCount); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts_fts`).Scan(&ftsCount); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts_fts f WHERE NOT EXISTS (SELECT 1 FROM posts p WHERE p.id = f.post_id)`).Scan(&orphanCount); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts p WHERE NOT EXISTS (SELECT 1 FROM posts_fts f WHERE f.post_id = p.id)`).Scan(&missingCount); err != nil {
			return err
		}
		if postCount != ftsCount || orphanCount != 0 || missingCount != 0 {
			return nil
		}

		rows, err := tx.QueryContext(
			ctx,
			`SELECT f.rowid, p.refs_json, f.refs
			 FROM posts p
			 JOIN posts_fts f ON f.post_id = p.id
			 WHERE p.refs_json != '[]' AND p.refs_json != ''`,
		)
		if err != nil {
			return err
		}
		var updates []refsUpdate
		for rows.Next() {
			var rowID int64
			var refsJSON string
			var ftsRefs sql.NullString
			if err := rows.Scan(&rowID, &refsJSON, &ftsRefs); err != nil {
				_ = rows.Close()
				return err
			}
			if !ftsRefs.Valid {
				continue
			}
			refs, err := decodeStringSlice(refsJSON)
			if err != nil || len(refs) <= 1 {
				continue
			}
			expectedNewline := strings.Join(refs, "\n")
			if ftsRefs.String == strings.Join(refs, " ") && ftsRefs.String != expectedNewline {
				updates = append(updates, refsUpdate{rowID: rowID, refs: expectedNewline})
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}

		if len(updates) == 0 {
			return nil
		}
		stmt, err := tx.PrepareContext(ctx, `UPDATE posts_fts SET refs = ? WHERE rowid = ?`)
		if err != nil {
			return err
		}
		defer func() {
			_ = stmt.Close()
		}()
		for _, u := range updates {
			if _, err := stmt.ExecContext(ctx, u.refs, u.rowID); err != nil {
				return err
			}
		}
		return nil
	})
}

func checkFilePermissions(dbPath string) backend.DoctorCheck {
	return checkFilePermissionsForOS(dbPath, runtime.GOOS)
}

func checkFilePermissionsForOS(dbPath, goos string) backend.DoctorCheck {
	if goos == "windows" {
		return backend.DoctorCheck{
			Name:     "file_permissions",
			OK:       false,
			Severity: "warn",
			Detail:   "NTFS ACL verification is not yet implemented on Windows",
		}
	}
	var loose []string
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		info, err := os.Stat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && p != dbPath {
				continue
			}
			return backend.DoctorCheck{
				Name:     "file_permissions",
				OK:       false,
				Severity: "warn",
				Detail:   fmt.Sprintf("stat %s: %v", filepath.Base(p), err),
			}
		}
		perm := info.Mode().Perm()
		if perm&0o077 != 0 {
			loose = append(loose, fmt.Sprintf("%s (%04o)", filepath.Base(p), perm))
		}
	}
	if len(loose) > 0 {
		return backend.DoctorCheck{
			Name:     "file_permissions",
			OK:       false,
			Severity: "warn",
			Detail:   "overly permissive mode: " + strings.Join(loose, ", "),
		}
	}
	return backend.DoctorCheck{Name: "file_permissions", OK: true, Severity: "ok", Detail: "owner-only (0600 or stricter)"}
}

func collectDoctorStats(ctx context.Context, tx *sql.Tx) (backend.DoctorStats, error) {
	var st backend.DoctorStats
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts`).Scan(&st.Posts); err != nil {
		return backend.DoctorStats{}, fmt.Errorf("count posts: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts WHERE superseded_by = ''`).Scan(&st.ActivePosts); err != nil {
		return backend.DoctorStats{}, fmt.Errorf("count active posts: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM posts WHERE superseded_by != ''`).Scan(&st.SupersededPosts); err != nil {
		return backend.DoctorStats{}, fmt.Errorf("count superseded posts: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM items`).Scan(&st.Items); err != nil {
		return backend.DoctorStats{}, fmt.Errorf("count items: %w", err)
	}
	items, err := inspectionItems(ctx, tx)
	if err != nil {
		return backend.DoctorStats{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+items+` WHERE current_status != ?`, core.StatusResolved).Scan(&st.OpenItems); err != nil {
		return backend.DoctorStats{}, fmt.Errorf("count open items: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+items+` WHERE current_verified = 0`).Scan(&st.UnverifiedItems); err != nil {
		return backend.DoctorStats{}, fmt.Errorf("count unverified items: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM relations`).Scan(&st.Relations); err != nil {
		return backend.DoctorStats{}, fmt.Errorf("count relations: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM events`).Scan(&st.Events); err != nil {
		return backend.DoctorStats{}, fmt.Errorf("count events: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tracks`).Scan(&st.Tracks); err != nil {
		return backend.DoctorStats{}, fmt.Errorf("count tracks: %w", err)
	}
	return st, nil
}

func isSQLiteInvalidBackupError(err error) bool {
	if err == nil {
		return false
	}
	var se *moderncsqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqliteLib.SQLITE_NOTADB, sqliteLib.SQLITE_CORRUPT:
			return true
		case sqliteLib.SQLITE_ERROR:
			msg := strings.ToLower(se.Error())
			return strings.Contains(msg, "no such table") ||
				strings.Contains(msg, "no such column") ||
				strings.Contains(msg, "duplicate column name")
		default:
			return false
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "file is not a database") ||
		strings.Contains(msg, "database disk image is malformed")
}

func wrapBackupQueryErr(ctx context.Context, action string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if isSQLiteInvalidBackupError(err) || errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s: %w", ErrInvalidBackup, action, err)
	}
	return fmt.Errorf("%s: %w", action, err)
}

func verifyBackupReadOnly(ctx context.Context, openPath, displayPath string, hasWAL bool) (core.Project, string, backend.DoctorStats, error) {
	if err := ctx.Err(); err != nil {
		return core.Project{}, "", backend.DoctorStats{}, err
	}
	params := url.Values{
		"mode":    {"ro"},
		"_pragma": {"query_only(1)"},
	}
	if hasWAL {
		params.Add("_pragma", "busy_timeout(5000)")
	} else {
		params.Set("immutable", "1")
	}
	srcDB, err := sql.Open("sqlite", buildDSN(openPath, params))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return core.Project{}, "", backend.DoctorStats{}, ctxErr
		}
		if isSQLiteInvalidBackupError(err) {
			return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("%w: open backup %q read-only: %w", ErrInvalidBackup, displayPath, err)
		}
		return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("open backup %q read-only: %w", displayPath, err)
	}
	srcDB.SetMaxOpenConns(1)
	defer func() {
		_ = srcDB.Close()
	}()

	tx, err := srcDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return core.Project{}, "", backend.DoctorStats{}, ctxErr
		}
		if isSQLiteInvalidBackupError(err) {
			return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("%w: begin backup verification snapshot: %w", ErrInvalidBackup, err)
		}
		return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("begin backup verification snapshot: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if ic, icErr := checkIntegrityResult(ctx, tx); !ic.OK {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return core.Project{}, "", backend.DoctorStats{}, ctxErr
		}
		if icErr != nil {
			if isSQLiteInvalidBackupError(icErr) {
				return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("%w: backup %q failed integrity_check: %w", ErrInvalidBackup, displayPath, icErr)
			}
			return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("backup %q integrity_check: %w", displayPath, icErr)
		}
		return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("%w: backup %q failed integrity_check: %s", ErrInvalidBackup, displayPath, ic.Detail)
	}
	if fk, fkErr := checkForeignKeysResult(ctx, tx); !fk.OK {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return core.Project{}, "", backend.DoctorStats{}, ctxErr
		}
		if fkErr != nil {
			if isSQLiteInvalidBackupError(fkErr) {
				return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("%w: backup %q failed foreign_key_check: %w", ErrInvalidBackup, displayPath, fkErr)
			}
			return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("backup %q foreign_key_check: %w", displayPath, fkErr)
		}
		return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("%w: backup %q failed foreign_key_check: %s", ErrInvalidBackup, displayPath, fk.Detail)
	}

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return core.Project{}, "", backend.DoctorStats{}, wrapBackupQueryErr(ctx, "read backup user_version", err)
	}
	if version < 1 || version > currentSchemaVersion {
		return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("%w: unsupported backup schema version %d (expected 1..%d)", ErrInvalidBackup, version, currentSchemaVersion)
	}

	var proj core.Project
	var gen string
	if err := tx.QueryRowContext(
		ctx,
		`SELECT project_id, project_name, generation FROM project_meta WHERE id = 1`,
	).Scan(&proj.ID, &proj.Name, &gen); err != nil {
		return core.Project{}, "", backend.DoctorStats{}, wrapBackupQueryErr(ctx, "read backup project_meta", err)
	}
	if strings.TrimSpace(proj.ID) == "" || strings.TrimSpace(proj.Name) == "" || strings.TrimSpace(gen) == "" {
		return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("%w: backup project_meta contains empty required field", ErrInvalidBackup)
	}

	stats, err := collectDoctorStats(ctx, tx)
	if err != nil {
		return core.Project{}, "", backend.DoctorStats{}, wrapBackupQueryErr(ctx, "collect backup stats", err)
	}
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		if isSQLiteInvalidBackupError(err) {
			return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("%w: close backup snapshot: %w", ErrInvalidBackup, err)
		}
		return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("close backup snapshot: %w", err)
	}
	if err := srcDB.Close(); err != nil {
		if isSQLiteInvalidBackupError(err) {
			return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("%w: close backup %q: %w", ErrInvalidBackup, displayPath, err)
		}
		return core.Project{}, "", backend.DoctorStats{}, fmt.Errorf("close backup %q: %w", displayPath, err)
	}
	return proj, gen, stats, nil
}

const maxRestoreFileBytes int64 = 4 << 30 // 4 GiB

func copyFileToPath(srcPath, dstPath string) error {
	return copyFileToPathWithLimit(srcPath, dstPath, maxRestoreFileBytes)
}

func copyFileToPathWithLimit(srcPath, dstPath string, maxBytes int64) error {
	if maxBytes < 0 || maxBytes == math.MaxInt64 {
		return fmt.Errorf("invalid max copy size %d", maxBytes)
	}
	src, err := openReadOnlyNoFollow(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	fi, err := src.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("source %q is not a regular file", srcPath)
	}
	clearNonblock(src)

	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = dst.Close()
			_ = os.Remove(dstPath)
		}
	}()
	n, err := io.Copy(dst, io.LimitReader(src, maxBytes+1))
	if err != nil {
		return err
	}
	if n > maxBytes {
		return fmt.Errorf("source %q exceeds maximum size of %d bytes", srcPath, maxBytes)
	}
	if err := dst.Sync(); err != nil {
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	ok = true
	return nil
}

func ensureWALCheckpointed(ctx context.Context, dbPath, displayPath string) error {
	walPath := dbPath + "-wal"
	displayWALPath := displayPath + "-wal"
	_, err := os.Stat(walPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat staged WAL %q: %w", displayWALPath, err)
	}

	db, err := sql.Open("sqlite", buildDSN(dbPath, url.Values{
		"_pragma": {"busy_timeout(5000)"},
	}))
	if err != nil {
		if isSQLiteInvalidBackupError(err) {
			return fmt.Errorf("%w: open staged database %q for checkpoint: %w", ErrInvalidBackup, displayPath, err)
		}
		return fmt.Errorf("open staged database %q for checkpoint: %w", displayPath, err)
	}
	db.SetMaxOpenConns(1)

	var busy, logFrames, checkpointed int
	cpErr := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed)
	closeErr := db.Close()
	if cpErr != nil {
		if isSQLiteInvalidBackupError(cpErr) {
			return fmt.Errorf("%w: checkpoint staged database %q: %w", ErrInvalidBackup, displayPath, cpErr)
		}
		return fmt.Errorf("checkpoint staged database %q: %w", displayPath, cpErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close staged database %q after checkpoint: %w", displayPath, closeErr)
	}
	if busy != 0 {
		return fmt.Errorf("incomplete WAL checkpoint on staged database %q: busy=%d log=%d checkpointed=%d", displayPath, busy, logFrames, checkpointed)
	}
	if logFrames < 0 || checkpointed < 0 || logFrames != checkpointed {
		return fmt.Errorf("%w: incomplete WAL checkpoint on staged database %q: busy=%d log=%d checkpointed=%d", ErrInvalidBackup, displayPath, busy, logFrames, checkpointed)
	}

	info, err := os.Stat(walPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat staged WAL %q after checkpoint: %w", displayWALPath, err)
	}
	if info.Size() > 0 {
		return fmt.Errorf("%w: staged WAL %q remained non-empty (%d bytes) after checkpoint", ErrInvalidBackup, displayWALPath, info.Size())
	}
	return nil
}

// publishNoClobber atomically publishes tmpPath at destPath via os.Link
// without ever overwriting an existing file or symlink, returning os.ErrExist
// if destPath already exists. The post-link unlink of tmpPath is best-effort;
// callers stage tmpPath in a private temp directory removed via defer so no
// stray files remain even if unlink fails.
func publishNoClobber(tmpPath, destPath string) error {
	if err := os.Link(tmpPath, destPath); err != nil {
		return err
	}
	// Best-effort cleanup: destPath is already atomically published.
	_ = os.Remove(tmpPath)
	return nil
}

func verifyRestoredCounts(src, dst backend.DoctorStats) error {
	if src != dst {
		return fmt.Errorf("%w: restored stats mismatch: source=%+v != restored=%+v", ErrInvalidBackup, src, dst)
	}
	return nil
}

func formatFailedChecks(checks []backend.DoctorCheck) string {
	var parts []string
	for _, c := range checks {
		if c.Severity == "fail" {
			parts = append(parts, fmt.Sprintf("%s: %s", c.Name, c.Detail))
		}
	}
	return strings.Join(parts, "; ")
}

type exportMeta struct {
	Project     core.Project
	Generation  string
	NextPostSeq int64
	NextItemSeq int64
}

type exportHeader struct {
	meta          exportMeta
	schemaVersion int
	stats         backend.DoctorStats
	tracks        []core.Track
}

func readExportHeader(ctx context.Context, tx *sql.Tx) (exportHeader, error) {
	// Select only non-secret v1-compatible columns so export works on both v1
	// and v2 schemas and never reads cursor_secret.
	var meta exportMeta
	if err := tx.QueryRowContext(
		ctx,
		`SELECT project_id, project_name, generation, next_post_seq, next_item_seq
		 FROM project_meta WHERE id = 1`,
	).Scan(&meta.Project.ID, &meta.Project.Name, &meta.Generation, &meta.NextPostSeq, &meta.NextItemSeq); err != nil {
		return exportHeader{}, fmt.Errorf("read project_meta: %w", err)
	}

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return exportHeader{}, fmt.Errorf("read user_version: %w", err)
	}

	stats, err := collectDoctorStats(ctx, tx)
	if err != nil {
		return exportHeader{}, err
	}

	rtx := &readTx{tx: tx}
	items, err := inspectionItems(ctx, tx)
	if err != nil {
		return exportHeader{}, err
	}
	tracks, err := rtx.listTracks(items)
	if err != nil {
		return exportHeader{}, err
	}

	return exportHeader{
		meta:          meta,
		schemaVersion: version,
		stats:         stats,
		tracks:        tracks,
	}, nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func newJSONLEncoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc
}

func writeJSONLHeader(enc *json.Encoder, hdr exportHeader) error {
	metaRec := struct {
		Type          string              `json:"type"`
		Project       core.Project        `json:"project"`
		SchemaVersion int                 `json:"schema_version"`
		Generation    string              `json:"generation"`
		NextPostSeq   int64               `json:"next_post_seq"`
		NextItemSeq   int64               `json:"next_item_seq"`
		Stats         backend.DoctorStats `json:"stats"`
	}{
		Type:          "meta",
		Project:       hdr.meta.Project,
		SchemaVersion: hdr.schemaVersion,
		Generation:    hdr.meta.Generation,
		NextPostSeq:   hdr.meta.NextPostSeq,
		NextItemSeq:   hdr.meta.NextItemSeq,
		Stats:         hdr.stats,
	}
	if err := enc.Encode(metaRec); err != nil {
		return err
	}
	for _, tr := range hdr.tracks {
		if err := enc.Encode(struct {
			Type string `json:"type"`
			core.Track
		}{Type: "track", Track: tr}); err != nil {
			return err
		}
	}
	return nil
}

func writeJSONLPost(enc *json.Encoder, p core.Post) error {
	return enc.Encode(struct {
		Type string `json:"type"`
		core.Post
	}{Type: "post", Post: p})
}

func writeJSONLRelation(enc *json.Encoder, rel core.Relation) error {
	return enc.Encode(struct {
		Type string `json:"type"`
		core.Relation
	}{Type: "relation", Relation: rel})
}

func writeJSONLItem(enc *json.Encoder, item core.Item) error {
	return enc.Encode(struct {
		Type string `json:"type"`
		core.Item
	}{Type: "item", Item: item})
}

func writeJSONLEvent(enc *json.Encoder, ev core.Event) error {
	return enc.Encode(struct {
		Type string `json:"type"`
		core.Event
	}{Type: "event", Event: ev})
}

func streamJSONLExport(ctx context.Context, tx *sql.Tx, w io.Writer, hdr exportHeader) error {
	enc := newJSONLEncoder(w)
	if err := writeJSONLHeader(enc, hdr); err != nil {
		return err
	}
	if err := streamJSONLPosts(ctx, tx, enc); err != nil {
		return err
	}
	if err := streamJSONLRelations(ctx, tx, enc); err != nil {
		return err
	}
	if err := streamJSONLItems(ctx, tx, enc); err != nil {
		return err
	}
	return streamJSONLEvents(ctx, tx, enc)
}

func streamJSONLPosts(ctx context.Context, tx *sql.Tx, enc *json.Encoder) error {
	rows, err := tx.QueryContext(ctx, `SELECT `+postSelectCols+` FROM posts p ORDER BY p.rowid ASC`)
	if err != nil {
		return fmt.Errorf("query posts for export: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return fmt.Errorf("scan post for export: %w", err)
		}
		if err := writeJSONLPost(enc, p); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate posts for export: %w", err)
	}
	return rows.Close()
}

func streamJSONLRelations(ctx context.Context, tx *sql.Tx, enc *json.Encoder) error {
	rows, err := tx.QueryContext(ctx, `SELECT from_id, to_id, kind, created_at FROM relations ORDER BY rowid ASC`)
	if err != nil {
		return fmt.Errorf("query relations for export: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var rel core.Relation
		if err := rows.Scan(&rel.FromID, &rel.ToID, &rel.Kind, &rel.CreatedAt); err != nil {
			return fmt.Errorf("scan relation for export: %w", err)
		}
		if err := writeJSONLRelation(enc, rel); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate relations for export: %w", err)
	}
	return rows.Close()
}

func streamJSONLItems(ctx context.Context, tx *sql.Tx, enc *json.Encoder) error {
	items, err := inspectionItems(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+itemSelectCols+` FROM `+items+` ORDER BY rowid ASC`)
	if err != nil {
		return fmt.Errorf("query items for export: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return fmt.Errorf("scan item for export: %w", err)
		}
		if err := writeJSONLItem(enc, item); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate items for export: %w", err)
	}
	return rows.Close()
}

func streamJSONLEvents(ctx context.Context, tx *sql.Tx, enc *json.Encoder) error {
	hasChanges, err := hasHistory(tx)
	if err != nil {
		return err
	}
	query := eventSelect + " ORDER BY e.seq"
	if !hasChanges {
		// A read-only export never upgrades an older database.
		query = `SELECT seq, op, actor, target, target_version, created_at, detail, NULL FROM events ORDER BY seq`
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("query events for export: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return fmt.Errorf("scan event for export: %w", err)
		}
		if err := writeJSONLEvent(enc, ev); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate events for export: %w", err)
	}
	return rows.Close()
}

func writeMarkdownHeader(bw *errWriter, hdr exportHeader) {
	bw.printf("# %s\n\n", escapeInlineHeading(hdr.meta.Project.Name))
	bw.printf("- Project ID: `%s`\n", escapeInlineHeading(hdr.meta.Project.ID))
	bw.printf("- Schema version: %d\n", hdr.schemaVersion)
	bw.printf("- Generation: `%s`\n", escapeInlineHeading(hdr.meta.Generation))
	bw.printf("- Stats: %d posts (%d active, %d superseded), %d items (%d open, %d unverified), %d relations, %d events, %d tracks\n\n",
		hdr.stats.Posts, hdr.stats.ActivePosts, hdr.stats.SupersededPosts,
		hdr.stats.Items, hdr.stats.OpenItems, hdr.stats.UnverifiedItems,
		hdr.stats.Relations, hdr.stats.Events, hdr.stats.Tracks,
	)

	bw.printf("## Tracks\n\n")
	if len(hdr.tracks) == 0 {
		bw.printf("_No tracks._\n\n")
		return
	}
	bw.printf("| Track | State | Headline | Next Step | Posts | Open Items |\n")
	bw.printf("| --- | --- | --- | --- | ---: | ---: |\n")
	for _, tr := range hdr.tracks {
		bw.printf("| %s | %s | %s | %s | %d | %d |\n",
			escapeMDCell(tr.Name),
			escapeMDCell(tr.State),
			escapeMDCell(tr.Headline),
			escapeMDCell(tr.NextStep),
			tr.Count,
			tr.OpenItems,
		)
	}
	bw.printf("\n")
}

func writeMarkdownItem(bw *errWriter, item core.Item) {
	bw.printf("### %s (%s)\n\n", escapeInlineHeading(item.ID), escapeInlineHeading(item.Kind))
	bw.printf("- Post: %s\n", escapeInlineHeading(item.PostID))
	bw.printf("- Track: %s\n", escapeInlineHeading(item.Track))
	bw.printf("- Author: %s\n", escapeInlineHeading(item.Author))
	if item.Recipient != "" {
		bw.printf("- Recipient: %s\n", escapeInlineHeading(item.Recipient))
	}
	if item.Claimant != "" {
		bw.printf("- Claimant: %s\n", escapeInlineHeading(item.Claimant))
	}
	bw.printf("- Created: %s\n", escapeInlineHeading(item.CreatedAt))
	bw.printf("- Updated: %s\n", escapeInlineHeading(item.UpdatedAt))
	bw.printf("- Status: %s\n", escapeInlineHeading(item.Status))
	if item.Implemented {
		bw.printf("- Implemented: yes")
		if item.ImplementedBy != "" {
			bw.printf(" (by %s", escapeInlineHeading(item.ImplementedBy))
			if item.ImplementedAt != "" {
				bw.printf(" at %s", escapeInlineHeading(item.ImplementedAt))
			}
			bw.printf(")")
		}
		bw.printf("\n")
		if item.ImplementedEvidence != "" {
			bw.printf("- Implemented evidence: %s\n", escapeInlineHeading(item.ImplementedEvidence))
		}
		if item.ImplementationVersion > 0 {
			bw.printf("- Implementation: v%d\n", item.ImplementationVersion)
		}
	} else {
		bw.printf("- Implemented: no\n")
	}
	if item.Verified {
		bw.printf("- Verification: Verified")
		if item.VerifiedBy != "" {
			bw.printf(" (by %s", escapeInlineHeading(item.VerifiedBy))
			if item.VerifiedAt != "" {
				bw.printf(" at %s", escapeInlineHeading(item.VerifiedAt))
			}
			bw.printf(")")
		}
		bw.printf("\n")
		if item.VerifiedNote != "" {
			bw.printf("- Verified note: %s\n", escapeInlineHeading(item.VerifiedNote))
		}
	} else if item.HasPriorVerification() {
		bw.printf("- Verification: Needs re-verification")
		if item.VerifiedBy != "" {
			bw.printf(" (previously verified by %s", escapeInlineHeading(item.VerifiedBy))
			if item.VerifiedAt != "" {
				bw.printf(" at %s", escapeInlineHeading(item.VerifiedAt))
			}
			bw.printf(")")
		} else if item.VerifiedAt != "" {
			bw.printf(" (previously verified at %s)", escapeInlineHeading(item.VerifiedAt))
		}
		bw.printf("\n")
		if item.VerifiedNote != "" {
			bw.printf("- Previous verified note: %s\n", escapeInlineHeading(item.VerifiedNote))
		}
	} else {
		bw.printf("- Verification: Unverified\n")
	}
	if item.VerificationKind == core.VerificationOrdinary {
		bw.printf("- Ordinary verification")
		if item.VerifiedImplementationVersion > 0 {
			bw.printf(" of implementation v%d", item.VerifiedImplementationVersion)
		}
		if item.EvidenceID != "" {
			bw.printf(" via %s", escapeInlineHeading(item.EvidenceID))
		}
		bw.printf(". Reviewer independence is unconfirmed.\n")
	}
	if item.Disposition != "" {
		bw.printf("- Disposition: %s\n", escapeInlineHeading(item.Disposition))
	}
	if item.ResolvedBy != "" || item.ResolvedAt != "" {
		bw.printf("- Resolved: %s %s\n", escapeInlineHeading(item.ResolvedBy), escapeInlineHeading(item.ResolvedAt))
	}
	if item.Anchor != "" {
		bw.printf("- Anchor: %s\n", escapeInlineHeading(item.Anchor))
	}
	if refs := escapeInlineSlice(mergeUniqueRefs(item.ResponseID, item.ResponseIDs)); len(refs) > 0 {
		bw.printf("- Response refs: %s\n", strings.Join(refs, ", "))
	}
	if refs := escapeInlineSlice(mergeUniqueRefs(item.EvidenceID, item.EvidenceIDs)); len(refs) > 0 {
		bw.printf("- Evidence refs: %s\n", strings.Join(refs, ", "))
	}
	if item.Note != "" {
		bw.printf("- Note: %s\n", escapeInlineHeading(item.Note))
	}
	bw.printf("\n")
	if item.Quote != "" {
		bw.printf("Quote:\n\n")
		writeFencedBlock(bw, item.Quote)
	}
	writeFencedBlock(bw, item.Body)
}

func writeMarkdownPost(bw *errWriter, p core.Post, rels []core.Relation) {
	heading := fmt.Sprintf("### %s: %s", escapeInlineHeading(p.ID), escapeInlineHeading(p.Title))
	if p.SupersededBy != "" {
		heading += fmt.Sprintf(" (superseded by %s)", escapeInlineHeading(p.SupersededBy))
	}
	bw.printf("%s\n\n", heading)
	bw.printf("- Author: %s\n", escapeInlineHeading(p.Author))
	bw.printf("- Created: %s\n", escapeInlineHeading(p.CreatedAt))
	bw.printf("- Kind: %s\n", escapeInlineHeading(p.Kind))
	bw.printf("- Track: %s\n", escapeInlineHeading(p.Track))
	bw.printf("- Version: %d\n", p.Version)
	bw.printf("- Root: %s\n", escapeInlineHeading(p.RootID))
	bw.printf("- Current: %s\n", escapeInlineHeading(p.CurrentID))
	if p.ParentID != "" {
		if p.Relation != "" {
			bw.printf("- Parent: %s (%s)\n", escapeInlineHeading(p.ParentID), escapeInlineHeading(p.Relation))
		} else {
			bw.printf("- Parent: %s\n", escapeInlineHeading(p.ParentID))
		}
	}
	if p.Supersedes != "" {
		bw.printf("- Supersedes: %s\n", escapeInlineHeading(p.Supersedes))
	}
	if p.SupersededBy != "" {
		bw.printf("- Superseded by: %s\n", escapeInlineHeading(p.SupersededBy))
	}
	if len(p.Refs) > 0 {
		bw.printf("- Refs: %s\n", strings.Join(escapeInlineSlice(p.Refs), ", "))
	}
	if p.Summary != "" {
		bw.printf("- Summary: %s\n", escapeInlineHeading(p.Summary))
	}
	if len(rels) > 0 {
		bw.printf("- Relations:\n")
		for _, rel := range rels {
			bw.printf("  - %s %s %s (%s)\n",
				escapeInlineHeading(rel.FromID),
				escapeInlineHeading(rel.Kind),
				escapeInlineHeading(rel.ToID),
				escapeInlineHeading(rel.CreatedAt),
			)
		}
	}
	bw.printf("\n")
	writeFencedBlock(bw, p.Body)
}

func streamMarkdownExport(ctx context.Context, tx *sql.Tx, w io.Writer, hdr exportHeader) error {
	bw := &errWriter{w: w}
	writeMarkdownHeader(bw, hdr)
	if bw.err != nil {
		return bw.err
	}

	if err := streamMarkdownItems(ctx, tx, bw); err != nil {
		return err
	}
	if err := streamMarkdownHistory(ctx, tx, bw); err != nil {
		return err
	}

	relsByPost, err := loadRelationsByPost(ctx, tx, hdr.stats.Posts)
	if err != nil {
		return err
	}

	return streamMarkdownPosts(ctx, tx, bw, relsByPost)
}

func streamMarkdownItems(ctx context.Context, tx *sql.Tx, bw *errWriter) error {
	bw.printf("## Review Items\n\n")
	if bw.err != nil {
		return bw.err
	}

	items, err := inspectionItems(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+itemSelectCols+` FROM `+items+` ORDER BY rowid ASC`)
	if err != nil {
		return fmt.Errorf("query items for export: %w", err)
	}
	defer rows.Close()

	hasItems := false
	for rows.Next() {
		hasItems = true
		item, err := scanItem(rows)
		if err != nil {
			return fmt.Errorf("scan item for export: %w", err)
		}
		writeMarkdownItem(bw, item)
		if bw.err != nil {
			return bw.err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate items for export: %w", err)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !hasItems {
		bw.printf("_No review items._\n\n")
	}
	return bw.err
}

func loadRelationsByPost(ctx context.Context, tx *sql.Tx, postHint int) (map[string][]core.Relation, error) {
	rows, err := tx.QueryContext(ctx, `SELECT from_id, to_id, kind, created_at FROM relations ORDER BY rowid ASC`)
	if err != nil {
		return nil, fmt.Errorf("query relations for export: %w", err)
	}
	defer rows.Close()

	relsByPost := make(map[string][]core.Relation, postHint)
	for rows.Next() {
		var rel core.Relation
		if err := rows.Scan(&rel.FromID, &rel.ToID, &rel.Kind, &rel.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan relation for export: %w", err)
		}
		relsByPost[rel.FromID] = append(relsByPost[rel.FromID], rel)
		if rel.ToID != rel.FromID {
			relsByPost[rel.ToID] = append(relsByPost[rel.ToID], rel)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate relations for export: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return relsByPost, nil
}

func streamMarkdownPosts(ctx context.Context, tx *sql.Tx, bw *errWriter, relsByPost map[string][]core.Relation) error {
	bw.printf("## Posts\n\n")
	if bw.err != nil {
		return bw.err
	}

	rows, err := tx.QueryContext(ctx, `SELECT `+postSelectCols+` FROM posts p ORDER BY p.rowid ASC`)
	if err != nil {
		return fmt.Errorf("query posts for export: %w", err)
	}
	defer rows.Close()

	hasPosts := false
	for rows.Next() {
		hasPosts = true
		p, err := scanPost(rows)
		if err != nil {
			return fmt.Errorf("scan post for export: %w", err)
		}
		writeMarkdownPost(bw, p, relsByPost[p.ID])
		if bw.err != nil {
			return bw.err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate posts for export: %w", err)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !hasPosts {
		bw.printf("_No posts._\n")
	}
	return bw.err
}

type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) printf(format string, args ...any) {
	if e.err != nil {
		return
	}
	_, e.err = fmt.Fprintf(e.w, format, args...)
}

func writeFencedBlock(bw *errWriter, body string) {
	fence := markdownFence(body)
	bw.printf("%s\n", fence)
	if body != "" {
		bw.printf("%s", body)
		if !strings.HasSuffix(body, "\n") {
			bw.printf("\n")
		}
	}
	bw.printf("%s\n\n", fence)
}

func markdownFence(s string) string {
	maxRun := 0
	cur := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	return strings.Repeat("`", max(3, maxRun+1))
}

func escapeMDCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	var b strings.Builder
	b.Grow(len(s))
	bs := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\\' {
			bs++
			continue
		}
		if ch == '|' {
			for range bs * 2 {
				b.WriteByte('\\')
			}
			bs = 0
			b.WriteString(`\|`)
			continue
		}
		for range bs {
			b.WriteByte('\\')
		}
		bs = 0
		b.WriteByte(ch)
	}
	for range bs * 2 {
		b.WriteByte('\\')
	}
	return b.String()
}

func escapeInlineHeading(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

func escapeInlineSlice(vals []string) []string {
	if len(vals) == 0 {
		return nil
	}
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = escapeInlineHeading(v)
	}
	return out
}

func mergeUniqueRefs(primary string, list []string) []string {
	var out []string
	seen := make(map[string]struct{}, len(list)+1)
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	add(primary)
	for _, v := range list {
		add(v)
	}
	return out
}
