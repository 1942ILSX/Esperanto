package runtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/web"
)

func profileError(err error) error {
	code := core.ErrInternal
	switch {
	case errors.Is(err, config.ErrInvalidHome):
		code = core.ErrInvalid
	case errors.Is(err, config.ErrBusy), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		code = core.ErrUnavailable
	}
	return wrappedCoreError{core: &core.Error{Code: code, Message: err.Error()}, err: err}
}

// Connect verifies the server before handing credentials to the profile.
// Network I/O must never run under a configuration lock.
func Connect(ctx context.Context, settings config.Provider, alias, rawURL, token string) (core.Project, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if settings == nil {
		return core.Project{}, &core.Error{Code: core.ErrUnavailable, Message: "configuration provider is not configured"}
	}
	if err := core.ValidateProjectName(alias); err != nil {
		return core.Project{}, &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("invalid server alias: %v", err)}
	}
	origin, err := web.ParseOrigin(rawURL)
	if err != nil {
		return core.Project{}, &core.Error{Code: core.ErrInvalid, Message: err.Error()}
	}
	if !web.ValidToken(token) {
		return core.Project{}, &core.Error{Code: core.ErrInvalid, Message: "a valid authentication token is required"}
	}

	// Check that the profile is readable before contacting the server.
	// Remote profiles may have no filesystem paths at all.
	if _, _, err := settings.LookupServer(ctx, alias); err != nil {
		return core.Project{}, profileError(err)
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

	err = settings.PutServer(ctx, config.ServerConfig{
		Name: alias, URL: normalizedURL, Token: token, ProjectID: proj.ID,
	})
	if err != nil {
		return core.Project{}, profileError(err)
	}
	return proj, nil
}
