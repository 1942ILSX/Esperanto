package esperanto_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/1942ILSX/Esperanto"
	"github.com/1942ILSX/Esperanto/backend/sqlite"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/config/fileconfig"
	"github.com/1942ILSX/Esperanto/core"
)

func TestExecuteWithoutCLI(t *testing.T) {
	var streams bytes.Buffer
	home := filepath.Join(t.TempDir(), "profile")
	app := esperanto.App{
		Config:  profile{fileconfig.At(config.Paths{Home: home}), "wrong"},
		Backend: sqlite.New(),
		Stdout:  &streams, Stderr: &streams,
		OpenBrowser: func(string) error { t.Fatal("unexpected browser"); return nil },
	}
	ctx := t.Context()
	post := core.Request{Op: core.OpPost, Actor: "Mira", Body: "first", RequestID: "note-01"}
	for _, tc := range []struct {
		project string
		req     core.Request
		want    string
	}{
		{"", post, core.ErrInvalid},
		{"bad/name/path", post, core.ErrInvalid},
		{"unconfigured/atlas", post, core.ErrUnavailable},
		{"atlas", core.Request{Op: core.OpBrief}, core.ErrNotFound},
		{"atlas", core.Request{Op: core.OpPost, Body: " "}, core.ErrInvalid},
		{"atlas", core.Request{Op: core.OpPost, Body: "related", Target: "P0001"}, core.ErrNotFound},
		{"atlas", core.Request{Op: core.OpPost, Body: "related", Cites: []string{"P0001"}}, core.ErrNotFound},
		{"atlas", core.Request{Op: core.OpPost, Body: "related", Supports: []string{"P0001"}}, core.ErrNotFound},
		{"atlas", core.Request{Op: core.OpPost, Body: "related", Challenges: []string{"P0001"}}, core.ErrNotFound},
	} {
		_, err := app.Execute(ctx, tc.project, tc.req)
		var ce *core.Error
		if !errors.As(err, &ce) || ce.Code != tc.want || tc.req.RequestID != "" && ce.RequestID != tc.req.RequestID {
			t.Fatalf("Execute(%q, %+v) = %+v, want %s", tc.project, tc.req, ce, tc.want)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := app.Execute(canceled, "atlas", post); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled operation: %v", err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("invalid or canceled operation created local state: %v", err)
	}
	for i := 0; i < 2; i++ {
		got, err := app.Execute(ctx, "atlas", post)
		if err != nil || got.RequestID != post.RequestID || got.Project.Name != "atlas" || got.Post == nil || got.Post.ID != "P0001" || got.Post.Author != "Mira" {
			t.Fatalf("write #%d = %+v, %v", i, got, err)
		}
	}
	post.Body = "changed"
	var ce *core.Error
	if _, err := app.Execute(ctx, "atlas", post); !errors.As(err, &ce) || ce.Code != core.ErrConflict || ce.RequestID != post.RequestID {
		t.Fatalf("conflicting request: %+v", ce)
	}
	got, err := app.Execute(ctx, "atlas", core.Request{Op: core.OpReply, Target: "P0001", Body: "second"})
	if err != nil || got.RequestID == "" || got.Post == nil || got.Post.ID != "P0002" {
		t.Fatalf("reply = %+v, %v", got, err)
	}
	if streams.Len() != 0 {
		t.Fatal("native operations wrote to CLI streams")
	}
}
