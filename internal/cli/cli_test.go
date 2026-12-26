package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/config/fileconfig"
	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
)

type runResult struct {
	code   int
	stdout string
	stderr string
}

type cliEnv struct {
	t           *testing.T
	home        string
	env         map[string]string
	lifecycle   LifecycleHandlers
	maintenance MaintenanceHandlers
	connector   Connector
}

func newCLIEnv(t *testing.T) *cliEnv {
	t.Helper()
	home := filepath.Join(t.TempDir(), "esperanto-home")
	return &cliEnv{
		t:    t,
		home: home,
		env: map[string]string{
			"ESPERANTO_HOME": home,
		},
	}
}

func (e *cliEnv) run(args ...string) runResult {
	e.t.Helper()
	return e.runWithStdin("", args...)
}

func (e *cliEnv) runWithStdin(stdin string, args ...string) runResult {
	e.t.Helper()
	var stdout, stderr bytes.Buffer
	envCopy := make(map[string]string, len(e.env))
	for k, v := range e.env {
		envCopy[k] = v
	}
	app := NewApp(AppOptions{
		Backend:     sqlite.Backend{},
		Stdin:       strings.NewReader(stdin),
		Stdout:      &stdout,
		Stderr:      &stderr,
		Config:      fileconfig.Provider{Getenv: func(key string) string { return envCopy[key] }},
		Connector:   e.connector,
		Lifecycle:   e.lifecycle,
		Maintenance: e.maintenance,
	})
	code := app.Run(context.Background(), args)
	return runResult{
		code:   code,
		stdout: stdout.String(),
		stderr: stderr.String(),
	}
}

func (e *cliEnv) assertHomeUntouched() {
	e.t.Helper()
	if _, err := os.Stat(e.home); !os.IsNotExist(err) {
		e.t.Fatalf("expected ESPERANTO_HOME %q not to exist, stat err=%v", e.home, err)
	}
}

func (e *cliEnv) mustRunJSON(args ...string) core.Result {
	e.t.Helper()
	return e.mustRunJSONStdin("", args...)
}

func (e *cliEnv) mustRunJSONStdin(stdin string, args ...string) core.Result {
	e.t.Helper()
	rr := e.runWithStdin(stdin, args...)
	if rr.code != 0 {
		e.t.Fatalf("args %v exited %d, want 0\nstdout:\n%s\nstderr:\n%s", args, rr.code, rr.stdout, rr.stderr)
	}
	if rr.stderr != "" {
		e.t.Fatalf("args %v wrote unexpected stderr:\n%s", args, rr.stderr)
	}
	var res core.Result
	if err := json.Unmarshal([]byte(rr.stdout), &res); err != nil {
		e.t.Fatalf("args %v returned invalid JSON: %v\nstdout:\n%s", args, err, rr.stdout)
	}
	if res.SchemaVersion != core.SchemaVersion {
		e.t.Fatalf("args %v schema_version = %d, want %d", args, res.SchemaVersion, core.SchemaVersion)
	}
	return res
}

func (e *cliEnv) mustRunText(args ...string) string {
	e.t.Helper()
	return e.mustRunTextStdin("", args...)
}

func (e *cliEnv) mustRunTextStdin(stdin string, args ...string) string {
	e.t.Helper()
	rr := e.runWithStdin(stdin, args...)
	if rr.code != 0 {
		e.t.Fatalf("args %v exited %d, want 0\nstdout:\n%s\nstderr:\n%s", args, rr.code, rr.stdout, rr.stderr)
	}
	if rr.stderr != "" {
		e.t.Fatalf("args %v wrote unexpected stderr:\n%s", args, rr.stderr)
	}
	return rr.stdout
}

func decodeJSONError(t *testing.T, rr runResult) *core.Error {
	t.Helper()
	if rr.stdout != "" {
		t.Fatalf("expected empty stdout on JSON error, got:\n%s", rr.stdout)
	}
	var env struct {
		SchemaVersion int         `json:"schema_version"`
		Error         *core.Error `json:"error"`
	}
	if err := json.Unmarshal([]byte(rr.stderr), &env); err != nil {
		t.Fatalf("stderr is not valid JSON error: %v\nstderr:\n%s", err, rr.stderr)
	}
	if env.SchemaVersion != core.SchemaVersion {
		t.Fatalf("error schema_version = %d, want %d", env.SchemaVersion, core.SchemaVersion)
	}
	if env.Error == nil {
		t.Fatalf("missing error object in JSON envelope:\n%s", rr.stderr)
	}
	return env.Error
}

func extractCursorFromCatchupText(t *testing.T, out string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if cur, ok := strings.CutPrefix(line, "Cursor: "); ok {
			return strings.TrimSpace(cur)
		}
	}
	t.Fatalf("Cursor line not found in catchup text output:\n%s", out)
	return ""
}

func TestHelpAndZeroFSSideEffects(t *testing.T) {
	allCommands := []string{
		"post", "reply", "revise", "show", "thread", "brief", "search", "posts", "reviews",
		"catchup", "ack", "ask", "claim", "respond", "implement", "verify",
		"resolve", "reopen", "track", "projects", "ui", "serve", "connect",
		"backup", "restore", "export", "doctor", "help",
	}

	topCases := []struct {
		name string
		args []string
	}{
		{name: "no args", args: nil},
		{name: "long help", args: []string{"--help"}},
		{name: "short help", args: []string{"-h"}},
		{name: "help command", args: []string{"help"}},
		{name: "help with project flag", args: []string{"--project", "atlas", "--help"}},
	}

	for _, tc := range topCases {
		t.Run("top/"+tc.name, func(t *testing.T) {
			env := newCLIEnv(t)
			rr := env.run(tc.args...)
			if rr.code != 0 {
				t.Fatalf("code = %d, want 0; stderr=%q", rr.code, rr.stderr)
			}
			if rr.stderr != "" {
				t.Fatalf("expected empty stderr, got %q", rr.stderr)
			}
			if rr.stdout == "" {
				t.Fatal("expected non-empty top-level help output")
			}
			lines := strings.Split(strings.TrimSuffix(rr.stdout, "\n"), "\n")
			if len(lines) > 35 {
				t.Fatalf("top-level help has %d lines, want <= 35", len(lines))
			}
			if !strings.Contains(rr.stdout, "esperanto [--project NAME] COMMAND") {
				t.Fatalf("top-level help missing usage header:\n%s", rr.stdout)
			}
			env.assertHomeUntouched()
		})
	}

	for _, cmd := range allCommands {
		invocations := []struct {
			label string
			args  []string
		}{
			{label: "cmd --help", args: []string{cmd, "--help"}},
			{label: "cmd -h", args: []string{cmd, "-h"}},
			{label: "--help cmd", args: []string{"--help", cmd}},
			{label: "help cmd", args: []string{"help", cmd}},
		}
		for _, inv := range invocations {
			t.Run(cmd+"/"+inv.label, func(t *testing.T) {
				env := newCLIEnv(t)
				rr := env.run(inv.args...)
				if rr.code != 0 {
					t.Fatalf("args %v exited %d, want 0; stderr=%q", inv.args, rr.code, rr.stderr)
				}
				if rr.stderr != "" {
					t.Fatalf("args %v wrote unexpected stderr: %q", inv.args, rr.stderr)
				}
				if !strings.Contains(rr.stdout, "Usage:") {
					t.Fatalf("args %v stdout missing Usage:\n%s", inv.args, rr.stdout)
				}
				if !strings.Contains(rr.stdout, "Example:") {
					t.Fatalf("args %v stdout missing Example:\n%s", inv.args, rr.stdout)
				}
				env.assertHomeUntouched()
			})
		}
	}
}

func TestFlagParsingAndEdgeCases(t *testing.T) {
	t.Run("global flags before and after subcommand and interspersed flags", func(t *testing.T) {
		env := newCLIEnv(t)

		// Global flags before subcommand (--project, --as, --json).
		p1 := env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "post", "--track", "search", "First post for parsing")
		if p1.Post == nil || p1.Post.ID != "P0001" || p1.Post.Author != "human" {
			t.Fatalf("unexpected P0001: %+v", p1.Post)
		}

		// Short -p before and after subcommand, plus = form.
		b1 := env.mustRunJSON("-p", "atlas", "brief", "--json")
		if b1.Project.Name != "atlas" || len(b1.Posts) != 1 {
			t.Fatalf("unexpected brief with -p before cmd: %+v", b1)
		}
		b2 := env.mustRunJSON("brief", "--project", "atlas", "--json")
		if b2.Project.Name != "atlas" || len(b2.Posts) != 1 {
			t.Fatalf("unexpected brief with --project after cmd: %+v", b2)
		}
		b3 := env.mustRunJSON("brief", "-p=atlas", "--json=true")
		if b3.Project.Name != "atlas" {
			t.Fatalf("unexpected brief with -p=atlas: %+v", b3)
		}
		textBrief := env.mustRunText("--project=atlas", "brief", "--json=false")
		if !strings.Contains(textBrief, "Project: atlas") {
			t.Fatalf("expected text brief when --json=false, got:\n%s", textBrief)
		}

		// Interspersed flags after positional args.
		p2 := env.mustRunJSON("reply", "P0001", "Second post", "--project", "atlas", "--relation", "supports", "--as", "codex", "--json")
		if p2.Post == nil || p2.Post.ID != "P0002" || p2.Post.ParentID != "P0001" || p2.Post.Relation != core.RelSupports {
			t.Fatalf("unexpected reply P0002: %+v", p2.Post)
		}

		th := env.mustRunJSON("thread", "P0001", "--json", "--project", "atlas")
		if th.Post == nil || th.Post.ID != "P0001" || len(th.Posts) != 1 {
			t.Fatalf("unexpected thread result: post=%+v related=%d", th.Post, len(th.Posts))
		}

		askRes := env.mustRunJSON("ask", "P0002", "--to", "codex", "请核对英文缩写", "--project", "atlas", "--as", "human", "--json")
		if askRes.Item == nil || askRes.Item.ID != "I001" || askRes.Item.Recipient != "codex" || askRes.Item.Body != "请核对英文缩写" {
			t.Fatalf("unexpected ask result: %+v", askRes.Item)
		}

		// Bare "-" as stdin sentinel alongside flags before and after.
		p3 := env.mustRunJSONStdin("来自标准输入的正文\n第二行", "post", "--track", "search", "-", "--project", "atlas", "--as", "human", "--json")
		if p3.Post == nil || p3.Post.Body != "来自标准输入的正文\n第二行" {
			t.Fatalf("unexpected stdin post: %+v", p3.Post)
		}

		// End-of-flags delimiter "--".
		p4 := env.mustRunJSON("--project", "atlas", "--json", "post", "--", "--literal-flag-text")
		if p4.Post == nil || p4.Post.Body != "--literal-flag-text" {
			t.Fatalf("expected literal body '--literal-flag-text', got %+v", p4.Post)
		}

		// "--json" after "--" must be treated as literal body, NOT JSON mode.
		outText := env.mustRunText("--project", "atlas", "post", "--", "--json")
		if strings.HasPrefix(strings.TrimSpace(outText), "{") {
			t.Fatalf("expected text output when --json follows --, got:\n%s", outText)
		}
		if !strings.Contains(outText, "P0005") {
			t.Fatalf("expected P0005 in text output, got:\n%s", outText)
		}
		showP5 := env.mustRunJSON("--project", "atlas", "show", "P0005", "--json")
		if showP5.Post == nil || showP5.Post.Body != "--json" {
			t.Fatalf("expected P0005 body '--json', got %+v", showP5.Post)
		}

		// "--" before subcommand also stops flag parsing for remaining args.
		p6 := env.mustRunJSON("--project", "atlas", "--json", "--", "post", "--after-double-dash")
		if p6.Post == nil || p6.Post.Body != "--after-double-dash" {
			t.Fatalf("expected P0006 body '--after-double-dash', got %+v", p6.Post)
		}
	})

	t.Run("repeatable ref cites supports challenges flags", func(t *testing.T) {
		env := newCLIEnv(t)
		env.mustRunJSON("--project", "atlas", "post", "Base A", "--json")
		env.mustRunJSON("--project", "atlas", "post", "Base B", "--json")
		env.mustRunJSON("--project", "atlas", "post", "Base C", "--json")
		env.mustRunJSON("--project", "atlas", "post", "Base D", "--json")

		res := env.mustRunJSON(
			"--project", "atlas", "--json", "post",
			"--ref", "docs/spec.md",
			"--ref", "commit:abc1234",
			"--cites", "P0001",
			"--cites", "P0002",
			"--supports", "P0003",
			"--challenges", "P0004",
			"Linked post with repeatable flags",
		)
		if res.Post == nil {
			t.Fatal("expected post in result")
		}
		wantRefs := []string{"docs/spec.md", "commit:abc1234"}
		if !reflect.DeepEqual(res.Post.Refs, wantRefs) {
			t.Fatalf("Refs = %v, want %v", res.Post.Refs, wantRefs)
		}
		gotEdges := make(map[string]bool)
		for _, r := range res.Relations {
			gotEdges[r.Kind+"->"+r.ToID] = true
		}
		for _, want := range []string{"cites->P0001", "cites->P0002", "supports->P0003", "challenges->P0004"} {
			if !gotEdges[want] {
				t.Fatalf("missing expected relation %q in %+v", want, res.Relations)
			}
		}
	})

	t.Run("explicit empty project does not fall back to ESPERANTO_PROJECT", func(t *testing.T) {
		for _, args := range [][]string{
			{"--project", "", "brief"},
			{"--project=", "brief"},
			{"-p", "", "brief"},
			{"brief", "--project", "", "--json"},
			{"--project", "", "post", "should not create"},
		} {
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				env := newCLIEnv(t)
				env.env["ESPERANTO_PROJECT"] = "atlas"
				rr := env.run(args...)
				if rr.code != 2 {
					t.Fatalf("args %v exited %d, want 2; stdout=%q stderr=%q", args, rr.code, rr.stdout, rr.stderr)
				}
				if rr.stdout != "" {
					t.Fatalf("expected empty stdout, got %q", rr.stdout)
				}
				if strings.Contains(strings.Join(args, " "), "--json") {
					ce := decodeJSONError(t, rr)
					if ce.Code != core.ErrInvalid {
						t.Fatalf("error code = %q, want %q", ce.Code, core.ErrInvalid)
					}
				} else if !strings.Contains(rr.stderr, "error [invalid]:") {
					t.Fatalf("expected invalid error on stderr, got %q", rr.stderr)
				}
				env.assertHomeUntouched()
			})
		}
	})

	t.Run("invalid flags and bad argument shapes exit 2", func(t *testing.T) {
		cases := []struct {
			name string
			args []string
		}{
			{name: "unknown flag before cmd", args: []string{"--bogus", "brief"}},
			{name: "command flag before subcommand", args: []string{"--track", "search", "post", "hi"}},
			{name: "unknown flag after cmd", args: []string{"--project", "atlas", "brief", "--bogus"}},
			{name: "unknown short flag", args: []string{"-z", "brief"}},
			{name: "bare dash as command", args: []string{"-"}},
			{name: "unknown command", args: []string{"boguscmd"}},
			{name: "missing command with flags only", args: []string{"--project", "atlas"}},
			{name: "malformed empty long flag", args: []string{"--=value", "brief"}},
			{name: "malformed empty short flag", args: []string{"-=value", "brief"}},
			{name: "missing value for string flag before cmd", args: []string{"--project"}},
			{name: "missing value for int flag", args: []string{"--project", "atlas", "search", "q", "--limit"}},
			{name: "duplicate project before cmd", args: []string{"--project", "atlas", "--project", "beta", "brief"}},
			{name: "duplicate project across cmd", args: []string{"--project", "atlas", "brief", "--project", "beta"}},
			{name: "duplicate track", args: []string{"--project", "atlas", "post", "--track", "a", "--track", "b", "hi"}},
			{name: "duplicate limit", args: []string{"--project", "atlas", "search", "--limit", "5", "--limit", "10", "q"}},
			{name: "duplicate json", args: []string{"--json", "--json", "projects"}},
			{name: "negative search limit", args: []string{"--project", "atlas", "search", "--limit", "-1", "q"}},
			{name: "negative search offset", args: []string{"--project", "atlas", "search", "--offset", "-1", "q"}},
			{name: "negative thread depth", args: []string{"--project", "atlas", "thread", "P0001", "--depth", "-1"}},
			{name: "negative thread limit", args: []string{"--project", "atlas", "thread", "P0001", "--limit", "-1"}},
			{name: "negative catchup max-bytes", args: []string{"--project", "atlas", "catchup", "--max-bytes", "-1"}},
			{name: "negative expected-version", args: []string{"--project", "atlas", "claim", "I001", "--expected-version", "-1"}},
			{name: "non-int limit", args: []string{"--project", "atlas", "search", "--limit", "abc", "q"}},
			{name: "invalid bool json", args: []string{"--json=maybe", "projects"}},
			{name: "invalid project traversal", args: []string{"--project", "../evil", "brief"}},
			{name: "invalid project triple slash", args: []string{"--project", "a/b/c", "brief"}},
			{name: "invalid windows reserved project", args: []string{"--project", "CON", "brief"}},
			{name: "post missing text", args: []string{"--project", "atlas", "post"}},
			{name: "post too many positionals", args: []string{"--project", "atlas", "post", "a", "b"}},
			{name: "reply missing text", args: []string{"--project", "atlas", "reply", "P0001"}},
			{name: "revise missing text", args: []string{"--project", "atlas", "revise", "P0001"}},
			{name: "show missing id", args: []string{"--project", "atlas", "show"}},
			{name: "thread missing id", args: []string{"--project", "atlas", "thread"}},
			{name: "brief extra positional", args: []string{"--project", "atlas", "brief", "extra"}},
			{name: "search missing query", args: []string{"--project", "atlas", "search"}},
			{name: "search multiple words unquoted", args: []string{"--project", "atlas", "search", "foo", "bar"}},
			{name: "catchup extra positional", args: []string{"--project", "atlas", "catchup", "extra"}},
			{name: "ack missing cursor", args: []string{"--project", "atlas", "ack"}},
			{name: "ack both positional and flag cursor", args: []string{"--project", "atlas", "ack", "cur1", "--cursor", "cur2"}},
			{name: "ask missing body", args: []string{"--project", "atlas", "ask", "P0001"}},
			{name: "claim missing id", args: []string{"--project", "atlas", "claim"}},
			{name: "claim release and to", args: []string{"--project", "atlas", "claim", "I001", "--release", "--to", "codex"}},
			{name: "respond missing post and note", args: []string{"--project", "atlas", "respond", "I001"}},
			{name: "respond positional and note flag", args: []string{"--project", "atlas", "respond", "I001", "note1", "--note", "note2"}},
			{name: "implement missing id", args: []string{"--project", "atlas", "implement"}},
			{name: "verify missing id", args: []string{"--project", "atlas", "verify"}},
			{name: "resolve missing id", args: []string{"--project", "atlas", "resolve"}},
			{name: "reopen missing id", args: []string{"--project", "atlas", "reopen"}},
			{name: "track list with set flags", args: []string{"--project", "atlas", "track", "list", "--headline", "x"}},
			{name: "track set missing name", args: []string{"--project", "atlas", "track", "set"}},
			{name: "track unknown subcommand", args: []string{"--project", "atlas", "track", "delete"}},
			{name: "help too many args", args: []string{"help", "post", "reply"}},
			{name: "help unknown command", args: []string{"help", "unknowncmd"}},
			{name: "projects extra arg", args: []string{"projects", "extra"}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := newCLIEnv(t)
				rr := env.run(tc.args...)
				if rr.code != 2 {
					t.Fatalf("args %v exited %d, want 2\nstdout:\n%s\nstderr:\n%s", tc.args, rr.code, rr.stdout, rr.stderr)
				}
				if rr.stdout != "" {
					t.Fatalf("args %v wrote unexpected stdout:\n%s", tc.args, rr.stdout)
				}
				if tc.name == "duplicate json" {
					ce := decodeJSONError(t, rr)
					if ce.Code != core.ErrInvalid {
						t.Fatalf("args %v JSON error code = %q, want %q", tc.args, ce.Code, core.ErrInvalid)
					}
					env.assertHomeUntouched()
					return
				}
				if !strings.Contains(rr.stderr, "error [invalid]:") {
					t.Fatalf("args %v stderr = %q, want error [invalid]", tc.args, rr.stderr)
				}
				env.assertHomeUntouched()

				// Verify JSON error formatting as well (unless already testing bad bool --json).
				if tc.name != "invalid bool json" {
					jsonArgs := append([]string{"--json"}, tc.args...)
					jrr := env.run(jsonArgs...)
					if jrr.code != 2 {
						t.Fatalf("json args %v exited %d, want 2; stderr=%q", jsonArgs, jrr.code, jrr.stderr)
					}
					ce := decodeJSONError(t, jrr)
					if ce.Code != core.ErrInvalid {
						t.Fatalf("json args %v code = %q, want %q", jsonArgs, ce.Code, core.ErrInvalid)
					}
					env.assertHomeUntouched()
				}
			})
		}
	})
}

