package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserAssetSelection(t *testing.T) {
	bin, home := buildEsperantoBinary(t), t.TempDir()
	mustRunOK(t, bin, home, "", "-p", "atlas", "post", "example")
	dir := filepath.Join(t.TempDir(), "trusted build")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fail := func(code int, args ...string) {
		t.Helper()
		got := runBinary(t, bin, home, "", append(args, "--json")...)
		if got.code != code || got.stdout != "" {
			t.Fatalf("%v: exit %d, want %d and no output, stderr %s", args, got.code, code, got.stderr)
		}
	}
	fail(2, "-p", "atlas", "ui", "--ui-dir", dir, "--no-open")
	fail(2, "-p", "atlas", "serve", "--ui-dir", dir, "--api-only")
	fail(2, "-p", "peer/atlas", "ui", "--ui-dir", dir, "--no-open")
	const page = "<title>Alternate</title>"
	for name, body := range map[string]string{"index.html": page, "main.mjs": "export const alternate = true;", ".hidden.js": "hidden", "data.json": "hidden"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(filepath.Dir(dir), "outside.js")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink(outside, filepath.Join(dir, "link.js")) == nil
	client := &http.Client{Timeout: 3 * time.Second}
	for _, mode := range []string{"ui", "serve", "api-only"} {
		t.Run(mode, func(t *testing.T) {
			args := []string{"-p", "atlas", "--json"}
			switch mode {
			case "ui":
				args = append(args, "ui", "--ui-dir", dir, "--no-open")
			case "serve":
				args = append(args, "serve", "--addr", "127.0.0.1:0", "--ui-dir", dir)
			default:
				args = append(args, "serve", "--addr", "127.0.0.1:0", "--api-only")
			}
			srv := startBackgroundServer(t, bin, home, "", args...)
			defer stopBackgroundServer(t, srv, mode)
			check := func(path string, want int, content string) {
				t.Helper()
				code, body := doBrowserRequest(t, client, "GET", srv.startup.Origin+path, "", nil)
				if code != want || !strings.Contains(string(body), content) {
					t.Fatalf("%s returned %d, want %d containing %q", path, code, want, content)
				}
			}
			mustRunOK(t, bin, home, "", "-p", "atlas", "brief", "--json")
			if mode == "api-only" {
				check("/", 404, "")
				fail(6, "-p", "atlas", "ui", "--no-open")
				return
			}
			check("/", 200, page)
			check("/main.mjs", 200, "export const alternate")
			for _, path := range []string{"/.hidden.js", "/data.json", "/api/private.js", "/app.js"} {
				check(path, 404, "")
			}
			if linked {
				check("/link.js", 404, "")
			}
			fail(4, "-p", "atlas", "ui", "--no-open", "--ui-dir", dir)
		})
	}
}

func TestHeadlessBuild(t *testing.T) {
	const tag = "-tags=headless"
	deps, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "-mod=readonly", tag, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, deps)
	}
	if strings.Contains(string(deps), "github.com/1942ILSX/Esperanto/internal/ui") {
		t.Fatal("headless build still imports the default UI")
	}

	bin, home := buildEsperantoBinary(t, tag), t.TempDir()
	mustRunOK(t, bin, home, "", "-p", "atlas", "post", "example")
	ui := []string{"-p", "atlas", "ui", "--no-open", "--json"}
	if out := runBinary(t, bin, home, "", ui...); out.code != 6 || !strings.Contains(out.stderr, "--ui-dir") {
		t.Fatalf("ui without assets: exit %d, stderr %s", out.code, out.stderr)
	}

	client := &http.Client{Timeout: 3 * time.Second}
	t.Run("serve defaults to API only", func(t *testing.T) {
		host := startBackgroundServer(t, bin, home, "", "-p", "atlas", "serve", "--addr", "127.0.0.1:0", "--json")
		defer stopBackgroundServer(t, host, "serve")
		mustRunOK(t, bin, home, "", "-p", "atlas", "brief")
		code, _ := doBrowserRequest(t, client, "GET", host.startup.Origin+"/", "", nil)
		if code != http.StatusNotFound {
			t.Fatalf("GET / returned %d, want 404", code)
		}
		if out := runBinary(t, bin, home, "", ui...); out.code != 6 {
			t.Fatalf("ui attached to an API-only host: exit %d", out.code)
		}
	})

	t.Run("mount and reuse external UI", func(t *testing.T) {
		dir := t.TempDir()
		const page = "<title>Standalone</title>"
		if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(page), 0o600); err != nil {
			t.Fatal(err)
		}
		host := startBackgroundServer(t, bin, home, "", append(ui, "--ui-dir", dir)...)
		defer stopBackgroundServer(t, host, "ui")
		code, body := doBrowserRequest(t, client, "GET", host.startup.Origin+"/", "", nil)
		if code != http.StatusOK || string(body) != page {
			t.Fatalf("GET / returned %d, body %q", code, body)
		}
		var reused serverStartup
		if err := json.Unmarshal([]byte(mustRunOK(t, bin, home, "", ui...)), &reused); err != nil {
			t.Fatal(err)
		}
		if !reused.ReusedExisting || reused.Origin != host.startup.Origin || reused.LoginCode != "" {
			t.Fatal("ui did not reuse the external UI host correctly")
		}
	})
}
