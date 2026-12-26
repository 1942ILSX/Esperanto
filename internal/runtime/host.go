package runtime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
	"github.com/1942ILSX/Esperanto/internal/web"
)

const (
	defaultUIAddr    = "127.0.0.1:0"
	defaultServeAddr = "127.0.0.1:8765"

	defaultStartupGrace     = 2 * time.Minute
	defaultHeartbeatTimeout = 45 * time.Second
	defaultReconnectGrace   = 15 * time.Second
	defaultTickInterval     = 1 * time.Second

	httpReadHeaderTimeout = 10 * time.Second
	httpReadTimeout       = 30 * time.Second
	httpWriteTimeout      = 60 * time.Second
	httpIdleTimeout       = 60 * time.Second
	httpShutdownTimeout   = 5 * time.Second

	configLockAttempts = 30
	configLockRetry    = 10 * time.Millisecond
)

const redactedValue = "[REDACTED]"

// ServerHandle represents a running or reused local ui/serve backend.
type ServerHandle struct {
	Origin         string
	LocalOrigin    string
	LoginCode      string // populated only for freshly started ephemeral UI
	Token          string
	Project        core.Project
	Mode           string // "ui" or "serve"
	ReusedExisting bool
	Done           <-chan struct{}
	stop           func(context.Context) error
}

// String redacts Token and LoginCode so logging ServerHandle (by value or
// pointer) never leaks secrets.
func (h ServerHandle) String() string {
	return fmt.Sprintf("ServerHandle{Origin:%q, LocalOrigin:%q, LoginCode:%s, Token:%s, Project:%+v, Mode:%q, ReusedExisting:%v}",
		h.Origin, h.LocalOrigin, redactSecret(h.LoginCode), redactSecret(h.Token), h.Project, h.Mode, h.ReusedExisting)
}

// GoString redacts Token and LoginCode for %#v formatting.
func (h ServerHandle) GoString() string {
	return h.String()
}

// Stop initiates graceful shutdown and waits until shutdown finishes or ctx
// expires. Calling Stop on a handle with ReusedExisting == true is a no-op so
// callers never terminate another process's server.
func (h *ServerHandle) Stop(ctx context.Context) error {
	if h == nil || h.stop == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return h.stop(ctx)
}

// UIOptions configures an ephemeral local Web UI backend.
type UIOptions struct {
	Paths            config.Paths
	ProjectName      string
	Addr             string        // default "127.0.0.1:0", MUST be literal loopback IP
	Principal        string        // default config.CurrentIdentity(os.Getenv)
	StartupGrace     time.Duration // default 2m
	HeartbeatTimeout time.Duration // default 45s
	ReconnectGrace   time.Duration // default 15s
	TickInterval     time.Duration // default 1s
}

// ServeOptions configures a long-running project HTTP server.
type ServeOptions struct {
	Paths         config.Paths
	ProjectName   string
	Addr          string            // default "127.0.0.1:8765"
	PublicOrigin  string            // optional HTTPS origin (e.g. behind reverse proxy)
	Token         string            // optional explicit token; auto-generated if empty
	Principal     string            // default "remote"
	LocalIdentity string            // optional host-local CLI identity; default config.CurrentIdentity(os.Getenv)
	Principals    map[string]string // optional multi-principal map
}

// String redacts Token and Principals secret values so logging ServeOptions
// never leaks secrets.
func (o ServeOptions) String() string {
	return fmt.Sprintf("ServeOptions{Paths:%+v, ProjectName:%q, Addr:%q, PublicOrigin:%q, Token:%s, Principal:%q, LocalIdentity:%q, Principals:%s}",
		o.Paths, o.ProjectName, o.Addr, o.PublicOrigin,
		redactSecret(o.Token), o.Principal, o.LocalIdentity, formatRedactedPrincipals(o.Principals))
}

// GoString redacts Token and Principals secret values for %#v formatting.
func (o ServeOptions) GoString() string {
	return o.String()
}

func redactSecret(s string) string {
	if s == "" {
		return `""`
	}
	return `"` + redactedValue + `"`
}

func formatRedactedPrincipals(principals map[string]string) string {
	if len(principals) == 0 {
		return "map[]"
	}
	names := make([]string, 0, len(principals))
	for name := range principals {
		names = append(names, name)
	}
	slices.Sort(names)
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = fmt.Sprintf("%q:%q", name, redactedValue)
	}
	return "map[" + strings.Join(parts, " ") + "]"
}