func TestNoAccidentalDBCreation(t *testing.T) {
	t.Run("missing project creates zero files", func(t *testing.T) {
		commands := [][]string{
			{"brief"},
			{"post", "hello"},
			{"show", "P0001"},
			{"search", "hello"},
			{"ui"},
			{"serve"},
		}
		for _, args := range commands {
			env := newCLIEnv(t)
			rr := env.run(args...)
			if rr.code != 2 {
				t.Fatalf("args %v exited %d, want 2; stderr=%q", args, rr.code, rr.stderr)
			}
			if rr.stdout != "" {
				t.Fatalf("expected empty stdout for %v, got %q", args, rr.stdout)
			}
			env.assertHomeUntouched()
		}
	})

	t.Run("non-existent local project exits 3 and creates zero files", func(t *testing.T) {
		commands := [][]string{
			{"--project", "atlas", "brief"},
			{"--project", "atlas", "show", "P0001"},
			{"--project", "atlas", "reply", "P0001", "x"},
			{"--project", "atlas", "search", "x"},
			{"--project", "atlas", "thread", "P0001"},
			{"--project", "atlas", "catchup"},
			{"--project", "atlas", "track"},
			{"--project", "atlas", "ask", "P0001", "x"},
			{"--project", "atlas", "revise", "P0001", "x"},
			{"--project", "atlas", "claim", "I001"},
			{"--project", "atlas", "respond", "I001", "x"},
			{"--project", "atlas", "implement", "I001"},
			{"--project", "atlas", "verify", "I001", "--evidence", "P0001"},
			{"--project", "atlas", "resolve", "I001", "--disposition", "ACCEPT"},
			{"--project", "atlas", "reopen", "I001"},
		}
		for _, args := range commands {
			t.Run(strings.Join(args[2:], "_"), func(t *testing.T) {
				env := newCLIEnv(t)
				rr := env.run(append(append([]string{}, args...), "--json")...)
				if rr.code != 3 {
					t.Fatalf("args %v exited %d, want 3; stderr=%q", args, rr.code, rr.stderr)
				}
				ce := decodeJSONError(t, rr)
				if ce.Code != core.ErrNotFound {
					t.Fatalf("args %v error code = %q, want %q", args, ce.Code, core.ErrNotFound)
				}
				env.assertHomeUntouched()
			})
		}
	})

	t.Run("invalid initial post kind exits 2 without creating project dir or db", func(t *testing.T) {
		env := newCLIEnv(t)
		rr := env.run("--project", "atlas", "post", "--kind", "bogus", "hello", "--json")
		if rr.code != 2 {
			t.Fatalf("exited %d, want 2; stdout=%q stderr=%q", rr.code, rr.stdout, rr.stderr)
		}
		ce := decodeJSONError(t, rr)
		if ce.Code != core.ErrInvalid {
			t.Fatalf("error code = %q, want %q", ce.Code, core.ErrInvalid)
		}
		projDir := filepath.Join(env.home, "projects", "atlas")
		if _, err := os.Stat(projDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected project dir %q not to exist, stat err=%v", projDir, err)
		}
		dbPath := filepath.Join(projDir, "board.db")
		if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected db %q not to exist, stat err=%v", dbPath, err)
		}
		env.assertHomeUntouched()
	})

	t.Run("post with cites/supports/challenges on missing project exits 3 without creating project dir or db", func(t *testing.T) {
		cases := []struct {
			name string
			flag string
			id   string
		}{
			{name: "cites", flag: "--cites", id: "P9999"},
			{name: "supports", flag: "--supports", id: "P0001"},
			{name: "challenges", flag: "--challenges", id: "P0001"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := newCLIEnv(t)
				rr := env.run("--project", "atlas", "post", tc.flag, tc.id, "hello", "--json")
				if rr.code != 3 {
					t.Fatalf("exited %d, want 3; stdout=%q stderr=%q", rr.code, rr.stdout, rr.stderr)
				}
				ce := decodeJSONError(t, rr)
				if ce.Code != core.ErrNotFound {
					t.Fatalf("error code = %q, want %q", ce.Code, core.ErrNotFound)
				}
				env.assertHomeUntouched()
			})
		}
	})

	t.Run("empty post exits 2 and creates zero files", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			stdin string
			args  []string
		}{
			{name: "empty literal", args: []string{"--project", "atlas", "post", "", "--json"}},
			{name: "empty literal with cites", args: []string{"--project", "atlas", "post", "--cites", "P0001", "", "--json"}},
			{name: "whitespace literal", args: []string{"--project", "atlas", "post", "  \n\t  ", "--json"}},
			{name: "empty stdin", stdin: "", args: []string{"--project", "atlas", "post", "-", "--json"}},
			{name: "whitespace stdin", stdin: " \n\t ", args: []string{"--project", "atlas", "post", "-", "--json"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := newCLIEnv(t)
				rr := env.runWithStdin(tc.stdin, tc.args...)
				if rr.code != 2 {
					t.Fatalf("exited %d, want 2; stderr=%q", rr.code, rr.stderr)
				}
				ce := decodeJSONError(t, rr)
				if ce.Code != core.ErrInvalid {
					t.Fatalf("error code = %q, want %q", ce.Code, core.ErrInvalid)
				}
				env.assertHomeUntouched()
			})
		}
	})

	t.Run("invalid UTF-8 identity exits 2 without creating local db", func(t *testing.T) {
		env := newCLIEnv(t)
		app := NewApp(AppOptions{
			Backend: sqlite.Backend{},
			Config:  fileconfig.Provider{Getenv: func(key string) string { return env.env[key] }},
		})
		ctx := core.WithIdentity(context.Background(), "\xff\xfe")
		_, err := app.executeOp(ctx, config.ProjectRef{Name: "atlas"}, core.Request{
			Op:   core.OpPost,
			Body: "hello",
		}, true, true)
		if err == nil {
			t.Fatal("expected error for invalid UTF-8 identity, got nil")
		}
		var ce *core.Error
		if !errors.As(err, &ce) || ce.Code != core.ErrInvalid {
			t.Fatalf("err = %v, want *core.Error with code %q", err, core.ErrInvalid)
		}
		if !strings.Contains(ce.Message, "identity must be valid UTF-8") {
			t.Fatalf("error message = %q, want substring %q", ce.Message, "identity must be valid UTF-8")
		}
		if got := exitCodeForError(err); got != 2 {
			t.Fatalf("exitCodeForError = %d, want 2", got)
		}
		env.assertHomeUntouched()
	})

	t.Run("remote project lab/atlas exits 6 and creates zero local atlas dir or DB", func(t *testing.T) {
		for _, args := range [][]string{
			{"--project", "lab/atlas", "brief"},
			{"--project", "lab/atlas", "brief", "--json"},
			{"--project", "lab/atlas", "post", "remote write attempt"},
			{"--project", "lab/atlas", "post", "remote write attempt", "--json"},
		} {
			t.Run(strings.Join(args, "_"), func(t *testing.T) {
				env := newCLIEnv(t)
				rr := env.run(args...)
				if rr.code != 6 {
					t.Fatalf("args %v exited %d, want 6; stdout=%q stderr=%q", args, rr.code, rr.stdout, rr.stderr)
				}
				if strings.Contains(strings.Join(args, " "), "--json") {
					ce := decodeJSONError(t, rr)
					if ce.Code != core.ErrUnavailable {
						t.Fatalf("error code = %q, want %q", ce.Code, core.ErrUnavailable)
					}
				} else if rr.stdout != "" || !strings.Contains(rr.stderr, "error [unavailable]:") {
					t.Fatalf("unexpected text output: stdout=%q stderr=%q", rr.stdout, rr.stderr)
				}
				env.assertHomeUntouched()
			})
		}

		// Even when another local project exists, remote lab/atlas must not create projects/atlas.
		env := newCLIEnv(t)
		env.mustRunJSON("--project", "other", "post", "local seed", "--json")
		rr := env.run("--project", "lab/atlas", "post", "must not touch local atlas", "--json")
		if rr.code != 6 {
			t.Fatalf("code = %d, want 6; stderr=%q", rr.code, rr.stderr)
		}
		ce := decodeJSONError(t, rr)
		if ce.Code != core.ErrUnavailable {
			t.Fatalf("error code = %q, want %q", ce.Code, core.ErrUnavailable)
		}
		atlasDir := filepath.Join(env.home, "projects", "atlas")
		if _, err := os.Stat(atlasDir); !os.IsNotExist(err) {
			t.Fatalf("remote lab/atlas created local directory %q (stat err=%v)", atlasDir, err)
		}
	})
}

func TestStdinMultilineAndBounds(t *testing.T) {
	t.Run("multiline chinese and markdown via stdin across commands", func(t *testing.T) {
		env := newCLIEnv(t)

		postBody := "# 检索方案设计\n\n支持两字中文“对空”与 `Fill` 检索：\n- 保留 `<tag>` 与 `a & b`\n- 代码块：\n```go\nfmt.Println(\"对空\")\n```\n"
		p1 := env.mustRunJSONStdin(postBody, "--project", "atlas", "--as", "human", "--json", "post", "--track", "search", "-")
		if p1.Post == nil || p1.Post.ID != "P0001" || p1.Post.Body != postBody {
			t.Fatalf("post - body mismatch:\ngot:  %q\nwant: %q", p1.Post.Body, postBody)
		}

		replyBody := "复现记录：\n1. 查询 `对空` 命中\n2. 边界 `<empty> & nil`\n"
		p2 := env.mustRunJSONStdin(replyBody, "--project", "atlas", "--as", "codex", "--json", "reply", "P0001", "-")
		if p2.Post == nil || p2.Post.ID != "P0002" || p2.Post.Body != replyBody {
			t.Fatalf("reply - body mismatch:\ngot:  %q\nwant: %q", p2.Post.Body, replyBody)
		}

		reviseBody := "# 检索方案设计 v2\n\n补充英文缩写策略 & `<strict>` 模式。\n"
		p3 := env.mustRunJSONStdin(reviseBody, "--project", "atlas", "--as", "human", "--json", "revise", "P0001", "-")
		if p3.Post == nil || p3.Post.ID != "P0003" || p3.Post.Body != reviseBody || p3.Post.Supersedes != "P0001" {
			t.Fatalf("revise - mismatch: %+v", p3.Post)
		}

		askBody := "请核对以下两点：\n- `Fill` 大小写匹配\n- 中文 `对空` 性能\n"
		i1 := env.mustRunJSONStdin(askBody, "--project", "atlas", "--as", "human", "--json", "ask", "P0003", "--to", "codex", "-")
		if i1.Item == nil || i1.Item.ID != "I001" || i1.Item.Body != askBody {
			t.Fatalf("ask - body mismatch:\ngot:  %q\nwant: %q", i1.Item.Body, askBody)
		}

		respPosNote := "第一行结论\n- 通过 `Fill` 测试\n- 保留 `<ok> & true`"
		r1 := env.mustRunJSONStdin(respPosNote+"\n", "--project", "atlas", "--as", "codex", "--json", "respond", "I001", "-")
		if r1.Item == nil || r1.Item.Status != core.StatusResponded || r1.Item.Note != respPosNote {
			t.Fatalf("respond I001 - mismatch: %+v", r1.Item)
		}

		i2 := env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "ask", "P0003", "--to", "codex", "Second ask")
		if i2.Item == nil || i2.Item.ID != "I002" {
			t.Fatalf("expected I002, got %+v", i2.Item)
		}

		respFlagNote := "通过 --note - 提交的多行说明\n第二行 `对空`"
		r2 := env.mustRunJSONStdin(respFlagNote, "--project", "atlas", "--as", "codex", "--json", "respond", "I002", "--note", "-")
		if r2.Item == nil || r2.Item.Status != core.StatusResponded || r2.Item.Note != respFlagNote {
			t.Fatalf("respond I002 --note - mismatch: %+v", r2.Item)
		}
	})

	t.Run("exact 256 KiB stdin succeeds", func(t *testing.T) {
		env := newCLIEnv(t)
		exact := strings.Repeat("a", maxStdinBytes)
		res := env.mustRunJSONStdin(exact, "--project", "atlas", "--json", "post", "-")
		if res.Post == nil || len(res.Post.Body) != maxStdinBytes {
			t.Fatalf("expected body len %d, got %d", maxStdinBytes, len(res.Post.Body))
		}
	})

	t.Run("oversized stdin exits 2 too_large and creates zero files", func(t *testing.T) {
		env := newCLIEnv(t)
		oversized := strings.Repeat("x", maxStdinBytes+1)

		rr := env.runWithStdin(oversized, "--project", "atlas", "--json", "post", "-")
		if rr.code != 2 {
			t.Fatalf("code = %d, want 2; stderr=%q", rr.code, rr.stderr)
		}
		ce := decodeJSONError(t, rr)
		if ce.Code != core.ErrTooLarge {
			t.Fatalf("error code = %q, want %q", ce.Code, core.ErrTooLarge)
		}
		env.assertHomeUntouched()

		// Text mode too.
		rrText := env.runWithStdin(oversized, "--project", "atlas", "post", "-")
		if rrText.code != 2 || rrText.stdout != "" || !strings.Contains(rrText.stderr, "error [too_large]:") {
			t.Fatalf("unexpected text error: code=%d stdout=%q stderr=%q", rrText.code, rrText.stdout, rrText.stderr)
		}
		env.assertHomeUntouched()

		// Oversized stdin on respond --note -.
		env.mustRunJSON("--project", "atlas", "--json", "post", "Seed")
		env.mustRunJSON("--project", "atlas", "--json", "ask", "P0001", "Check")
		rrNote := env.runWithStdin(oversized, "--project", "atlas", "--json", "respond", "I001", "--note", "-")
		if rrNote.code != 2 {
			t.Fatalf("respond oversized note code = %d, want 2; stderr=%q", rrNote.code, rrNote.stderr)
		}
		ceNote := decodeJSONError(t, rrNote)
		if ceNote.Code != core.ErrTooLarge {
			t.Fatalf("respond oversized note code = %q, want %q", ceNote.Code, core.ErrTooLarge)
		}
	})
}

