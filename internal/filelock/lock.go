// Package filelock provides advisory file locks for local hosts and settings.
package filelock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// AcquireWithAttempts waits for an exclusive lock for a bounded number of attempts.
// Cancellation interrupts both the initial attempt and the delay between retries.
func AcquireWithAttempts(ctx context.Context, lockPath string, attempts int, delay time.Duration) (*FileLock, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for attempt := range attempts {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		lock, acquired, err := TryAcquire(lockPath)
		if err != nil || acquired {
			return lock, acquired, err
		}
		if attempt < attempts-1 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, false, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return nil, false, nil
}

func checkNonDirAncestor(parent string) error {
	var prev string
	for cur := parent; cur != "" && cur != prev; prev, cur = cur, filepath.Dir(cur) {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("%q is not a directory", cur)
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Missing distinguishes absent files from invalid parent paths on Windows.
func Missing(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	// On Windows, stating a child under a regular file ancestor can return
	// ERROR_PATH_NOT_FOUND, which os classifies as os.ErrNotExist.
	if ancErr := checkNonDirAncestor(filepath.Dir(path)); ancErr != nil {
		return false, ancErr
	}
	return true, nil
}