// StartUI starts an ephemeral loopback Web UI server for a local project, or
// attaches to an already-running ui/serve backend for that project without
// taking ownership of its lifecycle.
func (m Modules) StartUI(ctx context.Context, opts UIOptions) (*ServerHandle, error) {
	if m.UI == nil {
		return nil, &core.Error{Code: core.ErrUnavailable, Message: "no local UI is installed"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := config.ValidateName(opts.ProjectName); err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("invalid project name: %v", err)}
	}
	addr := opts.Addr
	if addr == "" {
		addr = defaultUIAddr
	}
	if _, err := parseLoopbackAddr(addr); err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	principal := opts.Principal
	if principal == "" {
		principal = config.CurrentIdentity(os.Getenv)
	}
	startupGrace := opts.StartupGrace
	if startupGrace <= 0 {
		startupGrace = defaultStartupGrace
	}
	heartbeatTimeout := opts.HeartbeatTimeout
	if heartbeatTimeout <= 0 {
		heartbeatTimeout = defaultHeartbeatTimeout
	}
	reconnectGrace := opts.ReconnectGrace
	if reconnectGrace <= 0 {
		reconnectGrace = defaultReconnectGrace
	}
	tickInterval := opts.TickInterval
	if tickInterval <= 0 {
		tickInterval = defaultTickInterval
	}

	runDir, err := opts.Paths.ProjectRunDir(opts.ProjectName)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	if err := checkProjectNameCase(opts.Paths.ProjectsDir(), opts.ProjectName); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(runDir, "backend.lock")
	epPath := filepath.Join(runDir, "endpoint.json")

	locked, err := IsLocked(lockPath)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("check backend lock: %v", err)}
	}
	if locked {
		return reuseExistingHandle(ctx, opts.ProjectName, epPath)
	}

	dbPath, err := opts.Paths.ProjectDB(opts.ProjectName)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	if _, statErr := os.Stat(dbPath); errors.Is(statErr, os.ErrNotExist) {
		return nil, &core.Error{
			Code:    core.ErrNotFound,
			Message: fmt.Sprintf("local project %q does not exist (create it with: esperanto --project %s post \"...\")", opts.ProjectName, opts.ProjectName),
		}
	}

	lock, acquired, err := tryAcquireWithRetry(ctx, lockPath)
	if err != nil {
		return nil, lockAcquireError("acquire backend lock", err)
	}
	if !acquired {
		return reuseExistingHandle(ctx, opts.ProjectName, epPath)
	}

	releaseLock := true
	defer func() {
		if releaseLock {
			_ = lock.Release()
		}
	}()

	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{
		Name:            opts.ProjectName,
		CreateIfMissing: false,
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, &core.Error{
				Code:    core.ErrNotFound,
				Message: fmt.Sprintf("local project %q does not exist (create it with: esperanto --project %s post \"...\")", opts.ProjectName, opts.ProjectName),
			}
		}
		return nil, &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("open local project %q: %v", opts.ProjectName, err)}
	}
	closeStore := true
	defer func() {
		if closeStore {
			_ = store.Close()
		}
	}()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, &core.Error{Code: core.ErrUnavailable, Message: fmt.Sprintf("listen on %q: %v", addr, err)}
	}
	closeLn := true
	defer func() {
		if closeLn {
			_ = ln.Close()
		}
	}()

	origin, err := loopbackOriginFromListener(ln)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}

	token := rand.Text()
	loginCode := rand.Text()
	stopCh := make(chan struct{})
	var stopOnce sync.Once
	triggerStop := func() {
		stopOnce.Do(func() {
			close(stopCh)
		})
	}

	watchdog := &uiWatchdog{
		startedAt:        time.Now(),
		startupGrace:     startupGrace,
		heartbeatTimeout: heartbeatTimeout,
		reconnectGrace:   reconnectGrace,
	}

	handler, err := web.NewHandler(web.Config{
		UI:                m.UI,
		Project:           store.Project(),
		Executor:          core.NewService(store),
		Token:             token,
		Principal:         principal,
		Origin:            origin,
		LoginCode:         loginCode,
		Ephemeral:         true,
		HeartbeatInterval: min(20*time.Second, heartbeatTimeout/2),
		OnHeartbeat:       watchdog.onHeartbeat,
		OnSessionChange:   watchdog.onSessionChange,
		OnQuit:            triggerStop,
	})
	if err != nil {
		return nil, &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("create web handler: %v", err)}
	}

	ep := EndpointInfo{
		Version:   web.APIVersion,
		Mode:      "ui",
		Origin:    origin,
		Project:   store.Project(),
		Token:     token,
		PID:       os.Getpid(),
		StartedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := WriteEndpoint(epPath, ep); err != nil {
		return nil, &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("write endpoint: %v", err)}
	}
	removeEP := true
	defer func() {
		if removeEP {
			_ = RemoveEndpoint(epPath)
		}
	}()

	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		WriteTimeout:      httpWriteTimeout,
		IdleTimeout:       httpIdleTimeout,
	}

	done := make(chan struct{})
	removeEP = false
	closeLn = false
	closeStore = false
	releaseLock = false

	var serveWG sync.WaitGroup
	serveWG.Add(1)
	go func() {
		defer serveWG.Done()
		defer func() { _ = ln.Close() }()
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			triggerStop()
		}
	}()

	go func() {
		defer close(done)
		ticker := time.NewTicker(tickInterval)
		defer ticker.Stop()

	loop:
		for {
			select {
			case <-stopCh:
				break loop
			case <-ctx.Done():
				break loop
			case now := <-ticker.C:
				if watchdog.shouldExit(now) {
					break loop
				}
			}
		}

		shutdownCtx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
		shutdownHTTPServer(shutdownCtx, httpSrv)
		cancel()
		serveWG.Wait()
		_ = RemoveEndpoint(epPath)
		_ = store.Close()
		_ = lock.Release()
	}()

	return &ServerHandle{
		Origin:    origin,
		LoginCode: loginCode,
		Token:     token,
		Project:   store.Project(),
		Mode:      "ui",
		Done:      done,
		stop: func(stopCtx context.Context) error {
			triggerStop()
			select {
			case <-done:
				return nil
			case <-stopCtx.Done():
				return stopCtx.Err()
			}
		},
	}, nil
}

