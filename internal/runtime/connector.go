package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"path/filepath"
	"time"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/access"
	"github.com/1942ILSX/Esperanto/internal/filelock"
	"github.com/1942ILSX/Esperanto/internal/web"
)

const (
	remoteCheckTimeout = 15 * time.Second
	localCheckTimeout  = 5 * time.Second
)

// HybridConnector routes local CLI invocations to an active local ui/serve
// backend when its lock is held, opens the selected backend directly otherwise, and routes
// SERVER/PROJECT references over the authenticated HTTP client.
type HybridConnector struct {
	settings config.Provider
	backend  backend.Provider
}

// Connector uses the selected profile for local discovery and remote aliases.
func (m Modules) Connector() *HybridConnector {
	return &HybridConnector{settings: m.Config, backend: m.Backend}
}

// Open returns an access.Session for ref without ever falling back to direct mode when
// a remote reference is used or a local backend lock is held.
func (c *HybridConnector) Open(ctx context.Context, ref config.ProjectRef, createIfMissing bool) (access.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil || c.settings == nil {
		return access.Session{}, &core.Error{Code: core.ErrUnavailable, Message: "configuration provider is not configured"}
	}
	if ref.IsRemote() {
		cfg, err := resolveRemote(ctx, c.settings, ref, false)
		if err != nil {
			return access.Session{}, err
		}
		client, err := web.NewClient(cfg)
		if err != nil {
			return access.Session{}, &core.Error{Code: core.ErrInternal, Message: "configure remote client"}
		}
		return access.Session{Project: cfg.Project, Executor: client, Mode: "remote", Close: func() error { return nil }}, nil
	}
	if c.backend == nil {
		return access.Session{}, backend.Unavailable()
	}
	paths, err := c.settings.Paths()
	if err != nil {
		return access.Session{}, profileError(err)
	}
	return c.openLocalSession(ctx, paths, ref.Name, createIfMissing)
}

// resolveRemote verifies identity before either a CLI operation or a browser
// launch. Neither path may fall back to a local project on failure.
func resolveRemote(ctx context.Context, settings config.Provider, ref config.ProjectRef, requireUI bool) (web.ClientConfig, error) {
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

	if srv.Name != "" && srv.Name != ref.Server {
		return web.ClientConfig{}, &core.Error{Code: core.ErrConflict, Message: "configuration provider returned a different server alias"}
	}
	probeClient, err := web.NewClient(web.ClientConfig{
		Project: core.Project{Name: ref.Name, ID: srv.ProjectID},
		Origin:  srv.URL,
		Token:   srv.Token,
	})
	if err != nil {
		return web.ClientConfig{}, &core.Error{
			Code:    core.ErrInvalid,
			Message: fmt.Sprintf("invalid configuration for remote server %q: %v", ref.Server, err),
		}
	}

	checkCtx, cancel := withDefaultTimeout(ctx, remoteCheckTimeout)
	defer cancel()

	check := probeClient.CheckProject
	if requireUI {
		check = probeClient.CheckUI
	}
	proj, err := check(checkCtx)
	if err != nil {
		return web.ClientConfig{}, err
	}
	return web.ClientConfig{Origin: probeClient.Origin(), Token: srv.Token, Project: proj}, nil
}

func (c *HybridConnector) openLocalSession(ctx context.Context, paths config.Paths, projectName string, createIfMissing bool) (access.Session, error) {
	runDir, err := paths.ProjectRunDir(projectName)
	if err != nil {
		return access.Session{}, &core.Error{
			Code:    core.ErrInvalid,
			Message: err.Error(),
		}
	}
	lockPath := filepath.Join(runDir, "backend.lock")
	epPath := filepath.Join(runDir, "endpoint.json")

	sess, useDirect, err := checkOrReuseLocalBackend(ctx, projectName, lockPath, epPath)
	if err != nil {
		return access.Session{}, err
	}
	if !useDirect {
		return sess, nil
	}

	return access.OpenDirect(ctx, c.backend, paths, projectName, createIfMissing)
}

