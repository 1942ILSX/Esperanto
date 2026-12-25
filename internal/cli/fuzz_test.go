package cli

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/core"
)

func assertInvalidError(t *testing.T, context string, err error) {
	t.Helper()
	var coreErr *core.Error
	if !errors.As(err, &coreErr) {
		t.Fatalf("%s: error type = %T (%v), want *core.Error", context, err, err)
	}
	if coreErr.Code != core.ErrInvalid {
		t.Fatalf("%s: error code = %q, want %q (err=%v)", context, coreErr.Code, core.ErrInvalid, err)
	}
}

func assertParseArgsInvariants(t *testing.T, args []string, specs []flagSpec) {
	t.Helper()

	parsed, err := parseArgs(args, specs)
	if err != nil {
		assertInvalidError(t, "parseArgs", err)
		return
	}

	// Invariant: detectJSONFlagWithSpecs agrees with parsed.boolVal("json")
	// whenever parseArgs succeeds (when specs defines --json).
	byLong, byShort := buildFlagMaps(specs)
	if jsonSpec, ok := byLong["json"]; ok && jsonSpec.kind == flagBool {
		gotJSON := detectJSONFlagWithSpecs(args, specs)
		wantJSON := parsed.boolVal("json")
		if gotJSON != wantJSON {
			t.Fatalf("detectJSONFlagWithSpecs(%q) = %v, want %v", args, gotJSON, wantJSON)
		}
	}

	// Walk args using the same flag-consumption rules to locate:
	// - the effective "--" terminator (not consumed as a flag value), and
	// - every bare "-" not consumed as a preceding flag's value.
	var expectedAfterDashDash []string
	hasDashDash := false
	expectedBareDashCount := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			hasDashDash = true
			expectedAfterDashDash = args[i+1:]
			for _, tok := range expectedAfterDashDash {
				if tok == "-" {
					expectedBareDashCount++
				}
			}
			break
		}
		if arg == "-" {
			expectedBareDashCount++
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		spec, _, hasEq, ok, flagErr := matchFlag(arg, byLong, byShort)
		if flagErr != nil || !ok {
			t.Fatalf("parseArgs(%q) succeeded despite invalid/unknown flag %q (ok=%v err=%v)", args, arg, ok, flagErr)
		}
		if spec.kind != flagBool && !hasEq {
			i++
		}
	}

	// Invariant: tokens after an unconsumed "--" always appear verbatim in positionals.
	if hasDashDash {
		if len(parsed.positionals) < len(expectedAfterDashDash) {
			t.Fatalf("parseArgs(%q): positionals %q shorter than tail after -- %q", args, parsed.positionals, expectedAfterDashDash)
		}
		gotTail := parsed.positionals[len(parsed.positionals)-len(expectedAfterDashDash):]
		if !slices.Equal(gotTail, expectedAfterDashDash) {
			t.Fatalf("parseArgs(%q): positionals tail %q != tokens after -- %q", args, gotTail, expectedAfterDashDash)
		}
	}

	// Invariant: bare "-" not consumed as a preceding flag's value always lands in positionals.
	gotBareDashCount := 0
	for _, pos := range parsed.positionals {
		if pos == "-" {
			gotBareDashCount++
		}
	}
	if gotBareDashCount < expectedBareDashCount {
		t.Fatalf("parseArgs(%q): got %d bare '-' in positionals %q, want at least %d", args, gotBareDashCount, parsed.positionals, expectedBareDashCount)
	}
}

func FuzzParseArgs(f *testing.F) {
	seeds := []string{
		"",
		"-",
		"--",
		"--help",
		"-h",
		"post\x00--title\x00hello\x00body",
		"--project\x00atlas\x00--json\x00reply\x00P0001\x00--relation=challenges\x00-",
		"-p\x00atlas\x00--as\x00agent\x00claim\x00I001\x00--expected-version\x003",
		"--project=lab/atlas\x00update\x00P0001\x00--ref\x00a\x00--ref\x00b\x00--expected-version\x00-1",
		"search\x00--limit=0\x00--offset=10\x00--history=false\x00query",
		"serve\x00--addr\x00127.0.0.1:0\x00--origin\x00https://example.com\x00--token-stdin",
		"connect\x00lab\x00https://example.com\x00--token\x00tok123",
		"since\x00--cursor\x00abc\x00--consumer\x00c1\x00--track\x00main",
		"--\x00-not-a-flag\x00--unknown=val",
		"--=\x00-=\x00--json=maybe\x00--flag",
		"--title\x00--\x00--json",
		"--title\x00-\x00-",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}

	specSets := [][]flagSpec{
		withGlobalSpecs(postCommonFlagSpecs...),
		withGlobalSpecs(append([]flagSpec{{name: "relation", kind: flagString}}, postCommonFlagSpecs...)...),
		withGlobalSpecs(append([]flagSpec{{name: "expected-version", kind: flagInt}}, postCommonFlagSpecs...)...),
		withGlobalSpecs(
			flagSpec{name: "track", kind: flagString},
			flagSpec{name: "history", kind: flagBool},
			flagSpec{name: "limit", kind: flagInt},
			flagSpec{name: "offset", kind: flagInt},
		),
		withGlobalSpecs(
			flagSpec{name: "addr", kind: flagString},
			flagSpec{name: "origin", kind: flagStringSlice},
			flagSpec{name: "token", kind: flagString},
			flagSpec{name: "token-stdin", kind: flagBool},
			flagSpec{name: "principal", kind: flagString},
		),
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		tokens := strings.Split(string(data), "\x00")
		if len(data) == 0 {
			tokens = nil
		}

		cmd, combined, err := splitCommand(tokens)
		if err != nil {
			assertInvalidError(t, "splitCommand", err)
		} else {
			if specs, ok := commandFlagSpecs(cmd); ok {
				assertParseArgsInvariants(t, combined, specs)
			}
			if specs, ok := lifecycleFlagSpecs(cmd); ok {
				assertParseArgsInvariants(t, combined, specs)
			}
			if specs, ok := maintenanceFlagSpecs(cmd); ok {
				assertParseArgsInvariants(t, combined, specs)
			}
			assertParseArgsInvariants(t, combined, globalFlagSpecs)
		}

		for _, specs := range specSets {
			assertParseArgsInvariants(t, tokens, specs)
		}
	})
}
