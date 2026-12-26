package backend_test

import (
	"context"
	"errors"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/backend"
	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/core"
)

type wrongProject struct {
	closed bool
}

func (*wrongProject) Project() core.Project { return core.Project{ID: "other", Name: "other"} }
func (p *wrongProject) Close() error        { p.closed = true; return nil }
func (*wrongProject) Execute(context.Context, core.Request) (core.Result, error) {
	panic("should never receive requests")
}

type brokenProvider struct {
	backend.Provider
	project backend.Project
}

func (p brokenProvider) Open(context.Context, config.Paths, string, bool) (backend.Project, error) {
	return p.project, nil
}

func TestOpenFailsClosed(t *testing.T) {
	bad := &wrongProject{}
	for _, tc := range []struct {
		provider backend.Provider
		code     string
	}{
		{nil, core.ErrUnavailable},
		{brokenProvider{}, core.ErrUnavailable},
		{brokenProvider{project: bad}, core.ErrConflict},
	} {
		p, err := backend.Open(t.Context(), tc.provider, config.Paths{}, "Example", false)
		var detail *core.Error
		if p != nil || !errors.As(err, &detail) || detail.Code != tc.code {
			t.Fatalf("Open = %v, %v, want %s", p, err, tc.code)
		}
	}
	if !bad.closed {
		t.Fatal("project not closed after rejected identity")
	}
}