// StartServe starts a long-running authenticated HTTP server for a local
// project. Browser disconnects never stop serve, and /api/v1/quit is disabled.
func (m Modules) StartServe(ctx context.Context, opts ServeOptions) (*ServerHandle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := config.ValidateName(opts.ProjectName); err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("invalid project name: %v", err)}
	}
	addr := opts.Addr
	if addr == "" {
		addr = defaultServeAddr
	}
	principal := opts.Principal
	if principal == "" {
		principal = "remote"
	}
	localIdentity := opts.LocalIdentity
	if localIdentity == "" {
		localIdentity = config.CurrentIdentity(os.Getenv)
	} else if strings.TrimSpace(localIdentity) == "" {
		return nil, &core.Error{Code: core.ErrInvalid, Message: "local identity must not be blank"}
	}

	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("invalid listen address %q: %v", addr, err)}
	}
	ip, ipErr := netip.ParseAddr(host)
	isLoopback := ipErr == nil && ip.IsLoopback()

	var publicOrigin *url.URL
	if opts.PublicOrigin != "" {
		publicOrigin, err = web.ParseOrigin(opts.PublicOrigin)
		if err != nil {
			return nil, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
		}
	}
	if !isLoopback && (publicOrigin == nil || publicOrigin.Scheme != "https") {
		return nil, &core.Error{
			Code:    core.ErrInvalid,
			Message: "non-loopback --addr requires --origin https://...",
		}
	}

	remoteToken := opts.Token
	if remoteToken == "" {
		remoteToken = rand.Text()
	} else if !web.ValidToken(remoteToken) {
		return nil, &core.Error{Code: core.ErrInvalid, Message: "invalid bearer token format"}
	}
	localToken := generateDistinctToken(remoteToken, opts.Principals)

	runDir, err := opts.Paths.ProjectRunDir(opts.ProjectName)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	if err := checkProjectNameCase(opts.Paths.ProjectsDir(), opts.ProjectName); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(runDir, "backend.lock")
	epPath := filepath.Join(runDir, "endpoint.json")

	locked, err := IsLocked(lockPath)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("check backend lock: %v", err)}
	}
	if locked {
		return nil, &core.Error{
			Code:    core.ErrConflict,
			Message: fmt.Sprintf("a backend is already running for project %q", opts.ProjectName),
		}
	}

	dbPath, err := opts.Paths.ProjectDB(opts.ProjectName)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	if _, statErr := os.Stat(dbPath); errors.Is(statErr, os.ErrNotExist) {
		return nil, &core.Error{
			Code:    core.ErrNotFound,
			Message: fmt.Sprintf("local project %q does not exist (create it with: esperanto --project %s post \"...\")", opts.ProjectName, opts.ProjectName),
		}
	}

	lock, acquired, err := tryAcquireWithRetry(ctx, lockPath)
	if err != nil {
		return nil, lockAcquireError("acquire backend lock", err)
	}
	if !acquired {
		return nil, &core.Error{
			Code:    core.ErrConflict,
			Message: fmt.Sprintf("a backend is already running for project %q", opts.ProjectName),
		}
	}
	releaseLock := true
	defer func() {
		if releaseLock {
			_ = lock.Release()
		}
	}()

	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{
		Name:            opts.ProjectName,
		CreateIfMissing: false,
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, &core.Error{
				Code:    core.ErrNotFound,
				Message: fmt.Sprintf("local project %q does not exist (create it with: esperanto --project %s post \"...\")", opts.ProjectName, opts.ProjectName),
			}
		}
		return nil, &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("open local project %q: %v", opts.ProjectName, err)}
	}
	closeStore := true
	defer func() {
		if closeStore {
			_ = store.Close()
		}
	}()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, &core.Error{Code: core.ErrUnavailable, Message: fmt.Sprintf("listen on %q: %v", addr, err)}
	}
	closeLn := true
	defer func() {
		if closeLn {
			_ = ln.Close()
		}
	}()

	var (
		origin      string
		localOrigin string
		localLn     net.Listener
	)
	if publicOrigin != nil {
		origin = publicOrigin.String()
		localLn, err = net.Listen("tcp", defaultUIAddr)
		if err != nil {
			return nil, &core.Error{Code: core.ErrUnavailable, Message: fmt.Sprintf("listen on local loopback: %v", err)}
		}
		defer func() {
			if closeLn && localLn != nil {
				_ = localLn.Close()
			}
		}()
		localOrigin, err = loopbackOriginFromListener(localLn)
		if err != nil {
			return nil, &core.Error{Code: core.ErrInternal, Message: err.Error()}
		}
	} else {
		origin, err = loopbackOriginFromListener(ln)
		if err != nil {
			return nil, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
		}
	}

	svc := core.NewService(store)
	publicHandler, err := web.NewHandler(web.Config{
		UI:         m.UI,
		Project:    store.Project(),
		Executor:   svc,
		Token:      remoteToken,
		Principal:  principal,
		Principals: opts.Principals,
		Origin:     origin,
	})
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("create web handler: %v", err)}
	}
	localHandlerOrigin := origin
	if localOrigin != "" {
		localHandlerOrigin = localOrigin
	}
	localHandler, err := web.NewHandler(web.Config{
		UI:        m.UI,
		Project:   store.Project(),
		Executor:  svc,
		Token:     localToken,
		Principal: localIdentity,
		Origin:    localHandlerOrigin,
	})
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("create local web handler: %v", err)}
	}

	ep := EndpointInfo{
		Version:     web.APIVersion,
		Mode:        "serve",
		Origin:      origin,
		LocalOrigin: localOrigin,
		Project:     store.Project(),
		Token:       localToken,
		PID:         os.Getpid(),
		StartedAt:   time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := WriteEndpoint(epPath, ep); err != nil {
		return nil, &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("write endpoint: %v", err)}
	}
	removeEP := true
	defer func() {
		if removeEP {
			_ = RemoveEndpoint(epPath)
		}
	}()

	var (
		servedPublicHandler http.Handler
		localSrv            *http.Server
	)
	if publicOrigin != nil {
		localURL, parseErr := web.ParseOrigin(localOrigin)
		if parseErr != nil {
			return nil, &core.Error{Code: core.ErrInternal, Message: parseErr.Error()}
		}
		servedPublicHandler = requireHostHandler(publicOrigin.Host, publicHandler)
		localSrv = &http.Server{
			Handler:           requireHostHandler(localURL.Host, localHandler),
			ReadHeaderTimeout: httpReadHeaderTimeout,
			ReadTimeout:       httpReadTimeout,
			WriteTimeout:      httpWriteTimeout,
			IdleTimeout:       httpIdleTimeout,
		}
	} else {
		servedPublicHandler = splitLocalTokenHandler(localToken, localHandler, publicHandler)
	}

	publicSrv := &http.Server{
		Handler:           servedPublicHandler,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		WriteTimeout:      httpWriteTimeout,
		IdleTimeout:       httpIdleTimeout,
	}

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	triggerStop := func() {
		stopOnce.Do(func() {
			close(stopCh)
		})
	}

	done := make(chan struct{})
	removeEP = false
	closeLn = false
	closeStore = false
	releaseLock = false

	var serveWG sync.WaitGroup
	serveWG.Add(1)
	go func() {
		defer serveWG.Done()
		defer func() { _ = ln.Close() }()
		if err := publicSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			triggerStop()
		}
	}()
	if localLn != nil && localSrv != nil {
		serveWG.Add(1)
		go func() {
			defer serveWG.Done()
			defer func() { _ = localLn.Close() }()
			if err := localSrv.Serve(localLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				triggerStop()
			}
		}()
	}

	go func() {
		defer close(done)
		select {
		case <-stopCh:
		case <-ctx.Done():
		}

		shutdownCtx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
		var swg sync.WaitGroup
		swg.Add(1)
		go func() {
			defer swg.Done()
			shutdownHTTPServer(shutdownCtx, publicSrv)
		}()
		if localSrv != nil {
			swg.Add(1)
			go func() {
				defer swg.Done()
				shutdownHTTPServer(shutdownCtx, localSrv)
			}()
		}
		swg.Wait()
		cancel()
		serveWG.Wait()
		_ = RemoveEndpoint(epPath)
		_ = store.Close()
		_ = lock.Release()
	}()

	return &ServerHandle{
		Origin:      origin,
		LocalOrigin: localOrigin,
		Token:       remoteToken,
		Project:     store.Project(),
		Mode:        "serve",
		Done:        done,
		stop: func(stopCtx context.Context) error {
			triggerStop()
			select {
			case <-done:
				return nil
			case <-stopCtx.Done():
				return stopCtx.Err()
			}
		},
	}, nil
}

