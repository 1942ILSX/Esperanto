package fileconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/core"
)

// ConfigVersion is the current user configuration file schema version.
const ConfigVersion = 1

// Config holds user-level server aliases.
type Config struct {
	Version int                            `json:"version"`
	Servers map[string]config.ServerConfig `json:"servers,omitempty"`
}

const maxConfigBytes = 1 << 20

// LoadConfig reads path without creating any file or directory.
// If path does not exist, an empty initialized Config is returned.
func LoadConfig(path string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		return Config{}, errors.New("config path must not be empty")
	}
	f, err := openReadOnlyNoFollow(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{
				Version: ConfigVersion,
				Servers: make(map[string]config.ServerConfig),
			}, nil
		}
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return Config{}, fmt.Errorf("stat config: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return Config{}, errors.New("config file must be a regular file")
	}
	clearNonblock(f)
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	if len(data) > maxConfigBytes {
		return Config{}, fmt.Errorf("config file exceeds %d bytes", maxConfigBytes)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	if cfg.Version == 0 {
		cfg.Version = ConfigVersion
	}
	if cfg.Version != ConfigVersion {
		return Config{}, fmt.Errorf("unsupported config version %d", cfg.Version)
	}
	if cfg.Servers == nil {
		cfg.Servers = make(map[string]config.ServerConfig)
	}
	return cfg, nil
}

// SaveConfig atomically writes cfg to path with private (0600) permissions.
// It never mutates the caller's cfg.Servers map.
func SaveConfig(path string, cfg Config) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("config path must not be empty")
	}
	version := cfg.Version
	if version == 0 {
		version = ConfigVersion
	}
	if version != ConfigVersion {
		return fmt.Errorf("unsupported config version %d", version)
	}

	normalized := Config{
		Version: version,
		Servers: make(map[string]config.ServerConfig, len(cfg.Servers)),
	}
	for alias, srv := range cfg.Servers {
		if err := core.ValidateProjectName(alias); err != nil {
			return fmt.Errorf("invalid server alias: %w", err)
		}
		if srv.Name != "" && srv.Name != alias {
			return fmt.Errorf("server entry name %q does not match alias %q", srv.Name, alias)
		}
		if err := config.ValidateServerURL(srv.URL); err != nil {
			return fmt.Errorf("server %q: %w", alias, err)
		}
		srv.Name = alias
		normalized.Servers[alias] = srv
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	data, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	data = append(data, '\n')
	// Never publish a profile that the next reader will reject.
	if len(data) > maxConfigBytes {
		return fmt.Errorf("config file exceeds %d bytes", maxConfigBytes)
	}

	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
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
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	cleanup = false
	return nil
}
