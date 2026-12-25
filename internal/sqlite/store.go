// Package sqlite implements core.Store backed by a single SQLite database in
// WAL mode with separate writer and reader connection pools.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/core"
	moderncsqlite "modernc.org/sqlite" // Register the pure-Go SQLite database/sql driver.
	sqliteLib "modernc.org/sqlite/lib"
)

const (
	walRetryDeadline  = 10 * time.Second
	walRetryBaseDelay = 10 * time.Millisecond
	walRetryMaxDelay  = 100 * time.Millisecond
)

// OpenOptions configures how a SQLite project store is opened.
type OpenOptions struct {
	// Name is stored as the project name when creating a new database.
	// If empty, it defaults to the base filename without extension (or "default").
	Name string
	// CreateIfMissing allows Open to create the parent directory and database
	// file when path does not yet exist.
	CreateIfMissing bool
}

// Store implements core.Store over a local SQLite database file.
type Store struct {
	path      string
	project   core.Project
	created   bool
	writer    *sql.DB
	reader    *sql.DB
	closeOnce sync.Once
	closeErr  error
}

var _ core.Store = (*Store)(nil)

// Open opens an existing SQLite project store, or creates one when
// opts.CreateIfMissing is true.
func Open(path string, opts OpenOptions) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("sqlite store path must not be empty")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve store path %q: %w", path, err)
	}

	if filepath.Base(absPath) == "board.db" {
		requestedProjDir := filepath.Dir(absPath)
		requestedDirName := filepath.Base(requestedProjDir)
		projDir := requestedProjDir
		if resolvedDir, err := filepath.EvalSymlinks(projDir); err == nil {
			projDir = resolvedDir
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("resolve store directory %q: %w", projDir, err)
		}
		dirName := filepath.Base(projDir)
		projectsDir := filepath.Dir(projDir)
		trimmedName := strings.TrimSpace(opts.Name)
		switch {
		case trimmedName != "" && strings.EqualFold(dirName, trimmedName):
			if err := config.CheckProjectNameCase(projectsDir, trimmedName); err != nil {
				return nil, fmt.Errorf("open store %q: %w", absPath, err)
			}
		case trimmedName == "" && filepath.Base(projectsDir) == "projects":
			checkName := dirName
			if strings.EqualFold(requestedDirName, dirName) {
				checkName = requestedDirName
			}
			if err := config.CheckProjectNameCase(projectsDir, checkName); err != nil {
				return nil, fmt.Errorf("open store %q: %w", absPath, err)
			}
		}
	}

	var created bool
	info, err := os.Stat(absPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("stat store %q: %w", absPath, err)
		}
		if !opts.CreateIfMissing {
			return nil, fmt.Errorf("open store %q: %w", absPath, os.ErrNotExist)
		}
		created, err = createAndPublishDB(absPath, deriveProjectName(absPath, opts.Name))
		if err != nil {
			return nil, err
		}
	} else if info.IsDir() {
		return nil, fmt.Errorf("store path %q is a directory", absPath)
	}

	writerQuery := url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "synchronous(NORMAL)"},
		"_txlock": {"immediate"},
	}
	writer, err := sql.Open("sqlite", buildDSN(absPath, writerQuery))
	if err != nil {
		return nil, fmt.Errorf("open writer pool for %q: %w", absPath, err)
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)

	mode, err := enableWALMode(writer)
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("enable WAL mode for %q: %w", absPath, err)
	}
	if !strings.EqualFold(mode, "wal") {
		_ = writer.Close()
		return nil, fmt.Errorf("expected WAL journal mode for %q, got %q", absPath, mode)
	}

	proj, err := migrate(writer, deriveProjectName(absPath, opts.Name))
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("migrate store %q: %w", absPath, err)
	}

	chmodSidecars(absPath)

	readerQuery := url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "query_only(1)"},
		"mode":    {"ro"},
	}
	reader, err := sql.Open("sqlite", buildDSN(absPath, readerQuery))
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("open reader pool for %q: %w", absPath, err)
	}
	reader.SetMaxOpenConns(4)
	reader.SetMaxIdleConns(4)

	if err := reader.Ping(); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, fmt.Errorf("ping reader pool for %q: %w", absPath, err)
	}

	chmodSidecars(absPath)

	return &Store{
		path:    absPath,
		project: proj,
		created: created,
		writer:  writer,
		reader:  reader,
	}, nil
}

// Project returns the project identity loaded from project_meta.
func (s *Store) Project() core.Project {
	if s == nil {
		return core.Project{}
	}
	return s.project
}

// Created reports whether this Open call atomically published a new database
// file at Path.
func (s *Store) Created() bool {
	if s == nil {
		return false
	}
	return s.created
}

// Path returns the absolute filesystem path of the SQLite database file.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Close closes both reader and writer pools. It is safe to call more than once.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		var rErr, wErr error
		if s.reader != nil {
			rErr = s.reader.Close()
		}
		if s.writer != nil {
			wErr = s.writer.Close()
		}
		chmodSidecars(s.path)
		s.closeErr = errors.Join(rErr, wErr)
	})
	return s.closeErr
}

