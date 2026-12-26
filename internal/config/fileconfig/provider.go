// Package fileconfig implements the default environment and config.json profile.
package fileconfig

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/filelock"
)

// Provider reads the OS environment by default. Overriding Getenv isolates
// embedded hosts from the process environment.
type Provider struct {
	Getenv func(string) string
	paths  *config.Paths
}

var _ config.Provider = Provider{}

// At uses an explicit state directory while retaining the user's identity.
func At(paths config.Paths) Provider {
	return Provider{paths: &paths}
}

func (p Provider) Paths() (config.Paths, error) {
	if p.paths == nil {
		return ResolvePaths(p.Getenv)
	}
	if strings.TrimSpace(p.paths.Home) == "" || strings.ContainsRune(p.paths.Home, 0) {
		return config.Paths{}, config.ErrInvalidHome
	}
	return *p.paths, nil
}

func (p Provider) Identity() string { return CurrentIdentity(p.Getenv) }

func (p Provider) DefaultProject() string {
	if p.Getenv != nil {
		return p.Getenv("ESPERANTO_PROJECT")
	}
	return os.Getenv("ESPERANTO_PROJECT")
}

func (p Provider) read(ctx context.Context) (Config, error) {
	if err := ctx.Err(); err != nil {
		return Config{}, err
	}
	paths, err := p.Paths()
	if err != nil {
		return Config{}, err
	}
	return LoadConfig(ConfigFile(paths.Home))
}

func (p Provider) Servers(ctx context.Context) (map[string]string, error) {
	cfg, err := p.read(ctx)
	if err != nil {
		return nil, err
	}
	servers := make(map[string]string, len(cfg.Servers))
	for alias, srv := range cfg.Servers {
		servers[alias] = config.RedactURL(srv.URL)
	}
	return servers, nil
}

func (p Provider) LookupServer(ctx context.Context, alias string) (config.ServerConfig, bool, error) {
	cfg, err := p.read(ctx)
	if err != nil {
		return config.ServerConfig{}, false, err
	}
	srv, ok := cfg.Servers[alias]
	return srv, ok, nil
}

// PutServer reloads the profile inside the lock, after any network checks.
// Concurrent connect commands can safely update different aliases.
func (p Provider) PutServer(ctx context.Context, server config.ServerConfig) error {
	paths, err := p.Paths()
	if err != nil {
		return err
	}
	if err := core.ValidateProjectName(server.Name); err != nil {
		return err
	}
	if err := config.ValidateServerURL(server.URL); err != nil {
		return err
	}
	lock, acquired, err := filelock.AcquireWithAttempts(ctx, filepath.Join(paths.Home, "config.lock"), 30, 10*time.Millisecond)
	if err != nil {
		return fmt.Errorf("acquire config lock: %w", err)
	}
	if !acquired {
		return config.ErrBusy
	}
	defer func() { _ = lock.Release() }()
	path := ConfigFile(paths.Home)
	cfg, err := LoadConfig(path)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg.Servers[server.Name] = server
	if err := SaveConfig(path, cfg); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}
