//go:build !windows

package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func runWithTimeout(t *testing.T, timeout time.Duration, name string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatalf("%s hung for more than %s (likely blocked on FIFO)", name, timeout)
	}
}

func TestCopyFileToPathAndRestoreRejectFIFO(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "backup.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("Mkfifo(%q): %v", fifoPath, err)
	}

	t.Run("copyFileToPath_rejects_fifo", func(t *testing.T) {
		dst := filepath.Join(dir, "copied.db")
		var copyErr error
		runWithTimeout(t, 2*time.Second, "copyFileToPath(fifo)", func() {
			copyErr = copyFileToPath(fifoPath, dst)
		})
		if copyErr == nil || !strings.Contains(copyErr.Error(), "not a regular file") {
			t.Fatalf("copyFileToPath(fifo) err = %v, want not a regular file", copyErr)
		}
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dst should not exist after FIFO rejection, err = %v", err)
		}
	})

	t.Run("restore_rejects_fifo_backup", func(t *testing.T) {
		targetDB := filepath.Join(dir, "restored.db")
		var restoreErr error
		runWithTimeout(t, 2*time.Second, "Restore(fifo)", func() {
			_, restoreErr = Restore(context.Background(), fifoPath, targetDB, RestoreOptions{})
		})
		if !errors.Is(restoreErr, ErrInvalidBackup) {
			t.Fatalf("Restore(fifo) err = %v, want ErrInvalidBackup", restoreErr)
		}
		if _, err := os.Lstat(targetDB); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("targetDB should not exist after FIFO rejection, err = %v", err)
		}
	})

	t.Run("restore_rejects_fifo_wal_sidecar", func(t *testing.T) {
		backupDB := filepath.Join(dir, "valid.db")
		if err := os.WriteFile(backupDB, []byte("placeholder"), 0o600); err != nil {
			t.Fatalf("write backupDB: %v", err)
		}
		walFIFO := backupDB + "-wal"
		if err := syscall.Mkfifo(walFIFO, 0o600); err != nil {
			t.Fatalf("Mkfifo(%q): %v", walFIFO, err)
		}
		targetDB := filepath.Join(dir, "restored-wal.db")
		var restoreErr error
		runWithTimeout(t, 2*time.Second, "Restore(fifo wal)", func() {
			_, restoreErr = Restore(context.Background(), backupDB, targetDB, RestoreOptions{})
		})
		if !errors.Is(restoreErr, ErrInvalidBackup) {
			t.Fatalf("Restore(fifo wal) err = %v, want ErrInvalidBackup", restoreErr)
		}
		if _, err := os.Lstat(targetDB); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("targetDB should not exist after FIFO WAL rejection, err = %v", err)
		}
	})
}

func TestChmodSidecarsSkipsFIFOAndSymlink(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "board.db")
	if err := os.WriteFile(dbPath, []byte("db"), 0o644); err != nil {
		t.Fatalf("write db: %v", err)
	}
	if err := os.Chmod(dbPath, 0o644); err != nil {
		t.Fatalf("chmod db 0644: %v", err)
	}

	targetPath := filepath.Join(dir, "symlink-target")
	if err := os.WriteFile(targetPath, []byte("keep"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.Chmod(targetPath, 0o644); err != nil {
		t.Fatalf("chmod target 0644: %v", err)
	}

	if err := os.Symlink(targetPath, dbPath+"-wal"); err != nil {
		t.Fatalf("symlink wal: %v", err)
	}
	shmFIFO := dbPath + "-shm"
	if err := syscall.Mkfifo(shmFIFO, 0o644); err != nil {
		t.Fatalf("Mkfifo(%q): %v", shmFIFO, err)
	}
	if err := os.Chmod(shmFIFO, 0o644); err != nil {
		t.Fatalf("chmod shm fifo 0644: %v", err)
	}

	runWithTimeout(t, 2*time.Second, "chmodSidecars(fifo+symlink)", func() {
		chmodSidecars(dbPath)
	})

	dbInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat db: %v", err)
	}
	if got := dbInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("db perm = %04o, want 0600", got)
	}

	targetInfo, err := os.Stat(targetPath)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if got := targetInfo.Mode().Perm(); got != 0o644 {
		t.Fatalf("symlink target perm = %04o, want 0644 (must not be altered)", got)
	}

	fifoInfo, err := os.Lstat(shmFIFO)
	if err != nil {
		t.Fatalf("lstat shm fifo: %v", err)
	}
	if fifoInfo.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("shm sidecar is no longer a FIFO: %v", fifoInfo.Mode())
	}
	if got := fifoInfo.Mode().Perm(); got != 0o644 {
		t.Fatalf("shm fifo perm = %04o, want 0644 (must not be altered)", got)
	}
}
