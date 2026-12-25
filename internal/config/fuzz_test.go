package config

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzValidateName(f *testing.F) {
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
		if err := ValidateName(name); err != nil {
			return
		}
		if name == "" {
			t.Fatalf("ValidateName(%q) accepted empty name", name)
		}
		if len(name) > 64 {
			t.Fatalf("ValidateName(%q) accepted name longer than 64 bytes (len=%d)", name, len(name))
		}
		if strings.ContainsAny(name, "/\\\x00") {
			t.Fatalf("ValidateName(%q) accepted forbidden path or NUL character", name)
		}
		if name == "." || name == ".." || strings.Contains(name, "..") {
			t.Fatalf("ValidateName(%q) accepted dot traversal segment", name)
		}
		if strings.HasSuffix(name, ".") {
			t.Fatalf("ValidateName(%q) accepted trailing dot", name)
		}
		if strings.TrimSpace(name) != name {
			t.Fatalf("ValidateName(%q) accepted leading or trailing whitespace", name)
		}
		if !utf8.ValidString(name) {
			t.Fatalf("ValidateName(%q) accepted invalid UTF-8", name)
		}
		stem := name
		if dot := strings.IndexByte(name, '.'); dot >= 0 {
			stem = name[:dot]
		}
		switch strings.ToUpper(stem) {
		case "CON", "PRN", "AUX", "NUL",
			"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
			"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
			t.Fatalf("ValidateName(%q) accepted Windows reserved device name", name)
		}
		joined := filepath.Join(base, name)
		if filepath.Dir(joined) != base || filepath.Base(joined) != name {
			t.Fatalf("ValidateName(%q) violated single-segment path safety: joined=%q dir=%q base=%q", name, joined, filepath.Dir(joined), filepath.Base(joined))
		}
	})
}

func FuzzParseProjectRef(f *testing.F) {
	seeds := []string{
		"atlas",
		"lab/atlas",
		"",
		"/",
		"a/b/c",
		"../x",
		"lab/..",
		"  lab/atlas  ",
		"lab/atlas\x00",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		ref, err := ParseProjectRef(raw)
		if err != nil {
			return
		}
		if strings.TrimSpace(raw) != raw {
			t.Fatalf("ParseProjectRef(%q) accepted leading or trailing whitespace", raw)
		}
		if ref.String() != raw {
			t.Fatalf("ParseProjectRef(%q).String() = %q, want %q", raw, ref.String(), raw)
		}
		if err := ValidateName(ref.Name); err != nil {
			t.Fatalf("ParseProjectRef(%q) accepted invalid project name %q: %v", raw, ref.Name, err)
		}
		if ref.IsRemote() {
			if err := ValidateName(ref.Server); err != nil {
				t.Fatalf("ParseProjectRef(%q) accepted invalid server alias %q: %v", raw, ref.Server, err)
			}
		}
		roundTrip, err := ParseProjectRef(ref.String())
		if err != nil {
			t.Fatalf("ParseProjectRef(%q) round-trip ParseProjectRef(%q) failed: %v", raw, ref.String(), err)
		}
		if roundTrip != ref {
			t.Fatalf("ParseProjectRef(%q) round-trip mismatch: got %+v, want %+v", raw, roundTrip, ref)
		}
	})
}
