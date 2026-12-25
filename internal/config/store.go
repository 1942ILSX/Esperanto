package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// ConfigVersion is the current user configuration file schema version.
const ConfigVersion = 1

// ServerConfig stores one remote Esperanto server alias.
// Tokens are kept only in the user's private 0600 config file and must never
// be logged or written into project repositories.
type ServerConfig struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

// String redacts Token and URL userinfo so logging never exposes secrets.
func (s ServerConfig) String() string {
	return fmt.Sprintf("ServerConfig{Name:%q, URL:%q, HasToken:%v}", s.Name, RedactURL(s.URL), s.Token != "")
}

// GoString redacts Token and URL userinfo for %#v formatting.
func (s ServerConfig) GoString() string {
	return s.String()
}

// ValidateServerURL ensures raw is an http or https URL with a host and no
// embedded userinfo credentials.
func ValidateServerURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("server URL must not be empty")
	}
	if strings.ContainsRune(raw, 0) {
		return errors.New("server URL must not contain NUL bytes")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid server URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("server URL scheme must be http or https (got %q)", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("server URL must include a host")
	}
	if u.User != nil {
		return errors.New("server URL must not embed credentials")
	}
	return nil
}

// RedactURL strips any userinfo credentials from raw before display.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}

// Config holds user-level server aliases.
type Config struct {
	Version int                     `json:"version"`
	Servers map[string]ServerConfig `json:"servers,omitempty"`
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
				Servers: make(map[string]ServerConfig),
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
		cfg.Servers = make(map[string]ServerConfig)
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
		Servers: make(map[string]ServerConfig, len(cfg.Servers)),
	}
	for alias, srv := range cfg.Servers {
		if err := ValidateName(alias); err != nil {
			return fmt.Errorf("invalid server alias: %w", err)
		}
		if srv.Name != "" && srv.Name != alias {
			return fmt.Errorf("server entry name %q does not match alias %q", srv.Name, alias)
		}
		if err := ValidateServerURL(srv.URL); err != nil {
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