// Connect verifies a live remote Esperanto server before saving its alias and
// token into config.json with 0o600 permissions. Tokens are never included in
// returned errors.
func Connect(ctx context.Context, paths config.Paths, alias, rawURL, token string) (core.Project, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(paths.Home) == "" {
		err := fmt.Errorf("%w: home directory is empty", config.ErrInvalidHome)
		return core.Project{}, wrappedCoreError{
			core: &core.Error{Code: core.ErrInvalid, Message: err.Error()},
			err:  err,
		}
	}
	if err := config.ValidateName(alias); err != nil {
		return core.Project{}, &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("invalid server alias: %v", err)}
	}
	origin, err := web.ParseOrigin(rawURL)
	if err != nil {
		return core.Project{}, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	if !web.ValidToken(token) {
		return core.Project{}, &core.Error{Code: core.ErrInvalid, Message: "a valid authentication token is required"}
	}

	normalizedURL := origin.String()
	client, err := web.NewClient(web.ClientConfig{
		Origin: normalizedURL,
		Token:  token,
	})
	if err != nil {
		return core.Project{}, &core.Error{Code: core.ErrInvalid, Message: "invalid server origin or token"}
	}

	checkCtx, cancel := withDefaultTimeout(ctx, remoteCheckTimeout)
	defer cancel()

	proj, err := client.CheckProject(checkCtx)
	if err != nil {
		return core.Project{}, err
	}

	configPath := paths.ConfigFile()
	lockPath := filepath.Join(paths.Home, "config.lock")
	lock, acquired, err := tryAcquireWithAttempts(ctx, lockPath, configLockAttempts, configLockRetry)
	if err != nil {
		return core.Project{}, lockAcquireError("acquire config lock", err)
	}
	if !acquired {
		return core.Project{}, &core.Error{Code: core.ErrUnavailable, Message: "config.json is busy; try again"}
	}
	defer func() { _ = lock.Release() }()

	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		return core.Project{}, &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("load config: %v", err)}
	}
	if cfg.Servers == nil {
		cfg.Servers = make(map[string]config.ServerConfig)
	}
	cfg.Servers[alias] = config.ServerConfig{
		Name:  alias,
		URL:   normalizedURL,
		Token: token,
	}
	if err := config.SaveConfig(configPath, cfg); err != nil {
		return core.Project{}, &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("save config: %v", err)}
	}
	return proj, nil
}