func TestFullAtlasHandoffForwardAndReversed(t *testing.T) {
	env := newCLIEnv(t)

	// 1. Seed initial proposal P0001 (Forward: human -> codex).
	p1Text := env.mustRunText(
		"--project", "atlas", "--as", "human",
		"post", "--kind", "proposal", "--track", "search",
		"--title", "修复两字中文对空与短英文检索",
		"--summary", "短查询走子串匹配，长查询保留 FTS5",
		"--ref", "docs/search_design.md",
		"为什么搜不到对空？旧版方案关键词：legacy-trigram-only。补充 Fill 字段检索。",
	)
	for _, want := range []string{"P0001 [search] (proposal) by human v1", "Title: 修复两字中文对空与短英文检索", "Refs: docs/search_design.md"} {
		if !strings.Contains(p1Text, want) {
			t.Fatalf("post text missing %q:\n%s", want, p1Text)
		}
	}

	// Track metadata: set and list in both text and JSON.
	trSetText := env.mustRunText(
		"--project", "atlas", "--as", "human",
		"track", "set", "search",
		"--state", "active",
		"--headline", "Fix CJK and acronym search",
		"--next", "Verify short English terms",
	)
	for _, want := range []string{"TRACK", "search", "active", "Fix CJK and acronym search", "Verify short English terms"} {
		if !strings.Contains(trSetText, want) {
			t.Fatalf("track set text missing %q:\n%s", want, trSetText)
		}
	}
	trListText := env.mustRunText("--project", "atlas", "track", "list")
	if !strings.Contains(trListText, "search") || !strings.Contains(trListText, "Fix CJK and acronym search") {
		t.Fatalf("track list text unexpected:\n%s", trListText)
	}
	trListJSON := env.mustRunJSON("--project", "atlas", "track", "--json")
	if len(trListJSON.Tracks) == 0 || trListJSON.Tracks[0].Name != "search" || trListJSON.Tracks[0].State != "active" {
		t.Fatalf("track JSON unexpected: %+v", trListJSON.Tracks)
	}

	// 2. Codex replies with a challenges relation (P0002).
	p2JSON := env.mustRunJSON(
		"--project", "atlas", "--as", "codex", "--json",
		"reply", "P0001", "--relation", "challenges", "--kind", "review",
		"--title", "短英文缩写可能误召回",
		"两字中文“对空”已复现，但英文缩写如 Fill 或 AI 子串匹配可能误召回。",
	)
	if p2JSON.Post == nil || p2JSON.Post.ID != "P0002" || p2JSON.Post.Relation != core.RelChallenges {
		t.Fatalf("unexpected P0002: %+v", p2JSON.Post)
	}

	// Verify show P0001 includes challenges backlink in both text and JSON,
	// and exact-ID search matches active P0001 before it is superseded.
	showP1Before := env.mustRunText("--project", "atlas", "show", "P0001")
	if !strings.Contains(showP1Before, "challenges <- P0002") {
		t.Fatalf("show P0001 missing challenges backlink:\n%s", showP1Before)
	}
	showP1BeforeJSON := env.mustRunJSON("--project", "atlas", "show", "P0001", "--json")
	if len(showP1BeforeJSON.Backlinks) != 1 || showP1BeforeJSON.Backlinks[0].ID != "P0002" {
		t.Fatalf("show P0001 JSON backlinks = %+v, want P0002", showP1BeforeJSON.Backlinks)
	}
	sExactP1Before := env.mustRunJSON("--project", "atlas", "search", "P0001", "--json")
	if len(sExactP1Before.Posts) == 0 || sExactP1Before.Posts[0].ID != "P0001" {
		t.Fatalf("search P0001 before revise expected P0001, got %+v", sExactP1Before.Posts)
	}

	// 3. Human asks codex (I001) on P0002.
	i1Text := env.mustRunText(
		"--project", "atlas", "--as", "human",
		"ask", "P0002", "--to", "codex", "--kind", "review",
		"--quote", "英文缩写如 Fill 或 AI 子串匹配可能误召回",
		"--anchor", "L1:L1",
		"请核对英文缩写精度并给出基准报告",
	)
	for _, want := range []string{"I001 on P0002 [search] OPEN [unverified] v1", "To: codex"} {
		if !strings.Contains(i1Text, want) {
			t.Fatalf("ask text missing %q:\n%s", want, i1Text)
		}
	}

	// 4. Codex catchup (text & JSON): must show Needs You, Cursor, and Ack hint without advancing acked_seq.
	cuText1 := env.mustRunText("--project", "atlas", "catchup", "--as", "codex", "--consumer", "codex-work")
	for _, want := range []string{"Needs You:", "I001 on P0002", "OPEN [unverified]", "Events:", "Cursor: ", "Ack: esperanto --project atlas ack --as codex --consumer codex-work --cursor "} {
		if !strings.Contains(cuText1, want) {
			t.Fatalf("catchup text missing %q:\n%s", want, cuText1)
		}
	}
	cursor1 := extractCursorFromCatchupText(t, cuText1)
	cuJSON1 := env.mustRunJSON("--project", "atlas", "catchup", "--as", "codex", "--consumer", "codex-work", "--json")
	if cuJSON1.AckedSeq != 0 || cuJSON1.Cursor != cursor1 || len(cuJSON1.NeedsYou) != 1 || cuJSON1.NeedsYou[0].ID != "I001" {
		t.Fatalf("catchup JSON unexpected: acked=%d needs_you=%+v", cuJSON1.AckedSeq, cuJSON1.NeedsYou)
	}

	// Reading catchup again does NOT advance acked_seq.
	cuJSONAgain := env.mustRunJSON("--project", "atlas", "catchup", "--as", "codex", "--consumer", "codex-work", "--json")
	if cuJSONAgain.AckedSeq != 0 || len(cuJSONAgain.Events) != len(cuJSON1.Events) {
		t.Fatalf("catchup unexpectedly advanced position: acked=%d events=%d", cuJSONAgain.AckedSeq, len(cuJSONAgain.Events))
	}

	// Negative check: acking with mismatched consumer must fail with conflict (exit 4).
	badAck := env.run("--project", "atlas", "ack", cursor1, "--as", "codex", "--consumer", "wrong-consumer", "--json")
	if badAck.code != 4 || decodeJSONError(t, badAck).Code != core.ErrConflict {
		t.Fatalf("mismatched consumer ack should exit 4 conflict, got code=%d stderr=%q", badAck.code, badAck.stderr)
	}

	// Ack using positional cursor (text mode).
	ackText := env.mustRunText("--project", "atlas", "ack", cursor1, "--as", "codex", "--consumer", "codex-work")
	if !strings.Contains(ackText, "Acked seq #") {
		t.Fatalf("ack text unexpected:\n%s", ackText)
	}
	cuAfterAck := env.mustRunJSON("--project", "atlas", "catchup", "--as", "codex", "--consumer", "codex-work", "--json")
	if cuAfterAck.AckedSeq == 0 || len(cuAfterAck.Events) != 0 {
		t.Fatalf("expected 0 new events after ack, got acked=%d events=%d", cuAfterAck.AckedSeq, len(cuAfterAck.Events))
	}

	// 5. Claim, release, and re-assign I001.
	claimJSON := env.mustRunJSON("--project", "atlas", "--as", "codex", "--json", "claim", "I001", "--expected-version", "1")
	if claimJSON.Item == nil || claimJSON.Item.Status != core.StatusClaimed || claimJSON.Item.Claimant != "codex" || claimJSON.Item.Version != 2 {
		t.Fatalf("claim JSON unexpected: %+v", claimJSON.Item)
	}
	releaseText := env.mustRunText("--project", "atlas", "--as", "codex", "claim", "I001", "--release")
	if !strings.Contains(releaseText, "OPEN [unverified] v3") {
		t.Fatalf("release text unexpected:\n%s", releaseText)
	}
	assignText := env.mustRunText("--project", "atlas", "--as", "human", "claim", "I001", "--to", "codex")
	if !strings.Contains(assignText, "CLAIMED [unverified] v4") || !strings.Contains(assignText, "Claimant: codex") {
		t.Fatalf("assign text unexpected:\n%s", assignText)
	}

	// 6. Codex posts evidence P0003 and responds to I001 -> RESPONDED [unverified].
	p3JSON := env.mustRunJSON(
		"--project", "atlas", "--as", "codex", "--json",
		"post", "--kind", "evidence", "--track", "search",
		"--cites", "P0002", "--supports", "P0001",
		"--title", "短词检索基准报告",
		"对空 与 Fill 测试集全部通过，误报率 0%。",
	)
	if p3JSON.Post == nil || p3JSON.Post.ID != "P0003" {
		t.Fatalf("unexpected P0003: %+v", p3JSON.Post)
	}

	respText := env.mustRunText("--project", "atlas", "--as", "codex", "respond", "I001", "--post", "P0003", "已提交基准报告 P0003")
	if !strings.Contains(respText, "RESPONDED [unverified]") || strings.Contains(respText, "VERIFIED") || strings.Contains(respText, "RESOLVED") {
		t.Fatalf("respond text must show RESPONDED [unverified] and neither VERIFIED nor RESOLVED:\n%s", respText)
	}

	// Show I001 right after respond: RESPONDED + [unverified].
	showI1Responded := env.mustRunText("--project", "atlas", "show", "I001")
	if !strings.Contains(showI1Responded, "RESPONDED [unverified]") || strings.Contains(showI1Responded, "VERIFIED") || strings.Contains(showI1Responded, "RESOLVED") {
		t.Fatalf("show I001 after respond unexpected:\n%s", showI1Responded)
	}

	// 7. Implement I001 -> [IMPLEMENTED], still RESPONDED [unverified].
	implText := env.mustRunText("--project", "atlas", "--as", "codex", "implement", "I001", "--evidence", "P0003", "--note", "已实现短词双轨匹配")
	if !strings.Contains(implText, "RESPONDED [unverified] [IMPLEMENTED]") || !strings.Contains(implText, "Implemented: by codex via P0003") {
		t.Fatalf("implement text unexpected:\n%s", implText)
	}

	// Negative check: verify without evidence must fail with exit 2.
	badVerify := env.run("--project", "atlas", "--as", "human", "verify", "I001", "--json")
	if badVerify.code != 2 || decodeJSONError(t, badVerify).Code != core.ErrInvalid {
		t.Fatalf("verify without evidence should exit 2 invalid, got code=%d stderr=%q", badVerify.code, badVerify.stderr)
	}

	// 8. Human verifies I001 -> RESPONDED [VERIFIED by human via P0003] [IMPLEMENTED], still NOT RESOLVED!
	verifyText := env.mustRunText("--project", "atlas", "--as", "human", "verify", "I001", "--evidence", "P0003", "--note", "抽样复核通过")
	if !strings.Contains(verifyText, "RESPONDED [VERIFIED by human via P0003] [IMPLEMENTED]") || strings.Contains(verifyText, "RESOLVED") {
		t.Fatalf("verify text must distinguish RESPONDED+VERIFIED from RESOLVED:\n%s", verifyText)
	}
	showI1Verified := env.mustRunText("--project", "atlas", "show", "I001")
	for _, want := range []string{"RESPONDED [VERIFIED by human via P0003] [IMPLEMENTED]", "Implemented: by codex via P0003", "Verified: by human via P0003", "Source Post:"} {
		if !strings.Contains(showI1Verified, want) {
			t.Fatalf("show I001 verified missing %q:\n%s", want, showI1Verified)
		}
	}
	if strings.Contains(showI1Verified, "RESOLVED") {
		t.Fatalf("verified item must not yet be RESOLVED:\n%s", showI1Verified)
	}
	showI1VerifiedJSON := env.mustRunJSON("--project", "atlas", "show", "I001", "--json")
	if showI1VerifiedJSON.Item == nil || showI1VerifiedJSON.Item.Status != core.StatusResponded || !showI1VerifiedJSON.Item.Verified || !showI1VerifiedJSON.Item.Implemented {
		t.Fatalf("show I001 JSON verified unexpected: %+v", showI1VerifiedJSON.Item)
	}

	// Negative check: resolve without disposition or invalid disposition fails exit 2.
	badResolve := env.run("--project", "atlas", "--as", "human", "resolve", "I001", "--disposition", "MAYBE", "--json")
	if badResolve.code != 2 || decodeJSONError(t, badResolve).Code != core.ErrInvalid {
		t.Fatalf("resolve with invalid disposition should exit 2, got code=%d stderr=%q", badResolve.code, badResolve.stderr)
	}

	// 9. Human resolves I001 -> RESOLVED [VERIFIED ...] [IMPLEMENTED] [ACCEPT].
	resolveText := env.mustRunText("--project", "atlas", "--as", "human", "resolve", "I001", "--disposition", "ACCEPT", "--note", "结论清晰，接受合入")
	if !strings.Contains(resolveText, "RESOLVED [VERIFIED by human via P0003] [IMPLEMENTED] [ACCEPT]") {
		t.Fatalf("resolve text unexpected:\n%s", resolveText)
	}

	// 10. Human reopens I001 (default regression) -> OPEN, needs re-verify, provenance kept, disposition cleared.
	reopenText := env.mustRunText("--project", "atlas", "--as", "human", "reopen", "I001", "--note", "补充检查混合大小写")
	for _, want := range []string{
		"OPEN [NEEDS RE-VERIFY; prev by human via P0003] [IMPLEMENTED]",
		"Previous verification (needs re-verify): by human via P0003",
	} {
		if !strings.Contains(reopenText, want) {
			t.Fatalf("reopen text missing %q:\n%s", want, reopenText)
		}
	}
	if strings.Contains(reopenText, "[VERIFIED") || strings.Contains(reopenText, "[ACCEPT]") {
		t.Fatalf("reopen text must not keep active VERIFIED or ACCEPT:\n%s", reopenText)
	}
	showI1Reopened := env.mustRunText("--project", "atlas", "show", "I001")
	for _, want := range []string{
		"OPEN [NEEDS RE-VERIFY; prev by human via P0003] [IMPLEMENTED]",
		"Previous verification (needs re-verify): by human via P0003",
	} {
		if !strings.Contains(showI1Reopened, want) {
			t.Fatalf("show I001 reopened missing %q:\n%s", want, showI1Reopened)
		}
	}
	// Re-verify, resolve, then reopen with --reason followup -> keeps VERIFIED active.
	env.mustRunText("--project", "atlas", "--as", "human", "verify", "I001", "--evidence", "P0003", "--note", "混合大小写复测通过")
	reResolveJSON := env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "resolve", "I001", "--disposition", "ACCEPT", "--note", "混合大小写复测通过")
	if reResolveJSON.Item == nil || reResolveJSON.Item.Status != core.StatusResolved || reResolveJSON.Item.Disposition != core.DispositionAccept {
		t.Fatalf("re-resolve JSON unexpected: %+v", reResolveJSON.Item)
	}
	badReopen := env.run("--project", "atlas", "--as", "human", "reopen", "I001", "--reason", "nope", "--json")
	if badReopen.code != 2 || decodeJSONError(t, badReopen).Code != core.ErrInvalid {
		t.Fatalf("reopen with invalid reason should exit 2, got code=%d stderr=%q", badReopen.code, badReopen.stderr)
	}
	followupText := env.mustRunText("--project", "atlas", "--as", "human", "reopen", "I001", "--reason", "followup", "--note", "补充讨论")
	if !strings.Contains(followupText, "OPEN [VERIFIED by human via P0003] [IMPLEMENTED]") || strings.Contains(followupText, "[ACCEPT]") {
		t.Fatalf("followup reopen text unexpected:\n%s", followupText)
	}
	reResolveJSON = env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "resolve", "I001", "--disposition", "ACCEPT", "--note", "讨论收尾")
	if reResolveJSON.Item == nil || reResolveJSON.Item.Status != core.StatusResolved || reResolveJSON.Item.Disposition != core.DispositionAccept {
		t.Fatalf("re-resolve after followup JSON unexpected: %+v", reResolveJSON.Item)
	}

	// 11. Human revises P0001 -> P0004 (v2) omitting the legacy keyword.
	revText := env.mustRunText(
		"--project", "atlas", "--as", "human",
		"revise", "P0001", "--expected-version", "1",
		"最终方案：两字中文对空走子串，英文缩写 Fill 走词边界匹配。",
	)
	if !strings.Contains(revText, "P0004 [search] (proposal) by human v2") || !strings.Contains(revText, "Supersedes: P0001") {
		t.Fatalf("revise text unexpected:\n%s", revText)
	}

	// Show old P0001: superseded banner + original verbatim text + challenges backlink.
	showP1After := env.mustRunText("--project", "atlas", "show", "P0001")
	for _, want := range []string{
		"Superseded by P0004 (current: P0004)",
		"legacy-trigram-only",
		"challenges <- P0002",
	} {
		if !strings.Contains(showP1After, want) {
			t.Fatalf("show old P0001 missing %q:\n%s", want, showP1After)
		}
	}
	showP1AfterJSON := env.mustRunJSON("--project", "atlas", "show", "P0001", "--json")
	if showP1AfterJSON.Post == nil || showP1AfterJSON.Post.SupersededBy != "P0004" || showP1AfterJSON.Post.CurrentID != "P0004" {
		t.Fatalf("show old P0001 JSON unexpected: %+v", showP1AfterJSON.Post)
	}

	// 12. Human posts a decision P0005.
	p5JSON := env.mustRunJSON(
		"--project", "atlas", "--as", "human", "--json",
		"post", "--kind", "decision", "--track", "search",
		"--cites", "P0004", "--title", "采纳双轨检索方案",
		"正式采纳 P0004 中的双轨检索策略。",
	)
	if p5JSON.Post == nil || p5JSON.Post.ID != "P0005" || p5JSON.Post.Kind != core.KindDecision {
		t.Fatalf("unexpected P0005: %+v", p5JSON.Post)
	}

	// 13. REVERSED handoff (agent codex -> human):
	// Codex posts handoff P0006 and asks human (I002).
	p6JSON := env.mustRunJSON(
		"--project", "atlas", "--as", "codex", "--json",
		"post", "--kind", "handoff", "--track", "search",
		"--title", "索引缓存 TTL 建议",
		"建议将短查询结果缓存 TTL 设为 5 分钟，等待人类拍板。",
	)
	if p6JSON.Post == nil || p6JSON.Post.ID != "P0006" {
		t.Fatalf("unexpected P0006: %+v", p6JSON.Post)
	}
	i2JSON := env.mustRunJSON(
		"--project", "atlas", "--as", "codex", "--json",
		"ask", "P0006", "--to", "human", "--kind", "question",
		"--quote", "TTL 设为 5 分钟", "--anchor", "sec-ttl",
		"请人类确认 5 分钟缓存 TTL 是否符合预期",
	)
	if i2JSON.Item == nil || i2JSON.Item.ID != "I002" || i2JSON.Item.Author != "codex" || i2JSON.Item.Recipient != "human" {
		t.Fatalf("unexpected reversed ask I002: %+v", i2JSON.Item)
	}

	// Human sees I002 in Needs You; codex sees I002 in Waiting!
	briefHumanText := env.mustRunText("--project", "atlas", "brief", "--as", "human")
	for _, want := range []string{"Project: atlas", "Tracks:", "Recent Decisions:", "P0005", "Needs You:", "I002 on P0006", "Waiting:", "Recent Posts:"} {
		if !strings.Contains(briefHumanText, want) {
			t.Fatalf("human brief text missing %q:\n%s", want, briefHumanText)
		}
	}
	briefHumanJSON := env.mustRunJSON("--project", "atlas", "brief", "--as", "human", "--json")
	if len(briefHumanJSON.NeedsYou) != 1 || briefHumanJSON.NeedsYou[0].ID != "I002" {
		t.Fatalf("expected human NeedsYou=[I002], got %+v", briefHumanJSON.NeedsYou)
	}
	if len(briefHumanJSON.RecentDecisions) != 2 || briefHumanJSON.RecentDecisions[0].ID != "P0005" || briefHumanJSON.RecentDecisions[1].ID != "P0004" {
		t.Fatalf("expected RecentDecisions=[P0005, P0004] (excluding superseded P0001), got %+v", briefHumanJSON.RecentDecisions)
	}
	// Verify brief --history surfaces superseded P0001 while default brief excludes it.
	for _, p := range briefHumanJSON.Posts {
		if p.ID == "P0001" {
			t.Fatalf("default brief unexpectedly included superseded P0001")
		}
	}
	briefHistJSON := env.mustRunJSON("--project", "atlas", "brief", "--track", "search", "--history", "--json")
	foundSuperseded := false
	for _, p := range briefHistJSON.Posts {
		if p.ID == "P0001" {
			foundSuperseded = true
			break
		}
	}
	if !foundSuperseded {
		t.Fatalf("brief --history missing superseded P0001: %+v", briefHistJSON.Posts)
	}
	briefCodexJSON := env.mustRunJSON("--project", "atlas", "brief", "--as", "codex", "--json")
	if len(briefCodexJSON.Waiting) != 1 || briefCodexJSON.Waiting[0].ID != "I002" {
		t.Fatalf("expected codex Waiting=[I002], got %+v", briefCodexJSON.Waiting)
	}

	// Human catches up, replies P0007, claims/responds/verifies/resolves I002, and acks with --cursor.
	humanCU := env.mustRunJSON("--project", "atlas", "catchup", "--as", "human", "--consumer", "human-inbox", "--json")
	if len(humanCU.NeedsYou) != 1 || humanCU.NeedsYou[0].ID != "I002" {
		t.Fatalf("human catchup NeedsYou = %+v, want I002", humanCU.NeedsYou)
	}
	p7JSON := env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "reply", "P0006", "同意 5 分钟 TTL，并增加手动刷新入口。")
	if p7JSON.Post == nil || p7JSON.Post.ID != "P0007" {
		t.Fatalf("unexpected P0007: %+v", p7JSON.Post)
	}
	env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "claim", "I002")
	env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "respond", "I002", "--post", "P0007", "已确认 TTL")
	env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "verify", "I002", "--post", "P0007", "--note", "评审通过")
	env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "resolve", "I002", "--disposition", "ACCEPT", "--note", "完成拍板")
	ackHumanJSON := env.mustRunJSON("--project", "atlas", "ack", "--cursor", humanCU.Cursor, "--as", "human", "--consumer", "human-inbox", "--json")
	if ackHumanJSON.AckedSeq == 0 || ackHumanJSON.Generation == "" {
		t.Fatalf("human ack JSON unexpected: %+v", ackHumanJSON)
	}

	// Codex catches up and sees I002 resolved event and 0 pending items.
	codexCU2 := env.mustRunJSON("--project", "atlas", "catchup", "--as", "codex", "--consumer", "codex-work", "--limit", "50", "--json")
	if codexCU2.Pending != 0 || len(codexCU2.Waiting) != 0 || len(codexCU2.NeedsYou) != 0 {
		t.Fatalf("expected 0 pending items after reversed handoff resolution: pending=%d waiting=%d needs=%d", codexCU2.Pending, len(codexCU2.Waiting), len(codexCU2.NeedsYou))
	}
	foundResolveI2 := false
	for _, ev := range codexCU2.Events {
		if ev.Op == core.OpResolve && ev.Target == "I002" {
			foundResolveI2 = true
			break
		}
	}
	if !foundResolveI2 {
		t.Fatalf("codex catchup missing resolve event for I002: %+v", codexCU2.Events)
	}

	// 14. Search coverage: 2-char CJK "对空", ASCII "Fill", exact ID "P0001", and --history.
	sCJKText := env.mustRunText("--project", "atlas", "search", "对空")
	if !strings.Contains(sCJKText, "Search:") || !strings.Contains(sCJKText, "P0004") {
		t.Fatalf("search 对空 text unexpected:\n%s", sCJKText)
	}
	sCJKJSON := env.mustRunJSON("--project", "atlas", "search", "对空", "--json")
	if sCJKJSON.Total == 0 {
		t.Fatal("search 对空 JSON returned 0 matches")
	}

	sFillJSON := env.mustRunJSON("--project", "atlas", "search", "Fill", "--json")
	if sFillJSON.Total == 0 {
		t.Fatal("search Fill JSON returned 0 matches")
	}
	sFillLowerJSON := env.mustRunJSON("--project", "atlas", "search", "fill", "--json")
	if sFillLowerJSON.Total == 0 {
		t.Fatal("case-insensitive search fill returned 0 matches")
	}

	sExactActive := env.mustRunJSON("--project", "atlas", "search", "P0002", "--json")
	if len(sExactActive.Posts) == 0 || sExactActive.Posts[0].ID != "P0002" {
		t.Fatalf("search P0002 expected P0002 first, got %+v", sExactActive.Posts)
	}
	// Superseded P0001 is excluded by default, and ranked first with --history.
	sExactSupersededNoHist := env.mustRunJSON("--project", "atlas", "search", "P0001", "--json")
	if sExactSupersededNoHist.Total != 0 {
		t.Fatalf("search superseded P0001 without --history expected 0, got %+v", sExactSupersededNoHist.Posts)
	}
	sExactSupersededHist := env.mustRunJSON("--project", "atlas", "search", "P0001", "--history", "--json")
	if len(sExactSupersededHist.Posts) == 0 || sExactSupersededHist.Posts[0].ID != "P0001" {
		t.Fatalf("search P0001 --history expected P0001 first, got %+v", sExactSupersededHist.Posts)
	}

	// Search pagination with --limit and --offset.
	sPageText := env.mustRunText("--project", "atlas", "search", "对空", "--limit", "1", "--offset", "0")
	if !strings.Contains(sPageText, "More matches available") {
		t.Fatalf("expected pagination notice in search text:\n%s", sPageText)
	}
	sPageJSON := env.mustRunJSON("--project", "atlas", "search", "对空", "--limit", "1", "--offset", "1", "--json")
	if len(sPageJSON.Posts) != 1 || sPageJSON.Total < 2 {
		t.Fatalf("search pagination JSON unexpected: total=%d posts=%d", sPageJSON.Total, len(sPageJSON.Posts))
	}

	// Superseded-only keyword is hidden without --history, visible with --history.
	sNoHist := env.mustRunJSON("--project", "atlas", "search", "legacy-trigram-only", "--json")
	if sNoHist.Total != 0 {
		t.Fatalf("expected 0 matches without --history, got %d", sNoHist.Total)
	}
	sHistText := env.mustRunText("--project", "atlas", "search", "legacy-trigram-only", "--history")
	if !strings.Contains(sHistText, "P0001") || !strings.Contains(sHistText, "[superseded by P0004, current: P0004]") {
		t.Fatalf("search --history text unexpected:\n%s", sHistText)
	}
	sHistJSON := env.mustRunJSON("--project", "atlas", "search", "legacy-trigram-only", "--history", "--json")
	if sHistJSON.Total != 1 || len(sHistJSON.Posts) != 1 || sHistJSON.Posts[0].ID != "P0001" {
		t.Fatalf("search --history JSON unexpected: %+v", sHistJSON)
	}

	// 15. Thread (both text and JSON, including limit truncation and --history).
	thTruncText := env.mustRunText("--project", "atlas", "thread", "P0001", "--depth", "2", "--limit", "1", "--history")
	for _, want := range []string{"Target: P0001", "Superseded by P0004 (current: P0004)", "Related Posts:", "Notice: showing 1 of"} {
		if !strings.Contains(thTruncText, want) {
			t.Fatalf("thread text missing %q:\n%s", want, thTruncText)
		}
	}
	thFullJSON := env.mustRunJSON("--project", "atlas", "thread", "P0001", "--depth", "2", "--limit", "20", "--history", "--json")
	if thFullJSON.Post == nil || thFullJSON.Post.ID != "P0001" || len(thFullJSON.Posts) < 2 {
		t.Fatalf("thread JSON unexpected: post=%+v related=%d", thFullJSON.Post, len(thFullJSON.Posts))
	}

	// 16. Catchup with tight --max-bytes budget triggers clean truncation warning.
	cuTrimText := env.mustRunText("--project", "atlas", "catchup", "--as", "human", "--consumer", "fresh-budget", "--max-bytes", "350")
	if !strings.Contains(cuTrimText, "Warning: catchup output truncated") || !strings.Contains(cuTrimText, "Cursor: ") {
		t.Fatalf("expected catchup truncation warning and cursor:\n%s", cuTrimText)
	}
	cuTrimJSON := env.mustRunJSON("--project", "atlas", "catchup", "--as", "human", "--consumer", "fresh-budget", "--max-bytes", "350", "--json")
	if !cuTrimJSON.Truncated || cuTrimJSON.Cursor == "" {
		t.Fatalf("expected truncated=true and non-empty cursor, got truncated=%v cursor=%q", cuTrimJSON.Truncated, cuTrimJSON.Cursor)
	}

	// 17. Projects listing: local projects + pre-seeded config.json with fake secret token that MUST NEVER leak.
	env.mustRunJSON("--project", "beta", "--json", "post", "Second project seed")
	const secretToken = "secret-do-not-print"
	paths := config.Paths{Home: env.home}
	if err := fileconfig.SaveConfig(fileconfig.ConfigFile(paths.Home), fileconfig.Config{
		Version: fileconfig.ConfigVersion,
		Servers: map[string]config.ServerConfig{
			"lab": {
				Name:  "lab",
				URL:   "https://lab.example.test",
				Token: secretToken,
			},
			"staging": {
				Name:  "staging",
				URL:   "https://staging.example.test",
				Token: secretToken,
			},
		},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	projText := env.mustRunText("projects")
	for _, want := range []string{"Local projects:", "atlas", "beta", "Configured servers:", "lab", "https://lab.example.test", "staging", "https://staging.example.test"} {
		if !strings.Contains(projText, want) {
			t.Fatalf("projects text missing %q:\n%s", want, projText)
		}
	}
	if strings.Contains(projText, secretToken) {
		t.Fatalf("SECURITY FAILURE: projects text leaked secret token:\n%s", projText)
	}

	projRR := env.run("projects", "--json")
	if projRR.code != 0 || projRR.stderr != "" {
		t.Fatalf("projects --json failed: code=%d stderr=%q", projRR.code, projRR.stderr)
	}
	if strings.Contains(projRR.stdout, secretToken) || strings.Contains(projRR.stdout, `"token"`) {
		t.Fatalf("SECURITY FAILURE: projects --json leaked token:\n%s", projRR.stdout)
	}
	var projRes ProjectsResult
	if err := json.Unmarshal([]byte(projRR.stdout), &projRes); err != nil {
		t.Fatalf("invalid projects JSON: %v\n%s", err, projRR.stdout)
	}
	if projRes.SchemaVersion != core.SchemaVersion {
		t.Fatalf("projects schema_version = %d, want %d", projRes.SchemaVersion, core.SchemaVersion)
	}
	if !reflect.DeepEqual(projRes.Projects, []string{"atlas", "beta"}) {
		t.Fatalf("projects = %v, want [atlas beta]", projRes.Projects)
	}
	wantServers := []ServerSummary{
		{Name: "lab", URL: "https://lab.example.test"},
		{Name: "staging", URL: "https://staging.example.test"},
	}
	if !reflect.DeepEqual(projRes.Servers, wantServers) {
		t.Fatalf("servers = %+v, want %+v", projRes.Servers, wantServers)
	}
}

func TestProjectsEmptyHomeCreatesZeroFiles(t *testing.T) {
	env := newCLIEnv(t)

	txt := env.mustRunText("projects")
	if !strings.Contains(txt, "Local projects:\n  (none)") || !strings.Contains(txt, "Configured servers:\n  (none)") {
		t.Fatalf("unexpected empty projects text:\n%s", txt)
	}
	env.assertHomeUntouched()

	rr := env.run("projects", "--json")
	if rr.code != 0 || rr.stderr != "" {
		t.Fatalf("projects --json failed: code=%d stderr=%q", rr.code, rr.stderr)
	}
	var projRes ProjectsResult
	if err := json.Unmarshal([]byte(rr.stdout), &projRes); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, rr.stdout)
	}
	if projRes.SchemaVersion != core.SchemaVersion || len(projRes.Projects) != 0 || len(projRes.Servers) != 0 {
		t.Fatalf("unexpected empty projects JSON: %+v", projRes)
	}
	env.assertHomeUntouched()
}

