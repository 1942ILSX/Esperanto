package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/filelock"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
	"github.com/1942ILSX/Esperanto/internal/web"
)

const (
	remoteCheckTimeout = 15 * time.Second
	localCheckTimeout  = 5 * time.Second
)

// HybridConnector routes local CLI invocations to an active local ui/serve
// backend when its lock is held, opens SQLite directly otherwise, and routes
// SERVER/PROJECT references over the authenticated HTTP client.
type HybridConnector struct {
	settings config.Provider
}

// Connector uses the selected profile for local discovery and remote aliases.
func (m Modules) Connector() *HybridConnector {
	return &HybridConnector{settings: m.Config}
}

// Open returns a cli.Session for ref without ever falling back to SQLite when
// a remote reference is used or a local backend lock is held.
func (c *HybridConnector) Open(ctx context.Context, ref config.ProjectRef, createIfMissing bool) (cli.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil || c.settings == nil {
		return cli.Session{}, &core.Error{Code: core.ErrUnavailable, Message: "configuration provider is not configured"}
	}
	if ref.IsRemote() {
		cfg, err := resolveRemote(ctx, c.settings, ref)
		if err != nil {
			return cli.Session{}, err
		}
		client, err := web.NewClient(cfg)
		if err != nil {
			return cli.Session{}, &core.Error{Code: core.ErrInternal, Message: "configure remote client"}
		}
		return cli.Session{Executor: client, Mode: "remote", Close: func() error { return nil }}, nil
	}
	paths, err := c.settings.Paths()
	if err != nil {
		return cli.Session{}, profileError(err)
	}
	return openLocalSession(ctx, paths, ref.Name, createIfMissing)
}

// resolveRemote verifies identity before either a CLI operation or a browser
// launch. Neither path may fall back to a local project on failure.
func resolveRemote(ctx context.Context, settings config.Provider, ref config.ProjectRef) (web.ClientConfig, error) {
	if settings == nil {
		return web.ClientConfig{}, &core.Error{Code: core.ErrUnavailable, Message: "configuration provider is not configured"}
	}
	srv, ok, err := settings.LookupServer(ctx, ref.Server)
	if err != nil {
		return web.ClientConfig{}, profileError(err)
	}
	if !ok {
		return web.ClientConfig{}, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("remote server %q is not configured (run `esperanto connect %s URL --token-stdin`)", ref.Server, ref.Server),
		}
	}

	probeClient, err := web.NewClient(web.ClientConfig{
		Origin: srv.URL,
		Token:  srv.Token,
	})
	if err != nil {
		return web.ClientConfig{}, &core.Error{
			Code:    core.ErrInvalid,
			Message: fmt.Sprintf("invalid configuration for remote server %q: %v", ref.Server, err),
		}
	}

	checkCtx, cancel := withDefaultTimeout(ctx, remoteCheckTimeout)
	defer cancel()

	proj, err := probeClient.CheckProject(checkCtx)
	if err != nil {
		return web.ClientConfig{}, err
	}
	if proj.Name != ref.Name {
		return web.ClientConfig{}, &core.Error{
			Code:    core.ErrConflict,
			Message: fmt.Sprintf("remote server %q hosts project %q, not %q", ref.Server, proj.Name, ref.Name),
		}
	}

	return web.ClientConfig{Origin: probeClient.Origin(), Token: srv.Token, Project: proj}, nil
}

func openLocalSession(ctx context.Context, paths config.Paths, projectName string, createIfMissing bool) (cli.Session, error) {
	runDir, err := paths.ProjectRunDir(projectName)
	if err != nil {
		return cli.Session{}, &core.Error{
			Code:    core.ErrInvalid,
			Message: err.Error(),
		}
	}
	lockPath := filepath.Join(runDir, "backend.lock")
	epPath := filepath.Join(runDir, "endpoint.json")

	sess, useDirect, err := checkOrReuseLocalBackend(ctx, projectName, lockPath, epPath)
	if err != nil {
		return cli.Session{}, err
	}
	if !useDirect {
		return sess, nil
	}

	dbPath, err := paths.ProjectDB(projectName)
	if err != nil {
		return cli.Session{}, &core.Error{
			Code:    core.ErrInvalid,
			Message: err.Error(),
		}
	}

	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{
		Name:            projectName,
		CreateIfMissing: createIfMissing,
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cli.Session{}, &core.Error{
				Code:    core.ErrNotFound,
				Message: fmt.Sprintf("local project %q does not exist (create it with: esperanto --project %s post \"...\")", projectName, projectName),
			}
		}
		if errors.Is(err, os.ErrExist) {
			return cli.Session{}, &core.Error{
				Code:    core.ErrConflict,
				Message: fmt.Sprintf("open local project %q: %v", projectName, err),
			}
		}
		return cli.Session{}, &core.Error{
			Code:    core.ErrInternal,
			Message: fmt.Sprintf("open local project %q: %v", projectName, err),
		}
	}

	return cli.Session{
		Executor: core.NewService(store),
		Close:    store.Close,
		Mode:     "direct",
	}, nil
}

