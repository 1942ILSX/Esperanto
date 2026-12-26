package fileconfig

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/config"
)

func TestConfigLoadSave(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cfgdir")
	cfgPath := filepath.Join(dir, "config.json")

	// Missing config must not create directory or file.
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig missing: %v", err)
	}
	if cfg.Version != ConfigVersion || len(cfg.Servers) != 0 {
		t.Fatalf("unexpected default config: %+v", cfg)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected %s not to exist after LoadConfig, err=%v", dir, err)
	}

	cfg.Servers["lab"] = config.ServerConfig{
		Name:  "lab",
		URL:   "https://esperanto.example.org",
		Token: "synthetic-test-token",
	}
	if err := SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(cfgPath)
		if err != nil {
			t.Fatalf("Stat config: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("config mode = %o, want 0600", perm)
		}
	}

	loaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig saved: %v", err)
	}
	if !reflect.DeepEqual(loaded, cfg) {
		t.Fatalf("loaded = %+v, want %+v", loaded, cfg)
	}

	if _, err := LoadConfig(""); err == nil {
		t.Fatal("LoadConfig(\"\") succeeded, want error")
	}
	if err := SaveConfig("", cfg); err == nil {
		t.Fatal("SaveConfig(\"\") succeeded, want error")
	}
	if err := SaveConfig(cfgPath, Config{Version: 99}); err == nil {
		t.Fatal("SaveConfig version 99 succeeded, want error")
	}

	origMap := map[string]config.ServerConfig{
		"lab": {URL: "https://user:secret@esperanto.example.org"},
	}
	if err := SaveConfig(cfgPath, Config{Version: ConfigVersion, Servers: origMap}); err == nil {
		t.Fatal("SaveConfig with URL credentials succeeded, want error")
	}
	if origMap["lab"].Name != "" {
		t.Fatalf("SaveConfig mutated caller map: %+v", origMap["lab"])
	}
	if err := SaveConfig(cfgPath, Config{
		Version: ConfigVersion,
		Servers: map[string]config.ServerConfig{"lab": {Name: "other", URL: "https://esperanto.example.org"}},
	}); err == nil {
		t.Fatal("SaveConfig with alias/name mismatch succeeded, want error")
	}

	sc := config.ServerConfig{Name: "lab", URL: "https://u:pw@esperanto.example.org", Token: "tok-secret"}
	if strings.Contains(sc.String(), "tok-secret") || strings.Contains(sc.String(), "pw") {
		t.Fatalf("config.ServerConfig.String leaked secret: %s", sc.String())
	}
	if strings.Contains(sc.GoString(), "tok-secret") || strings.Contains(sc.GoString(), "pw") {
		t.Fatalf("config.ServerConfig.GoString leaked secret: %s", sc.GoString())
	}
}

