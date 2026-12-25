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
	paths *config.Paths
}

var _ cli.Connector = (*HybridConnector)(nil)

// NewHybridConnector returns a HybridConnector using paths when non-nil, or
// lazily resolving paths via config.ResolvePaths(os.Getenv) on each Open call.
func NewHybridConnector(paths *config.Paths) *HybridConnector {
	var cp *config.Paths
	if paths != nil {
		v := *paths
		cp = &v
	}
	return &HybridConnector{paths: cp}
}

func (c *HybridConnector) resolvePaths() (config.Paths, error) {
	if c != nil && c.paths != nil {
		return *c.paths, nil
	}
	paths, err := config.ResolvePaths(os.Getenv)
	if err != nil {
		code := core.ErrInternal
		if errors.Is(err, config.ErrInvalidHome) {
			code = core.ErrInvalid
		}
		return config.Paths{}, &core.Error{Code: code, Message: err.Error()}
	}
	return paths, nil
}

// Open returns a cli.Session for ref without ever falling back to SQLite when
// a remote reference is used or a local backend lock is held.
func (c *HybridConnector) Open(ctx context.Context, ref config.ProjectRef, createIfMissing bool) (cli.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	paths, err := c.resolvePaths()
	if err != nil {
		return cli.Session{}, err
	}

	if ref.IsRemote() {
		return openRemoteSession(ctx, paths, ref)
	}
	return openLocalSession(ctx, paths, ref.Name, createIfMissing)
}

func openRemoteSession(ctx context.Context, paths config.Paths, ref config.ProjectRef) (cli.Session, error) {
	cfg, err := config.LoadConfig(paths.ConfigFile())
	if err != nil {
		return cli.Session{}, &core.Error{
			Code:    core.ErrInternal,
			Message: fmt.Sprintf("load config: %v", err),
		}
	}
	srv, ok := cfg.Servers[ref.Server]
	if !ok {
		return cli.Session{}, &core.Error{
			Code:    core.ErrUnavailable,
			Message: fmt.Sprintf("remote server %q is not configured (run `esperanto connect %s URL`)", ref.Server, ref.Server),
		}
	}

	probeClient, err := web.NewClient(web.ClientConfig{
		Origin: srv.URL,
		Token:  srv.Token,
	})
	if err != nil {
		return cli.Session{}, &core.Error{
			Code:    core.ErrInvalid,
			Message: fmt.Sprintf("invalid configuration for remote server %q: %v", ref.Server, err),
		}
	}

	checkCtx, cancel := withDefaultTimeout(ctx, remoteCheckTimeout)
	defer cancel()

	proj, err := probeClient.CheckProject(checkCtx)
	if err != nil {
		return cli.Session{}, err
	}
	if proj.Name != ref.Name {
		return cli.Session{}, &core.Error{
			Code:    core.ErrConflict,
			Message: fmt.Sprintf("remote server %q hosts project %q, not %q", ref.Server, proj.Name, ref.Name),
		}
	}

	execClient, err := web.NewClient(web.ClientConfig{
		Origin:  srv.URL,
		Token:   srv.Token,
		Project: proj,
	})
	if err != nil {
		return cli.Session{}, &core.Error{
			Code:    core.ErrInternal,
			Message: fmt.Sprintf("configure remote client for %q: %v", ref.Server, err),
		}
	}
	return cli.Session{
		Executor: execClient,
		Close:    func() error { return nil },
		Mode:     "remote",
	}, nil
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

func checkNonDirAncestor(parent string) error {
	var prev string
	for cur := parent; cur != "" && cur != prev; prev, cur = cur, filepath.Dir(cur) {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("%q is not a directory", cur)
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func statMissing(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	// On Windows, stating a child under a regular file ancestor can return
	// ERROR_PATH_NOT_FOUND, which os classifies as os.ErrNotExist.
	if ancErr := checkNonDirAncestor(filepath.Dir(path)); ancErr != nil {
		return false, ancErr
	}
	return true, nil
}

func checkOrReuseLocalBackend(ctx context.Context, projectName, lockPath, epPath string) (cli.Session, bool, error) {
	for attempt := range 4 {
		lockMissing, lockStatErr := statMissing(lockPath)
		switch {
		case lockStatErr != nil:
			return cli.Session{}, false, &core.Error{
				Code:    core.ErrInternal,
				Message: fmt.Sprintf("stat backend lock for project %q: %v", projectName, lockStatErr),
			}
		case lockMissing:
			// Avoid creating runDir/lockPath when neither lock nor endpoint exists.
			if epMissing, epStatErr := statMissing(epPath); epStatErr != nil {
				return cli.Session{}, false, &core.Error{
					Code:    core.ErrInternal,
					Message: fmt.Sprintf("stat endpoint for project %q: %v", projectName, epStatErr),
				}
			} else if epMissing {
				return cli.Session{}, true, nil
			}
		default:
			locked, err := IsLocked(lockPath)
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
			if epMissing, epStatErr := statMissing(epPath); epStatErr != nil {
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
		lock, acquired, acqErr := TryAcquire(lockPath)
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
