package contract

import (
	"context"
	"crypto/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/runtime"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
	"github.com/1942ILSX/Esperanto/internal/web"
)

// principalClient dispatches requests using a Bearer token that matches the
// authenticated identity attached via core.WithIdentity. Identity is always
// derived server-side from Config.Principals, never from a spoofed header.
type principalClient struct {
	defaultClient *web.Client
	byPrincipal   map[string]*web.Client
}

func newPrincipalClient(t *testing.T, origin string, project core.Project, defaultToken string, principals map[string]string) *principalClient {
	t.Helper()
	defaultClient, err := web.NewClient(web.ClientConfig{
		Origin:  origin,
		Token:   defaultToken,
		Project: project,
	})
	if err != nil {
		t.Fatalf("web.NewClient(default): %v", err)
	}
	checked, err := defaultClient.CheckProject(context.Background())
	if err != nil {
		t.Fatalf("CheckProject: %v", err)
	}
	if checked != project {
		t.Fatalf("CheckProject = %+v, want %+v", checked, project)
	}
	byPrincipal := make(map[string]*web.Client, len(principals))
	for name, tok := range principals {
		c, err := web.NewClient(web.ClientConfig{
			Origin:  origin,
			Token:   tok,
			Project: checked,
		})
		if err != nil {
			t.Fatalf("web.NewClient(%q): %v", name, err)
		}
		byPrincipal[name] = c
	}
	return &principalClient{
		defaultClient: defaultClient,
		byPrincipal:   byPrincipal,
	}
}

func (p *principalClient) Execute(ctx context.Context, req core.Request) (core.Result, error) {
	if c, ok := p.byPrincipal[core.IdentityFromContext(ctx)]; ok {
		return c.Execute(ctx, req)
	}
	return p.defaultClient.Execute(ctx, req)
}

func syntheticTokens() (defaultToken string, principals map[string]string) {
	return rand.Text(), map[string]string{
		"alice-id":   rand.Text(),
		"other-user": rand.Text(),
	}
}

func TestUIHTTPContract(t *testing.T) {
	RunSuite(t, func(t *testing.T, name string) core.Executor {
		t.Helper()
		store, err := sqlite.Open(filepath.Join(t.TempDir(), name+".db"), sqlite.OpenOptions{
			Name:            name,
			CreateIfMissing: true,
		})
		if err != nil {
			t.Fatalf("sqlite.Open(%q): %v", name, err)
		}
		// Register store cleanup first so t.Cleanup closes the HTTP server before SQLite.
		t.Cleanup(func() { _ = store.Close() })

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		origin := "http://" + ln.Addr().String()
		defaultToken, principals := syntheticTokens()

		h, err := web.NewHandler(web.Config{
			Project:    store.Project(),
			Executor:   core.NewService(store),
			Token:      defaultToken,
			Principal:  "local",
			Principals: principals,
			Origin:     origin,
		})
		if err != nil {
			_ = ln.Close()
			t.Fatalf("web.NewHandler: %v", err)
		}

		ts := &httptest.Server{
			Listener: ln,
			Config:   &http.Server{Handler: h},
		}
		ts.Start()
		t.Cleanup(ts.Close)

		return newPrincipalClient(t, origin, store.Project(), defaultToken, principals)
	})
}

func TestRemoteServeContract(t *testing.T) {
	RunSuite(t, func(t *testing.T, name string) core.Executor {
		t.Helper()
		paths := config.Paths{Home: t.TempDir()}
		dbPath, err := sqlite.ProjectDB(paths.Home, name)
		if err != nil {
			t.Fatalf("ProjectDB(%q): %v", name, err)
		}
		store, err := sqlite.Open(dbPath, sqlite.OpenOptions{
			Name:            name,
			CreateIfMissing: true,
		})
		if err != nil {
			t.Fatalf("sqlite.Open(%q): %v", name, err)
		}
		if err := store.Close(); err != nil {
			t.Fatalf("store.Close(%q): %v", name, err)
		}

		defaultToken, principals := syntheticTokens()
		handle, err := runtime.Modules{Backend: sqlite.Backend{}}.StartServe(context.Background(), runtime.ServeOptions{
			LocalIdentity: "host",
			Paths:         paths,
			ProjectName:   name,
			Addr:          "127.0.0.1:0",
			Token:         defaultToken,
			Principal:     "remote",
			Principals:    principals,
		})
		if err != nil {
			t.Fatalf("StartServe(%q): %v", name, err)
		}
		t.Cleanup(func() { _ = handle.Stop(context.Background()) })

		return newPrincipalClient(t, handle.Origin, handle.Project, defaultToken, principals)
	})
}
