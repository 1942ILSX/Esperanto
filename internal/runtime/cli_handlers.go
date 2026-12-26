package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/web"
)

const maxTokenStdinBytes = 1024

// CLIHandlers returns cli.LifecycleHandlers wired to StartUI, StartServe, and
// Connect. openBrowser may be nil when automatic browser launching is disabled.
func (m Modules) CLIHandlers(openBrowser func(string) error) cli.LifecycleHandlers {
	return cli.LifecycleHandlers{
		UI: func(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions, args []string) error {
			return m.runUICommand(ctx, app, ref, opts, args, openBrowser)
		},
		Serve: func(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions, args []string) error {
			return m.runServeCommand(ctx, app, ref, opts, args)
		},
		Connect: func(ctx context.Context, app *cli.App, opts cli.LifecycleOptions, args []string) error {
			return runConnectCommand(ctx, app, opts, args)
		},
	}
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(val string) error {
	*s = append(*s, val)
	return nil
}

func (m Modules) runUICommand(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions, args []string, openBrowser func(string) error) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", "", "")
	uiDir := uiDirectoryFlag(fs)
	noOpen := fs.Bool("no-open", false, "")
	if err := fs.Parse(args); err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("invalid ui flags: %v", err)}
	}
	if fs.NArg() != 0 {
		return &core.Error{Code: core.ErrInvalid, Message: "ui takes no positional arguments"}
	}
	addrSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "addr" {
			addrSet = true
		}
	})

	if ref.IsRemote() {
		if addrSet {
			return &core.Error{Code: core.ErrInvalid, Message: "--addr cannot be used with a remote project"}
		}
		if *uiDir != "" {
			return &core.Error{Code: core.ErrInvalid, Message: "--ui-dir cannot be used with a remote project"}
		}
		cfg, err := resolveRemote(ctx, app.Settings(), ref, true)
		if err != nil {
			return err
		}
		remoteURL := cfg.Origin
		if opts.JSON {
			out := struct {
				SchemaVersion  int          `json:"schema_version"`
				Mode           string       `json:"mode"`
				Origin         string       `json:"origin"`
				Project        core.Project `json:"project"`
				ReusedExisting bool         `json:"reused_existing"`
			}{
				SchemaVersion:  core.SchemaVersion,
				Mode:           "remote",
				Origin:         remoteURL,
				Project:        cfg.Project,
				ReusedExisting: true,
			}
			if err := writeJSON(app.Stdout(), out); err != nil {
				return err
			}
		} else {
			if err := writeTextf(app.Stdout(), "Remote project %s is served at: %s\n", ref.String(), remoteURL); err != nil {
				return err
			}
		}
		if !*noOpen && openBrowser != nil {
			if err := openBrowser(remoteURL); err != nil {
				fmt.Fprintf(app.Stderr(), "warning: could not open browser: %v\n", err)
			}
		}
		return nil
	}

	if m.Backend == nil {
		return backend.Unavailable()
	}
	paths, err := app.ResolvePaths()
	if err != nil {
		code := core.ErrInternal
		if errors.Is(err, config.ErrInvalidHome) {
			code = core.ErrInvalid
		}
		return &core.Error{Code: code, Message: err.Error()}
	}

	if *uiDir != "" {
		root, err := m.mountUI(*uiDir)
		if err != nil {
			return err
		}
		defer root.Close()
	}
	handle, err := m.StartUI(ctx, UIOptions{
		Paths:       paths,
		ProjectName: ref.Name,
		Addr:        *addr,
		Principal:   app.Settings().Identity(),
	})
	if err != nil {
		return err
	}

	if *uiDir != "" && handle.ReusedExisting {
		return &core.Error{Code: core.ErrConflict, Message: "--ui-dir requires a new UI host, this project is already running"}
	}
	if opts.JSON {
		out := struct {
			SchemaVersion  int          `json:"schema_version"`
			Mode           string       `json:"mode"`
			Origin         string       `json:"origin"`
			Project        core.Project `json:"project"`
			ReusedExisting bool         `json:"reused_existing"`
			LoginCode      string       `json:"login_code,omitempty"`
		}{
			SchemaVersion:  core.SchemaVersion,
			Mode:           handle.Mode,
			Origin:         handle.Origin,
			Project:        handle.Project,
			ReusedExisting: handle.ReusedExisting,
			LoginCode:      handle.LoginCode,
		}
		if err := writeJSON(app.Stdout(), out); err != nil {
			stopOwnedHandle(handle)
			return err
		}
	} else {
		if handle.ReusedExisting {
			if err := writeTextf(app.Stdout(), "Reusing running %s backend for %s: %s\n", handle.Mode, handle.Project.Name, handle.Origin); err != nil {
				return err
			}
		} else {
			if err := writeTextf(app.Stdout(), "Esperanto UI for %s: %s\n", handle.Project.Name, handle.Origin); err != nil {
				stopOwnedHandle(handle)
				return err
			}
			if handle.LoginCode != "" {
				if err := writeTextf(app.Stdout(), "One-time sign-in code: %s\n", handle.LoginCode); err != nil {
					stopOwnedHandle(handle)
					return err
				}
			}
		}
	}

	if !*noOpen && openBrowser != nil {
		if err := openBrowser(handle.Origin); err != nil {
			fmt.Fprintf(app.Stderr(), "warning: could not open browser: %v\n", err)
		}
	}
	if handle.ReusedExisting {
		return nil
	}
	<-handle.Done
	return nil
}