func TestLoadSaveConfigEdgeCases(t *testing.T) {
	dir := t.TempDir()

	// Corrupt JSON.
	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(corruptPath); err == nil {
		t.Fatal("LoadConfig corrupt JSON succeeded, want error")
	}

	// Unsupported version.
	badVerPath := filepath.Join(dir, "badver.json")
	if err := os.WriteFile(badVerPath, []byte(`{"version":42}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(badVerPath); err == nil {
		t.Fatal("LoadConfig unsupported version succeeded, want error")
	}

	// Version 0 and missing servers map normalize cleanly.
	zeroPath := filepath.Join(dir, "zero.json")
	if err := os.WriteFile(zeroPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(zeroPath)
	if err != nil {
		t.Fatalf("LoadConfig empty object: %v", err)
	}
	if cfg.Version != ConfigVersion || cfg.Servers == nil || len(cfg.Servers) != 0 {
		t.Fatalf("unexpected normalized config: %+v", cfg)
	}

	// SaveConfig rejects invalid alias and invalid URL.
	outPath := filepath.Join(dir, "out.json")
	if err := SaveConfig(outPath, Config{
		Servers: map[string]config.ServerConfig{"../bad": {URL: "https://example.org"}},
	}); err == nil {
		t.Fatal("SaveConfig invalid alias succeeded, want error")
	}
	if err := SaveConfig(outPath, Config{
		Servers: map[string]config.ServerConfig{"lab": {URL: "ftp://example.org"}},
	}); err == nil {
		t.Fatal("SaveConfig invalid URL succeeded, want error")
	}
	// Version 0 in SaveConfig defaults to ConfigVersion.
	if err := SaveConfig(outPath, Config{
		Servers: map[string]config.ServerConfig{"lab": {URL: "https://example.org"}},
	}); err != nil {
		t.Fatalf("SaveConfig version 0: %v", err)
	}

	// Directory path triggers non-ErrNotExist read error.
	_, err = LoadConfig(dir)
	if err == nil {
		t.Fatal("LoadConfig on directory succeeded, want error")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LoadConfig on directory returned ErrNotExist: %v", err)
	}
}

func TestSaveConfigEdgeCases(t *testing.T) {
	dir := t.TempDir()

	errorCases := []struct {
		name string
		path string
		cfg  Config
	}{
		{
			name: "empty path",
			path: "",
			cfg:  Config{Version: ConfigVersion},
		},
		{
			name: "whitespace path",
			path: "   ",
			cfg:  Config{Version: ConfigVersion},
		},
		{
			name: "unsupported version",
			path: filepath.Join(dir, "bad-ver.json"),
			cfg:  Config{Version: 99},
		},
		{
			name: "invalid server alias",
			path: filepath.Join(dir, "invalid-alias.json"),
			cfg: Config{
				Version: ConfigVersion,
				Servers: map[string]config.ServerConfig{
					"../escape": {URL: "https://example.org"},
				},
			},
		},
		{
			name: "empty server alias key",
			path: filepath.Join(dir, "empty-alias.json"),
			cfg: Config{
				Version: ConfigVersion,
				Servers: map[string]config.ServerConfig{
					"": {URL: "https://example.org"},
				},
			},
		},
		{
			name: "mismatched map key vs config.ServerConfig.Name",
			path: filepath.Join(dir, "mismatch.json"),
			cfg: Config{
				Version: ConfigVersion,
				Servers: map[string]config.ServerConfig{
					"lab": {Name: "prod", URL: "https://example.org"},
				},
			},
		},
		{
			name: "invalid URL scheme",
			path: filepath.Join(dir, "bad-url.json"),
			cfg: Config{
				Version: ConfigVersion,
				Servers: map[string]config.ServerConfig{
					"lab": {Name: "lab", URL: "ftp://example.org"},
				},
			},
		},
		{
			name: "embedded URL credentials",
			path: filepath.Join(dir, "creds.json"),
			cfg: Config{
				Version: ConfigVersion,
				Servers: map[string]config.ServerConfig{
					"lab": {Name: "lab", URL: "https://user:pass@example.org"},
				},
			},
		},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := SaveConfig(tc.path, tc.cfg); err == nil {
				t.Fatalf("SaveConfig(%s) succeeded, want error", tc.name)
			}
		})
	}

	t.Run("file as parent directory fails MkdirAll", func(t *testing.T) {
		parentFile := filepath.Join(dir, "not-a-dir")
		if err := os.WriteFile(parentFile, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(parentFile, "sub", "config.json")
		err := SaveConfig(target, Config{
			Version: ConfigVersion,
			Servers: map[string]config.ServerConfig{
				"lab": {Name: "lab", URL: "https://example.org"},
			},
		})
		if err == nil {
			t.Fatalf("SaveConfig(%q) succeeded, want MkdirAll error", target)
		}
		if !strings.Contains(err.Error(), "create config dir") {
			t.Fatalf("SaveConfig(%q) err = %v, want create config dir context", target, err)
		}
	})

	t.Run("non-empty directory target fails Rename and cleans up temp file", func(t *testing.T) {
		parentDir := filepath.Join(dir, "rename-fail")
		targetDir := filepath.Join(parentDir, "config.json")
		if err := os.MkdirAll(targetDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(targetDir, "keep"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := SaveConfig(targetDir, Config{
			Version: ConfigVersion,
			Servers: map[string]config.ServerConfig{
				"lab": {Name: "lab", URL: "https://example.org"},
			},
		})
		if err == nil {
			t.Fatalf("SaveConfig(%q) succeeded, want Rename error", targetDir)
		}
		if !strings.Contains(err.Error(), "replace config") {
			t.Fatalf("SaveConfig(%q) err = %v, want replace config context", targetDir, err)
		}
		entries, readErr := os.ReadDir(parentDir)
		if readErr != nil {
			t.Fatalf("ReadDir(%q): %v", parentDir, readErr)
		}
		if len(entries) != 1 || entries[0].Name() != "config.json" {
			t.Fatalf("unexpected files left in dir: %v", entries)
		}
	})

	t.Run("nil Servers map saves and loads cleanly", func(t *testing.T) {
		p := filepath.Join(dir, "nil-servers.json")
		if err := SaveConfig(p, Config{Version: ConfigVersion, Servers: nil}); err != nil {
			t.Fatalf("SaveConfig(nil Servers): %v", err)
		}
		loaded, err := LoadConfig(p)
		if err != nil {
			t.Fatalf("LoadConfig(nil Servers): %v", err)
		}
		if loaded.Version != ConfigVersion || loaded.Servers == nil || len(loaded.Servers) != 0 {
			t.Fatalf("loaded = %+v, want version=%d and empty non-nil Servers", loaded, ConfigVersion)
		}
	})

	t.Run("empty config.ServerConfig.Name is normalized from alias without mutating caller", func(t *testing.T) {
		p := filepath.Join(dir, "normalize-name.json")
		servers := map[string]config.ServerConfig{
			"lab": {URL: "https://example.org", Token: "synthetic-tok"},
		}
		if err := SaveConfig(p, Config{Version: ConfigVersion, Servers: servers}); err != nil {
			t.Fatalf("SaveConfig: %v", err)
		}
		if servers["lab"].Name != "" {
			t.Fatalf("caller map was mutated: Name = %q, want empty", servers["lab"].Name)
		}
		loaded, err := LoadConfig(p)
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if got := loaded.Servers["lab"].Name; got != "lab" {
			t.Fatalf("loaded.Servers[lab].Name = %q, want %q", got, "lab")
		}
	})

	t.Run("atomic overwrite preserves 0600 permissions and leaves no temp files", func(t *testing.T) {
		overwriteDir := filepath.Join(dir, "overwrite")
		if err := os.MkdirAll(overwriteDir, 0o700); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(overwriteDir, "config.json")
		if err := os.WriteFile(p, []byte(`{"version":1}`), 0o644); err != nil {
			t.Fatal(err)
		}
		want := Config{
			Version: ConfigVersion,
			Servers: map[string]config.ServerConfig{
				"lab": {Name: "lab", URL: "https://updated.example.org", Token: "synthetic-updated"},
			},
		}
		if err := SaveConfig(p, want); err != nil {
			t.Fatalf("SaveConfig overwrite: %v", err)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(p)
			if err != nil {
				t.Fatalf("Stat(%q): %v", p, err)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Fatalf("overwritten config mode = %o, want 0600", perm)
			}
		}
		entries, err := os.ReadDir(overwriteDir)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", overwriteDir, err)
		}
		if len(entries) != 1 || entries[0].Name() != "config.json" {
			t.Fatalf("unexpected files left in dir: %v", entries)
		}
		got, err := LoadConfig(p)
		if err != nil {
			t.Fatalf("LoadConfig overwrite: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("loaded = %+v, want %+v", got, want)
		}
	})
}

func TestLoadConfigBoundsAndSymlink(t *testing.T) {
	dir := t.TempDir()

	// Oversized config file is rejected.
	bigPath := filepath.Join(dir, "big.json")
	if err := os.WriteFile(bigPath, []byte(strings.Repeat("a", maxConfigBytes+1)), 0o600); err != nil {
		t.Fatalf("write big config: %v", err)
	}
	if _, err := LoadConfig(bigPath); err == nil {
		t.Fatal("LoadConfig(oversized) succeeded, want error")
	}

	if runtime.GOOS != "windows" {
		target := filepath.Join(dir, "target.json")
		if err := os.WriteFile(target, []byte(`{"version":1}`), 0o600); err != nil {
			t.Fatalf("write target: %v", err)
		}
		linkPath := filepath.Join(dir, "config.json")
		if err := os.Symlink(target, linkPath); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if _, err := LoadConfig(linkPath); err == nil {
			t.Fatal("LoadConfig(symlink) succeeded, want error")
		}
	}
}