func reuseExistingHandle(ctx context.Context, projectName, epPath string) (*ServerHandle, error) {
	ep, _, err := connectRunningBackend(ctx, projectName, epPath)
	if err != nil {
		return nil, err
	}
	closed := make(chan struct{})
	close(closed)
	return &ServerHandle{
		Origin:         ep.Origin,
		LocalOrigin:    ep.LocalOrigin,
		Project:        ep.Project,
		Mode:           ep.Mode,
		ReusedExisting: true,
		Done:           closed,
		stop:           func(context.Context) error { return nil },
	}, nil
}

func shutdownHTTPServer(ctx context.Context, srv *http.Server) {
	if err := srv.Shutdown(ctx); err != nil {
		_ = srv.Close()
	}
}

func parseLoopbackAddr(addr string) (netip.Addr, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("invalid loopback address %q: %w", addr, err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return netip.Addr{}, fmt.Errorf("address %q must bind a literal loopback IP (e.g. 127.0.0.1:0 or [::1]:0)", addr)
	}
	return ip, nil
}

func loopbackOriginFromListener(ln net.Listener) (string, error) {
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return "", errors.New("listener address is not TCP")
	}
	if !tcpAddr.IP.IsLoopback() {
		return "", errors.New("bound listener address must be loopback")
	}
	raw := "http://" + ln.Addr().String()
	origin, err := web.ParseOrigin(raw)
	if err != nil {
		return "", err
	}
	return origin.String(), nil
}

