package core

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzValidateProjectName(f *testing.F) {
	seeds := []string{
		"atlas",
		"a_b-1.2",
		"",
		".",
		"..",
		"a/b",
		"a\\b",
		"atlas\x00",
		" lead",
		"trail ",
		"con",
		"émoji🚀",
		strings.Repeat("a", 128),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	base := filepath.FromSlash("/base")
	f.Fuzz(func(t *testing.T, name string) {
		if err := ValidateProjectName(name); err != nil {
			return
		}
		if name == "" {
			t.Fatalf("ValidateProjectName(%q) accepted empty name", name)
		}
		if len(name) > 64 {
			t.Fatalf("ValidateProjectName(%q) accepted name longer than 64 bytes (len=%d)", name, len(name))
		}
		if strings.ContainsAny(name, "/\\\x00") {
			t.Fatalf("ValidateProjectName(%q) accepted forbidden path or NUL character", name)
		}
		if name == "." || name == ".." || strings.Contains(name, "..") {
			t.Fatalf("ValidateProjectName(%q) accepted dot traversal segment", name)
		}
		if strings.HasSuffix(name, ".") {
			t.Fatalf("ValidateProjectName(%q) accepted trailing dot", name)
		}
		if strings.TrimSpace(name) != name {
			t.Fatalf("ValidateProjectName(%q) accepted leading or trailing whitespace", name)
		}
		if !utf8.ValidString(name) {
			t.Fatalf("ValidateProjectName(%q) accepted invalid UTF-8", name)
		}
		stem := name
		if dot := strings.IndexByte(name, '.'); dot >= 0 {
			stem = name[:dot]
		}
		switch strings.ToUpper(stem) {
		case "CON", "PRN", "AUX", "NUL",
			"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
			"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
			t.Fatalf("ValidateProjectName(%q) accepted Windows reserved device name", name)
		}
		joined := filepath.Join(base, name)
		if filepath.Dir(joined) != base || filepath.Base(joined) != name {
			t.Fatalf("ValidateProjectName(%q) violated single-segment path safety: joined=%q dir=%q base=%q", name, joined, filepath.Dir(joined), filepath.Base(joined))
		}
	})
}