func TestStdoutStderrDisciplineAndJSONContract(t *testing.T) {
	env := newCLIEnv(t)

	// Success JSON: stdout only, empty stderr, schema_version=1, NO HTML escaping of <tag>, >, &, Chinese.
	body := "测试 <tag attr=\"1\"> & 结论 > 基线 对空"
	rr := env.run("--project", "atlas", "--json", "post", "--title", "标题 <A&B>", body)
	if rr.code != 0 {
		t.Fatalf("code = %d, want 0; stderr=%q", rr.code, rr.stderr)
	}
	if rr.stderr != "" {
		t.Fatalf("expected empty stderr on --json success, got:\n%s", rr.stderr)
	}
	for _, escaped := range []string{`\u003c`, `\u003e`, `\u0026`} {
		if strings.Contains(rr.stdout, escaped) {
			t.Fatalf("JSON stdout unexpectedly HTML-escaped %s:\n%s", escaped, rr.stdout)
		}
	}
	if !strings.Contains(rr.stdout, "<tag") || !strings.Contains(rr.stdout, "& 结论 >") || !strings.Contains(rr.stdout, "对空") {
		t.Fatalf("JSON stdout missing unescaped HTML/CJK characters:\n%s", rr.stdout)
	}
	var res core.Result
	if err := json.Unmarshal([]byte(rr.stdout), &res); err != nil {
		t.Fatalf("invalid JSON stdout: %v\n%s", err, rr.stdout)
	}
	if res.SchemaVersion != core.SchemaVersion || res.Post == nil || res.Post.Body != body {
		t.Fatalf("unexpected decoded result: %+v", res)
	}

	// Error JSON: stderr only, empty stdout, schema_version=1, error.code & error.message, NO HTML escaping.
	errCases := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{
			name:     "parse error with HTML chars",
			args:     []string{"--json", "<bad&cmd>"},
			wantCode: 2,
			wantErr:  core.ErrInvalid,
		},
		{
			name:     "not found",
			args:     []string{"--project", "atlas", "show", "P9999", "--json"},
			wantCode: 3,
			wantErr:  core.ErrNotFound,
		},
		{
			name:     "unavailable remote",
			args:     []string{"--project", "lab/atlas", "brief", "--json"},
			wantCode: 6,
			wantErr:  core.ErrUnavailable,
		},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			errRR := env.run(tc.args...)
			if errRR.code != tc.wantCode {
				t.Fatalf("code = %d, want %d; stdout=%q stderr=%q", errRR.code, tc.wantCode, errRR.stdout, errRR.stderr)
			}
			ce := decodeJSONError(t, errRR)
			if ce.Code != tc.wantErr || ce.Message == "" {
				t.Fatalf("error = %+v, want code=%q non-empty message", ce, tc.wantErr)
			}
			for _, escaped := range []string{`\u003c`, `\u003e`, `\u0026`} {
				if strings.Contains(errRR.stderr, escaped) {
					t.Fatalf("JSON stderr unexpectedly HTML-escaped %s:\n%s", escaped, errRR.stderr)
				}
			}
		})
	}
}

func TestIdempotencyAndConflicts(t *testing.T) {
	t.Run("request-id replay and conflict", func(t *testing.T) {
		env := newCLIEnv(t)
		const reqID = "req-idempotent-001"

		first := env.mustRunJSON("--project", "atlas", "--as", "human", "--request-id", reqID, "--json", "post", "Idempotent body")
		if first.Post == nil || first.Post.ID != "P0001" || first.Replayed {
			t.Fatalf("first post unexpected: post=%+v replayed=%v", first.Post, first.Replayed)
		}

		// Same request-id + identical payload -> replayed=true, identical Post.ID.
		second := env.mustRunJSON("--project", "atlas", "--as", "human", "--request-id", reqID, "--json", "post", "Idempotent body")
		if second.Post == nil || second.Post.ID != first.Post.ID || !second.Replayed {
			t.Fatalf("replayed post unexpected: post=%+v replayed=%v", second.Post, second.Replayed)
		}

		// Text replay displays [REPLAYED].
		replayText := env.mustRunText("--project", "atlas", "--as", "human", "--request-id", reqID, "post", "Idempotent body")
		if !strings.Contains(replayText, "P0001") || !strings.Contains(replayText, "[REPLAYED]") {
			t.Fatalf("text replay missing [REPLAYED]:\n%s", replayText)
		}

		// Total posts must still be 1.
		brief := env.mustRunJSON("--project", "atlas", "brief", "--json")
		if brief.Total != 1 || len(brief.Posts) != 1 {
			t.Fatalf("total posts = %d (len=%d), want 1", brief.Total, len(brief.Posts))
		}

		// Same request-id + conflicting payload -> exit 4, conflict + request_id.
		confJSON := env.run("--project", "atlas", "--as", "human", "--request-id", reqID, "--json", "post", "Different payload")
		if confJSON.code != 4 {
			t.Fatalf("conflict code = %d, want 4; stderr=%q", confJSON.code, confJSON.stderr)
		}
		ce := decodeJSONError(t, confJSON)
		if ce.Code != core.ErrConflict || ce.RequestID != reqID {
			t.Fatalf("conflict error = %+v, want code=conflict request_id=%q", ce, reqID)
		}

		confText := env.run("--project", "atlas", "--as", "human", "--request-id", reqID, "post", "Different payload")
		if confText.code != 4 || confText.stdout != "" {
			t.Fatalf("conflict text code=%d stdout=%q", confText.code, confText.stdout)
		}
		if !strings.Contains(confText.stderr, "error [conflict]:") || !strings.Contains(confText.stderr, "request_id: "+reqID) {
			t.Fatalf("conflict text stderr unexpected:\n%s", confText.stderr)
		}
	})

	t.Run("claim conflict reports current_version and current_item", func(t *testing.T) {
		env := newCLIEnv(t)
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "post", "Claim target post")
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "ask", "P0001", "--to", "codex", "Review me")
		claimed := env.mustRunJSON("--project", "atlas", "--as", "codex", "--json", "claim", "I001")
		if claimed.Item == nil || claimed.Item.Version != 2 || claimed.Item.Claimant != "codex" {
			t.Fatalf("unexpected claimed item: %+v", claimed.Item)
		}

		// Second actor attempts to claim I001 -> exit 4 with current_version and current_item.
		rrJSON := env.run("--project", "atlas", "--as", "claude", "--json", "claim", "I001")
		if rrJSON.code != 4 {
			t.Fatalf("claim conflict code = %d, want 4; stderr=%q", rrJSON.code, rrJSON.stderr)
		}
		ce := decodeJSONError(t, rrJSON)
		if ce.Code != core.ErrConflict || ce.CurrentVersion != 2 || ce.CurrentItem == nil {
			t.Fatalf("unexpected claim conflict error: %+v", ce)
		}
		if ce.CurrentItem.ID != "I001" || ce.CurrentItem.Claimant != "codex" || ce.CurrentItem.Status != core.StatusClaimed {
			t.Fatalf("unexpected current_item: %+v", ce.CurrentItem)
		}

		rrText := env.run("--project", "atlas", "--as", "claude", "claim", "I001")
		if rrText.code != 4 || rrText.stdout != "" {
			t.Fatalf("claim conflict text code=%d stdout=%q", rrText.code, rrText.stdout)
		}
		for _, want := range []string{"error [conflict]:", "current_version: 2", "current_item: I001 (v2, status: CLAIMED, claimant: codex)"} {
			if !strings.Contains(rrText.stderr, want) {
				t.Fatalf("claim conflict text missing %q:\n%s", want, rrText.stderr)
			}
		}
	})

	t.Run("concurrent claims produce exactly one winner and one conflict", func(t *testing.T) {
		env := newCLIEnv(t)
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "post", "Race post")
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "ask", "P0001", "Race item")

		actors := []string{"codex", "claude"}
		results := make([]runResult, len(actors))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, actor := range actors {
			wg.Add(1)
			go func(idx int, name string) {
				defer wg.Done()
				<-start
				results[idx] = env.run("--project", "atlas", "--as", name, "--json", "claim", "I001", "--expected-version", "1")
			}(i, actor)
		}
		close(start)
		wg.Wait()

		winners, conflicts := 0, 0
		for i, rr := range results {
			switch rr.code {
			case 0:
				winners++
			case 4:
				conflicts++
				ce := decodeJSONError(t, rr)
				if ce.Code != core.ErrConflict || ce.CurrentVersion != 2 || ce.CurrentItem == nil {
					t.Fatalf("actor %s conflict payload unexpected: %+v", actors[i], ce)
				}
			default:
				t.Fatalf("actor %s got unexpected exit code %d; stdout=%q stderr=%q", actors[i], rr.code, rr.stdout, rr.stderr)
			}
		}
		if winners != 1 || conflicts != 1 {
			t.Fatalf("concurrent claims winners=%d conflicts=%d, want 1 winner and 1 conflict", winners, conflicts)
		}
	})

	t.Run("revise conflict reports current_version and current_post", func(t *testing.T) {
		env := newCLIEnv(t)
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "post", "--title", "Spec v1", "Version 1 body")
		rev := env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "revise", "P0001", "--expected-version", "1", "--title", "Spec v2", "Version 2 body")
		if rev.Post == nil || rev.Post.ID != "P0002" || rev.Post.Version != 2 {
			t.Fatalf("unexpected revision P0002: %+v", rev.Post)
		}

		// Revising already-superseded P0001 fails with exit 4 and current_post=P0002.
		rrJSON := env.run("--project", "atlas", "--as", "codex", "--json", "revise", "P0001", "Stale competing revision")
		if rrJSON.code != 4 {
			t.Fatalf("revise conflict code = %d, want 4; stderr=%q", rrJSON.code, rrJSON.stderr)
		}
		ce := decodeJSONError(t, rrJSON)
		if ce.Code != core.ErrConflict || ce.CurrentVersion != 2 || ce.CurrentPost == nil {
			t.Fatalf("unexpected revise conflict error: %+v", ce)
		}
		if ce.CurrentPost.ID != "P0002" || ce.CurrentPost.CurrentID != "P0002" || ce.CurrentPost.Version != 2 {
			t.Fatalf("unexpected current_post: %+v", ce.CurrentPost)
		}

		// Text mode prints readable current_version and current_post.
		rrText := env.run("--project", "atlas", "--as", "codex", "revise", "P0001", "Stale competing revision")
		if rrText.code != 4 || rrText.stdout != "" {
			t.Fatalf("revise conflict text code=%d stdout=%q", rrText.code, rrText.stdout)
		}
		for _, want := range []string{"error [conflict]:", "current_version: 2", "current_post: P0002 (v2, current: P0002,"} {
			if !strings.Contains(rrText.stderr, want) {
				t.Fatalf("revise conflict text missing %q:\n%s", want, rrText.stderr)
			}
		}

		// Wrong --expected-version on latest P0002 also conflicts.
		rrStaleVer := env.run("--project", "atlas", "--as", "codex", "--json", "revise", "P0002", "--expected-version", "1", "Wrong version")
		if rrStaleVer.code != 4 {
			t.Fatalf("stale version revise code = %d, want 4; stderr=%q", rrStaleVer.code, rrStaleVer.stderr)
		}
		ceStale := decodeJSONError(t, rrStaleVer)
		if ceStale.Code != core.ErrConflict || ceStale.CurrentVersion != 2 || ceStale.CurrentPost == nil || ceStale.CurrentPost.ID != "P0002" {
			t.Fatalf("unexpected stale version conflict: %+v", ceStale)
		}
	})
}

func TestTwoProjectIsolationAndEnvOverride(t *testing.T) {
	env := newCLIEnv(t)

	// Populate atlas P0001 and I001.
	aPost := env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "post", "--track", "search", "Atlas-only content alpha-token")
	aItem := env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "ask", "P0001", "--to", "codex", "Atlas-only ask")
	if aPost.Post.ID != "P0001" || aItem.Item.ID != "I001" {
		t.Fatalf("unexpected atlas IDs: post=%s item=%s", aPost.Post.ID, aItem.Item.ID)
	}

	// Populate beta P0001 and I001.
	bPost := env.mustRunJSON("--project", "beta", "--as", "codex", "--json", "post", "--track", "storage", "Beta-only content beta-token")
	bItem := env.mustRunJSON("--project", "beta", "--as", "codex", "--json", "ask", "P0001", "--to", "human", "Beta-only ask")
	if bPost.Post.ID != "P0001" || bItem.Item.ID != "I001" {
		t.Fatalf("unexpected beta IDs: post=%s item=%s", bPost.Post.ID, bItem.Item.ID)
	}

	// Default selection via ESPERANTO_PROJECT=atlas.
	env.env["ESPERANTO_PROJECT"] = "atlas"
	showAtlasP1 := env.mustRunJSON("show", "P0001", "--json")
	if showAtlasP1.Project.Name != "atlas" || showAtlasP1.Post.Body != "Atlas-only content alpha-token" {
		t.Fatalf("ESPERANTO_PROJECT=atlas returned wrong post: %+v", showAtlasP1)
	}
	showAtlasI1 := env.mustRunJSON("show", "I001", "--json")
	if showAtlasI1.Project.Name != "atlas" || showAtlasI1.Item.Body != "Atlas-only ask" {
		t.Fatalf("ESPERANTO_PROJECT=atlas returned wrong item: %+v", showAtlasI1)
	}

	// --project beta and -p beta MUST override ESPERANTO_PROJECT=atlas.
	showBetaP1 := env.mustRunJSON("--project", "beta", "show", "P0001", "--json")
	if showBetaP1.Project.Name != "beta" || showBetaP1.Post.Body != "Beta-only content beta-token" {
		t.Fatalf("--project beta failed to override ESPERANTO_PROJECT: %+v", showBetaP1)
	}
	showBetaI1 := env.mustRunJSON("show", "I001", "-p", "beta", "--json")
	if showBetaI1.Project.Name != "beta" || showBetaI1.Item.Body != "Beta-only ask" {
		t.Fatalf("-p beta failed to override ESPERANTO_PROJECT: %+v", showBetaI1)
	}

	// Cross-project search isolation.
	sAtlas := env.mustRunJSON("search", "beta-token", "--json")
	if sAtlas.Total != 0 {
		t.Fatalf("atlas search leaked beta content: %+v", sAtlas.Posts)
	}
	sBeta := env.mustRunJSON("--project", "beta", "search", "alpha-token", "--json")
	if sBeta.Total != 0 {
		t.Fatalf("beta search leaked atlas content: %+v", sBeta.Posts)
	}

	// projects lists both sorted.
	rr := env.run("projects", "--json")
	if rr.code != 0 || rr.stderr != "" {
		t.Fatalf("projects --json failed: code=%d stderr=%q", rr.code, rr.stderr)
	}
	var proj ProjectsResult
	if err := json.Unmarshal([]byte(rr.stdout), &proj); err != nil {
		t.Fatalf("invalid projects JSON: %v", err)
	}
	if !reflect.DeepEqual(proj.Projects, []string{"atlas", "beta"}) {
		t.Fatalf("projects = %v, want [atlas beta]", proj.Projects)
	}
}

