//go:build windows

// Package runtime coordinates local backend locking, endpoint discovery,
// hybrid direct/reuse/remote CLI routing, and UI/serve/connect lifecycles.
package runtime

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	lockfileFailImmediately               = 0x00000001
	lockfileExclusiveLock                 = 0x00000002
	errorLockViolation      syscall.Errno = 33
)

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32DLL.NewProc("LockFileEx")
	procUnlockFileEx = kernel32DLL.NewProc("UnlockFileEx")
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
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("open lock file: %w", err)
	}
	_ = f.Chmod(0o600)

	acquired, err := tryLockFileEx(f, true)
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
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// On Windows, opening a child under a regular file ancestor can return
			// ERROR_PATH_NOT_FOUND, which os classifies as os.ErrNotExist.
			if ancErr := checkNonDirAncestor(filepath.Dir(path)); ancErr != nil {
				return false, fmt.Errorf("open lock file: %w", ancErr)
			}
			return false, nil
		}
		return false, fmt.Errorf("open lock file: %w", err)
	}
	acquired, err := tryLockFileEx(f, false)
	if err != nil {
		_ = f.Close()
		return false, fmt.Errorf("probe lock: %w", err)
	}
	if !acquired {
		_ = f.Close()
		return true, nil
	}
	_ = unlockFileEx(f)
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
	unlockErr := unlockFileEx(f)
	closeErr := f.Close()
	return errors.Join(unlockErr, closeErr)
}

func tryLockFileEx(f *os.File, exclusive bool) (bool, error) {
	defer runtime.KeepAlive(f)
	flags := uint32(lockfileFailImmediately)
	if exclusive {
		flags |= lockfileExclusiveLock
	}
	var ov syscall.Overlapped
	r1, _, callErr := procLockFileEx.Call(
		uintptr(syscall.Handle(f.Fd())),
		uintptr(flags),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ov)),
	)
	if r1 != 0 {
		return true, nil
	}
	if errors.Is(callErr, errorLockViolation) {
		return false, nil
	}
	return false, callErr
}

func unlockFileEx(f *os.File) error {
	defer runtime.KeepAlive(f)
	var ov syscall.Overlapped
	r1, _, callErr := procUnlockFileEx.Call(
		uintptr(syscall.Handle(f.Fd())),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ov)),
	)
	if r1 != 0 {
		return nil
	}
	return callErr
}