func (m Modules) runServeCommand(ctx context.Context, app *cli.App, ref config.ProjectRef, opts cli.LifecycleOptions, args []string) error {
	if ref.IsRemote() {
		return &core.Error{
			Code:    core.ErrInvalid,
			Message: fmt.Sprintf("serve only hosts local projects (got remote project %q)", ref.String()),
		}
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", "", "")
	uiDir := uiDirectoryFlag(fs)
	apiOnly := fs.Bool("api-only", false, "")
	var origins stringSliceFlag
	fs.Var(&origins, "origin", "")
	tokenFlag := fs.String("token", "", "")
	tokenStdin := fs.Bool("token-stdin", false, "")
	principal := fs.String("principal", "", "")
	if err := fs.Parse(args); err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("invalid serve flags: %v", err)}
	}
	if fs.NArg() != 0 {
		return &core.Error{Code: core.ErrInvalid, Message: "serve takes no positional arguments"}
	}
	if *apiOnly && *uiDir != "" {
		return &core.Error{Code: core.ErrInvalid, Message: "--api-only and --ui-dir cannot be combined"}
	}
	if *apiOnly {
		m.UI = nil
	}
	if len(origins) > 1 {
		return &core.Error{Code: core.ErrInvalid, Message: "serve supports at most one --origin value"}
	}
	var publicOrigin string
	if len(origins) == 1 {
		publicOrigin = origins[0]
	}

	var tokenSet bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "token" {
			tokenSet = true
		}
	})
	token, err := readTokenFlags(app, *tokenFlag, tokenSet, *tokenStdin, true)
	if err != nil {
		return err
	}
	generated := token == ""

	if m.Backend == nil {
		return backend.Unavailable()
	}
	paths, err := app.ResolvePaths()
	if err != nil {
		code := core.ErrInternal
		if errors.Is(err, config.ErrInvalidHome) {
			code = core.ErrInvalid
		}
		return &core.Error{Code: code, Message: err.Error()}
	}

	if *uiDir != "" {
		root, err := m.mountUI(*uiDir)
		if err != nil {
			return err
		}
		defer root.Close()
	}
	handle, err := m.StartServe(ctx, ServeOptions{
		Paths:         paths,
		ProjectName:   ref.Name,
		Addr:          *addr,
		PublicOrigin:  publicOrigin,
		Token:         token,
		Principal:     *principal,
		LocalIdentity: app.Settings().Identity(),
	})
	if err != nil {
		return err
	}

	outToken := ""
	if generated {
		outToken = handle.Token
	}

	if opts.JSON {
		out := struct {
			SchemaVersion int          `json:"schema_version"`
			Mode          string       `json:"mode"`
			Origin        string       `json:"origin"`
			LocalOrigin   string       `json:"local_origin,omitempty"`
			Project       core.Project `json:"project"`
			Token         string       `json:"token,omitempty"`
		}{
			SchemaVersion: core.SchemaVersion,
			Mode:          handle.Mode,
			Origin:        handle.Origin,
			LocalOrigin:   handle.LocalOrigin,
			Project:       handle.Project,
			Token:         outToken,
		}
		if err := writeJSON(app.Stdout(), out); err != nil {
			stopOwnedHandle(handle)
			return err
		}
	} else {
		if err := writeTextf(app.Stdout(), "Serving project %s (%s) at: %s\n", handle.Project.Name, handle.Project.ID, handle.Origin); err != nil {
			stopOwnedHandle(handle)
			return err
		}
		if handle.LocalOrigin != "" {
			if err := writeTextf(app.Stdout(), "Local CLI origin: %s\n", handle.LocalOrigin); err != nil {
				stopOwnedHandle(handle)
				return err
			}
		}
		if generated {
			if err := writeTextf(app.Stdout(), "Generated bearer token (shown once, keep private): %s\n", outToken); err != nil {
				stopOwnedHandle(handle)
				return err
			}
		}
	}

	<-handle.Done
	return nil
}

