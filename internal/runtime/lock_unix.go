//go:build !windows

// Package runtime coordinates local backend locking, endpoint discovery,
// hybrid direct/reuse/remote CLI routing, and UI/serve/connect lifecycles.
package runtime

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// FileLock holds an exclusive advisory OS file lock.
type FileLock struct {
	mu     sync.Mutex
	file   *os.File
	closed bool
}

// TryAcquire creates the parent directory (0o700) and lock file (0o600) if
// needed and attempts a non-blocking exclusive lock. If the lock is already
// held by another handle or process, it returns (nil, false, nil).
func TryAcquire(path string) (*FileLock, bool, error) {
	if strings.TrimSpace(path) == "" {
		return nil, false, errors.New("lock path must not be empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("create lock directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("open lock file: %w", err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, false, fmt.Errorf("stat lock file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, false, errors.New("lock file must be a regular file")
	}
	_ = f.Chmod(0o600)

	acquired, err := tryFlock(f, syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		_ = f.Close()
		return nil, false, fmt.Errorf("acquire lock: %w", err)
	}
	if !acquired {
		_ = f.Close()
		return nil, false, nil
	}
	return &FileLock{file: f}, true, nil
}

// IsLocked reports whether path is currently locked without creating any
// directory or file. If path does not exist, it returns (false, nil).
func IsLocked(path string) (bool, error) {
	if strings.TrimSpace(path) == "" {
		return false, errors.New("lock path must not be empty")
	}
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("open lock file: %w", err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return false, fmt.Errorf("stat lock file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return false, errors.New("lock file must be a regular file")
	}
	acquired, err := tryFlock(f, syscall.LOCK_SH|syscall.LOCK_NB)
	if err != nil {
		_ = f.Close()
		return false, fmt.Errorf("probe lock: %w", err)
	}
	if !acquired {
		_ = f.Close()
		return true, nil
	}
	_ = unlockFlock(f)
	_ = f.Close()
	return false, nil
}

// Release unlocks and closes the underlying lock file. It is safe to call more
// than once.
func (l *FileLock) Release() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.file == nil {
		return nil
	}
	l.closed = true
	f := l.file
	l.file = nil
	unlockErr := unlockFlock(f)
	closeErr := f.Close()
	return errors.Join(unlockErr, closeErr)
}

func tryFlock(f *os.File, how int) (bool, error) {
	fd := int(f.Fd())
	for {
		err := syscall.Flock(fd, how)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return false, nil
		}
		return false, err
	}
}

func unlockFlock(f *os.File) error {
	fd := int(f.Fd())
	for {
		err := syscall.Flock(fd, syscall.LOCK_UN)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		return err
	}
}