func TestLifecycleHooks(t *testing.T) {
	t.Run("configured hooks receive validated ProjectRef, LifecycleOptions, and normalized args", func(t *testing.T) {
		var (
			uiCalled      bool
			uiRef         config.ProjectRef
			uiOpts        LifecycleOptions
			uiArgs        []string
			serveCalled   bool
			serveRef      config.ProjectRef
			serveOpts     LifecycleOptions
			serveArgs     []string
			connectCalled bool
			connectOpts   LifecycleOptions
			connectArgs   []string
		)

		env := newCLIEnv(t)
		env.lifecycle = LifecycleHandlers{
			UI: func(_ context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, args []string) error {
				uiCalled = true
				uiRef = ref
				uiOpts = opts
				uiArgs = append([]string(nil), args...)
				_, err := fmt.Fprintf(app.Stdout(), "ui started for %s\n", ref.String())
				return err
			},
			Serve: func(_ context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, args []string) error {
				serveCalled = true
				serveRef = ref
				serveOpts = opts
				serveArgs = append([]string(nil), args...)
				_, err := fmt.Fprintf(app.Stdout(), "serving %s\n", ref.String())
				return err
			},
			Connect: func(_ context.Context, app *App, opts LifecycleOptions, args []string) error {
				connectCalled = true
				connectOpts = opts
				connectArgs = append([]string(nil), args...)
				_, err := fmt.Fprintf(app.Stdout(), "connected %s\n", strings.Join(args, " "))
				return err
			},
		}

		// Local ui with explicit known flags and global LifecycleOptions.
		rrUI := env.run("--project", "atlas", "--json", "--as", "human", "ui", "--addr", "127.0.0.1:8080", "--no-open")
		if rrUI.code != 0 || rrUI.stderr != "" || !uiCalled {
			t.Fatalf("ui failed: code=%d stderr=%q called=%v", rrUI.code, rrUI.stderr, uiCalled)
		}
		if uiRef != (config.ProjectRef{Name: "atlas"}) {
			t.Fatalf("ui ref = %+v, want local atlas", uiRef)
		}
		if !uiOpts.JSON || uiOpts.Actor != "human" {
			t.Fatalf("ui opts = %+v, want JSON=true Actor=human", uiOpts)
		}
		if !reflect.DeepEqual(uiArgs, []string{"--addr", "127.0.0.1:8080", "--no-open"}) {
			t.Fatalf("ui args = %v, want [--addr 127.0.0.1:8080 --no-open]", uiArgs)
		}
		if !strings.Contains(rrUI.stdout, "ui started for atlas") {
			t.Fatalf("ui stdout unexpected: %q", rrUI.stdout)
		}

		// Remote ref ui is allowed and passes LifecycleOptions.
		uiCalled = false
		rrRemoteUI := env.run("ui", "-p", "lab/atlas", "--no-open")
		if rrRemoteUI.code != 0 || !uiCalled || uiRef != (config.ProjectRef{Server: "lab", Name: "atlas"}) || uiOpts.JSON {
			t.Fatalf("remote ui failed: code=%d called=%v ref=%+v opts=%+v", rrRemoteUI.code, uiCalled, uiRef, uiOpts)
		}

		// Serve with validated local ProjectRef, flags, and LifecycleOptions.
		rrServe := env.run("serve", "--project", "atlas", "--json", "--addr", "127.0.0.1:0", "--origin", "https://app.example.test", "--token", "sec", "--principal", "bot")
		if rrServe.code != 0 || rrServe.stderr != "" || !serveCalled {
			t.Fatalf("serve failed: code=%d stderr=%q called=%v", rrServe.code, rrServe.stderr, serveCalled)
		}
		if serveRef != (config.ProjectRef{Name: "atlas"}) || !serveOpts.JSON {
			t.Fatalf("serve ref=%+v opts=%+v", serveRef, serveOpts)
		}
		wantServeArgs := []string{"--addr", "127.0.0.1:0", "--origin", "https://app.example.test", "--token", "sec", "--principal", "bot"}
		if !reflect.DeepEqual(serveArgs, wantServeArgs) {
			t.Fatalf("serve args = %v, want %v", serveArgs, wantServeArgs)
		}

		// Serve MUST reject remote project ref (lab/atlas) with exit 2 without calling hook.
		serveCalled = false
		rrRemoteServe := env.run("serve", "--project", "lab/atlas", "--json")
		if rrRemoteServe.code != 2 || serveCalled {
			t.Fatalf("remote serve: code=%d called=%v stderr=%q, want code=2 called=false", rrRemoteServe.code, serveCalled, rrRemoteServe.stderr)
		}
		if ce := decodeJSONError(t, rrRemoteServe); ce.Code != core.ErrInvalid {
			t.Fatalf("remote serve error code = %q, want %q", ce.Code, core.ErrInvalid)
		}

		// Connect does not require --project, forwards normalized args and LifecycleOptions.JSON.
		rrConn := env.run("connect", "lab", "https://esperanto.example.test", "--token", "tok-test", "--json")
		if rrConn.code != 0 || rrConn.stderr != "" || !connectCalled {
			t.Fatalf("connect failed: code=%d stderr=%q called=%v", rrConn.code, rrConn.stderr, connectCalled)
		}
		if !connectOpts.JSON {
			t.Fatalf("connect opts.JSON = false, want true")
		}
		if !reflect.DeepEqual(connectArgs, []string{"--token", "tok-test", "lab", "https://esperanto.example.test"}) {
			t.Fatalf("connect args = %v", connectArgs)
		}

		// --token -h MUST be parsed as token value "-h" and call Connect hook (NOT help).
		connectCalled = false
		rrTokenHelp := env.run("connect", "lab", "https://example.org", "--token", "-h")
		if rrTokenHelp.code != 0 || rrTokenHelp.stderr != "" || !connectCalled {
			t.Fatalf("connect --token -h: code=%d called=%v stdout=%q stderr=%q", rrTokenHelp.code, connectCalled, rrTokenHelp.stdout, rrTokenHelp.stderr)
		}
		if connectOpts.JSON {
			t.Fatalf("connect --token -h unexpectedly set opts.JSON=true")
		}
		if !reflect.DeepEqual(connectArgs, []string{"--token", "-h", "lab", "https://example.org"}) {
			t.Fatalf("connect --token -h args = %v", connectArgs)
		}

		// --token --json MUST be parsed as token value "--json" and NOT flip opts.JSON.
		connectCalled = false
		rrTokenJSON := env.run("connect", "lab", "https://example.org", "--token", "--json")
		if rrTokenJSON.code != 0 || rrTokenJSON.stderr != "" || !connectCalled {
			t.Fatalf("connect --token --json: code=%d called=%v stdout=%q stderr=%q", rrTokenJSON.code, connectCalled, rrTokenJSON.stdout, rrTokenJSON.stderr)
		}
		if connectOpts.JSON {
			t.Fatalf("connect --token --json hijacked opts.JSON=true, want false")
		}
		if !reflect.DeepEqual(connectArgs, []string{"--token", "--json", "lab", "https://example.org"}) {
			t.Fatalf("connect --token --json args = %v", connectArgs)
		}

		// Unknown lifecycle flags and invalid/missing --project must fail exit 2 BEFORE calling hooks.
		uiCalled = false
		serveCalled = false
		connectCalled = false
		for _, bad := range [][]string{
			{"ui"},
			{"ui", "--project", "../bad"},
			{"ui", "--project", "atlas", "--port", "8080"},
			{"serve"},
			{"serve", "--project", "a/b/c"},
			{"serve", "--project", "atlas", "--unknown-flag"},
			{"connect", "lab", "https://example.org", "--unknown-flag"},
		} {
			rr := env.run(bad...)
			if rr.code != 2 || uiCalled || serveCalled || connectCalled {
				t.Fatalf("args %v: code=%d ui=%v serve=%v connect=%v, want code=2 and hooks not called; stderr=%q", bad, rr.code, uiCalled, serveCalled, connectCalled, rr.stderr)
			}
		}
		env.assertHomeUntouched()
	})

	t.Run("hook errors map exit codes cleanly", func(t *testing.T) {
		cases := []struct {
			name     string
			err      error
			wantCode int
			wantErr  string
		}{
			{name: "unauthorized", err: &core.Error{Code: core.ErrUnauthorized, Message: "bad token"}, wantCode: 5, wantErr: core.ErrUnauthorized},
			{name: "forbidden", err: &core.Error{Code: core.ErrForbidden, Message: "denied"}, wantCode: 5, wantErr: core.ErrForbidden},
			{name: "internal generic", err: errors.New("boom"), wantCode: 1, wantErr: core.ErrInternal},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := newCLIEnv(t)
				env.lifecycle.Connect = func(context.Context, *App, LifecycleOptions, []string) error { return tc.err }
				rr := env.run("connect", "lab", "https://example.test", "--json")
				if rr.code != tc.wantCode {
					t.Fatalf("code = %d, want %d; stderr=%q", rr.code, tc.wantCode, rr.stderr)
				}
				ce := decodeJSONError(t, rr)
				if ce.Code != tc.wantErr {
					t.Fatalf("error code = %q, want %q", ce.Code, tc.wantErr)
				}
			})
		}
	})

	t.Run("nil hooks return exit 6 unavailable and create zero files", func(t *testing.T) {
		for _, args := range [][]string{
			{"--project", "atlas", "ui"},
			{"--project", "atlas", "ui", "--json"},
			{"--project", "atlas", "serve"},
			{"--project", "atlas", "serve", "--json"},
			{"connect", "lab", "https://example.test"},
			{"connect", "lab", "https://example.test", "--json"},
		} {
			t.Run(strings.Join(args, "_"), func(t *testing.T) {
				env := newCLIEnv(t)
				rr := env.run(args...)
				if rr.code != 6 {
					t.Fatalf("args %v code = %d, want 6; stdout=%q stderr=%q", args, rr.code, rr.stdout, rr.stderr)
				}
				if strings.Contains(strings.Join(args, " "), "--json") {
					ce := decodeJSONError(t, rr)
					if ce.Code != core.ErrUnavailable {
						t.Fatalf("error code = %q, want %q", ce.Code, core.ErrUnavailable)
					}
				} else if rr.stdout != "" || !strings.Contains(rr.stderr, "error [unavailable]:") {
					t.Fatalf("unexpected stderr: %q", rr.stderr)
				}
				env.assertHomeUntouched()
			})
		}
	})
}

type stubConnector struct {
	open func(ctx context.Context, ref config.ProjectRef, createIfMissing bool) (Session, error)
}

func (s stubConnector) Open(ctx context.Context, ref config.ProjectRef, createIfMissing bool) (Session, error) {
	return s.open(ctx, ref, createIfMissing)
}

func TestConnectorAndEnvironmentEdgeCases(t *testing.T) {
	t.Run("invalid ESPERANTO_HOME with NUL byte exits 2", func(t *testing.T) {
		for _, args := range [][]string{
			{"projects", "--json"},
			{"--project", "atlas", "brief", "--json"},
		} {
			env := newCLIEnv(t)
			env.env["ESPERANTO_HOME"] = "bad\x00home"
			rr := env.run(args...)
			if rr.code != 2 {
				t.Fatalf("args %v code = %d, want 2; stderr=%q", args, rr.code, rr.stderr)
			}
			ce := decodeJSONError(t, rr)
			if ce.Code != core.ErrInvalid {
				t.Fatalf("args %v error code = %q, want %q", args, ce.Code, core.ErrInvalid)
			}
		}
	})

	t.Run("connector returning nil executor exits 6 unavailable", func(t *testing.T) {
		env := newCLIEnv(t)
		closed := false
		env.connector = stubConnector{
			open: func(context.Context, config.ProjectRef, bool) (Session, error) {
				return Session{
					Executor: nil,
					Close: func() error {
						closed = true
						return nil
					},
				}, nil
			},
		}
		rr := env.run("--project", "atlas", "brief", "--json")
		if rr.code != 6 {
			t.Fatalf("code = %d, want 6; stderr=%q", rr.code, rr.stderr)
		}
		ce := decodeJSONError(t, rr)
		if ce.Code != core.ErrUnavailable {
			t.Fatalf("error code = %q, want %q", ce.Code, core.ErrUnavailable)
		}
		if !closed {
			t.Fatal("expected session Close to be called when executor is nil")
		}
	})

	t.Run("Run handles nil context safely", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		home := filepath.Join(t.TempDir(), "nil-ctx-home")
		app := NewApp(AppOptions{
			Backend: sqlite.Backend{},
			Stdout:  &stdout,
			Stderr:  &stderr,
			Config: fileconfig.Provider{Getenv: func(k string) string {
				if k == "ESPERANTO_HOME" {
					return home
				}
				return ""
			}},
		})
		var nilCtx context.Context
		code := app.Run(nilCtx, []string{"--help"})
		if code != 0 || stderr.Len() != 0 || stdout.Len() == 0 {
			t.Fatalf("Run(nil, --help): code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if _, err := os.Stat(home); !os.IsNotExist(err) {
			t.Fatalf("expected home %q untouched, stat err=%v", home, err)
		}
	})
}

func TestReviewRegressions(t *testing.T) {
	t.Run("failed initial post leaves no orphan board.db or project dir", func(t *testing.T) {
		oversizedLiteral := strings.Repeat("b", maxStdinBytes+1)
		cases := []struct {
			name      string
			args      []string
			wantCode  int
			wantErr   string
			homeClean bool
		}{
			{
				name:     "invalid kind",
				args:     []string{"--project", "atlas", "--json", "post", "--kind", "bogus", "hello"},
				wantCode: 2,
				wantErr:  core.ErrInvalid,
			},
			{
				name:     "missing cites target",
				args:     []string{"--project", "atlas", "--json", "post", "--cites", "P0001", "hello"},
				wantCode: 3,
				wantErr:  core.ErrNotFound,
			},
			{
				name:     "invalid request id",
				args:     []string{"--project", "atlas", "--json", "--request-id", "bad id", "post", "hello"},
				wantCode: 2,
				wantErr:  core.ErrInvalid,
			},
			{
				name:      "oversized literal body",
				args:      []string{"--project", "atlas", "--json", "post", oversizedLiteral},
				wantCode:  2,
				wantErr:   core.ErrTooLarge,
				homeClean: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := newCLIEnv(t)
				rr := env.run(tc.args...)
				if rr.code != tc.wantCode {
					t.Fatalf("code = %d, want %d; stdout=%q stderr=%q", rr.code, tc.wantCode, rr.stdout, rr.stderr)
				}
				ce := decodeJSONError(t, rr)
				if ce.Code != tc.wantErr {
					t.Fatalf("error code = %q, want %q", ce.Code, tc.wantErr)
				}

				projDir := filepath.Join(env.home, "projects", "atlas")
				dbPath := filepath.Join(projDir, "board.db")
				if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
					t.Fatalf("orphan board.db left behind at %q (stat err=%v)", dbPath, err)
				}
				if _, err := os.Stat(projDir); !os.IsNotExist(err) {
					t.Fatalf("orphan project dir left behind at %q (stat err=%v)", projDir, err)
				}
				if tc.homeClean {
					env.assertHomeUntouched()
				}

				// projects listing must also see zero local projects.
				projRR := env.run("projects", "--json")
				if projRR.code != 0 {
					t.Fatalf("projects --json exited %d: %s", projRR.code, projRR.stderr)
				}
				var proj ProjectsResult
				if err := json.Unmarshal([]byte(projRR.stdout), &proj); err != nil {
					t.Fatalf("unmarshal projects: %v", err)
				}
				if len(proj.Projects) != 0 {
					t.Fatalf("projects = %v, want empty", proj.Projects)
				}
			})
		}

		// Failed post on an ALREADY-EXISTING project must NOT remove the existing DB!
		env := newCLIEnv(t)
		env.mustRunJSON("--project", "atlas", "--json", "post", "Seed post")
		rr := env.run("--project", "atlas", "--json", "post", "--kind", "bogus", "Bad post")
		if rr.code != 2 {
			t.Fatalf("bad post on existing project exited %d, want 2", rr.code)
		}
		show := env.mustRunJSON("--project", "atlas", "--json", "show", "P0001")
		if show.Post == nil || show.Post.Body != "Seed post" {
			t.Fatalf("existing project DB was damaged after failed post: %+v", show)
		}
	})

	t.Run("projects redacts URL userinfo and uses map key alias", func(t *testing.T) {
		env := newCLIEnv(t)
		if err := os.MkdirAll(env.home, 0o700); err != nil {
			t.Fatalf("mkdir home: %v", err)
		}
		rawCfg := `{
  "version": 1,
  "servers": {
    "lab": {
      "name": "wrong-inner-name",
      "url": "https://u:pw@example.org/esperanto",
      "token": "secret-token-xyz"
    }
  }
}`
		if err := os.WriteFile(filepath.Join(env.home, "config.json"), []byte(rawCfg), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}

		txt := env.mustRunText("projects")
		if !strings.Contains(txt, "lab") || !strings.Contains(txt, "https://example.org/esperanto") {
			t.Fatalf("projects text missing alias or redacted URL:\n%s", txt)
		}
		for _, forbidden := range []string{"wrong-inner-name", "u:pw", "pw@", "secret-token-xyz"} {
			if strings.Contains(txt, forbidden) {
				t.Fatalf("projects text leaked %q:\n%s", forbidden, txt)
			}
		}

		rr := env.run("projects", "--json")
		if rr.code != 0 || rr.stderr != "" {
			t.Fatalf("projects --json failed: code=%d stderr=%q", rr.code, rr.stderr)
		}
		for _, forbidden := range []string{"wrong-inner-name", "u:pw", "pw@", "secret-token-xyz"} {
			if strings.Contains(rr.stdout, forbidden) {
				t.Fatalf("projects --json leaked %q:\n%s", forbidden, rr.stdout)
			}
		}
		var proj ProjectsResult
		if err := json.Unmarshal([]byte(rr.stdout), &proj); err != nil {
			t.Fatalf("unmarshal projects JSON: %v", err)
		}
		want := []ServerSummary{{Name: "lab", URL: "https://example.org/esperanto"}}
		if !reflect.DeepEqual(proj.Servers, want) {
			t.Fatalf("servers = %+v, want %+v", proj.Servers, want)
		}
	})

	t.Run("implement --note persists note on returned item", func(t *testing.T) {
		env := newCLIEnv(t)
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "post", "Feature proposal")
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "ask", "P0001", "--to", "codex", "Implement feature")

		impl := env.mustRunJSON("--project", "atlas", "--as", "codex", "--json", "implement", "I001", "--note", "Implemented in commit abc123")
		if impl.Item == nil || !impl.Item.Implemented || impl.Item.Note != "Implemented in commit abc123" {
			t.Fatalf("implement JSON item unexpected: %+v", impl.Item)
		}

		show := env.mustRunJSON("--project", "atlas", "--json", "show", "I001")
		if show.Item == nil || show.Item.Note != "Implemented in commit abc123" {
			t.Fatalf("show I001 note did not persist: %+v", show.Item)
		}
	})

	t.Run("revising a reply prints Parent without (supersedes) in revise and show", func(t *testing.T) {
		env := newCLIEnv(t)
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "post", "Original root post")
		env.mustRunJSON("--project", "atlas", "--as", "codex", "--json", "reply", "P0001", "Initial reply body")

		revText := env.mustRunText("--project", "atlas", "--as", "codex", "revise", "P0002", "Revised reply body")
		if !strings.Contains(revText, "Parent: P0001\n") || !strings.Contains(revText, "Supersedes: P0002\n") {
			t.Fatalf("revise output missing clean Parent/Supersedes lines:\n%s", revText)
		}
		if strings.Contains(revText, "Parent: P0001 (supersedes)") {
			t.Fatalf("revise output printed misleading Parent relation:\n%s", revText)
		}

		showText := env.mustRunText("--project", "atlas", "show", "P0003")
		if !strings.Contains(showText, "Parent: P0001\n") || !strings.Contains(showText, "Supersedes: P0002\n") {
			t.Fatalf("show output missing clean Parent/Supersedes lines:\n%s", showText)
		}
		if strings.Contains(showText, "Parent: P0001 (supersedes)") {
			t.Fatalf("show output printed misleading Parent relation:\n%s", showText)
		}
	})

	t.Run("P2 validations, formatting, and nil receiver safety", func(t *testing.T) {
		env := newCLIEnv(t)
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "post", "Seed P0001")
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "post", "Evidence P0002")
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "post", "Evidence P0003")
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "ask", "P0001", "Review P0001")

		// Reject explicit 0 on --expected-version, --limit, --depth, --max-bytes.
		for _, args := range [][]string{
			{"--project", "atlas", "claim", "I001", "--expected-version", "0", "--json"},
			{"--project", "atlas", "search", "Seed", "--limit", "0", "--json"},
			{"--project", "atlas", "thread", "P0001", "--depth", "0", "--json"},
			{"--project", "atlas", "thread", "P0001", "--limit", "0", "--json"},
			{"--project", "atlas", "catchup", "--max-bytes", "0", "--json"},
			{"--project", "atlas", "catchup", "--limit", "0", "--json"},
		} {
			rr := env.run(args...)
			if rr.code != 2 || decodeJSONError(t, rr).Code != core.ErrInvalid {
				t.Fatalf("args %v: code=%d stderr=%q, want exit 2 invalid", args, rr.code, rr.stderr)
			}
		}

		// Explicit --offset 0 remains allowed.
		s0 := env.mustRunJSON("--project", "atlas", "search", "Seed", "--offset", "0", "--json")
		if s0.Total == 0 {
			t.Fatal("expected search --offset 0 to succeed with matches")
		}

		// Reject passing both --evidence and --post on implement and verify.
		for _, cmd := range []string{"implement", "verify"} {
			rr := env.run("--project", "atlas", cmd, "I001", "--evidence", "P0002", "--post", "P0003", "--json")
			if rr.code != 2 || decodeJSONError(t, rr).Code != core.ErrInvalid {
				t.Fatalf("%s with both --evidence and --post: code=%d stderr=%q, want exit 2 invalid", cmd, rr.code, rr.stderr)
			}
		}

		// track list extra error message.
		rrTrack := env.run("--project", "atlas", "track", "list", "extra")
		if rrTrack.code != 2 || !strings.Contains(rrTrack.stderr, "track list takes no extra arguments") {
			t.Fatalf("track list extra: code=%d stderr=%q", rrTrack.code, rrTrack.stderr)
		}

		// Multiple verify calls accumulate EvidenceIDs and formatShowItem prints all of them.
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "verify", "I001", "--evidence", "P0002")
		env.mustRunJSON("--project", "atlas", "--as", "human", "--json", "verify", "I001", "--evidence", "P0003")
		showI1 := env.mustRunText("--project", "atlas", "show", "I001")
		if !strings.Contains(showI1, "via P0002, P0003") {
			t.Fatalf("show I001 missing multiple EvidenceIDs:\n%s", showI1)
		}

		// Replayed track set prints [REPLAYED].
		env.mustRunText("--project", "atlas", "--request-id", "req-track-1", "track", "set", "search", "--headline", "H1")
		replayTrack := env.mustRunText("--project", "atlas", "--request-id", "req-track-1", "track", "set", "search", "--headline", "H1")
		if !strings.Contains(replayTrack, "[REPLAYED]") {
			t.Fatalf("replayed track set missing [REPLAYED]:\n%s", replayTrack)
		}

		// Nil *App receiver guard on runLifecycle must not panic.
		var nilApp *App
		_, err := nilApp.runLifecycle(context.Background(), "connect", []string{"lab", "https://example.org"})
		var ce *core.Error
		if !errors.As(err, &ce) || ce.Code != core.ErrUnavailable {
			t.Fatalf("nilApp.runLifecycle err = %v, want core.ErrUnavailable", err)
		}
	})
}

