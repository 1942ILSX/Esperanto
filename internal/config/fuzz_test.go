package config

import (
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/core"
)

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
		if err := core.ValidateProjectName(ref.Name); err != nil {
			t.Fatalf("ParseProjectRef(%q) accepted invalid project name %q: %v", raw, ref.Name, err)
		}
		if ref.IsRemote() {
			if err := core.ValidateProjectName(ref.Server); err != nil {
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
