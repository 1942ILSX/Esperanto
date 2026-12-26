package access

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
)

func TestNormalizeError(t *testing.T) {
	if got := NormalizeError(nil, "req_1"); got != nil {
		t.Fatalf("NormalizeError(nil) = %+v, want nil", got)
	}

	t.Run("empty code filled and request_id attached without mutating input", func(t *testing.T) {
		orig := &core.Error{}
		got := NormalizeError(orig, "req_42")
		if got == nil {
			t.Fatal("NormalizeError returned nil")
		}
		if got.Code != core.ErrInternal {
			t.Fatalf("Code = %q, want %q", got.Code, core.ErrInternal)
		}
		if got.Message != "" {
			t.Fatalf("Message = %q, want empty (bare core.Error.Error returns e.Message)", got.Message)
		}
		if got.RequestID != "req_42" {
			t.Fatalf("RequestID = %q, want %q", got.RequestID, "req_42")
		}
		// Original error must not be mutated.
		if orig.Code != "" || orig.RequestID != "" {
			t.Fatalf("NormalizeError mutated input error: %+v", orig)
		}
	})

	t.Run("wrapped empty-message core.Error fills Message from outer error", func(t *testing.T) {
		orig := &core.Error{}
		wrapped := fmt.Errorf("outer context: %w", orig)
		got := NormalizeError(wrapped, "req_msg")
		if got.Code != core.ErrInternal || got.Message != "outer context: " || got.RequestID != "req_msg" {
			t.Fatalf("NormalizeError(wrapped empty) = %+v", got)
		}
	})

	t.Run("existing request_id preserved", func(t *testing.T) {
		orig := &core.Error{Code: core.ErrConflict, Message: "clash", RequestID: "req_orig"}
		got := NormalizeError(orig, "req_new")
		if got.Code != core.ErrConflict || got.Message != "clash" || got.RequestID != "req_orig" {
			t.Fatalf("NormalizeError = %+v, want code=conflict msg=clash req=req_orig", got)
		}
	})

	t.Run("wrapped core.Error unwrapped cleanly", func(t *testing.T) {
		wrapped := fmt.Errorf("outer: %w", &core.Error{Code: core.ErrNotFound, Message: "missing item"})
		got := NormalizeError(wrapped, "req_wrap")
		if got.Code != core.ErrNotFound || got.Message != "missing item" || got.RequestID != "req_wrap" {
			t.Fatalf("NormalizeError(wrapped) = %+v", got)
		}
	})

	t.Run("non-core error converted to internal with request_id", func(t *testing.T) {
		got := NormalizeError(errors.New("disk full"), "req_io")
		if got.Code != core.ErrInternal || got.Message != "disk full" || got.RequestID != "req_io" {
			t.Fatalf("NormalizeError(plain) = %+v", got)
		}
	})
}

type fakeSession struct {
	fail   error
	closed int
	id     string
}

func (s *fakeSession) Open(_ context.Context, _ config.ProjectRef, create bool) (Session, error) {
	if !create {
		return Session{}, errors.New("missing create flag for first post")
	}
	return Session{Executor: s, Close: func() error {
		s.closed++
		return errors.New("close failed")
	}}, nil
}

func (s *fakeSession) Execute(_ context.Context, req core.Request) (core.Result, error) {
	s.id = req.RequestID
	return core.Result{Latest: 1}, s.fail
}

func TestExecuteCloseFailure(t *testing.T) {
	for _, tc := range []struct {
		want string
		fail error
	}{
		{"close failed", nil},
		{"write failed", errors.New("write failed")},
	} {
		t.Run(tc.want, func(t *testing.T) {
			s := &fakeSession{fail: tc.fail}
			result, err := Execute(t.Context(), s, config.ProjectRef{Name: "atlas"}, core.Request{Op: core.OpPost, Body: "first"})
			var ce *core.Error
			if !errors.As(err, &ce) || ce.Message != tc.want || s.id == "" || s.id != ce.RequestID || result.Latest != 0 || s.closed != 1 {
				t.Fatalf("result=%+v, error=%+v, session=%+v", result, ce, s)
			}
		})
	}
}