func TestMaintenanceHooks(t *testing.T) {
	t.Run("configured hooks receive validated local ProjectRef, LifecycleOptions, and args", func(t *testing.T) {
		var (
			backupCalled  bool
			backupRef     config.ProjectRef
			backupOpts    LifecycleOptions
			backupOut     string
			restoreCalled bool
			restoreRef    config.ProjectRef
			restoreOpts   LifecycleOptions
			restoreFrom   string
			exportCalled  bool
			exportRef     config.ProjectRef
			exportOpts    LifecycleOptions
			exportFmt     string
			exportOut     string
			doctorCalled  bool
			doctorRef     config.ProjectRef
			doctorOpts    LifecycleOptions
		)

		env := newCLIEnv(t)
		env.maintenance = MaintenanceHandlers{
			Backup: func(_ context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, outPath string) error {
				backupCalled = true
				backupRef = ref
				backupOpts = opts
				backupOut = outPath
				_, err := fmt.Fprintf(app.Stdout(), "backup %s -> %s\n", ref.Name, outPath)
				return err
			},
			Restore: func(_ context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, fromPath string) error {
				restoreCalled = true
				restoreRef = ref
				restoreOpts = opts
				restoreFrom = fromPath
				_, err := fmt.Fprintf(app.Stdout(), "restore %s <- %s\n", ref.Name, fromPath)
				return err
			},
			Export: func(_ context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions, format, outPath string) error {
				exportCalled = true
				exportRef = ref
				exportOpts = opts
				exportFmt = format
				exportOut = outPath
				_, err := fmt.Fprintf(app.Stdout(), "export %s (%s) -> %s\n", ref.Name, format, outPath)
				return err
			},
			Doctor: func(_ context.Context, app *App, ref config.ProjectRef, opts LifecycleOptions) error {
				doctorCalled = true
				doctorRef = ref
				doctorOpts = opts
				_, err := fmt.Fprintf(app.Stdout(), "doctor %s ok\n", ref.Name)
				return err
			},
		}

		// backup via --out with --json.
		rr := env.run("--project", "atlas", "backup", "--out", "./atlas-bak.db", "--json")
		if rr.code != 0 || rr.stderr != "" || !backupCalled {
			t.Fatalf("backup --out failed: code=%d stderr=%q called=%v", rr.code, rr.stderr, backupCalled)
		}
		if backupRef != (config.ProjectRef{Name: "atlas"}) || !backupOpts.JSON || backupOut != "./atlas-bak.db" {
			t.Fatalf("backup got ref=%+v opts=%+v out=%q", backupRef, backupOpts, backupOut)
		}

		// backup via positional PATH with -p after subcommand.
		backupCalled = false
		rr = env.run("backup", "./pos-bak.db", "-p", "atlas")
		if rr.code != 0 || !backupCalled || backupOpts.JSON || backupOut != "./pos-bak.db" {
			t.Fatalf("backup positional failed: code=%d called=%v opts=%+v out=%q", rr.code, backupCalled, backupOpts, backupOut)
		}

		// restore via --from with --json.
		rr = env.run("--project", "atlas", "--json", "restore", "--from", "./atlas-bak.db")
		if rr.code != 0 || rr.stderr != "" || !restoreCalled {
			t.Fatalf("restore --from failed: code=%d stderr=%q called=%v", rr.code, rr.stderr, restoreCalled)
		}
		if restoreRef != (config.ProjectRef{Name: "atlas"}) || !restoreOpts.JSON || restoreFrom != "./atlas-bak.db" {
			t.Fatalf("restore got ref=%+v opts=%+v from=%q", restoreRef, restoreOpts, restoreFrom)
		}

		// restore via positional PATH.
		restoreCalled = false
		rr = env.run("-p", "atlas", "restore", "./pos-bak.db")
		if rr.code != 0 || !restoreCalled || restoreOpts.JSON || restoreFrom != "./pos-bak.db" {
			t.Fatalf("restore positional failed: code=%d called=%v opts=%+v from=%q", rr.code, restoreCalled, restoreOpts, restoreFrom)
		}

		// export with default format ("jsonl") and --out.
		rr = env.run("--project", "atlas", "export", "--out", "./atlas.jsonl", "--json")
		if rr.code != 0 || rr.stderr != "" || !exportCalled {
			t.Fatalf("export default format failed: code=%d stderr=%q called=%v", rr.code, rr.stderr, exportCalled)
		}
		if exportRef != (config.ProjectRef{Name: "atlas"}) || !exportOpts.JSON || exportFmt != "jsonl" || exportOut != "./atlas.jsonl" {
			t.Fatalf("export got ref=%+v opts=%+v fmt=%q out=%q", exportRef, exportOpts, exportFmt, exportOut)
		}

		// export with --format markdown and positional PATH.
		exportCalled = false
		rr = env.run("export", "./atlas.md", "--format", "markdown", "-p", "atlas")
		if rr.code != 0 || !exportCalled || exportOpts.JSON || exportFmt != "markdown" || exportOut != "./atlas.md" {
			t.Fatalf("export markdown failed: code=%d called=%v opts=%+v fmt=%q out=%q", rr.code, exportCalled, exportOpts, exportFmt, exportOut)
		}

		// doctor with --json and without --json.
		rr = env.run("--project", "atlas", "doctor", "--json")
		if rr.code != 0 || rr.stderr != "" || !doctorCalled {
			t.Fatalf("doctor --json failed: code=%d stderr=%q called=%v", rr.code, rr.stderr, doctorCalled)
		}
		if doctorRef != (config.ProjectRef{Name: "atlas"}) || !doctorOpts.JSON {
			t.Fatalf("doctor got ref=%+v opts=%+v", doctorRef, doctorOpts)
		}

		doctorCalled = false
		rr = env.run("doctor", "-p", "atlas")
		if rr.code != 0 || !doctorCalled || doctorOpts.JSON {
			t.Fatalf("doctor text failed: code=%d called=%v opts=%+v", rr.code, doctorCalled, doctorOpts)
		}

		env.assertHomeUntouched()
	})

	t.Run("all four reject remote project refs with exit 2", func(t *testing.T) {
		called := false
		env := newCLIEnv(t)
		env.maintenance = MaintenanceHandlers{
			Backup: func(context.Context, *App, config.ProjectRef, LifecycleOptions, string) error {
				called = true
				return nil
			},
			Restore: func(context.Context, *App, config.ProjectRef, LifecycleOptions, string) error {
				called = true
				return nil
			},
			Export: func(context.Context, *App, config.ProjectRef, LifecycleOptions, string, string) error {
				called = true
				return nil
			},
			Doctor: func(context.Context, *App, config.ProjectRef, LifecycleOptions) error { called = true; return nil },
		}

		for _, tc := range []struct {
			cmd  string
			args []string
		}{
			{cmd: "backup", args: []string{"--project", "lab/atlas", "backup", "--out", "./a.db", "--json"}},
			{cmd: "restore", args: []string{"--project", "lab/atlas", "restore", "--from", "./a.db", "--json"}},
			{cmd: "export", args: []string{"--project", "lab/atlas", "export", "--out", "./a.jsonl", "--json"}},
			{cmd: "doctor", args: []string{"--project", "lab/atlas", "doctor", "--json"}},
		} {
			t.Run(tc.cmd, func(t *testing.T) {
				called = false
				rr := env.run(tc.args...)
				if rr.code != 2 || called {
					t.Fatalf("args %v: code=%d called=%v stderr=%q, want exit 2 and hook not called", tc.args, rr.code, called, rr.stderr)
				}
				ce := decodeJSONError(t, rr)
				if ce.Code != core.ErrInvalid {
					t.Fatalf("error code = %q, want %q", ce.Code, core.ErrInvalid)
				}
				wantMsg := tc.cmd + ` only operates on local projects (got remote project "lab/atlas")`
				if ce.Message != wantMsg {
					t.Fatalf("error message = %q, want %q", ce.Message, wantMsg)
				}
				env.assertHomeUntouched()
			})
		}
	})

	t.Run("invalid flags, missing paths, conflicts, and bad formats exit 2", func(t *testing.T) {
		called := false
		env := newCLIEnv(t)
		env.maintenance = MaintenanceHandlers{
			Backup: func(context.Context, *App, config.ProjectRef, LifecycleOptions, string) error {
				called = true
				return nil
			},
			Restore: func(context.Context, *App, config.ProjectRef, LifecycleOptions, string) error {
				called = true
				return nil
			},
			Export: func(context.Context, *App, config.ProjectRef, LifecycleOptions, string, string) error {
				called = true
				return nil
			},
			Doctor: func(context.Context, *App, config.ProjectRef, LifecycleOptions) error { called = true; return nil },
		}

		cases := []struct {
			name string
			args []string
		}{
			{name: "backup missing project", args: []string{"backup", "--out", "./a.db"}},
			{name: "backup missing out", args: []string{"--project", "atlas", "backup"}},
			{name: "backup empty out", args: []string{"--project", "atlas", "backup", "--out", "   "}},
			{name: "backup positional and --out", args: []string{"--project", "atlas", "backup", "./a.db", "--out", "./b.db"}},
			{name: "backup too many positionals", args: []string{"--project", "atlas", "backup", "./a.db", "./b.db"}},
			{name: "backup unknown flag", args: []string{"--project", "atlas", "backup", "--from", "./a.db"}},
			{name: "restore missing project", args: []string{"restore", "--from", "./a.db"}},
			{name: "restore missing from", args: []string{"--project", "atlas", "restore"}},
			{name: "restore empty from", args: []string{"--project", "atlas", "restore", "--from", ""}},
			{name: "restore positional and --from", args: []string{"--project", "atlas", "restore", "./a.db", "--from", "./b.db"}},
			{name: "restore too many positionals", args: []string{"--project", "atlas", "restore", "./a.db", "./b.db"}},
			{name: "restore unknown flag", args: []string{"--project", "atlas", "restore", "--out", "./a.db"}},
			{name: "export missing project", args: []string{"export", "--out", "./a.jsonl"}},
			{name: "export missing out", args: []string{"--project", "atlas", "export"}},
			{name: "export empty out", args: []string{"--project", "atlas", "export", "--out", ""}},
			{name: "export positional and --out", args: []string{"--project", "atlas", "export", "./a.jsonl", "--out", "./b.jsonl"}},
			{name: "export too many positionals", args: []string{"--project", "atlas", "export", "./a.jsonl", "./b.jsonl"}},
			{name: "export invalid format yaml", args: []string{"--project", "atlas", "export", "--out", "./a.yaml", "--format", "yaml"}},
			{name: "export invalid format md", args: []string{"--project", "atlas", "export", "--out", "./a.md", "--format", "md"}},
			{name: "export empty format", args: []string{"--project", "atlas", "export", "--out", "./a.jsonl", "--format", ""}},
			{name: "export unknown flag", args: []string{"--project", "atlas", "export", "--out", "./a.jsonl", "--bogus"}},
			{name: "doctor missing project", args: []string{"doctor"}},
			{name: "doctor extra positional", args: []string{"--project", "atlas", "doctor", "extra"}},
			{name: "doctor unknown flag", args: []string{"--project", "atlas", "doctor", "--out", "./x"}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				called = false
				args := append(append([]string{}, tc.args...), "--json")
				rr := env.run(args...)
				if rr.code != 2 || called {
					t.Fatalf("args %v: code=%d called=%v stderr=%q, want exit 2 and hook not called", args, rr.code, called, rr.stderr)
				}
				ce := decodeJSONError(t, rr)
				if ce.Code != core.ErrInvalid {
					t.Fatalf("args %v error code = %q, want %q", args, ce.Code, core.ErrInvalid)
				}
				env.assertHomeUntouched()
			})
		}
	})

	t.Run("nil handlers return exit 6 unavailable and create zero files", func(t *testing.T) {
		for _, tc := range []struct {
			cmd  string
			args []string
		}{
			{cmd: "backup", args: []string{"--project", "atlas", "backup", "--out", "./a.db"}},
			{cmd: "restore", args: []string{"--project", "atlas", "restore", "--from", "./a.db"}},
			{cmd: "export", args: []string{"--project", "atlas", "export", "--out", "./a.jsonl"}},
			{cmd: "doctor", args: []string{"--project", "atlas", "doctor"}},
		} {
			t.Run(tc.cmd+"/text", func(t *testing.T) {
				env := newCLIEnv(t)
				rr := env.run(tc.args...)
				if rr.code != 6 || rr.stdout != "" {
					t.Fatalf("code=%d stdout=%q stderr=%q, want exit 6", rr.code, rr.stdout, rr.stderr)
				}
				want := "error [unavailable]: " + tc.cmd + " handler is not configured"
				if !strings.Contains(rr.stderr, want) {
					t.Fatalf("stderr = %q, want %q", rr.stderr, want)
				}
				env.assertHomeUntouched()
			})
			t.Run(tc.cmd+"/json", func(t *testing.T) {
				env := newCLIEnv(t)
				rr := env.run(append(append([]string{}, tc.args...), "--json")...)
				if rr.code != 6 {
					t.Fatalf("code=%d stderr=%q, want exit 6", rr.code, rr.stderr)
				}
				ce := decodeJSONError(t, rr)
				if ce.Code != core.ErrUnavailable || ce.Message != tc.cmd+" handler is not configured" {
					t.Fatalf("error = %+v, want unavailable %q", ce, tc.cmd+" handler is not configured")
				}
				env.assertHomeUntouched()
			})
		}

		// Nil *App receiver guard on runMaintenance must not panic.
		var nilApp *App
		_, err := nilApp.runMaintenance(context.Background(), "doctor", []string{"--project", "atlas"})
		var ce *core.Error
		if !errors.As(err, &ce) || ce.Code != core.ErrUnavailable {
			t.Fatalf("nilApp.runMaintenance err = %v, want core.ErrUnavailable", err)
		}
	})
}

