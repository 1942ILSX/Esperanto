package cli

import (
	"encoding/json"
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
const baselineScopes = "release default track"
const ledgerFilters = "track topic verdict state " + pageFields
const ledgerFields = "track topic hypothesis conditions verdict reason retry-when from evidence"

var researchCommands = map[string]researchCommand{
	"ref.list":    {false, "", "topic query " + pageFields},
	"ref.used":    {false, "", "track " + pageFields},
	"ref.show":    {false, "id", "track " + pageFields},
	"ref.history": {false, "id", pageFields},
	"ref.add":     {true, "", cardFields},
	"ref.import":  {true, "file", "title topic summary source conditions limitations"},
	"ref.revise":  {true, "id", cardFields + " expected-version"},
	"ref.check":   {true, "id file", "expected-version"},

	"baseline.add":     {true, "", "title revision digest protocol dataset result post"},
	"baseline.show":    {false, "", "track"},
	"baseline.list":    {false, "", "query " + pageFields},
	"baseline.select":  {true, "id", baselineScopes + " reason expected-version"},
	"baseline.clear":   {true, "", baselineScopes + " reason expected-version"},
	"baseline.history": {false, "", baselineScopes + " " + pageFields},

	"ledger.add":     {true, "", ledgerFields},
	"ledger.show":    {false, "id", ""},
	"ledger.list":    {false, "", "query " + ledgerFilters},
	"ledger.search":  {false, "query", ledgerFilters},
	"ledger.history": {false, "id", pageFields},
	"ledger.revise":  {true, "id", ledgerFields + " change-reason expected-version"},
	"ledger.reopen":  {true, "id", "from evidence change-reason expected-version"},

	"profile.set":     {true, "", "track objective hypothesis protocol card clear-cards expected-version"},
	"profile.show":    {false, "", "track"},
	"profile.history": {false, "", "track " + pageFields},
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
	var ordered []string
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	var specs []flagSpec
	for _, name := range ordered {
		kind := flagString
		switch name {
		case "source", "card":
			kind = flagStringSlice
		case "release", "default", "clear-cards":
			kind = flagBool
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
	if len(pos) == 0 {
		return req, invalidArgf("missing action; see %s --help", cmd)
	}
	action := cmd + "." + pos[0]
	spec, ok := researchCommands[action]
	args := strings.Fields(spec.args)
	if action == "baseline.show" && len(pos) == 2 {
		if p.has("track") {
			return req, invalidArgf("baseline show accepts a record ID or --track NAME, not both")
		}
		args = []string{"id"}
	}
	if !ok || len(pos) != len(args)+1 {
		return req, invalidArgf("invalid action or positional arguments; see %s --help", cmd)
	}
	fields := map[string]any{}
	for i, name := range args {
		if strings.TrimSpace(pos[i+1]) == "" {
			return req, invalidArgf("%s cannot be empty", name)
		}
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
		if f.name == "post" {
			key = "post_id"
		}
		switch f.kind {
		case flagBool:
			// Scope selectors and --clear-cards are translated below.
		case flagStringSlice:
			for _, v := range p.sliceVal(f.name) {
				if !utf8.ValidString(v) {
					return req, invalidArgf("invalid UTF-8")
				}
			}
			fields[key+"s"] = p.sliceVal(f.name)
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
	if p.has("track") && strings.TrimSpace(p.stringVal("track")) == "" {
		return req, invalidArgf("--track NAME cannot be empty")
	}
	if cmd == "profile" && !p.has("track") {
		return req, invalidArgf("profile requires --track NAME")
	}
	if p.boolVal("clear-cards") {
		if p.has("card") {
			return req, invalidArgf("use either --card or --clear-cards")
		}
		fields["cards"] = []string{}
	}
	switch action {
	case "baseline.select", "baseline.clear", "baseline.history":
		scope, err := baselineScope(p)
		if err != nil {
			return req, err
		}
		fields["scope"] = scope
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

func baselineScope(p *parsedArgs) (string, error) {
	var scope string
	for _, name := range strings.Fields(baselineScopes) {
		if (name == "track" && p.has("track")) || p.boolVal(name) {
			if scope != "" {
				return "", invalidArgf("choose exactly one of --release, --default or --track NAME")
			}
			scope = name
		}
	}
	if scope == "" {
		return "", invalidArgf("choose a baseline scope with --release, --default or --track NAME")
	}
	return scope, nil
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
		opened, err := f.Stat()
		if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			return invalidArgf("Markdown file changed while opening it")
		}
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
