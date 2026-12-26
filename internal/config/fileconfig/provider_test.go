package fileconfig

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/config"
)

func TestProfileDoesNotCreateStateOnReadOrCancellation(t *testing.T) {
	home := filepath.Join(t.TempDir(), "missing")
	env := map[string]string{"ESPERANTO_HOME": home, "ESPERANTO_PROJECT": "lab/atlas"}
	p := Provider{Getenv: func(k string) string { return env[k] }}
	if p.DefaultProject() != "lab/atlas" || p.Identity() == "" {
		t.Fatal("missing profile identity or selection")
	}
	ctx := t.Context()
	if list, err := p.Servers(ctx); err != nil || len(list) != 0 {
		t.Fatalf("empty aliases: %v", err)
	}
	if _, found, err := p.LookupServer(ctx, "lab"); err != nil || found {
		t.Fatalf("unexpected alias: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := p.PutServer(canceled, config.ServerConfig{Name: "lab", URL: "https://example.test"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("PutServer = %v", err)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("profile created state")
	}
}

func TestProfileRejectsOversizedUpdateWithoutLosingPriorAlias(t *testing.T) {
	p := At(config.Paths{Home: t.TempDir()})
	ctx := t.Context()
	original := config.ServerConfig{Name: "lab", URL: "https://example.test", Token: "old-secret"}
	if err := p.PutServer(ctx, original); err != nil {
		t.Fatal(err)
	}
	large := original
	large.Token = strings.Repeat("x", maxConfigBytes)
	if err := p.PutServer(ctx, large); err == nil {
		t.Fatal("oversized replacement succeeded")
	}
	got, ok, err := p.LookupServer(ctx, "lab")
	if err != nil || !ok || got != original {
		t.Fatal("previous alias no longer readable")
	}
	list, err := p.Servers(ctx)
	if err != nil || list["lab"] != original.URL || len(list) != 1 {
		t.Fatal("expected exactly one origin without credentials")
	}
}