func TestFormatHelpers(t *testing.T) {
	t.Run("singleLineExcerpt", func(t *testing.T) {
		cases := []struct {
			name     string
			in       string
			maxRunes int
			want     string
		}{
			{name: "empty", in: "", maxRunes: 10, want: ""},
			{name: "whitespace only", in: "  \t\n\r  ", maxRunes: 10, want: ""},
			{name: "multiline collapse", in: "first\n  second\t\tthird\r\nfourth", maxRunes: 40, want: "first second third fourth"},
			{name: "unicode truncation with ellipsis", in: "你好世界测试文本", maxRunes: 6, want: "你好世..."},
			{name: "unicode exact fit", in: "你好世界", maxRunes: 4, want: "你好世界"},
			{name: "maxRunes <= 3 truncates without ellipsis", in: "你好世界", maxRunes: 2, want: "你好"},
			{name: "non-positive maxRunes disables truncation", in: "alpha\n beta", maxRunes: 0, want: "alpha beta"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := singleLineExcerpt(tc.in, tc.maxRunes); got != tc.want {
					t.Fatalf("singleLineExcerpt(%q, %d) = %q, want %q", tc.in, tc.maxRunes, got, tc.want)
				}
			})
		}
	})

	t.Run("shellQuoteForOS", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
			want string
		}{
			{name: "empty", in: "", want: "''"},
			{name: "safe token", in: "atlas_v1/foo-bar:1.2=ok", want: "atlas_v1/foo-bar:1.2=ok"},
			{name: "spaces", in: "hello world", want: "'hello world'"},
			{name: "embedded single quotes", in: "it's ok", want: `'it'\''s ok'`},
			{name: "metacharacters", in: "a$b;c", want: "'a$b;c'"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := shellQuoteForOS(tc.in, "darwin"); got != tc.want {
					t.Fatalf("shellQuoteForOS(%q, %q) = %q, want %q", tc.in, "darwin", got, tc.want)
				}
			})
		}
	})

	t.Run("formatTracks", func(t *testing.T) {
		var emptyBuf bytes.Buffer
		if err := formatTracks(&emptyBuf, core.Result{}); err != nil {
			t.Fatalf("formatTracks(empty): %v", err)
		}
		if got := emptyBuf.String(); got != "No tracks found.\n" {
			t.Fatalf("formatTracks(empty) = %q, want %q", got, "No tracks found.\n")
		}

		var popBuf bytes.Buffer
		res := core.Result{
			Replayed: true,
			Tracks: []core.Track{
				{Name: "search", State: "active", Count: 4, OpenItems: 2, Headline: "Fix CJK", NextStep: "Benchmark"},
				{Name: "ops", Count: 1},
			},
		}
		if err := formatTracks(&popBuf, res); err != nil {
			t.Fatalf("formatTracks(populated): %v", err)
		}
		got := popBuf.String()
		for _, want := range []string{
			"[REPLAYED]",
			"TRACK",
			"STATE",
			"POSTS",
			"OPEN",
			"HEADLINE",
			"NEXT",
			"search",
			"active",
			"Fix CJK",
			"Benchmark",
			"ops",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("formatTracks(populated) missing %q:\n%s", want, got)
			}
		}

		var opsLine string
		for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
			if fields := strings.Fields(line); len(fields) > 0 && fields[0] == "ops" {
				opsLine = line
				break
			}
		}
		if opsLine == "" {
			t.Fatalf("formatTracks(populated) missing ops line:\n%s", got)
		}
		opsFields := strings.Fields(opsLine)
		wantOpsFields := []string{"ops", "-", "1", "0", "-", "-"}
		if !reflect.DeepEqual(opsFields, wantOpsFields) {
			t.Fatalf("ops line fields = %v, want %v\nfull output:\n%s", opsFields, wantOpsFields, got)
		}
	})
}

func TestExitCodeForError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{name: "nil", err: nil, want: 0},
		{name: "invalid", err: &core.Error{Code: core.ErrInvalid, Message: "bad"}, want: 2},
		{name: "too_large", err: &core.Error{Code: core.ErrTooLarge, Message: "big"}, want: 2},
		{name: "not_found", err: &core.Error{Code: core.ErrNotFound, Message: "missing"}, want: 3},
		{name: "conflict", err: &core.Error{Code: core.ErrConflict, Message: "stale"}, want: 4},
		{name: "unauthorized", err: &core.Error{Code: core.ErrUnauthorized, Message: "no auth"}, want: 5},
		{name: "forbidden", err: &core.Error{Code: core.ErrForbidden, Message: "denied"}, want: 5},
		{name: "unavailable", err: &core.Error{Code: core.ErrUnavailable, Message: "down"}, want: 6},
		{name: "internal", err: &core.Error{Code: core.ErrInternal, Message: "boom"}, want: 1},
		{name: "unknown code", err: &core.Error{Code: "custom_unknown", Message: "odd"}, want: 1},
		{name: "wrapped core.Error", err: fmt.Errorf("wrap: %w", &core.Error{Code: core.ErrConflict, Message: "stale"}), want: 4},
		{name: "non-core error", err: errors.New("plain error"), want: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := exitCodeForError(tc.err); got != tc.want {
				t.Fatalf("exitCodeForError(%v) = %d, want %d", tc.err, got, tc.want)
			}
		})
	}
}

func TestNormalizeError(t *testing.T) {
	if got := normalizeError(nil, "req_1"); got != nil {
		t.Fatalf("normalizeError(nil) = %+v, want nil", got)
	}

	t.Run("empty code filled and request_id attached without mutating input", func(t *testing.T) {
		orig := &core.Error{}
		got := normalizeError(orig, "req_42")
		if got == nil {
			t.Fatal("normalizeError returned nil")
		}
		if got.Code != core.ErrInternal {
			t.Fatalf("Code = %q, want %q", got.Code, core.ErrInternal)
		}
		if got.Message != "" {
			t.Fatalf("Message = %q, want empty (bare core.Error.Error returns e.Message)", got.Message)
		}
		if got.RequestID != "req_42" {
			t.Fatalf("RequestID = %q, want %q", got.RequestID, "req_42")
		}
		// Original error must not be mutated.
		if orig.Code != "" || orig.RequestID != "" {
			t.Fatalf("normalizeError mutated input error: %+v", orig)
		}
	})

	t.Run("wrapped empty-message core.Error fills Message from outer error", func(t *testing.T) {
		orig := &core.Error{}
		wrapped := fmt.Errorf("outer context: %w", orig)
		got := normalizeError(wrapped, "req_msg")
		if got.Code != core.ErrInternal || got.Message != "outer context: " || got.RequestID != "req_msg" {
			t.Fatalf("normalizeError(wrapped empty) = %+v", got)
		}
	})

	t.Run("existing request_id preserved", func(t *testing.T) {
		orig := &core.Error{Code: core.ErrConflict, Message: "clash", RequestID: "req_orig"}
		got := normalizeError(orig, "req_new")
		if got.Code != core.ErrConflict || got.Message != "clash" || got.RequestID != "req_orig" {
			t.Fatalf("normalizeError = %+v, want code=conflict msg=clash req=req_orig", got)
		}
	})

	t.Run("wrapped core.Error unwrapped cleanly", func(t *testing.T) {
		wrapped := fmt.Errorf("outer: %w", &core.Error{Code: core.ErrNotFound, Message: "missing item"})
		got := normalizeError(wrapped, "req_wrap")
		if got.Code != core.ErrNotFound || got.Message != "missing item" || got.RequestID != "req_wrap" {
			t.Fatalf("normalizeError(wrapped) = %+v", got)
		}
	})

	t.Run("non-core error converted to internal with request_id", func(t *testing.T) {
		got := normalizeError(errors.New("disk full"), "req_io")
		if got.Code != core.ErrInternal || got.Message != "disk full" || got.RequestID != "req_io" {
			t.Fatalf("normalizeError(plain) = %+v", got)
		}
	})
}

func TestReconstructLifecycleArgs(t *testing.T) {
	specs := []flagSpec{
		{name: "addr", kind: flagString},
		{name: "origin", kind: flagStringSlice},
		{name: "port", kind: flagInt},
		{name: "open", kind: flagBool},
		{name: "tls", kind: flagBool},
		{name: "unused", kind: flagString},
	}

	t.Run("all flag kinds plus double-dash for leading-dash positional", func(t *testing.T) {
		p := newParsedArgs()
		p.seen["addr"] = true
		p.strings["addr"] = "127.0.0.1:8080"
		p.seen["origin"] = true
		p.slices["origin"] = []string{"https://a.example", "https://b.example"}
		p.seen["port"] = true
		p.ints["port"] = 9000
		p.seen["open"] = true
		p.bools["open"] = true
		p.seen["tls"] = true
		p.bools["tls"] = false
		p.positionals = []string{"lab", "--literal"}

		got := reconstructLifecycleArgs(p, specs)
		want := []string{
			"--addr", "127.0.0.1:8080",
			"--origin", "https://a.example",
			"--origin", "https://b.example",
			"--port", "9000",
			"--open",
			"--tls=false",
			"--",
			"lab",
			"--literal",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("reconstructLifecycleArgs = %v, want %v", got, want)
		}
	})

	t.Run("normal positionals and bare dash omit double-dash", func(t *testing.T) {
		p := newParsedArgs()
		p.seen["addr"] = true
		p.strings["addr"] = ":0"
		p.positionals = []string{"atlas", "-"}

		got := reconstructLifecycleArgs(p, specs)
		want := []string{"--addr", ":0", "atlas", "-"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("reconstructLifecycleArgs = %v, want %v", got, want)
		}
	})

	t.Run("empty parsed args returns nil", func(t *testing.T) {
		got := reconstructLifecycleArgs(newParsedArgs(), specs)
		if len(got) != 0 {
			t.Fatalf("reconstructLifecycleArgs(empty) = %v, want empty", got)
		}
	})
}

func TestFormatShowItemAndReplayed(t *testing.T) {
	t.Run("full item fields with multiple responses and evidence", func(t *testing.T) {
		var buf bytes.Buffer
		it := core.Item{
			ID:                  "I007",
			PostID:              "P0010",
			Track:               "search",
			Kind:                core.ItemReview,
			Status:              core.StatusResolved,
			Author:              "human",
			Recipient:           "codex",
			Claimant:            "codex",
			Anchor:              "L10:L20",
			Quote:               "exact quoted line",
			ResponseID:          "P0011",
			ResponseIDs:         []string{"P0011", "P0012"},
			Implemented:         true,
			ImplementedBy:       "codex",
			ImplementedEvidence: "P0011",
			ImplementedAt:       "2026-01-02T03:04:05Z",
			Verified:            true,
			VerifiedBy:          "human",
			EvidenceID:          "P0012",
			EvidenceIDs:         []string{"P0011", "P0012"},
			VerifiedAt:          "2026-01-02T04:05:06Z",
			VerifiedNote:        "looks good",
			Disposition:         core.DispositionAccept,
			ResolvedBy:          "human",
			ResolvedAt:          "2026-01-02T05:06:07Z",
			Note:                "shipped",
			Body:                "body without trailing newline",
			Version:             4,
			CreatedAt:           "2026-01-01T00:00:00Z",
			UpdatedAt:           "2026-01-02T05:06:07Z",
		}
		src := &core.Post{
			ID:           "P0010",
			Track:        "search",
			Kind:         core.KindProposal,
			Author:       "human",
			Title:        "Original proposal",
			SupersededBy: "P0015",
			CurrentID:    "P0015",
		}
		if err := formatShowItem(&buf, it, src); err != nil {
			t.Fatalf("formatShowItem: %v", err)
		}
		got := buf.String()
		for _, want := range []string{
			"I007 (review) [search] RESOLVED [VERIFIED by human via P0012] [IMPLEMENTED] [ACCEPT] v4",
			"To: codex",
			"Claimant: codex",
			"Anchor: L10:L20",
			"Quote: exact quoted line",
			"Responses: P0011, P0012",
			"Implemented: by codex via P0011 at 2026-01-02T03:04:05Z",
			"Verified: by human via P0011, P0012 at 2026-01-02T04:05:06Z — looks good",
			"Disposition: ACCEPT (by human at 2026-01-02T05:06:07Z)",
			"Note: shipped",
			"body without trailing newline\n",
			"Source Post:",
			"P0010 [search] (proposal) by human — Original proposal",
			"Superseded by P0015 (current: P0015)",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("formatShowItem missing %q:\n%s", want, got)
			}
		}
	})

	t.Run("single response_id and single EvidenceIDs slice fallback", func(t *testing.T) {
		var buf bytes.Buffer
		it := core.Item{
			ID:          "I008",
			PostID:      "P0020",
			Track:       "core",
			Kind:        core.ItemQuestion,
			Status:      core.StatusResponded,
			Author:      "codex",
			ResponseID:  "P0021",
			Verified:    true,
			VerifiedBy:  "human",
			EvidenceIDs: []string{"P0021"},
			Body:        "single evidence test\n",
			Version:     2,
		}
		if err := formatShowItem(&buf, it, nil); err != nil {
			t.Fatalf("formatShowItem(single): %v", err)
		}
		got := buf.String()
		for _, want := range []string{
			"Response: P0021\n",
			"Verified: by human via P0021\n",
			"single evidence test\n",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("formatShowItem(single) missing %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "Source Post:") {
			t.Fatalf("unexpected Source Post section when sourcePost is nil:\n%s", got)
		}
	})

	t.Run("single EvidenceID field fallback when EvidenceIDs empty", func(t *testing.T) {
		var buf bytes.Buffer
		it := core.Item{
			ID:         "I009",
			PostID:     "P0030",
			Track:      "core",
			Kind:       core.ItemQuestion,
			Status:     core.StatusResponded,
			Author:     "human",
			Verified:   true,
			VerifiedBy: "codex",
			EvidenceID: "P0031",
			Body:       "legacy single evidence",
			Version:    2,
		}
		if err := formatShowItem(&buf, it, nil); err != nil {
			t.Fatalf("formatShowItem(evidenceID): %v", err)
		}
		if got := buf.String(); !strings.Contains(got, "Verified: by codex via P0031\n") {
			t.Fatalf("formatShowItem(evidenceID) missing Verified line:\n%s", got)
		}
	})

	t.Run("replayed markers on write and ack formatters", func(t *testing.T) {
		var itemBuf bytes.Buffer
		itemRes := core.Result{
			Replayed: true,
			Item: &core.Item{
				ID:      "I010",
				PostID:  "P0040",
				Track:   "ops",
				Status:  core.StatusOpen,
				Version: 1,
				Note:    "replay note",
			},
		}
		if err := formatItemWrite(&itemBuf, itemRes); err != nil {
			t.Fatalf("formatItemWrite: %v", err)
		}
		if got := itemBuf.String(); !strings.Contains(got, "[REPLAYED]") || !strings.Contains(got, "Note: replay note") {
			t.Fatalf("formatItemWrite(replayed) unexpected:\n%s", got)
		}

		var ackBuf bytes.Buffer
		if err := formatAck(&ackBuf, core.Result{AckedSeq: 12, Generation: "gen1", Latest: 15, Replayed: true}); err != nil {
			t.Fatalf("formatAck: %v", err)
		}
		if got := ackBuf.String(); got != "Acked seq #12 (generation: gen1, latest: #15) [REPLAYED]\n" {
			t.Fatalf("formatAck(replayed) = %q", got)
		}

		var postBuf bytes.Buffer
		if err := formatPostWrite(&postBuf, core.Result{
			Replayed: true,
			Post: &core.Post{
				ID:      "P0040",
				Track:   "ops",
				Kind:    core.KindNote,
				Author:  "human",
				Version: 1,
			},
		}); err != nil {
			t.Fatalf("formatPostWrite: %v", err)
		}
		if got := postBuf.String(); !strings.Contains(got, "[REPLAYED]") {
			t.Fatalf("formatPostWrite(replayed) unexpected:\n%s", got)
		}
	})
}

func TestShellQuoteForOS(t *testing.T) {
	cases := []struct {
		name        string
		in          string
		wantDarwin  string
		wantWindows string
	}{
		{name: "empty", in: "", wantDarwin: "''", wantWindows: `""`},
		{name: "safe simple", in: "atlas", wantDarwin: "atlas", wantWindows: "atlas"},
		{name: "safe slash", in: "lab/atlas", wantDarwin: "lab/atlas", wantWindows: "lab/atlas"},
		{name: "safe punctuation", in: "a.b_c-1:2=3", wantDarwin: "a.b_c-1:2=3", wantWindows: "a.b_c-1:2=3"},
		{name: "spaces", in: "hello world", wantDarwin: "'hello world'", wantWindows: `"hello world"`},
		{name: "single quote", in: "it's", wantDarwin: `'it'\''s'`, wantWindows: `"it's"`},
		{name: "double quotes", in: `say "hi"`, wantDarwin: `'say "hi"'`, wantWindows: `"say \"hi\""`},
		{name: "trailing backslash", in: `C:\path\`, wantDarwin: `'C:\path\'`, wantWindows: `"C:\path\\"`},
		{name: "multiple trailing backslashes", in: `C:\path\\`, wantDarwin: `'C:\path\\'`, wantWindows: `"C:\path\\\\"`},
		{name: "backslash before quote", in: `a\"b`, wantDarwin: `'a\"b'`, wantWindows: `"a\\\"b"`},
		{name: "two backslashes before quote", in: `a\\"b`, wantDarwin: `'a\\"b'`, wantWindows: `"a\\\\\"b"`},
		{name: "three backslashes before quote", in: `a\\\"b`, wantDarwin: `'a\\\"b'`, wantWindows: `"a\\\\\\\"b"`},
		{name: "backslash before non-quote", in: `a\b`, wantDarwin: `'a\b'`, wantWindows: `"a\b"`},
		{name: "double backslash before non-quote", in: `a\\b`, wantDarwin: `'a\\b'`, wantWindows: `"a\\b"`},
		{name: "posix metacharacters", in: "a$b;c", wantDarwin: "'a$b;c'", wantWindows: `"a$b;c"`},
		{name: "windows env syntax", in: "%PATH%", wantDarwin: "'%PATH%'", wantWindows: `"%PATH%"`},
		{name: "cjk with space", in: "对空 搜索", wantDarwin: "'对空 搜索'", wantWindows: `"对空 搜索"`},
	}

	for _, tc := range cases {
		for _, goos := range []string{"darwin", "windows"} {
			want := tc.wantDarwin
			if goos == "windows" {
				want = tc.wantWindows
			}
			t.Run(goos+"/"+tc.name, func(t *testing.T) {
				if got := shellQuoteForOS(tc.in, goos); got != want {
					t.Fatalf("shellQuoteForOS(%q, %q) = %q, want %q", tc.in, goos, got, want)
				}
			})
		}
	}
}

func TestBuildAckHintFormatting(t *testing.T) {
	t.Run("all flags quoted", func(t *testing.T) {
		rctx := renderContext{
			projectRef: "lab/my project",
			req: core.Request{
				Actor:    `o'brien "dev"`,
				Consumer: "worker 1",
				Track:    `search "v2"`,
			},
		}
		cursor := `cur 1 "a"`

		got := buildAckHint(rctx, cursor)

		var want string
		if runtime.GOOS == "windows" {
			want = `esperanto --project 'lab/my project' ack --as 'o''brien "dev"' --consumer 'worker 1' --track 'search "v2"' --cursor 'cur 1 "a"'`
		} else {
			want = `esperanto --project 'lab/my project' ack --as 'o'\''brien "dev"' --consumer 'worker 1' --track 'search "v2"' --cursor 'cur 1 "a"'`
		}
		if got != want {
			t.Fatalf("buildAckHint() =\n  got:  %s\n  want: %s", got, want)
		}
		for _, flag := range []string{"--project", "--as", "--consumer", "--track", "--cursor"} {
			if !strings.Contains(got, flag) {
				t.Fatalf("buildAckHint() missing flag %s in %q", flag, got)
			}
		}
	})

	t.Run("optional flags omitted", func(t *testing.T) {
		got := buildAckHint(renderContext{}, "abc123")
		want := "esperanto ack --cursor abc123"
		if got != want {
			t.Fatalf("buildAckHint() = %q, want %q", got, want)
		}
	})

	t.Run("buildAckHintForOS windows and unix dangerous payloads", func(t *testing.T) {
		rctx := renderContext{
			projectRef: "lab/proj",
			req: core.Request{
				Actor:    `$(whoami)`,
				Consumer: `%PATH%`,
				Track:    "a`b \"c\" 'd'",
			},
		}
		cursor := "cur$(1)%OS%'x'"

		gotWin := buildAckHintForOS(rctx, cursor, "windows")
		wantWin := `esperanto --project lab/proj ack --as '$(whoami)' --consumer '%PATH%' --track 'a` + "`" + `b "c" ''d''' --cursor 'cur$(1)%OS%''x'''`
		if gotWin != wantWin {
			t.Fatalf("buildAckHintForOS(windows) =\n  got:  %s\n  want: %s", gotWin, wantWin)
		}

		gotUnix := buildAckHintForOS(rctx, cursor, "darwin")
		wantUnix := `esperanto --project lab/proj ack --as '$(whoami)' --consumer '%PATH%' --track 'a` + "`" + `b "c" '\''d'\''' --cursor 'cur$(1)%OS%'\''x'\'''`
		if gotUnix != wantUnix {
			t.Fatalf("buildAckHintForOS(darwin) =\n  got:  %s\n  want: %s", gotUnix, wantUnix)
		}
	})

	t.Run("buildAckHintForOS rejects newlines on windows", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			rctx   renderContext
			cursor string
		}{
			{name: "lf in track", rctx: renderContext{req: core.Request{Track: "a\nb"}}, cursor: "c1"},
			{name: "cr in actor", rctx: renderContext{req: core.Request{Actor: "a\rb"}}, cursor: "c1"},
			{name: "lf in cursor", rctx: renderContext{}, cursor: "c1\ncalc"},
			{name: "crlf in consumer", rctx: renderContext{req: core.Request{Consumer: "w\r\n1"}}, cursor: "c1"},
			{name: "lf in project", rctx: renderContext{projectRef: "lab/p\n1"}, cursor: "c1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := buildAckHintForOS(tc.rctx, tc.cursor, "windows")
				if strings.ContainsAny(got, "\r\n") {
					t.Fatalf("buildAckHintForOS(windows) contained newline: %q", got)
				}
				if !strings.Contains(got, "omitted") {
					t.Fatalf("buildAckHintForOS(windows) = %q, expected omission notice", got)
				}
			})
		}
	})
}