func runConnectCommand(ctx context.Context, app *cli.App, opts cli.LifecycleOptions, args []string) error {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	tokenFlag := fs.String("token", "", "")
	tokenStdin := fs.Bool("token-stdin", false, "")
	if err := fs.Parse(args); err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("invalid connect flags: %v", err)}
	}
	if fs.NArg() != 2 {
		return &core.Error{Code: core.ErrInvalid, Message: "connect requires NAME and URL"}
	}
	alias := fs.Arg(0)
	rawURL := fs.Arg(1)

	origin, err := web.ParseOrigin(rawURL)
	if err != nil {
		return &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	var tokenSet bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "token" {
			tokenSet = true
		}
	})
	token, err := readTokenFlags(app, *tokenFlag, tokenSet, *tokenStdin, false)
	if err != nil {
		return err
	}

	proj, err := Connect(ctx, app.Settings(), alias, origin.String(), token)
	if err != nil {
		return err
	}

	if opts.JSON {
		out := struct {
			SchemaVersion int          `json:"schema_version"`
			Server        string       `json:"server"`
			URL           string       `json:"url"`
			Project       core.Project `json:"project"`
		}{
			SchemaVersion: core.SchemaVersion,
			Server:        alias,
			URL:           origin.String(),
			Project:       proj,
		}
		return writeJSON(app.Stdout(), out)
	}
	return writeTextf(app.Stdout(), "Connected %s -> %s (project %s, %s)\n", alias, origin.String(), proj.Name, proj.ID)
}

func readTokenFlags(app *cli.App, tokenFlag string, tokenSet, tokenStdin, allowEmpty bool) (string, error) {
	if tokenSet && tokenStdin {
		return "", &core.Error{
			Code:    core.ErrInvalid,
			Message: "cannot use both --token and --token-stdin",
		}
	}
	if tokenStdin {
		return readBoundedToken(app.Stdin())
	}
	if tokenSet {
		if !web.ValidToken(tokenFlag) {
			return "", &core.Error{
				Code:    core.ErrInvalid,
				Message: "invalid token format",
			}
		}
		fmt.Fprintln(app.Stderr(), "warning: --token exposes secrets in process listings; prefer --token-stdin")
		return tokenFlag, nil
	}
	if !allowEmpty {
		return "", &core.Error{
			Code:    core.ErrInvalid,
			Message: "token is required (pass --token or --token-stdin)",
		}
	}
	return "", nil
}

func readBoundedToken(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxTokenStdinBytes+1))
	if err != nil {
		return "", &core.Error{
			Code:    core.ErrInternal,
			Message: fmt.Sprintf("read token from stdin: %v", err),
		}
	}
	if len(data) > maxTokenStdinBytes {
		return "", &core.Error{
			Code:    core.ErrTooLarge,
			Message: "token from stdin exceeds 1024 bytes",
		}
	}
	tok := strings.TrimSpace(string(data))
	if tok == "" {
		return "", &core.Error{
			Code:    core.ErrInvalid,
			Message: "token from stdin must not be empty",
		}
	}
	if !web.ValidToken(tok) {
		return "", &core.Error{
			Code:    core.ErrInvalid,
			Message: "invalid token format",
		}
	}
	return tok, nil
}

func stopOwnedHandle(h *ServerHandle) {
	if h == nil || h.ReusedExisting {
		return
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = h.Stop(stopCtx)
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("encode json output: %v", err)}
	}
	return nil
}

func writeTextf(w io.Writer, format string, args ...any) error {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return &core.Error{Code: core.ErrInternal, Message: fmt.Sprintf("write output: %v", err)}
	}
	return nil
}
