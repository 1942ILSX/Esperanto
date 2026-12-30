package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func TestReviewContextNegotiation(t *testing.T) {
	item := core.Item{ID: "I001", ImplementationVersion: 3, VerifiedImplementationVersion: 2, VerificationKind: core.VerificationOrdinary}
	items := []core.Item{item}
	posts := []core.Post{{ID: "P0002", Preview: "Revised"}}
	h := newTestHandler(t, Config{Executor: &stubExecutor{fn: func(_ context.Context, req core.Request) (core.Result, error) {
		if req.Op == core.OpImplement {
			return core.Result{}, &core.Error{Code: core.ErrConflict, CurrentItem: &item}
		}
		return core.Result{SchemaVersion: core.SchemaVersion, Project: testProject, Item: &item, Items: items, NeedsYou: items, Waiting: items,
			Posts: posts, RecentDecisions: posts, Backlinks: posts}, nil
	}}})
	for _, op := range []string{core.OpBrief, core.OpImplement} {
		for _, extended := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", strings.NewReader(`{"op":"`+op+`"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+testToken)
			req.Header.Set(ProjectHeader, testProject.ID)
			req.Header.Set(VersionHeader, APIVersion)
			req.Header.Set(pageInfoHeader, "1")
			req.Header.Set(historyHeader, "1")
			if extended {
				req.Header.Set(reviewContextHeader, "1")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			wantStatus, count := http.StatusOK, 4
			if op == core.OpImplement {
				wantStatus, count = http.StatusConflict, 1
			}
			wantPreviews := 3
			if op == core.OpImplement || !extended {
				wantPreviews = 0
			}
			if !extended {
				count = 0
			}
			body := rec.Body.String()
			if rec.Code != wantStatus || strings.Count(body, `"preview"`) != wantPreviews ||
				strings.Count(body, `"implementation_version"`) != count || strings.Count(body, `"verified_implementation_version"`) != count ||
				strings.Count(body, `"verification_kind"`) != count {
				t.Fatalf("op %s extended=%v: %d %s", op, extended, rec.Code, body)
			}
		}
	}
}
