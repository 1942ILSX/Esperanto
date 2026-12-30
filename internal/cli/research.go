package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/core"
)

// These declarations are the CLI vocabulary only. The host validates all
// state transitions, field limits and references for every access path.
type researchCommand struct {
	write bool
	args  string
	flags string
}

const cardFields = "title topic summary source conditions limitations body external"
const pageFields = "limit offset"

var researchCommands = map[string]researchCommand{
	"ref.list":    {false, "", "topic query " + pageFields},
	"ref.used":    {false, "", "track " + pageFields},
	"ref.show":    {false, "id", "track " + pageFields},
	"ref.history": {false, "id", pageFields},
	"ref.add":     {true, "", cardFields},
	"ref.import":  {true, "file", "title topic summary source conditions limitations"},
	"ref.revise":  {true, "id", cardFields + " expected-version"},
	"ref.check":   {true, "id file", "expected-version"},
}

func researchFlags(cmd string) []flagSpec {
	names := map[string]bool{}
	for action, spec := range researchCommands {
		if !strings.HasPrefix(action, cmd+".") {
			continue
		}
		for _, name := range strings.Fields(spec.flags) {
			names[name] = true
		}
	}
	var specs []flagSpec
	for name := range names {
		kind := flagString
		switch name {
		case "source":
			kind = flagStringSlice
		case "limit", "offset", "expected-version":
			kind = flagInt
		}
		specs = append(specs, flagSpec{name: name, kind: kind})
	}
	return withGlobalSpecs(specs...)
}

func pluginCall(name, action string, body any) *core.PluginCall {
	data, _ := json.Marshal(body)
	return &core.PluginCall{Name: name, Version: core.PluginProtocol, Action: action, Input: data}
}

func (a *App) researchRequest(cmd string, p *parsedArgs) (core.Request, error) {
	var req core.Request
	pos := p.positionals
	if len(pos) < 1 {
		return req, invalidArgf("missing action; see %s --help", cmd)
	}
	action := cmd + "." + pos[0]
	spec, ok := researchCommands[action]
	args := strings.Fields(spec.args)
	if !ok || len(pos) != len(args)+1 {
		return req, invalidArgf("invalid action or positional arguments; see %s --help", cmd)
	}
	fields := map[string]any{}
	for i, name := range args {
		if !utf8.ValidString(pos[i+1]) {
			return req, invalidArgf("invalid UTF-8")
		}
		fields[name] = pos[i+1]
	}
	for _, f := range researchFlags(cmd) {
		if !p.has(f.name) {
			continue
		}
		switch f.name {
		case "project", "as", "request-id", "json", "help":
			continue
		}
		if !strings.Contains(" "+spec.flags+" ", " "+f.name+" ") {
			return req, invalidArgf("--%s does not apply to %s", f.name, action)
		}
		key := strings.ReplaceAll(f.name, "-", "_")
		switch f.kind {
		case flagStringSlice:
			for _, v := range p.sliceVal(f.name) {
				if !utf8.ValidString(v) {
					return req, invalidArgf("invalid UTF-8")
				}
			}
			fields["sources"] = p.sliceVal(f.name)
		case flagInt:
			fields[key] = p.intVal(f.name)
		default:
			value := p.stringVal(f.name)
			if f.name == "body" {
				var err error
				value, err = a.readTextArg(value)
				if err != nil {
					return req, err
				}
			}
			if !utf8.ValidString(value) {
				return req, invalidArgf("invalid UTF-8")
			}
			fields[key] = value
		}
	}
	if action == "ref.import" || action == "ref.check" {
		if err := a.sourceFile(action, fields); err != nil {
			return req, err
		}
		if action == "ref.import" {
			action = "ref.add"
		}
	}
	req.Op = core.OpPluginRead
	if spec.write {
		req.Op = core.OpPluginWrite
	}
	req.Plugin = pluginCall("research", action, fields)
	return req, nil
}

// Only explicitly selected client files are examined. No host ever resolves a
// remote user's path, and importing a file discloses just its base name.
func (a *App) sourceFile(action string, fields map[string]any) error {
	path := fields["file"].(string)
	delete(fields, "file")
	name := filepath.Base(path)
	info, err := os.Lstat(path)
	if action == "ref.check" {
		fields["external"] = name
		fields["availability"] = "unavailable"
		if err == nil && info.Mode().IsRegular() {
			fields["availability"] = "available"
		}
		return nil
	}
	var data []byte
	if path == "-" {
		text, err := a.readTextArg("-")
		if err != nil {
			return err
		}
		data = []byte(text)
		name = "stdin.md"
	} else {
		if err != nil || !info.Mode().IsRegular() {
			return invalidArgf("select a readable, regular Markdown file")
		}
		f, err := os.Open(path)
		if err != nil {
			return invalidArgf("cannot open Markdown file")
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, maxStdinBytes+1))
		if err != nil {
			return invalidArgf("cannot read Markdown file")
		}
	}
	if len(data) > maxStdinBytes || !utf8.Valid(data) {
		return invalidArgf("import requires UTF-8 Markdown up to 256 KiB")
	}
	fields["body"] = string(data)
	if fields["title"] == nil {
		fields["title"] = name
	}
	if fields["sources"] == nil {
		fields["sources"] = []string{name}
	}
	return nil
}

func formatExtension(w io.Writer, name string, data json.RawMessage) error {
	if name != "research" {
		return writeJSON(w, data)
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	var b strings.Builder
	renderResearch(&b, value, "")
	_, err := io.WriteString(w, b.String())
	return err
}

func renderResearch(b *strings.Builder, v any, indent string) {
	switch item := v.(type) {
	case map[string]any:
		if id, ok := item["id"]; ok {
			fmt.Fprintf(b, "%s%v", indent, id)
			if ver := item["version"]; ver != nil {
				fmt.Fprintf(b, "@v%v", ver)
			}
			if title := item["title"]; title != nil {
				fmt.Fprintf(b, " · %v", title)
			}
			if latest, ok := item["current_version"].(float64); ok && latest != item["version"] {
				fmt.Fprintf(b, " (updated: v%v)", latest)
			}
			b.WriteByte('\n')
			indent += "  "
			for _, k := range []string{"id", "version", "title", "current_version"} {
				delete(item, k)
			}
		}
		var keys []string
		for k := range item {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch child := item[k].(type) {
			case map[string]any, []any:
				fmt.Fprintf(b, "%s%s:\n", indent, k)
				renderResearch(b, child, indent+"  ")
			default:
				fmt.Fprintf(b, "%s%s: %v\n", indent, k, child)
			}
		}
	case []any:
		for _, child := range item {
			renderResearch(b, child, indent)
		}
	default:
		fmt.Fprintf(b, "%s%v\n", indent, item)
	}
}