func tryAcquireWithRetry(ctx context.Context, lockPath string) (*FileLock, bool, error) {
	return tryAcquireWithAttempts(ctx, lockPath, 4, 5*time.Millisecond)
}

func tryAcquireWithAttempts(ctx context.Context, lockPath string, attempts int, delay time.Duration) (*FileLock, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for attempt := range attempts {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		lock, acquired, err := TryAcquire(lockPath)
		if err != nil || acquired {
			return lock, acquired, err
		}
		if attempt < attempts-1 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, false, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return nil, false, nil
}

type wrappedCoreError struct {
	core *core.Error
	err  error
}

func (e wrappedCoreError) Error() string { return e.err.Error() }

func (e wrappedCoreError) Unwrap() []error { return []error{e.core, e.err} }

func checkProjectNameCase(projectsDir, name string) error {
	err := config.CheckProjectNameCase(projectsDir, name)
	if err == nil {
		return nil
	}
	code := core.ErrInternal
	if errors.Is(err, os.ErrExist) {
		code = core.ErrConflict
	}
	return wrappedCoreError{
		core: &core.Error{Code: code, Message: err.Error()},
		err:  err,
	}
}

func lockAcquireError(action string, err error) *core.Error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &core.Error{Code: core.ErrUnavailable, Message: fmt.Sprintf("%s: %v", action, err)}
	}
	return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("%s: %v", action, err)}
}

func generateDistinctToken(primary string, others map[string]string) string {
	for {
		tok := rand.Text()
		if tok == primary {
			continue
		}
		dup := false
		for _, other := range others {
			if tok == other {
				dup = true
				break
			}
		}
		if !dup {
			return tok
		}
	}
}

func splitLocalTokenHandler(localToken string, localHandler, publicHandler http.Handler) http.Handler {
	localDigest := sha256.Sum256([]byte("Bearer " + localToken))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authVals := r.Header.Values("Authorization")
		if len(authVals) == 1 {
			got := sha256.Sum256([]byte(authVals[0]))
			if subtle.ConstantTimeCompare(got[:], localDigest[:]) == 1 {
				localHandler.ServeHTTP(w, r)
				return
			}
		}
		publicHandler.ServeHTTP(w, r)
	})
}

func requireHostHandler(allowedHost string, next http.Handler) http.Handler {
	want := strings.ToLower(allowedHost)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.ToLower(r.Host) != want {
			web.SetSecurityHeaders(w.Header())
			if strings.HasPrefix(r.URL.Path, "/api/") {
				w.Header().Set(web.VersionHeader, web.APIVersion)
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"forbidden","message":"Unrecognized host for this listener."}}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}
