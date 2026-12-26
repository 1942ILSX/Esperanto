// Package access executes one project operation for either a CLI command
// or an in-process client. Hosts provide the local and remote connectors.
package access

import (
	"context"
	"crypto/rand"
	"errors"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/backend"
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
)

// Session represents an open connection to a single project's Executor.
type Session struct {
	Project  core.Project
	Executor core.Executor
	Close    func() error
	Mode     string // "direct", "ui-reuse", "serve-reuse", "remote"
}

// Connector opens a Session for a local or remote project reference.
type Connector interface {
	Open(ctx context.Context, ref config.ProjectRef, createIfMissing bool) (Session, error)
}

// Execute opens one session and closes it before returning. A failed write
// may already have committed, including when Close itself fails. Preserve
// the request ID so callers can safely replay the same operation.
func Execute(ctx context.Context, connector Connector, ref config.ProjectRef, req core.Request) (result core.Result, err error) {
	if err := ctx.Err(); err != nil {
		return core.Result{}, err
	}
	if req.IsWrite() && req.RequestID == "" {
		req.RequestID = "req_" + rand.Text()
	}
	if connector == nil {
		return core.Result{}, &core.Error{Code: core.ErrUnavailable, Message: "project connector is not configured", RequestID: req.RequestID}
	}
	create := ref.ExpectedID == "" && !ref.IsRemote() && req.CanCreateProject()
	if create {
		if err := core.ValidateLocalCreateRequest(req); err != nil {
			return core.Result{}, NormalizeError(err, req.RequestID)
		}
		if !utf8.ValidString(core.IdentityFromContext(ctx)) {
			return core.Result{}, &core.Error{Code: core.ErrInvalid, Message: "identity must be valid UTF-8", RequestID: req.RequestID}
		}
	}
	sess, err := connector.Open(ctx, ref, create)
	if err != nil {
		return core.Result{}, NormalizeError(err, req.RequestID)
	}
	if sess.Close != nil {
		defer func() {
			if closeErr := sess.Close(); closeErr != nil && err == nil {
				result = core.Result{}
				err = NormalizeError(closeErr, req.RequestID)
			}
		}()
	}
	// Reject a mismatched handoff before passing its target to the backend.
	if ref.ExpectedID != "" && (sess.Project.ID != ref.ExpectedID || sess.Project.Name != ref.Name) {
		return core.Result{}, &core.Error{
			Code: core.ErrConflict, Message: "reference belongs to a different project, check the project ID and alias", RequestID: req.RequestID,
		}
	}
	if sess.Executor == nil {
		return core.Result{}, &core.Error{Code: core.ErrUnavailable, Message: "project connector returned nil executor", RequestID: req.RequestID}
	}
	result, err = sess.Executor.Execute(ctx, req)
	if err != nil {
		return core.Result{}, NormalizeError(err, req.RequestID)
	}
	return result, nil
}

// OpenDirect opens the selected backend after any local discovery checks.
func OpenDirect(ctx context.Context, b backend.Provider, paths config.Paths, name string, create bool) (Session, error) {
	project, err := backend.Open(ctx, b, paths.Home, name, create)
	if err != nil {
		return Session{}, err
	}
	return Session{Project: project.Project(), Executor: project, Close: project.Close, Mode: "direct"}, nil
}

// NormalizeError adds a missing request ID without modifying a shared error.
func NormalizeError(err error, requestID string) *core.Error {
	if err == nil {
		return nil
	}
	var ce *core.Error
	if errors.As(err, &ce) && ce != nil {
		cp := *ce
		if cp.Code == "" {
			cp.Code = core.ErrInternal
		}
		if cp.Message == "" {
			cp.Message = err.Error()
		}
		if cp.RequestID == "" && requestID != "" {
			cp.RequestID = requestID
		}
		return &cp
	}
	return &core.Error{
		Code:      core.ErrInternal,
		Message:   err.Error(),
		RequestID: requestID,
	}
}
