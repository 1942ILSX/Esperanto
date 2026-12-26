package backend_test

import (
	"context"
	"errors"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/backend"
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

func (p brokenProvider) Open(context.Context, string, string, bool) (backend.Project, error) {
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
		p, err := backend.Open(t.Context(), tc.provider, "", "Example", false)
		var detail *core.Error
		if p != nil || !errors.As(err, &detail) || detail.Code != tc.code {
			t.Fatalf("Open = %v, %v, want %s", p, err, tc.code)
		}
	}
	if !bad.closed {
		t.Fatal("project not closed after rejected identity")
	}
}

type driftingProject struct {
	id     core.Project
	result core.Result
	calls  int
}

func (p *driftingProject) Project() core.Project { return p.id }
func (*driftingProject) Close() error            { return nil }
func (p *driftingProject) Execute(context.Context, core.Request) (core.Result, error) {
	p.calls++
	return p.result, nil
}

func TestProjectCannotSwitchDuringOperation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		change    func(*driftingProject)
		wantCalls int
	}{
		{"before execution", func(p *driftingProject) { p.id.ID = "another" }, 0},
		{"wrong ID", func(p *driftingProject) { p.result.Project.ID = "another" }, 1},
		{"wrong name", func(p *driftingProject) { p.result.Project.Name = "Another" }, 1},
		{"wrong schema", func(p *driftingProject) { p.result.SchemaVersion++ }, 1},
		{"wrong request", func(p *driftingProject) { p.result.RequestID = "another" }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := core.Project{ID: "p1", Name: "Example"}
			src := &driftingProject{id: want, result: core.Result{
				SchemaVersion: core.SchemaVersion, Project: want, RequestID: "r1", Post: &core.Post{Body: "private"},
			}}
			p, err := backend.Open(t.Context(), brokenProvider{project: src}, "", want.Name, false)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			tc.change(src)
			res, err := p.Execute(t.Context(), core.Request{Op: core.OpBrief, RequestID: "r1"})
			var detail *core.Error
			if !errors.As(err, &detail) || detail.Code != core.ErrConflict || detail.RequestID != "r1" || res.Post != nil {
				t.Fatalf("Execute = %+v, %v, want conflict with no data", res, err)
			}
			if src.calls != tc.wantCalls || p.Project() != want {
				t.Fatalf("got %d calls to %v, want %d to %v", src.calls, p.Project(), tc.wantCalls, want)
			}
		})
	}
}
