package config

import (
	"path/filepath"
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

func TestEmptyPathsHomeRejected(t *testing.T) {
	var empty Paths
	if _, err := empty.ProjectRunDir("atlas"); err == nil {
		t.Fatal("empty Paths.ProjectRunDir succeeded, want error")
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
	if got := RedactURL("://not-a-url"); got != "[invalid origin]" {
		t.Errorf("RedactURL malformed = %q", got)
	}
	if got := RedactURL("https://example.org/api"); got != "https://example.org/api" {
		t.Errorf("RedactURL no-user = %q", got)
	}
	if got := RedactURL("https://u:secret@example.org/api?access_token=secret#fragment"); got != "https://example.org/api" {
		t.Errorf("RedactURL with-user = %q", got)
	}
}

func TestProjectRunDirInvalidNames(t *testing.T) {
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
		if runDir, err := paths.ProjectRunDir(name); err == nil {
			t.Errorf("ProjectRunDir(%q) = %q, want error", name, runDir)
		}
	}
}