func checkOrReuseLocalBackend(ctx context.Context, projectName, lockPath, epPath string) (access.Session, bool, error) {
	for attempt := range 4 {
		lockMissing, lockStatErr := filelock.Missing(lockPath)
		switch {
		case lockStatErr != nil:
			return access.Session{}, false, &core.Error{
				Code:    core.ErrInternal,
				Message: fmt.Sprintf("stat backend lock for project %q: %v", projectName, lockStatErr),
			}
		case lockMissing:
			// Avoid creating runDir/lockPath when neither lock nor endpoint exists.
			if epMissing, epStatErr := filelock.Missing(epPath); epStatErr != nil {
				return access.Session{}, false, &core.Error{
					Code:    core.ErrInternal,
					Message: fmt.Sprintf("stat endpoint for project %q: %v", projectName, epStatErr),
				}
			} else if epMissing {
				return access.Session{}, true, nil
			}
		default:
			locked, err := filelock.IsLocked(lockPath)
			if err != nil {
				return access.Session{}, false, &core.Error{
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
					return access.Session{}, false, reuseErr
				}
				if attempt < 3 {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				return access.Session{}, false, reuseErr
			}
			if epMissing, epStatErr := filelock.Missing(epPath); epStatErr != nil {
				return access.Session{}, false, &core.Error{
					Code:    core.ErrInternal,
					Message: fmt.Sprintf("stat endpoint for project %q: %v", projectName, epStatErr),
				}
			} else if epMissing {
				return access.Session{}, true, nil
			}
		}

		// A potentially stale endpoint.json exists; remove it only while holding
		// the exclusive backend lock so a racing live backend is never disrupted.
		lock, acquired, acqErr := filelock.TryAcquire(lockPath)
		if acqErr != nil {
			return access.Session{}, false, &core.Error{
				Code:    core.ErrInternal,
				Message: fmt.Sprintf("acquire backend lock for stale endpoint cleanup: %v", acqErr),
			}
		}
		if acquired {
			_ = RemoveEndpoint(epPath)
			_ = lock.Release()
			return access.Session{}, true, nil
		}
		if attempt < 3 {
			time.Sleep(5 * time.Millisecond)
		}
	}

	sess, err := reuseSession(ctx, projectName, epPath)
	if err != nil {
		return access.Session{}, false, err
	}
	return sess, false, nil
}

func reuseSession(ctx context.Context, projectName, epPath string) (access.Session, error) {
	ep, client, err := connectRunningBackend(ctx, projectName, epPath, false)
	if err != nil {
		return access.Session{}, err
	}
	mode := "backend-reuse"
	switch ep.Mode {
	case "ui":
		mode = "ui-reuse"
	case "serve":
		mode = "serve-reuse"
	}
	return access.Session{
		Project:  ep.Project,
		Executor: client,
		Close:    func() error { return nil },
		Mode:     mode,
	}, nil
}

func connectRunningBackend(ctx context.Context, projectName, epPath string, requireUI bool) (EndpointInfo, *web.Client, error) {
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
	if err != nil || !isLoopbackHTTPOrigin(parsedOrigin) {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("local backend endpoint for project %q must use a loopback HTTP origin", projectName),
		}
	}
	origin = parsedOrigin.String()

	client, err := web.NewClient(web.ClientConfig{
		Project: ep.Project,
		Origin:  origin,
		Token:   ep.Token,
	})
	if err != nil {
		return EndpointInfo{}, nil, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("local backend endpoint for project %q has an invalid origin or token", projectName),
		}
	}

	checkCtx, cancel := withDefaultTimeout(ctx, localCheckTimeout)
	defer cancel()

	check := client.CheckProject
	if requireUI {
		check = client.CheckUI
	}
	if _, err := check(checkCtx); err != nil {
		return EndpointInfo{}, nil, err
	}
	return ep, client, nil
}

func isLoopbackHTTPOrigin(u *url.URL) bool {
	if u == nil || u.Scheme != "http" {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err == nil && ip.IsLoopback()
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