func TestHelpAccuracy(t *testing.T) {
	normalizeWS := func(s string) string {
		return strings.Join(strings.Fields(s), " ")
	}

	t.Run("post clarifies non-creation with non-blank relation flags", func(t *testing.T) {
		env := newCLIEnv(t)
		out := normalizeWS(env.mustRunText("help", "post"))
		for _, want := range []string{
			"initializes a new local project database",
			"unless non-blank --cites, --supports, or --challenges",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("help post missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("connect documents JSON output, requires token, and uses parseable example", func(t *testing.T) {
		env := newCLIEnv(t)
		raw := env.mustRunText("help", "connect")
		out := normalizeWS(raw)
		for _, want := range []string{
			"Requires --token or --token-stdin.",
			"JSON: {schema_version, server, url, project}.",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("help connect missing %q:\n%s", want, raw)
			}
		}
		_, example, ok := strings.Cut(raw, "Example:")
		if !ok {
			t.Fatalf("help connect missing Example section:\n%s", raw)
		}
		wantExample := `printf '%s\n' "$TOKEN" | esperanto connect lab https://esperanto.example.org --token-stdin`
		if !strings.Contains(example, wantExample) {
			t.Fatalf("help connect example missing %q:\n%s", wantExample, raw)
		}
		_, cmdTail, ok := strings.Cut(example, "| esperanto connect ")
		if !ok {
			t.Fatalf("help connect example missing pipeline invocation:\n%s", example)
		}
		tokens := strings.Fields(cmdTail)
		parsed, err := parseArgs(tokens, withGlobalSpecs(connectFlagSpecs...))
		if err != nil {
			t.Fatalf("parseArgs(%v) failed: %v", tokens, err)
		}
		wantPos := []string{"lab", "https://esperanto.example.org"}
		if !reflect.DeepEqual(parsed.positionals, wantPos) {
			t.Fatalf("example positionals = %v, want %v", parsed.positionals, wantPos)
		}
		if !parsed.boolVal("token-stdin") {
			t.Fatalf("example did not parse --token-stdin as true")
		}
	})

	t.Run("serve documents default addr, non-loopback https origin, and optional JSON fields", func(t *testing.T) {
		env := newCLIEnv(t)
		out := normalizeWS(env.mustRunText("help", "serve"))
		for _, want := range []string{
			"(default: 127.0.0.1:8765)",
			"non-loopback IP or hostname --addr requires an https:// --origin",
			"JSON: {schema_version, mode, origin, local_origin, project, token}",
			"local_origin only when --origin is set",
			"token only when auto-generated",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("help serve missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("ui documents remote mode and optional login_code JSON field", func(t *testing.T) {
		env := newCLIEnv(t)
		out := normalizeWS(env.mustRunText("help", "ui"))
		for _, want := range []string{
			`mode: "remote"`,
			"--addr rejected",
			"JSON: {schema_version, mode, origin, project, reused_existing, login_code}",
			"login_code omitted when reusing a backend or for remote projects",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("help ui missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("doctor documents failure output and exit code", func(t *testing.T) {
		env := newCLIEnv(t)
		out := normalizeWS(env.mustRunText("help", "doctor"))
		for _, want := range []string{
			"ok: false",
			"writes the report to stdout",
			"an error summary to stderr",
			"exits 1",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("help doctor missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("top-level commands and commandHelps match bidirectionally", func(t *testing.T) {
		var cmds []string
		inPrimary := true
		for _, line := range strings.Split(topLevelHelp, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				if len(cmds) > 0 {
					inPrimary = false
				}
				continue
			}
			if inPrimary {
				if strings.HasPrefix(line, "  ") {
					fields := strings.Fields(trimmed)
					if len(fields) > 0 {
						cmds = append(cmds, fields[0])
					}
				}
				continue
			}
			for _, prefix := range []string{"Review", "Other commands", "Maintenance commands"} {
				if rest, ok := strings.CutPrefix(trimmed, prefix); ok {
					for _, name := range strings.Split(rest, ",") {
						if name = strings.TrimSpace(name); name != "" {
							cmds = append(cmds, name)
						}
					}
				}
			}
		}
		listed := make(map[string]bool, len(cmds))
		for _, cmd := range cmds {
			listed[cmd] = true
			if strings.TrimSpace(commandHelps[cmd]) == "" {
				t.Errorf("command %q listed in topLevelHelp has missing or empty commandHelps entry", cmd)
			}
		}
		if len(commandHelps) != len(cmds) {
			t.Errorf("len(commandHelps) = %d, len(topLevelHelp commands) = %d", len(commandHelps), len(cmds))
		}
		for cmd := range commandHelps {
			if !listed[cmd] {
				t.Errorf("command %q in commandHelps is not listed in topLevelHelp", cmd)
			}
		}
	})
}

func TestNilReceiverDefaults(t *testing.T) {
	t.Run("App", func(t *testing.T) {
		var nilApp *App
		if got := nilApp.Stdin(); got != os.Stdin {
			t.Fatalf("nilApp.Stdin() = %v, want os.Stdin", got)
		}
		if got := nilApp.Stdout(); got != os.Stdout {
			t.Fatalf("nilApp.Stdout() = %v, want os.Stdout", got)
		}
		if got := nilApp.Stderr(); got != os.Stderr {
			t.Fatalf("nilApp.Stderr() = %v, want os.Stderr", got)
		}

		if nilApp.Settings() != nil {
			t.Fatal("nil App must not invent a profile")
		}
		if _, err := nilApp.ResolvePaths(); err == nil {
			t.Fatal("nil App unexpectedly resolved process paths")
		}
	})

	t.Run("parsedArgs", func(t *testing.T) {
		var nilArgs *parsedArgs
		if nilArgs.has("k") {
			t.Fatal("nilArgs.has = true, want false")
		}
		if got := nilArgs.stringVal("k"); got != "" {
			t.Fatalf("nilArgs.stringVal = %q, want empty", got)
		}
		if got := nilArgs.sliceVal("k"); got != nil {
			t.Fatalf("nilArgs.sliceVal = %v, want nil", got)
		}
		if got := nilArgs.intVal("k"); got != 0 {
			t.Fatalf("nilArgs.intVal = %d, want 0", got)
		}
		if got := nilArgs.boolVal("k"); got {
			t.Fatal("nilArgs.boolVal = true, want false")
		}
	})
}

func TestFormatItemLineAndSupersededBanner(t *testing.T) {
	t.Run("writeItemLine without claimant or disposition", func(t *testing.T) {
		var b strings.Builder
		it := core.Item{
			ID:      "I001",
			PostID:  "P0001",
			Kind:    core.ItemReview,
			Status:  core.StatusOpen,
			Version: 1,
			Body:    "plain review item",
		}
		writeItemLine(&b, "  ", it, false)
		got := b.String()
		want := "  I001 (review) OPEN [unverified] v1 — plain review item\n"
		if got != want {
			t.Fatalf("writeItemLine() = %q, want %q", got, want)
		}
	})

	t.Run("writeItemLine with claimant, implemented, and disposition", func(t *testing.T) {
		var b strings.Builder
		it := core.Item{
			ID:          "I002",
			PostID:      "P0005",
			Kind:        core.ItemAction,
			Status:      core.StatusResolved,
			Implemented: true,
			Disposition: core.DispositionAccept,
			Recipient:   "human",
			Claimant:    "codex",
			Version:     3,
			Body:        "done action item",
		}
		writeItemLine(&b, "  ", it, true)
		got := b.String()
		want := "  I002 on P0005 (action) RESOLVED [unverified] [IMPLEMENTED] [ACCEPT] to:human claimant:codex v3 — done action item\n"
		if got != want {
			t.Fatalf("writeItemLine() = %q, want %q", got, want)
		}
	})

	t.Run("writeItemLine with prior verification needing re-verify", func(t *testing.T) {
		var b strings.Builder
		it := core.Item{
			ID:         "I003",
			PostID:     "P0002",
			Kind:       core.ItemReview,
			Status:     core.StatusOpen,
			Verified:   false,
			VerifiedBy: "human",
			EvidenceID: "P0004",
			Version:    5,
			Body:       "reopened on regression",
		}
		writeItemLine(&b, "  ", it, true)
		got := b.String()
		want := "  I003 on P0002 (review) OPEN [NEEDS RE-VERIFY; prev by human via P0004] v5 — reopened on regression\n"
		if got != want {
			t.Fatalf("writeItemLine() = %q, want %q", got, want)
		}
	})

	t.Run("formatVerificationBadge and formatItemWrite fall back to EvidenceIDs when EvidenceID is empty", func(t *testing.T) {
		verifiedItem := core.Item{
			ID:          "I004",
			PostID:      "P0002",
			Status:      core.StatusResponded,
			Verified:    true,
			VerifiedBy:  "alice",
			EvidenceIDs: []string{"P0002", "P0004"},
			Version:     3,
		}
		if got := formatVerificationBadge(verifiedItem); got != "[VERIFIED by alice via P0004]" {
			t.Fatalf("formatVerificationBadge(verified) = %q, want [VERIFIED by alice via P0004]", got)
		}
		var b1 strings.Builder
		if err := formatItemWrite(&b1, core.Result{Item: &verifiedItem}); err != nil {
			t.Fatalf("formatItemWrite(verified): %v", err)
		}
		if !strings.Contains(b1.String(), "Verified: by alice via P0004") {
			t.Fatalf("formatItemWrite(verified) missing fallback ref:\n%s", b1.String())
		}

		reverifyItem := core.Item{
			ID:          "I005",
			PostID:      "P0002",
			Status:      core.StatusOpen,
			Verified:    false,
			VerifiedBy:  "bob",
			EvidenceIDs: []string{"P0002", "P0005"},
			Version:     4,
		}
		if got := formatVerificationBadge(reverifyItem); got != "[NEEDS RE-VERIFY; prev by bob via P0005]" {
			t.Fatalf("formatVerificationBadge(reverify) = %q, want [NEEDS RE-VERIFY; prev by bob via P0005]", got)
		}
		var b2 strings.Builder
		if err := formatItemWrite(&b2, core.Result{Item: &reverifyItem}); err != nil {
			t.Fatalf("formatItemWrite(reverify): %v", err)
		}
		if !strings.Contains(b2.String(), "Previous verification (needs re-verify): by bob via P0005") {
			t.Fatalf("formatItemWrite(reverify) missing fallback ref:\n%s", b2.String())
		}
	})

	t.Run("supersededBanner when CurrentID differs from SupersededBy", func(t *testing.T) {
		cases := []struct {
			name string
			post core.Post
			want string
		}{
			{
				name: "CurrentID set without SupersededBy",
				post: core.Post{ID: "P0001", CurrentID: "P0003"},
				want: "Superseded (current: P0003)",
			},
			{
				name: "SupersededBy set with empty CurrentID",
				post: core.Post{ID: "P0001", SupersededBy: "P0002"},
				want: "Superseded by P0002 (current: P0002)",
			},
			{
				name: "SupersededBy and CurrentID both set and distinct",
				post: core.Post{ID: "P0001", SupersededBy: "P0002", CurrentID: "P0004"},
				want: "Superseded by P0002 (current: P0004)",
			},
			{
				name: "CurrentID equals ID without SupersededBy",
				post: core.Post{ID: "P0001", CurrentID: "P0001"},
				want: "",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := supersededBanner(tc.post); got != tc.want {
					t.Fatalf("supersededBanner(%+v) = %q, want %q", tc.post, got, tc.want)
				}
			})
		}
	})
}

func TestPSSingleQuoteEscapesUnicodeDelimiters(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: "''"},
		{name: "safe token", in: "atlas-1.0_a/b:c=d", want: "atlas-1.0_a/b:c=d"},
		{name: "ascii single quote", in: "alice's;calc", want: "'alice''s;calc'"},
		{name: "right single quote", in: "alice\u2019s;calc", want: "'alice\u2019\u2019s;calc'"},
		{name: "left single quote", in: "\u2018", want: "'\u2018\u2018'"},
		{name: "low-9 single quote", in: "\u201a", want: "'\u201a\u201a'"},
		{name: "high-reversed-9 single quote", in: "\u201b", want: "'\u201b\u201b'"},
		{name: "mixed delimiters", in: "a'b\u2018c\u2019d\u201ae\u201bf", want: "'a''b\u2018\u2018c\u2019\u2019d\u201a\u201ae\u201b\u201bf'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := psSingleQuote(tc.in); got != tc.want {
				t.Fatalf("psSingleQuote(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestAuditRegressionsM44(t *testing.T) {
	t.Run("direct connector maps case collision to conflict exit 4", func(t *testing.T) {
		env := newCLIEnv(t)
		env.mustRunJSON("--project", "atlas", "--json", "post", "Seed")

		for _, args := range [][]string{
			{"--project", "Atlas", "--json", "brief"},
			{"--project", "Atlas", "--json", "post", "Collision"},
		} {
			rr := env.run(args...)
			if rr.code != 4 {
				t.Fatalf("%v exit code = %d, want 4; stdout=%q stderr=%q", args, rr.code, rr.stdout, rr.stderr)
			}
			ce := decodeJSONError(t, rr)
			if ce.Code != core.ErrConflict {
				t.Fatalf("%v error code = %q, want %q", args, ce.Code, core.ErrConflict)
			}
		}
	})

	t.Run("claim --release --to empty string fails fast exit 2", func(t *testing.T) {
		env := newCLIEnv(t)
		rr := env.run("--project", "atlas", "--json", "claim", "I001", "--release", "--to", "")
		if rr.code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", rr.code, rr.stderr)
		}
		ce := decodeJSONError(t, rr)
		if ce.Code != core.ErrInvalid {
			t.Fatalf("error code = %q, want %q", ce.Code, core.ErrInvalid)
		}
		env.assertHomeUntouched()
	})

	t.Run("respond note over 64 KiB rejected before executeOp", func(t *testing.T) {
		env := newCLIEnv(t)
		oversized := strings.Repeat("n", maxNoteBytes+1)

		cases := []struct {
			name  string
			stdin string
			args  []string
		}{
			{
				name: "positional",
				args: []string{"--project", "atlas", "--json", "respond", "I001", oversized},
			},
			{
				name: "flag",
				args: []string{"--project", "atlas", "--json", "respond", "I001", "--note", oversized},
			},
			{
				name:  "stdin",
				stdin: oversized,
				args:  []string{"--project", "atlas", "--json", "respond", "I001", "-"},
			},
			{
				name:  "flag stdin",
				stdin: oversized,
				args:  []string{"--project", "atlas", "--json", "respond", "I001", "--note", "-"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rr := env.runWithStdin(tc.stdin, tc.args...)
				if rr.code != 2 {
					t.Fatalf("exit code = %d, want 2; stderr=%q", rr.code, rr.stderr)
				}
				ce := decodeJSONError(t, rr)
				if ce.Code != core.ErrTooLarge {
					t.Fatalf("error code = %q, want %q", ce.Code, core.ErrTooLarge)
				}
				env.assertHomeUntouched()
			})
		}

		// Exact 64 KiB note passes preflight and succeeds.
		env.mustRunJSON("--project", "atlas", "--json", "post", "Seed")
		env.mustRunJSON("--project", "atlas", "--json", "ask", "P0001", "Check")
		exact := strings.Repeat("k", maxNoteBytes)
		res := env.mustRunJSONStdin(exact, "--project", "atlas", "--json", "respond", "I001", "-")
		if res.Item == nil || len(res.Item.Note) != maxNoteBytes {
			t.Fatalf("expected resolution note len %d, got item=%+v", maxNoteBytes, res.Item)
		}

		// Exact 64 KiB note with trailing newline also passes preflight and trims cleanly.
		env.mustRunJSON("--project", "atlas", "--json", "ask", "P0001", "Check trailing newline")
		res = env.mustRunJSONStdin(exact+"\n", "--project", "atlas", "--json", "respond", "I002", "-")
		if res.Item == nil || len(res.Item.Note) != maxNoteBytes {
			t.Fatalf("expected resolution note len %d after trimming newline, got item=%+v", maxNoteBytes, res.Item)
		}
	})

	t.Run("blank body rejected for all hasTextArg commands before executeOp", func(t *testing.T) {
		env := newCLIEnv(t)
		cmds := []struct {
			name string
			base []string
		}{
			{name: "post", base: []string{"--project", "atlas", "--json", "post"}},
			{name: "reply", base: []string{"--project", "atlas", "--json", "reply", "P0001"}},
			{name: "revise", base: []string{"--project", "atlas", "--json", "revise", "P0001"}},
			{name: "ask", base: []string{"--project", "atlas", "--json", "ask", "P0001"}},
		}
		inputs := []struct {
			label string
			arg   string
			stdin string
		}{
			{label: "empty", arg: ""},
			{label: "whitespace", arg: "  \n\t  "},
			{label: "blank stdin", arg: "-", stdin: " \n\t "},
		}
		for _, c := range cmds {
			for _, in := range inputs {
				t.Run(c.name+"_"+in.label, func(t *testing.T) {
					args := append(append([]string{}, c.base...), in.arg)
					rr := env.runWithStdin(in.stdin, args...)
					if rr.code != 2 {
						t.Fatalf("exit code = %d, want 2; stderr=%q", rr.code, rr.stderr)
					}
					ce := decodeJSONError(t, rr)
					if ce.Code != core.ErrInvalid {
						t.Fatalf("error code = %q, want %q", ce.Code, core.ErrInvalid)
					}
					env.assertHomeUntouched()
				})
			}
		}
	})

	t.Run("blank respond note without post rejected before executeOp", func(t *testing.T) {
		env := newCLIEnv(t)
		cases := []struct {
			name  string
			stdin string
			args  []string
		}{
			{name: "empty positional", args: []string{"--project", "atlas", "--json", "respond", "I001", ""}},
			{name: "whitespace positional", args: []string{"--project", "atlas", "--json", "respond", "I001", "   \t\n  "}},
			{name: "empty flag", args: []string{"--project", "atlas", "--json", "respond", "I001", "--note", ""}},
			{name: "whitespace flag", args: []string{"--project", "atlas", "--json", "respond", "I001", "--note", "   "}},
			{name: "whitespace post and note", args: []string{"--project", "atlas", "--json", "respond", "I001", "--post", "  ", "--note", "  "}},
			{name: "blank stdin", stdin: " \n\t ", args: []string{"--project", "atlas", "--json", "respond", "I001", "-"}},
			{name: "blank flag stdin", stdin: " \n\t ", args: []string{"--project", "atlas", "--json", "respond", "I001", "--note", "-"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rr := env.runWithStdin(tc.stdin, tc.args...)
				if rr.code != 2 {
					t.Fatalf("exit code = %d, want 2; stderr=%q", rr.code, rr.stderr)
				}
				ce := decodeJSONError(t, rr)
				if ce.Code != core.ErrInvalid {
					t.Fatalf("error code = %q, want %q", ce.Code, core.ErrInvalid)
				}
				env.assertHomeUntouched()
			})
		}

		// With a valid --post, a blank note is allowed through preflight.
		env.mustRunJSON("--project", "atlas", "--json", "post", "Seed")
		env.mustRunJSON("--project", "atlas", "--json", "ask", "P0001", "Check")
		env.mustRunJSON("--project", "atlas", "--json", "respond", "I001", "--post", "P0001", "--note", "")
	})
}
