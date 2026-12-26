package fileconfig

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/1942ILSX/Esperanto/internal/config"
)

// ResolvePaths determines the user-scoped Esperanto home directory.
// ESPERANTO_HOME takes precedence over os.UserConfigDir()/esperanto.
// It never creates directories.
func ResolvePaths(getenv func(string) string) (config.Paths, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if raw := strings.TrimSpace(getenv("ESPERANTO_HOME")); raw != "" {
		if strings.ContainsRune(raw, 0) {
			return config.Paths{}, fmt.Errorf("%w: contains a NUL byte", config.ErrInvalidHome)
		}
		abs, err := filepath.Abs(filepath.Clean(raw))
		if err != nil {
			return config.Paths{}, fmt.Errorf("resolve home path: %w", err)
		}
		return config.Paths{Home: abs}, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return config.Paths{}, fmt.Errorf("resolve user config dir: %w", err)
	}
	return config.Paths{Home: filepath.Join(base, "esperanto")}, nil
}

// ConfigFile returns the path to the user config JSON file.
func ConfigFile(home string) string {
	return filepath.Join(home, "config.json")
}

// CurrentIdentity returns the OS username for receipt and consumer scoping.
func CurrentIdentity(getenv func(string) string) string {
	return currentIdentityWithLookup(getenv, func() (string, error) {
		u, err := user.Current()
		if err != nil {
			return "", err
		}
		return u.Username, nil
	})
}

func currentIdentityWithLookup(getenv func(string) string, lookupUser func() (string, error)) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if lookupUser != nil {
		if raw, err := lookupUser(); err == nil && strings.TrimSpace(raw) != "" {
			name := strings.TrimSpace(raw)
			// Preserve DOMAIN\user on Windows to avoid collapsing distinct principals.
			if !strings.ContainsRune(name, 0) {
				return name
			}
		}
	}
	for _, key := range []string{"USER", "USERNAME"} {
		if v := strings.TrimSpace(getenv(key)); v != "" && !strings.ContainsRune(v, 0) {
			return v
		}
	}
	return "local"
}
