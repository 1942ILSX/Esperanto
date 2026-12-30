package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/1942ILSX/Esperanto/core"
)

func (a *App) pluginRequest(p *parsedArgs) (core.Request, error) {
	pos := p.positionals
	var req core.Request
	if len(pos) == 1 && pos[0] == "list" && !p.has("input") {
		req.Op = core.OpPlugins
		return req, nil
	}
	if len(pos) == 2 && (pos[0] == "enable" || pos[0] == "disable") && !p.has("input") {
		req.Op = core.OpPluginSet
		req.Plugin = &core.PluginCall{Name: pos[1], Version: core.PluginProtocol, Action: pos[0]}
		return req, nil
	}
	if len(pos) != 3 || (pos[0] != "read" && pos[0] != "write") {
		return req, invalidArgf("expected plugin list, enable, disable, read or write; see plugin --help")
	}
	call := &core.PluginCall{Name: pos[1], Version: core.PluginProtocol, Action: pos[2]}
	req.Op = core.OpPluginRead
	if pos[0] == "write" {
		req.Op = core.OpPluginWrite
	}
	if p.has("input") {
		input, err := a.readTextArg(p.stringVal("input"))
		if err != nil {
			return req, err
		}
		call.Input = json.RawMessage(input)
	}
	req.Plugin = call
	return req, req.ValidateText()
}

func formatPlugins(w io.Writer, res core.Result) error {
	var b strings.Builder
	if len(res.Plugins) == 0 {
		b.WriteString("No project plugins installed.\n")
	}
	for _, p := range res.Plugins {
		state := "disabled"
		if p.Enabled {
			state = "enabled"
		}
		if !p.Available {
			state += " (unavailable)"
		}
		fmt.Fprintf(&b, "%s · %s v%d · %s\n", p.Name, p.Title, p.Version, state)
		for _, group := range []struct {
			kind    string
			actions []string
		}{{"Read", p.Reads}, {"Write", p.Writes}, {"Attach", p.Attachments}} {
			if len(group.actions) > 0 {
				fmt.Fprintf(&b, "  %s: %s\n", group.kind, strings.Join(group.actions, ", "))
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
