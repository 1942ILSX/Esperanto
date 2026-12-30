package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func TestPluginNegotiation(t *testing.T) {
	h := newTestHandler(t, Config{Executor: &stubExecutor{fn: func(context.Context, core.Request) (core.Result, error) {
		return core.Result{SchemaVersion: core.SchemaVersion, Project: testProject, Extensions: map[string]json.RawMessage{"notes": json.RawMessage("1")}, PluginWarnings: []string{"unavailable"}}, nil
	}}})
	for _, extended := range []bool{false, true} {
		r := httptest.NewRequest(http.MethodPost, testOrigin+"/api/v1/execute", strings.NewReader(`{"op":"brief"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+testToken)
		r.Header.Set(ProjectHeader, testProject.ID)
		r.Header.Set(VersionHeader, APIVersion)
		if extended {
			r.Header.Set(pluginHeader, "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, "extensions") != extended || strings.Contains(body, "plugin_warnings") != extended {
			t.Fatalf("header=%v: %d %s", extended, w.Code, body)
		}
	}
}