func checkOrReuseLocalBackend(ctx context.Context, projectName, lockPath, epPath string) (cli.Session, bool, error) {
	for attempt := range 4 {
		lockMissing, lockStatErr := filelock.Missing(lockPath)
		switch {
		case lockStatErr != nil:
			return cli.Session{}, false, &core.Error{
				Code:    core.ErrInternal,
				Message: fmt.Sprintf("stat backend lock for project %q: %v", projectName, lockStatErr),
			}
		case lockMissing:
			// Avoid creating runDir/lockPath when neither lock nor endpoint exists.
			if epMissing, epStatErr := filelock.Missing(epPath); epStatErr != nil {
				return cli.Session{}, false, &core.Error{
					Code:    core.ErrInternal,
					Message: fmt.Sprintf("stat endpoint for project %q: %v", projectName, epStatErr),
				}
			} else if epMissing {
				return cli.Session{}, true, nil
			}
		default:
			locked, err := filelock.IsLocked(lockPath)
			if err != nil {
				return cli.Session{}, false, &core.Error{
					Code:    core.ErrInternal,
					Message: fmt.Sprintf("check backend lock for project %q: %v", projectName, err),
				}
			}
			if locked {
				sess, reuseErr := reuseSession(ctx, projectName, epPath)
				if reuseErr == nil {
					return sess, false, nil
				}
				var ce *core.Error
				if errors.As(reuseErr, &ce) && ce != nil && ce.Code == core.ErrConflict {
					return cli.Session{}, false, reuseErr
				}
				if attempt < 3 {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				return cli.Session{}, false, reuseErr
			}
			if epMissing, epStatErr := filelock.Missing(epPath); epStatErr != nil {
				return cli.Session{}, false, &core.Error{
					Code:    core.ErrInternal,
					Message: fmt.Sprintf("stat endpoint for project %q: %v", projectName, epStatErr),
				}
			} else if epMissing {
				return cli.Session{}, true, nil
			}
		}

		// A potentially stale endpoint.json exists; remove it only while holding
		// the exclusive backend lock so a racing live backend is never disrupted.
		lock, acquired, acqErr := filelock.TryAcquire(lockPath)
		if acqErr != nil {
			return cli.Session{}, false, &core.Error{
				Code:    core.ErrInternal,
				Message: fmt.Sprintf("acquire backend lock for stale endpoint cleanup: %v", acqErr),
			}
		}
		if acquired {
			_ = RemoveEndpoint(epPath)
			_ = lock.Release()
			return cli.Session{}, true, nil
		}
		if attempt < 3 {
			time.Sleep(5 * time.Millisecond)
		}
	}

	sess, err := reuseSession(ctx, projectName, epPath)
	if err != nil {
		return cli.Session{}, false, err
	}
	return sess, false, nil
}

func reuseSession(ctx context.Context, projectName, epPath string) (cli.Session, error) {
	ep, client, err := connectRunningBackend(ctx, projectName, epPath)
	if err != nil {
		return cli.Session{}, err
	}
	mode := "backend-reuse"
	switch ep.Mode {
	case "ui":
		mode = "ui-reuse"
	case "serve":
		mode = "serve-reuse"
	}
	return cli.Session{
		Executor: client,
		Close:    func() error { return nil },
		Mode:     mode,
	}, nil
}

func connectRunningBackend(ctx context.Context, projectName, epPath string) (EndpointInfo, *web.Client, error) {
	ep, err := ReadEndpoint(epPath)
	if err != nil {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("local backend for project %q holds its lock, but endpoint discovery failed: %v", projectName, err),
		}
	}
	if ep.Version != web.APIVersion {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrConflict,
			Message: fmt.Sprintf("local backend for project %q uses incompatible API version %q (expected %q)", projectName, ep.Version, web.APIVersion),
		}
	}
	if ep.Project.Name != projectName {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrConflict,
			Message: fmt.Sprintf("local backend endpoint project %q does not match requested project %q", ep.Project.Name, projectName),
		}
	}
	if !web.ValidToken(ep.Project.ID) || !web.ValidToken(ep.Token) {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("local backend endpoint for project %q is missing valid identity or token", projectName),
		}
	}

	origin := ep.LocalOrigin
	if origin == "" {
		origin = ep.Origin
	}
	parsedOrigin, err := web.ParseOrigin(origin)
	if err != nil || parsedOrigin.Scheme != "http" {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("local backend endpoint for project %q must use a loopback HTTP origin", projectName),
		}
	}
	ip, ipErr := netip.ParseAddr(parsedOrigin.Hostname())
	if ipErr != nil || !ip.IsLoopback() {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("local backend endpoint for project %q must use a loopback HTTP origin", projectName),
		}
	}
	origin = parsedOrigin.String()

	probeClient, err := web.NewClient(web.ClientConfig{
		Origin: origin,
		Token:  ep.Token,
	})
	if err != nil {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("local backend endpoint for project %q has an invalid origin or token", projectName),
		}
	}

	checkCtx, cancel := withDefaultTimeout(ctx, localCheckTimeout)
	defer cancel()

	proj, err := probeClient.CheckProject(checkCtx)
	if err != nil {
		var ce *core.Error
		if errors.As(err, &ce) && ce != nil {
			return EndpointInfo{}, nil, ce
		}
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("local backend for project %q is unreachable", projectName),
		}
	}
	if proj.ID != ep.Project.ID || proj.Name != projectName {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrConflict,
			Message: fmt.Sprintf("local backend project identity mismatch for %q", projectName),
		}
	}

	execClient, err := web.NewClient(web.ClientConfig{
		Origin:  origin,
		Token:   ep.Token,
		Project: proj,
	})
	if err != nil {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("failed to initialize client for local backend of project %q", projectName),
		}
	}
	return ep, execClient, nil
}

func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}
