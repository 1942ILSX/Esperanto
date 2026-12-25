package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestParseProjectRef(t *testing.T) {
	valid := []struct {
		raw    string
		server string
		name   string
		remote bool
	}{
		{"atlas", "", "atlas", false},
		{"Atlas_2.0-rc1", "", "Atlas_2.0-rc1", false},
		{"lab/atlas", "lab", "atlas", true},
		{"win-host.1/my_proj", "win-host.1", "my_proj", true},
	}
	for _, tc := range valid {
		ref, err := ParseProjectRef(tc.raw)
		if err != nil {
			t.Errorf("ParseProjectRef(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if ref.Server != tc.server || ref.Name != tc.name || ref.IsRemote() != tc.remote || ref.String() != tc.raw {
			t.Errorf("ParseProjectRef(%q) = %+v, want server=%q name=%q remote=%v", tc.raw, ref, tc.server, tc.name, tc.remote)
		}
	}

	invalid := []string{
		"",
		" ",
		" atlas",
		"atlas ",
		"../evil",
		"a..b",
		"a/b/c",
		"/atlas",
		"lab/",
		".hidden",
		"-dash",
		"trailing.",
		"has space",
		"bad\\slash",
		"null\x00byte",
		"CON",
		"con.txt",
		"nul",
		"com1",
		"LPT9",
		strings.Repeat("a", 65),
		"lab/CON",
		"PRN/atlas",
	}
	for _, raw := range invalid {
		if ref, err := ParseProjectRef(raw); err == nil {
			t.Errorf("ParseProjectRef(%q) = %+v, want error", raw, ref)
		}
	}
}

func TestResolvePathsAndListLocalProjects(t *testing.T) {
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

	// Missing directory must return empty slice and create nothing.
	projects, err := paths.ListLocalProjects()
	if err != nil {
		t.Fatalf("ListLocalProjects missing dir: %v", err)
	}
	if len(projects) != 0 {
		t.Fatalf("ListLocalProjects = %v, want empty", projects)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("expected %s not to exist after ListLocalProjects, stat err=%v", home, err)
	}

	// Populate valid projects, an empty dir, and an invalid dir name.
	for _, name := range []string{"beta", "alpha"} {
		dbPath, err := paths.ProjectDB(name)
		if err != nil {
			t.Fatalf("ProjectDB(%q): %v", name, err)
		}
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dbPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(paths.ProjectsDir(), "empty-dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(paths.ProjectsDir(), ".hidden"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.ProjectsDir(), ".hidden", "board.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.MkdirAll(filepath.Join(paths.ProjectsDir(), "CON"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(paths.ProjectsDir(), "CON", "board.db"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got, err := paths.ListLocalProjects()
	if err != nil {
		t.Fatalf("ListLocalProjects: %v", err)
	}
	want := []string{"alpha", "beta"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListLocalProjects = %v, want %v", got, want)
	}
}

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

	cfg.Servers["lab"] = ServerConfig{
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

	origMap := map[string]ServerConfig{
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
		Servers: map[string]ServerConfig{"lab": {Name: "other", URL: "https://esperanto.example.org"}},
	}); err == nil {
		t.Fatal("SaveConfig with alias/name mismatch succeeded, want error")
	}

	sc := ServerConfig{Name: "lab", URL: "https://u:pw@esperanto.example.org", Token: "tok-secret"}
	if strings.Contains(sc.String(), "tok-secret") || strings.Contains(sc.String(), "pw") {
		t.Fatalf("ServerConfig.String leaked secret: %s", sc.String())
	}
	if strings.Contains(sc.GoString(), "tok-secret") || strings.Contains(sc.GoString(), "pw") {
		t.Fatalf("ServerConfig.GoString leaked secret: %s", sc.GoString())
	}
}

func TestEmptyPathsHomeRejected(t *testing.T) {
	var empty Paths
	if _, err := empty.ProjectDir("atlas"); err == nil {
		t.Fatal("empty Paths.ProjectDir succeeded, want error")
	}
	if _, err := empty.ProjectDB("atlas"); err == nil {
		t.Fatal("empty Paths.ProjectDB succeeded, want error")
	}
	if _, err := empty.ProjectRunDir("atlas"); err == nil {
		t.Fatal("empty Paths.ProjectRunDir succeeded, want error")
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
	if got.ConfigFile() != filepath.Join(wantHome, "config.json") {
		t.Fatalf("ConfigFile = %q", got.ConfigFile())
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

func TestValidateServerURLAndRedactURL(t *testing.T) {
	valid := []string{
		"https://esperanto.example.org",
		"http://127.0.0.1:8765",
		"http://localhost:8765/base",
	}
	for _, raw := range valid {
		if err := ValidateServerURL(raw); err != nil {
			t.Errorf("ValidateServerURL(%q) unexpected error: %v", raw, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"https://example.org/\x00bad",
		"://not-a-url",
		"ftp://example.org",
		"javascript:alert(1)",
		"https://",
		"https://user:pass@example.org",
	}
	for _, raw := range invalid {
		if err := ValidateServerURL(raw); err == nil {
			t.Errorf("ValidateServerURL(%q) succeeded, want error", raw)
		}
	}

	// RedactURL handles malformed URLs, URLs without userinfo, and URLs with userinfo.
	if got := RedactURL("://not-a-url"); got != "://not-a-url" {
		t.Errorf("RedactURL malformed = %q", got)
	}
	if got := RedactURL("https://example.org/api"); got != "https://example.org/api" {
		t.Errorf("RedactURL no-user = %q", got)
	}
	if got := RedactURL("https://u:secret@example.org/api"); got != "https://example.org/api" {
		t.Errorf("RedactURL with-user = %q", got)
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
		Servers: map[string]ServerConfig{"../bad": {URL: "https://example.org"}},
	}); err == nil {
		t.Fatal("SaveConfig invalid alias succeeded, want error")
	}
	if err := SaveConfig(outPath, Config{
		Servers: map[string]ServerConfig{"lab": {URL: "ftp://example.org"}},
	}); err == nil {
		t.Fatal("SaveConfig invalid URL succeeded, want error")
	}
	// Version 0 in SaveConfig defaults to ConfigVersion.
	if err := SaveConfig(outPath, Config{
		Servers: map[string]ServerConfig{"lab": {URL: "https://example.org"}},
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

func TestResolvePathsEdgeCases(t *testing.T) {
	t.Run("NUL byte returns ErrInvalidHome", func(t *testing.T) {
		_, err := ResolvePaths(func(k string) string {
			if k == "ESPERANTO_HOME" {
				return "dir\x00name"
			}
			return ""
		})
		if !errors.Is(err, ErrInvalidHome) {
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

func TestProjectDirAndRunDirInvalidNames(t *testing.T) {
	paths := Paths{Home: filepath.Join(t.TempDir(), "home")}
	invalidNames := []string{
		"",
		" ",
		"../escape",
		".hidden",
		"-leading-dash",
		"has/slash",
		"CON",
		"nul.txt",
		"bad\x00name",
		strings.Repeat("a", 65),
	}

	for _, name := range invalidNames {
		if dir, err := paths.ProjectDir(name); err == nil {
			t.Errorf("ProjectDir(%q) = %q, want error", name, dir)
		}
		if db, err := paths.ProjectDB(name); err == nil {
			t.Errorf("ProjectDB(%q) = %q, want error", name, db)
		}
		if runDir, err := paths.ProjectRunDir(name); err == nil {
			t.Errorf("ProjectRunDir(%q) = %q, want error", name, runDir)
		}
	}

	dir, err := paths.ProjectDir("atlas")
	if err != nil {
		t.Fatalf("ProjectDir(atlas) unexpected error: %v", err)
	}
	if want := filepath.Join(paths.Home, "projects", "atlas"); dir != want {
		t.Fatalf("ProjectDir(atlas) = %q, want %q", dir, want)
	}

	// Non-directory entry in projects dir is ignored, and board.db as a directory is skipped.
	if err := os.MkdirAll(filepath.Join(paths.ProjectsDir(), "dir-as-db", "board.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.ProjectsDir(), "stray-file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := paths.ListLocalProjects()
	if err != nil {
		t.Fatalf("ListLocalProjects: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ListLocalProjects = %v, want empty", got)
	}

	// Regular file where projects dir is expected triggers non-ErrNotExist ReadDir error.
	fileHome := filepath.Join(t.TempDir(), "file-home")
	if err := os.MkdirAll(fileHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fileHome, "projects"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = (Paths{Home: fileHome}).ListLocalProjects()
	if err == nil {
		t.Fatal("ListLocalProjects with file-as-projects-dir succeeded, want error")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ListLocalProjects with file-as-projects-dir returned ErrNotExist: %v", err)
	}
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
				Servers: map[string]ServerConfig{
					"../escape": {URL: "https://example.org"},
				},
			},
		},
		{
			name: "empty server alias key",
			path: filepath.Join(dir, "empty-alias.json"),
			cfg: Config{
				Version: ConfigVersion,
				Servers: map[string]ServerConfig{
					"": {URL: "https://example.org"},
				},
			},
		},
		{
			name: "mismatched map key vs ServerConfig.Name",
			path: filepath.Join(dir, "mismatch.json"),
			cfg: Config{
				Version: ConfigVersion,
				Servers: map[string]ServerConfig{
					"lab": {Name: "prod", URL: "https://example.org"},
				},
			},
		},
		{
			name: "invalid URL scheme",
			path: filepath.Join(dir, "bad-url.json"),
			cfg: Config{
				Version: ConfigVersion,
				Servers: map[string]ServerConfig{
					"lab": {Name: "lab", URL: "ftp://example.org"},
				},
			},
		},
		{
			name: "embedded URL credentials",
			path: filepath.Join(dir, "creds.json"),
			cfg: Config{
				Version: ConfigVersion,
				Servers: map[string]ServerConfig{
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
			Servers: map[string]ServerConfig{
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
			Servers: map[string]ServerConfig{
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

	t.Run("empty ServerConfig.Name is normalized from alias without mutating caller", func(t *testing.T) {
		p := filepath.Join(dir, "normalize-name.json")
		servers := map[string]ServerConfig{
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
			Servers: map[string]ServerConfig{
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

func TestCheckProjectNameCase(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	if err := CheckProjectNameCase(missingDir, "atlas"); err != nil {
		t.Fatalf("missing dir should be ok, got %v", err)
	}

	projectsDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectsDir, "atlas"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(projectsDir, "beta"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := CheckProjectNameCase(projectsDir, "atlas"); err != nil {
		t.Fatalf("exact case match should be ok, got %v", err)
	}
	if err := CheckProjectNameCase(projectsDir, "gamma"); err != nil {
		t.Fatalf("distinct project name should be ok, got %v", err)
	}
	if err := CheckProjectNameCase("", "atlas"); err != nil {
		t.Fatalf("empty dir should be ok, got %v", err)
	}
	if err := CheckProjectNameCase(projectsDir, ""); err != nil {
		t.Fatalf("empty name should be ok, got %v", err)
	}

	for _, candidate := range []string{"Atlas", "ATLAS", "aTlAs"} {
		err := CheckProjectNameCase(projectsDir, candidate)
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("CheckProjectNameCase(%q) = %v, want os.ErrExist", candidate, err)
		}
		if !strings.Contains(err.Error(), "case mismatch") {
			t.Fatalf("CheckProjectNameCase(%q) error %q missing 'case mismatch'", candidate, err.Error())
		}
	}

	notADir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := CheckProjectNameCase(notADir, "atlas")
	if err == nil {
		t.Fatal("CheckProjectNameCase with file path succeeded, want error")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CheckProjectNameCase with file path returned ErrNotExist: %v", err)
	}

	// Regular file as a higher ancestor (e.g. ESPERANTO_HOME itself) is also rejected.
	fileHome := filepath.Join(t.TempDir(), "file-home")
	if err := os.WriteFile(fileHome, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := Paths{Home: fileHome}
	if _, err := p.ListLocalProjects(); err == nil {
		t.Fatal("ListLocalProjects with file ancestor succeeded, want error")
	} else if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ListLocalProjects with file ancestor returned ErrNotExist: %v", err)
	}
	if err := CheckProjectNameCase(p.ProjectsDir(), "atlas"); err == nil {
		t.Fatal("CheckProjectNameCase with file ancestor succeeded, want error")
	} else if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CheckProjectNameCase with file ancestor returned ErrNotExist: %v", err)
	}
	if err := checkNotDirAncestor(filepath.Join(t.TempDir(), "missing-a", "missing-b")); err != nil {
		t.Fatalf("checkNotDirAncestor(missing subtree) = %v, want nil", err)
	}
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
