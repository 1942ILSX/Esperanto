package sqlite

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func TestPluginTransactions(t *testing.T) {
	store := openTestStore(t, "atlas")
	plugin := core.Plugin{
		Manifest: core.PluginManifest{Name: "notes", Title: "Notes", Version: 1, Reads: []string{"list"}, Writes: []string{"add"}, Attachments: []string{"attach"}},
		Read: func(v core.PluginView, c core.PluginCall) (any, error) {
			_, n, err := v.Records.List("notes", core.PluginQuery{})
			return n, err
		},
		Write: func(e core.PluginEdit, c core.PluginCall) (any, error) {
			id, err := e.Writer.NextID("notes", "N")
			if err != nil {
				return nil, err
			}
			if err := e.Writer.Append("notes", core.PluginRecord{ID: id, Version: 1, Data: c.Input, Actor: e.Actor, Time: e.Time}); err != nil {
				return nil, err
			}
			if string(c.Input) == "null" {
				return nil, errors.New("late failure")
			}
			return id, nil
		},
		Preview: func(core.PluginView, core.Request, core.Result) (any, error) {
			return nil, errors.New("optional preview failed")
		},
	}
	if _, err := core.NewServiceWithPlugins(store, plugin, plugin); err == nil {
		t.Fatal("accepted duplicate registration")
	}
	s, err := core.NewServiceWithPlugins(store, plugin)
	if err != nil {
		t.Fatal(err)
	}
	run := func(op, action, id, raw, want string) core.Result {
		t.Helper()
		req := core.Request{Op: op, RequestID: id}
		if action != "" {
			req.Plugin = &core.PluginCall{Name: "notes", Action: action, Version: 1, Input: json.RawMessage(raw)}
			if raw == "" {
				req.Plugin.Input = nil
			}
		}
		if op == core.OpPost {
			req.Body = "hello"
		}
		res, err := s.Execute(t.Context(), req)
		if want == "error" && err != nil {
			return res
		}
		var ce *core.Error
		if want != "" && errors.As(err, &ce) && ce.Code == want {
			return res
		}
		if err != nil || want != "" {
			t.Fatalf("%s %s: %v, want %s", op, action, err, want)
		}
		return res
	}
	if run(core.OpPlugins, "", "", "", "").Plugins[0].Enabled {
		t.Fatal("enabled on a new project")
	}
	run(core.OpPluginWrite, "add", "a", "{}", core.ErrUnavailable)
	run(core.OpPluginSet, "enable", "e", "", "")
	run(core.OpPluginWrite, "list", "bad", "{}", core.ErrInvalid)
	run(core.OpPluginRead, "add", "", "{}", core.ErrInvalid)
	run(core.OpPost, "attach", "p", "null", "error")
	run(core.OpPluginWrite, "add", "a", "{}", "")
	if !run(core.OpPluginWrite, "add", "a", "{}", "").Replayed {
		t.Fatal("did not replay receipt")
	}
	run(core.OpPluginWrite, "add", "a", `{"x":2}`, core.ErrConflict)
	post := run(core.OpPost, "attach", "p", "{}", "")
	if post.Post.ID != "P0001" || string(post.Extensions["notes"]) != `"N0002"` {
		t.Fatalf("partial commit: %+v", post)
	}
	if r := run(core.OpBrief, "", "", "", ""); len(r.PluginWarnings) != 1 || r.Latest != 1 || len(r.Posts) != 1 {
		t.Fatalf("preview changed discussion: %+v", r)
	}
	run(core.OpPluginSet, "disable", "d", "", "")
	run(core.OpPluginRead, "list", "", "", core.ErrUnavailable)
	run(core.OpPluginSet, "enable", "f", "", "")
	if r := run(core.OpPluginRead, "list", "", "", ""); string(r.Extensions["notes"]) != "2" {
		t.Fatalf("lost notes: %+v", r)
	}
}
