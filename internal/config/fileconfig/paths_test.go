package fileconfig

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/config"
)

func TestResolvePathsCustomHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "custom-home")
	paths, err := ResolvePaths(func(k string) string {
		if k == "ESPERANTO_HOME" {
			return home
		}
		return ""
	})
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	if paths.Home != home {
		t.Fatalf("Home = %q, want %q", paths.Home, home)
	}
}

func TestResolvePathsFallbacksAndHelpers(t *testing.T) {
	// NUL byte in ESPERANTO_HOME is rejected.
	if _, err := ResolvePaths(func(k string) string {
		if k == "ESPERANTO_HOME" {
			return "bad\x00home"
		}
		return ""
	}); err == nil {
		t.Fatal("ResolvePaths with NUL byte succeeded, want error")
	}

	// Empty ESPERANTO_HOME falls back to os.UserConfigDir()/esperanto.
	wantBase, err := os.UserConfigDir()
	if err != nil {
		t.Skipf("os.UserConfigDir unavailable in environment: %v", err)
	}
	got, err := ResolvePaths(func(string) string { return "" })
	if err != nil {
		t.Fatalf("ResolvePaths default fallback: %v", err)
	}
	wantHome := filepath.Join(wantBase, "esperanto")
	if got.Home != wantHome {
		t.Fatalf("Home = %q, want %q", got.Home, wantHome)
	}
	if ConfigFile(got.Home) != filepath.Join(wantHome, "config.json") {
		t.Fatalf("ConfigFile = %q", ConfigFile(got.Home))
	}
	if got.RunDir() != filepath.Join(wantHome, "run") {
		t.Fatalf("RunDir = %q", got.RunDir())
	}
	runDir, err := got.ProjectRunDir("atlas")
	if err != nil || runDir != filepath.Join(wantHome, "run", "atlas") {
		t.Fatalf("ProjectRunDir(atlas) = (%q, %v)", runDir, err)
	}
	if _, err := got.ProjectRunDir("../bad"); err == nil {
		t.Fatal("ProjectRunDir(../bad) succeeded, want error")
	}

	// nil getenv falls back to os.Getenv cleanly.
	t.Setenv("ESPERANTO_HOME", filepath.Join(t.TempDir(), "env-home"))
	envPaths, err := ResolvePaths(nil)
	if err != nil {
		t.Fatalf("ResolvePaths(nil): %v", err)
	}
	if filepath.Base(envPaths.Home) != "env-home" {
		t.Fatalf("ResolvePaths(nil) Home = %q, want env-home suffix", envPaths.Home)
	}
}

func TestCurrentIdentity(t *testing.T) {
	if id := CurrentIdentity(nil); strings.TrimSpace(id) == "" {
		t.Fatal("CurrentIdentity(nil) returned empty string")
	}
	id := CurrentIdentity(func(k string) string {
		if k == "USER" {
			return "synthetic-user"
		}
		return ""
	})
	if strings.TrimSpace(id) == "" || strings.ContainsRune(id, 0) {
		t.Fatalf("CurrentIdentity returned invalid identity %q", id)
	}
}

func TestResolvePathsEdgeCases(t *testing.T) {
	t.Run("NUL byte returns ErrInvalidHome", func(t *testing.T) {
		_, err := ResolvePaths(func(k string) string {
			if k == "ESPERANTO_HOME" {
				return "dir\x00name"
			}
			return ""
		})
		if !errors.Is(err, config.ErrInvalidHome) {
			t.Fatalf("ResolvePaths(NUL) err = %v, want errors.Is(_, ErrInvalidHome)", err)
		}
	})

	t.Run("relative ESPERANTO_HOME resolves to cleaned absolute path", func(t *testing.T) {
		const rel = "relative-esperanto/sub/../home"
		want, err := filepath.Abs(filepath.Clean(rel))
		if err != nil {
			t.Fatalf("filepath.Abs(%q): %v", rel, err)
		}
		got, err := ResolvePaths(func(k string) string {
			if k == "ESPERANTO_HOME" {
				return "  " + rel + "  "
			}
			return ""
		})
		if err != nil {
			t.Fatalf("ResolvePaths(relative) unexpected error: %v", err)
		}
		if got.Home != want {
			t.Fatalf("ResolvePaths(relative).Home = %q, want %q", got.Home, want)
		}
	})

	t.Run("whitespace-only ESPERANTO_HOME falls back to user config dir", func(t *testing.T) {
		base, err := os.UserConfigDir()
		if err != nil {
			t.Skipf("os.UserConfigDir unavailable: %v", err)
		}
		got, err := ResolvePaths(func(k string) string {
			if k == "ESPERANTO_HOME" {
				return "   \t  "
			}
			return ""
		})
		if err != nil {
			t.Fatalf("ResolvePaths(whitespace) unexpected error: %v", err)
		}
		want := filepath.Join(base, "esperanto")
		if got.Home != want {
			t.Fatalf("ResolvePaths(whitespace).Home = %q, want %q", got.Home, want)
		}
	})

	t.Run("empty HOME without ESPERANTO_HOME fails on POSIX", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX HOME semantics only")
		}
		t.Setenv("HOME", "")
		t.Setenv("XDG_CONFIG_HOME", "")
		if _, err := ResolvePaths(func(string) string { return "" }); err == nil {
			t.Fatal("ResolvePaths with empty HOME and XDG_CONFIG_HOME succeeded, want error")
		}
	})
}

func TestCurrentIdentityEnvCases(t *testing.T) {
	failLookup := func() (string, error) { return "", errors.New("user lookup unavailable") }
	cases := []struct {
		name       string
		lookupUser func() (string, error)
		env        map[string]string
		want       string
	}{
		{
			name:       "lookupUser wins over env",
			lookupUser: func() (string, error) { return `DOMAIN\dana`, nil },
			env:        map[string]string{"USER": "alice"},
			want:       `DOMAIN\dana`,
		},
		{
			name:       "lookupUser with NUL falls back to USER",
			lookupUser: func() (string, error) { return "bad\x00user", nil },
			env:        map[string]string{"USER": "alice"},
			want:       "alice",
		},
		{name: "USER set", lookupUser: failLookup, env: map[string]string{"USER": "alice"}, want: "alice"},
		{name: "USERNAME fallback", lookupUser: failLookup, env: map[string]string{"USER": "  ", "USERNAME": "bob"}, want: "bob"},
		{name: "USER with NUL falls back to USERNAME", lookupUser: failLookup, env: map[string]string{"USER": "bad\x00user", "USERNAME": "carol"}, want: "carol"},
		{name: "empty env falls back to local", lookupUser: failLookup, env: map[string]string{}, want: "local"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := currentIdentityWithLookup(func(k string) string { return tc.env[k] }, tc.lookupUser)
			if id != tc.want {
				t.Fatalf("currentIdentityWithLookup(%v) = %q, want %q", tc.env, id, tc.want)
			}
		})
	}
}
