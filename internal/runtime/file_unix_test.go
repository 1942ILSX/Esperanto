//go:build !windows

package runtime

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReadEndpointRejectsFIFOWithoutBlocking(t *testing.T) {
	fifoPath := filepath.Join(t.TempDir(), "endpoint.json")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := ReadEndpoint(fifoPath)
		errCh <- err
	}()

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("ReadEndpoint(fifo) succeeded, want error")
		}
		if !strings.Contains(err.Error(), "regular file") {
			t.Fatalf("ReadEndpoint(fifo) error = %q, want substring %q", err.Error(), "regular file")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadEndpoint(fifo) blocked instead of failing immediately")
	}
}