// Read executes fn inside a read-only snapshot transaction on the reader pool.
func (s *Store) Read(ctx context.Context, fn func(core.ReadTx) error) error {
	if s == nil {
		return errors.New("sqlite store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()
	return fn(&readTx{tx: tx})
}

// Write executes fn inside an immediate transaction on the single-connection
// writer pool. The transaction commits only if fn returns nil.
func (s *Store) Write(ctx context.Context, fn func(core.WriteTx) error) error {
	if s == nil {
		return errors.New("sqlite store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := fn(&writeTx{readTx: readTx{tx: tx}}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

// Backup writes a consistent snapshot of the database to destPath using
// VACUUM INTO a private temporary file, verifies it with PRAGMA integrity_check
// in read-only mode, applies 0o600 permissions, and publishes it without
// following symlinks or overwriting an existing destination.
func (s *Store) Backup(ctx context.Context, destPath string) error {
	if s == nil {
		return errors.New("sqlite store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	absDest, err := validateBackupDest(destPath)
	if err != nil {
		return err
	}
	_, err = backupDB(ctx, s.writer, absDest)
	return err
}

// buildDSN formats an absolute filesystem path as a properly escaped file: URI
// so spaces, '?', '#', and '%' in directory names never break SQLite parsing.
func buildDSN(absPath string, query url.Values) string {
	return formatSQLiteFileURI(filepath.ToSlash(absPath), query)
}

func formatSQLiteFileURI(slashPath string, query url.Values) string {
	path := slashPath
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	// Host must stay empty: SQLite's _sqlite3ParseUri rejects every URI
	// authority other than "" or "localhost" (including UNC server names and
	// '?' in Windows extended-length paths like \\?\C:\...). Leaving Host
	// empty emits file:////server/share/... and file:////%3F/C:/... so SQLite
	// treats the leading slashes as part of the filesystem path.
	u := url.URL{
		Scheme:   "file",
		Path:     path,
		RawQuery: query.Encode(),
	}
	return u.String()
}

// chmodSidecars applies owner-only 0o600 permissions to the database file and
// any existing regular WAL/SHM sidecar files (best-effort on non-POSIX systems).
//
// IMPORTANT: Never open and close an extra file descriptor to a live SQLite
// database or sidecar file here. On POSIX, close(2) releases ALL fcntl
// byte-range advisory locks held by the current process on that inode, which
// breaks SQLite's concurrent locking across processes. Using os.Lstat +
// os.Chmod avoids opening any fd while still skipping symlinks and FIFOs.
func chmodSidecars(absPath string) {
	if absPath == "" {
		return
	}
	for _, p := range []string{absPath, absPath + "-wal", absPath + "-shm"} {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if err := os.Chmod(p, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = err
		}
	}
}

// createAndPublishDB initializes a new database inside a private temporary
// directory using DELETE journal mode so all schema and metadata bytes live in
// a single file, then atomically publishes it at absPath without clobbering.
// It returns true only when this call won the atomic publish. If another
// opener publishes first, it validates the existing target, returns false, and
// lets Open proceed against the winner's already-initialized database.
func createAndPublishDB(absPath, projectName string) (bool, error) {
	parentDir := filepath.Dir(absPath)
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return false, fmt.Errorf("create store directory for %q: %w", absPath, err)
	}

	tmpDir, err := os.MkdirTemp(parentDir, ".esperanto-init-*")
	if err != nil {
		return false, fmt.Errorf("create temporary init directory for %q: %w", absPath, err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	tmpDB := filepath.Join(tmpDir, "init.db")
	f, err := os.OpenFile(tmpDB, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, fmt.Errorf("pre-create temporary store for %q: %w", absPath, err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("close temporary store for %q: %w", absPath, err)
	}

	initQuery := url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "journal_mode(DELETE)"},
	}
	initDB, err := sql.Open("sqlite", buildDSN(tmpDB, initQuery))
	if err != nil {
		return false, fmt.Errorf("open temporary store for %q: %w", absPath, err)
	}
	initDB.SetMaxOpenConns(1)

	if _, err := migrate(initDB, projectName); err != nil {
		_ = initDB.Close()
		return false, fmt.Errorf("migrate temporary store for %q: %w", absPath, err)
	}
	if err := initDB.Close(); err != nil {
		return false, fmt.Errorf("close temporary store for %q: %w", absPath, err)
	}

	if err := publishNoClobber(tmpDB, absPath); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return false, fmt.Errorf("publish store %q: %w", absPath, err)
		}
		info, statErr := os.Stat(absPath)
		if statErr != nil {
			return false, fmt.Errorf("stat store %q: %w", absPath, statErr)
		}
		if info.IsDir() {
			return false, fmt.Errorf("store path %q is a directory", absPath)
		}
		return false, nil
	}
	return true, nil
}

func isSQLiteBusy(err error) bool {
	var se *moderncsqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqliteLib.SQLITE_BUSY
}

// enableWALMode switches the database to WAL mode, retrying on SQLITE_BUSY up
// to walRetryDeadline with jittered exponential backoff because SQLite does
// not always invoke busy_timeout during concurrent journal mode transitions.
func enableWALMode(db *sql.DB) (string, error) {
	deadline := time.Now().Add(walRetryDeadline)
	delay := walRetryBaseDelay
	for {
		var mode string
		err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode)
		if err == nil || !isSQLiteBusy(err) {
			return mode, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return "", err
		}
		jitter := time.Duration(rand.Int64N(int64(delay/2) + 1))
		time.Sleep(min(delay+jitter, remaining))
		delay = min(delay*2, walRetryMaxDelay)
	}
}

func deriveProjectName(absPath, explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	base := filepath.Base(absPath)
	ext := filepath.Ext(base)
	name := strings.TrimSpace(strings.TrimSuffix(base, ext))
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "default"
	}
	return name
}
