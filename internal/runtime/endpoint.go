package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/1942ILSX/Esperanto/internal/core"
)

// EndpointInfo describes a running local ui or serve backend for host-local
// CLI discovery and reuse. Token is stored only inside the user's private
// 0o600 runtime directory.
type EndpointInfo struct {
	Version     string       `json:"version"`
	Mode        string       `json:"mode"` // "ui" or "serve"
	Origin      string       `json:"origin"`
	LocalOrigin string       `json:"local_origin,omitempty"`
	Project     core.Project `json:"project"`
	Token       string       `json:"token"`
	PID         int          `json:"pid"`
	StartedAt   string       `json:"started_at"`
}

// String redacts Token so logging EndpointInfo never leaks secrets.
func (e EndpointInfo) String() string {
	return fmt.Sprintf("EndpointInfo{Version:%q, Mode:%q, Origin:%q, LocalOrigin:%q, Project:%+v, PID:%d, HasToken:%v}",
		e.Version, e.Mode, e.Origin, e.LocalOrigin, e.Project, e.PID, e.Token != "")
}

// GoString redacts Token for %#v formatting.
func (e EndpointInfo) GoString() string {
	return e.String()
}

// WriteEndpoint atomically writes ep to path with 0o600 permissions inside a
// 0o700 directory.
func WriteEndpoint(path string, ep EndpointInfo) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("endpoint path must not be empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create endpoint directory: %w", err)
	}
	data, err := json.MarshalIndent(ep, "", "  ")
	if err != nil {
		return fmt.Errorf("encode endpoint: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".endpoint-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp endpoint: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp endpoint: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp endpoint: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp endpoint: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp endpoint: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace endpoint: %w", err)
	}
	cleanup = false
	return nil
}

const maxEndpointBytes = 64 * 1024

// ReadEndpoint reads and decodes EndpointInfo from path.
func ReadEndpoint(path string) (EndpointInfo, error) {
	if strings.TrimSpace(path) == "" {
		return EndpointInfo{}, errors.New("endpoint path must not be empty")
	}
	f, err := openReadOnlyNoFollow(path)
	if err != nil {
		return EndpointInfo{}, fmt.Errorf("read endpoint: %w", err)
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return EndpointInfo{}, fmt.Errorf("stat endpoint: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return EndpointInfo{}, errors.New("endpoint file must be a regular file")
	}
	clearNonblock(f)
	data, err := io.ReadAll(io.LimitReader(f, maxEndpointBytes+1))
	if err != nil {
		return EndpointInfo{}, fmt.Errorf("read endpoint: %w", err)
	}
	if len(data) > maxEndpointBytes {
		return EndpointInfo{}, fmt.Errorf("endpoint file exceeds %d bytes", maxEndpointBytes)
	}
	var ep EndpointInfo
	if err := json.Unmarshal(data, &ep); err != nil {
		return EndpointInfo{}, fmt.Errorf("parse endpoint: %w", err)
	}
	return ep, nil
}

// RemoveEndpoint removes path, ignoring os.ErrNotExist.
func RemoveEndpoint(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove endpoint: %w", err)
	}
	return nil
}
