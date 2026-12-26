//go:build !windows

package fileconfig

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLoadConfigRejectsFIFOWithoutBlocking(t *testing.T) {
	fifoPath := filepath.Join(t.TempDir(), "config.json")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := LoadConfig(fifoPath)
		errCh <- err
	}()

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("LoadConfig(fifo) succeeded, want error")
		}
		if !strings.Contains(err.Error(), "regular file") {
			t.Fatalf("LoadConfig(fifo) error = %q, want substring %q", err.Error(), "regular file")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("LoadConfig(fifo) blocked instead of failing immediately")
	}
}
