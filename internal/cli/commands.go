package cli

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/core"
	"github.com/1942ILSX/Esperanto/internal/access"
)

// ServerSummary describes a configured remote server alias without exposing
// authentication tokens.
type ServerSummary struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// ProjectsResult is the JSON contract returned by `esperanto projects --json`.
type ProjectsResult struct {
	SchemaVersion int             `json:"schema_version"`
	Projects      []string        `json:"projects"`
	Servers       []ServerSummary `json:"servers"`
}

type renderContext struct {
	op         string
	projectRef string
	req        core.Request
}

var postCommonFlagSpecs = []flagSpec{
	{name: "title", kind: flagString},
	{name: "summary", kind: flagString},
	{name: "kind", kind: flagString},
	{name: "track", kind: flagString},
	{name: "ref", kind: flagStringSlice},
	{name: "card", kind: flagStringSlice},
	{name: "cites", kind: flagStringSlice},
	{name: "supports", kind: flagStringSlice},
	{name: "challenges", kind: flagStringSlice},
}

func commandFlagSpecs(cmd string) ([]flagSpec, bool) {
	switch cmd {
	case "ref", "baseline", "ledger", "profile":
		return researchFlags(cmd), true
	case "plugin":
		return withGlobalSpecs(flagSpec{name: "input", kind: flagString}), true
	case "post":
		return withGlobalSpecs(postCommonFlagSpecs...), true
	case "reply":
		specs := append([]flagSpec{{name: "relation", kind: flagString}}, postCommonFlagSpecs...)
		return withGlobalSpecs(specs...), true
	case "revise":
		specs := append([]flagSpec{{name: "expected-version", kind: flagInt}}, postCommonFlagSpecs...)
		return withGlobalSpecs(specs...), true
	case "show":
		return withGlobalSpecs(flagSpec{name: "compact", kind: flagBool}), true
	case "history":
		return withGlobalSpecs(
			flagSpec{name: "track", kind: flagString},
			flagSpec{name: "compact", kind: flagBool},
			flagSpec{name: "limit", kind: flagInt},
			flagSpec{name: "offset", kind: flagInt},
		), true
	case "thread":
		return withGlobalSpecs(
			flagSpec{name: "compact", kind: flagBool},
			flagSpec{name: "offset", kind: flagInt},
			flagSpec{name: "depth", kind: flagInt},
			flagSpec{name: "limit", kind: flagInt},
			flagSpec{name: "history", kind: flagBool},
		), true
	case "brief":
		return withGlobalSpecs(
			flagSpec{name: "fold-by-track", kind: flagBool},
			flagSpec{name: "limit", kind: flagInt},
			flagSpec{name: "offset", kind: flagInt},
			flagSpec{name: "compact", kind: flagBool},
			flagSpec{name: "track", kind: flagString},
			flagSpec{name: "history", kind: flagBool},
		), true
	case "posts", "reviews":
		specs := []flagSpec{
			{name: "compact", kind: flagBool},
			{name: "track", kind: flagString},
			{name: "author", kind: flagString},
			{name: "limit", kind: flagInt},
			{name: "offset", kind: flagInt},
		}
		if cmd == "posts" {
			specs = append(specs,
				flagSpec{name: "kind", kind: flagString},
				flagSpec{name: "history", kind: flagBool})
		} else {
			specs = append(specs,
				flagSpec{name: "post", kind: flagString}, flagSpec{name: "to", kind: flagString},
				flagSpec{name: "status", kind: flagString}, flagSpec{name: "filter", kind: flagString})
		}
		return withGlobalSpecs(specs...), true
	case "search":
		return withGlobalSpecs(
			flagSpec{name: "compact", kind: flagBool},
			flagSpec{name: "track", kind: flagString},
			flagSpec{name: "history", kind: flagBool},
			flagSpec{name: "limit", kind: flagInt},
			flagSpec{name: "offset", kind: flagInt},
		), true
	case "catchup":
		return withGlobalSpecs(
			flagSpec{name: "compact", kind: flagBool},
			flagSpec{name: "consumer", kind: flagString},
			flagSpec{name: "track", kind: flagString},
			flagSpec{name: "limit", kind: flagInt},
			flagSpec{name: "max-bytes", kind: flagInt},
		), true
	case "ack":
		return withGlobalSpecs(
			flagSpec{name: "cursor", kind: flagString},
			flagSpec{name: "consumer", kind: flagString},
			flagSpec{name: "track", kind: flagString},
		), true
	case "ask":
		return withGlobalSpecs(
			flagSpec{name: "to", kind: flagString},
			flagSpec{name: "quote", kind: flagString},
			flagSpec{name: "anchor", kind: flagString},
			flagSpec{name: "kind", kind: flagString},
			flagSpec{name: "track", kind: flagString},
		), true
	case "claim":
		return withGlobalSpecs(
			flagSpec{name: "to", kind: flagString},
			flagSpec{name: "release", kind: flagBool},
			flagSpec{name: "expected-version", kind: flagInt},
		), true
	case "respond":
		return withGlobalSpecs(
			flagSpec{name: "post", kind: flagString},
			flagSpec{name: "note", kind: flagString},
			flagSpec{name: "expected-version", kind: flagInt},
		), true
	case "implement", "verify":
		return withGlobalSpecs(
			flagSpec{name: "evidence", kind: flagString},
			flagSpec{name: "post", kind: flagString},
			flagSpec{name: "note", kind: flagString},
			flagSpec{name: "expected-version", kind: flagInt},
		), true
	case "resolve":
		return withGlobalSpecs(
			flagSpec{name: "disposition", kind: flagString},
			flagSpec{name: "note", kind: flagString},
			flagSpec{name: "expected-version", kind: flagInt},
		), true
	case "reopen":
		return withGlobalSpecs(
			flagSpec{name: "reason", kind: flagString},
			flagSpec{name: "note", kind: flagString},
			flagSpec{name: "expected-version", kind: flagInt},
		), true
	case "track":
		return withGlobalSpecs(
			flagSpec{name: "headline", kind: flagString},
			flagSpec{name: "next", kind: flagString},
			flagSpec{name: "state", kind: flagString},
		), true
	default:
		return nil, false
	}
}

var (
	uiFlagSpecs = []flagSpec{
		{name: "ui-dir", kind: flagString},
		{name: "addr", kind: flagString},
		{name: "no-open", kind: flagBool},
	}
	serveFlagSpecs = []flagSpec{
		{name: "ui-dir", kind: flagString},
		{name: "api-only", kind: flagBool},
		{name: "addr", kind: flagString},
		{name: "origin", kind: flagStringSlice},
		{name: "token", kind: flagString},
		{name: "token-stdin", kind: flagBool},
		{name: "principal", kind: flagString},
	}
	connectFlagSpecs = []flagSpec{
		{name: "token", kind: flagString},
		{name: "token-stdin", kind: flagBool},
	}
	backupFlagSpecs = []flagSpec{
		{name: "out", kind: flagString},
	}
	restoreFlagSpecs = []flagSpec{
		{name: "from", kind: flagString},
	}
	exportFlagSpecs = []flagSpec{
		{name: "out", kind: flagString},
		{name: "format", kind: flagString},
	}
)

func lifecycleFlagSpecs(cmd string) ([]flagSpec, bool) {
	switch cmd {
	case "ui":
		return uiFlagSpecs, true
	case "serve":
		return serveFlagSpecs, true
	case "connect":
		return connectFlagSpecs, true
	default:
		return nil, false
	}
}

func maintenanceFlagSpecs(cmd string) ([]flagSpec, bool) {
	switch cmd {
	case "backup":
		return backupFlagSpecs, true
	case "restore":
		return restoreFlagSpecs, true
	case "export":
		return exportFlagSpecs, true
	case "doctor":
		return nil, true
	default:
		return nil, false
	}
}

func jsonModeOnParseErr(parsed *parsedArgs, combined []string, specs []flagSpec) bool {
	if parsed != nil && parsed.has("json") {
		return parsed.boolVal("json")
	}
	return detectJSONFlagWithSpecs(combined, specs)
}

func (a *App) dispatch(ctx context.Context, args []string) (bool, error) {
	if len(args) == 0 {
		return false, printTopHelp(a.Stdout())
	}

	cmd, combined, err := splitCommand(args)
	if err != nil {
		return detectJSONFlag(args), err
	}

	if cmd == "" {
		parsed, err := parseArgs(combined, globalFlagSpecs)
		if err != nil {
			return jsonModeOnParseErr(parsed, combined, globalFlagSpecs), err
		}
		if parsed.boolVal("help") {
			return false, printTopHelp(a.Stdout())
		}
		return parsed.boolVal("json"), invalidArgf("missing command; run `esperanto --help` for usage")
	}

	switch cmd {
	case "help":
		return a.runHelp(combined)
	case "projects":
		return a.runProjects(ctx, combined)
	case "ui", "serve", "connect":
		return a.runLifecycle(ctx, cmd, combined)
	case "backup", "restore", "export", "doctor":
		return a.runMaintenance(ctx, cmd, combined)
	}

	specs, ok := commandFlagSpecs(cmd)
	if !ok {
		return detectJSONFlag(args), invalidArgf("unknown command %q; run `esperanto --help` for usage", cmd)
	}

	parsed, err := parseArgs(combined, specs)
	if err != nil {
		return jsonModeOnParseErr(parsed, combined, specs), err
	}
	if parsed.boolVal("help") {
		return false, printCommandHelp(a.Stdout(), cmd)
	}
	jsonMode := parsed.boolVal("json")

	req, ref, err := a.buildCoreRequest(cmd, parsed)
	if err != nil {
		return jsonMode, err
	}

	res, err := access.Execute(ctx, a.connector, ref, req)
	if err != nil {
		return jsonMode, err
	}

	rctx := renderContext{
		op:         req.Op,
		projectRef: ref.String(),
		req:        req,
	}
	return jsonMode, formatResult(a.Stdout(), rctx, res, jsonMode)
}

func (a *App) runHelp(combined []string) (bool, error) {
	parsed, err := parseArgs(combined, globalFlagSpecs)
	if err != nil {
		return jsonModeOnParseErr(parsed, combined, globalFlagSpecs), err
	}
	if parsed.boolVal("help") {
		return false, printCommandHelp(a.Stdout(), "help")
	}
	jsonMode := parsed.boolVal("json")
	if len(parsed.positionals) == 0 {
		return false, printTopHelp(a.Stdout())
	}
	if len(parsed.positionals) > 1 {
		return jsonMode, invalidArgf("help accepts at most one command name")
	}
	target := parsed.positionals[0]
	if !hasCommandHelp(target) {
		return jsonMode, invalidArgf("unknown command %q; run `esperanto --help` for available commands", target)
	}
	return false, printCommandHelp(a.Stdout(), target)
}

func (a *App) runProjects(ctx context.Context, combined []string) (bool, error) {
	parsed, err := parseArgs(combined, globalFlagSpecs)
	if err != nil {
		return jsonModeOnParseErr(parsed, combined, globalFlagSpecs), err
	}
	if parsed.boolVal("help") {
		return false, printCommandHelp(a.Stdout(), "projects")
	}
	jsonMode := parsed.boolVal("json")
	if len(parsed.positionals) > 0 {
		return jsonMode, invalidArgf("projects takes no positional arguments")
	}

	if a.settings == nil {
		return jsonMode, &core.Error{Code: core.ErrUnavailable, Message: "configuration provider is not configured"}
	}
	// A remote-only client can enumerate its aliases without a local home
	// or a storage provider.
	var localProjects []string
	if a.backend != nil {
		paths, err := a.ResolvePaths()
		if err != nil {
			code := core.ErrInternal
			if errors.Is(err, config.ErrInvalidHome) {
				code = core.ErrInvalid
			}
			return jsonMode, &core.Error{Code: code, Message: err.Error()}
		}
		localProjects, err = a.backend.List(ctx, paths.Home)
		if err != nil {
			return jsonMode, err
		}
	}
	if localProjects == nil {
		localProjects = []string{}
	}

	origins, err := a.settings.Servers(ctx)
	if err != nil {
		return jsonMode, &core.Error{Code: core.ErrInternal, Message: err.Error()}
	}

	aliases := make([]string, 0, len(origins))
	for alias := range origins {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)

	servers := make([]ServerSummary, 0, len(aliases))
	for _, alias := range aliases {
		servers = append(servers, ServerSummary{
			Name: alias,
			URL:  config.RedactURL(origins[alias]),
		})
	}

	out := ProjectsResult{
		SchemaVersion: core.SchemaVersion,
		Projects:      localProjects,
		Servers:       servers,
	}
	return jsonMode, formatProjects(a.Stdout(), out, jsonMode)
}

func (a *App) runLifecycle(ctx context.Context, cmd string, combined []string) (bool, error) {
	if a == nil {
		return detectJSONFlag(combined), &core.Error{
			Code:    core.ErrUnavailable,
			Message: "cli app is not initialized",
		}
	}

	cmdSpecs, ok := lifecycleFlagSpecs(cmd)
	if !ok {
		return detectJSONFlag(combined), invalidArgf("unknown command %q", cmd)
	}
	allSpecs := withGlobalSpecs(cmdSpecs...)

	parsed, err := parseArgs(combined, allSpecs)
	if err != nil {
		return jsonModeOnParseErr(parsed, combined, allSpecs), err
	}
	if parsed.boolVal("help") {
		return false, printCommandHelp(a.Stdout(), cmd)
	}
	jsonMode := parsed.boolVal("json")
	opts := LifecycleOptions{
		JSON:      jsonMode,
		Actor:     parsed.stringVal("as"),
		RequestID: parsed.stringVal("request-id"),
	}
	passArgs := reconstructLifecycleArgs(parsed, cmdSpecs)

	switch cmd {
	case "ui":
		ref, err := a.resolveProjectRef(parsed)
		if err != nil {
			return jsonMode, err
		}
		if a.lifecycle.UI == nil {
			return jsonMode, &core.Error{
				Code:    core.ErrUnavailable,
				Message: "ui command is not enabled in this build",
			}
		}
		return jsonMode, a.lifecycle.UI(ctx, a, ref, opts, passArgs)

	case "serve":
		ref, err := a.resolveProjectRef(parsed)
		if err != nil {
			return jsonMode, err
		}
		if ref.IsRemote() {
			return jsonMode, invalidArgf("serve only hosts local projects (got remote project %q)", ref.String())
		}
		if a.lifecycle.Serve == nil {
			return jsonMode, &core.Error{
				Code:    core.ErrUnavailable,
				Message: "serve command is not enabled in this build",
			}
		}
		return jsonMode, a.lifecycle.Serve(ctx, a, ref, opts, passArgs)

	case "connect":
		if a.lifecycle.Connect == nil {
			return jsonMode, &core.Error{
				Code:    core.ErrUnavailable,
				Message: "connect command is not enabled in this build",
			}
		}
		return jsonMode, a.lifecycle.Connect(ctx, a, opts, passArgs)

	default:
		return jsonMode, invalidArgf("unknown command %q", cmd)
	}
}

func (a *App) runMaintenance(ctx context.Context, cmd string, combined []string) (bool, error) {
	if a == nil {
		return detectJSONFlag(combined), &core.Error{
			Code:    core.ErrUnavailable,
			Message: "cli app is not initialized",
		}
	}

	cmdSpecs, ok := maintenanceFlagSpecs(cmd)
	if !ok {
		return detectJSONFlag(combined), invalidArgf("unknown command %q", cmd)
	}
	allSpecs := withGlobalSpecs(cmdSpecs...)

	parsed, err := parseArgs(combined, allSpecs)
	if err != nil {
		return jsonModeOnParseErr(parsed, combined, allSpecs), err
	}
	if parsed.boolVal("help") {
		return false, printCommandHelp(a.Stdout(), cmd)
	}
	jsonMode := parsed.boolVal("json")
	opts := LifecycleOptions{
		JSON:      jsonMode,
		Actor:     parsed.stringVal("as"),
		RequestID: parsed.stringVal("request-id"),
	}

	ref, err := a.resolveProjectRef(parsed)
	if err != nil {
		return jsonMode, err
	}
	if ref.IsRemote() {
		return jsonMode, invalidArgf("%s only operates on local projects (got remote project %q)", cmd, ref.String())
	}

	pos := parsed.positionals
	switch cmd {
	case "backup":
		if len(pos) > 1 {
			return jsonMode, invalidArgf("backup accepts at most one positional PATH")
		}
		if len(pos) == 1 && parsed.has("out") {
			return jsonMode, invalidArgf("specify output path either as a positional argument or via --out, not both")
		}
		outPath := parsed.stringVal("out")
		if len(pos) == 1 {
			outPath = pos[0]
		}
		if strings.TrimSpace(outPath) == "" {
			return jsonMode, invalidArgf("backup requires an output path (positional PATH or --out)")
		}
		if a.maintenance.Backup == nil {
			return jsonMode, &core.Error{
				Code:    core.ErrUnavailable,
				Message: "backup handler is not configured",
			}
		}
		return jsonMode, a.maintenance.Backup(ctx, a, ref, opts, outPath)

	case "restore":
		if len(pos) > 1 {
			return jsonMode, invalidArgf("restore accepts at most one positional PATH")
		}
		if len(pos) == 1 && parsed.has("from") {
			return jsonMode, invalidArgf("specify backup path either as a positional argument or via --from, not both")
		}
		fromPath := parsed.stringVal("from")
		if len(pos) == 1 {
			fromPath = pos[0]
		}
		if strings.TrimSpace(fromPath) == "" {
			return jsonMode, invalidArgf("restore requires a backup path (positional PATH or --from)")
		}
		if a.maintenance.Restore == nil {
			return jsonMode, &core.Error{
				Code:    core.ErrUnavailable,
				Message: "restore handler is not configured",
			}
		}
		return jsonMode, a.maintenance.Restore(ctx, a, ref, opts, fromPath)

	case "export":
		if len(pos) > 1 {
			return jsonMode, invalidArgf("export accepts at most one positional PATH")
		}
		if len(pos) == 1 && parsed.has("out") {
			return jsonMode, invalidArgf("specify output path either as a positional argument or via --out, not both")
		}
		outPath := parsed.stringVal("out")
		if len(pos) == 1 {
			outPath = pos[0]
		}
		if strings.TrimSpace(outPath) == "" {
			return jsonMode, invalidArgf("export requires an output path (positional PATH or --out)")
		}
		format := "jsonl"
		if parsed.has("format") {
			format = strings.ToLower(strings.TrimSpace(parsed.stringVal("format")))
		}
		if format != "jsonl" && format != "markdown" {
			return jsonMode, invalidArgf("invalid export format %q (expected jsonl or markdown)", parsed.stringVal("format"))
		}
		if a.maintenance.Export == nil {
			return jsonMode, &core.Error{
				Code:    core.ErrUnavailable,
				Message: "export handler is not configured",
			}
		}
		return jsonMode, a.maintenance.Export(ctx, a, ref, opts, format, outPath)

	case "doctor":
		if len(pos) > 0 {
			return jsonMode, invalidArgf("doctor takes no positional arguments")
		}
		if a.maintenance.Doctor == nil {
			return jsonMode, &core.Error{
				Code:    core.ErrUnavailable,
				Message: "doctor handler is not configured",
			}
		}
		return jsonMode, a.maintenance.Doctor(ctx, a, ref, opts)

	default:
		return jsonMode, invalidArgf("unknown command %q", cmd)
	}
}

func requirePositiveIfSet(p *parsedArgs, names ...string) error {
	for _, name := range names {
		if p.has(name) && p.intVal(name) <= 0 {
			return invalidArgf("flag --%s must be positive", name)
		}
	}
	return nil
}

func (a *App) buildCoreRequest(cmd string, p *parsedArgs) (req core.Request, ref config.ProjectRef, err error) {
	req.Compact = p.boolVal("compact")
	// A missing Track profile has version zero, so creation may pin that state.
	if cmd != "profile" {
		if err := requirePositiveIfSet(p, "expected-version"); err != nil {
			return req, ref, err
		}
	}
	if err := requirePositiveIfSet(p, "limit", "depth", "max-bytes"); err != nil {
		return req, ref, err
	}
	pos := p.positionals

	// Validate positional argument shape and incompatible flag combinations
	// before resolving the project or reading stdin.
	var textArg string
	var hasTextArg bool
	var respondNoteRaw string
	var hasRespondNote bool

	switch cmd {
	case "ref", "baseline", "ledger", "profile":
		req, err = a.researchRequest(cmd, p)
		if err != nil {
			return req, ref, err
		}
	case "plugin":
		req, err = a.pluginRequest(p)
		if err != nil {
			return req, ref, err
		}
	case "post":
		if len(pos) == 0 {
			return req, ref, invalidArgf("post requires TEXT (or - to read from stdin)")
		}
		if len(pos) > 1 {
			return req, ref, invalidArgf("post accepts a single TEXT argument (got %d)", len(pos))
		}
		textArg = pos[0]
		hasTextArg = true
		req.Op = core.OpPost
		req.Title = p.stringVal("title")
		req.Summary = p.stringVal("summary")
		req.Kind = p.stringVal("kind")
		req.Track = p.stringVal("track")
		req.Refs = p.sliceVal("ref")
		req.Cites = p.sliceVal("cites")
		req.Supports = p.sliceVal("supports")
		req.Challenges = p.sliceVal("challenges")

	case "reply":
		if len(pos) != 2 {
			return req, ref, invalidArgf("reply requires POST_ID and TEXT (or - to read from stdin)")
		}
		textArg = pos[1]
		hasTextArg = true
		req.Op = core.OpReply
		req.Target = pos[0]
		req.Relation = p.stringVal("relation")
		req.Title = p.stringVal("title")
		req.Summary = p.stringVal("summary")
		req.Kind = p.stringVal("kind")
		req.Track = p.stringVal("track")
		req.Refs = p.sliceVal("ref")
		req.Cites = p.sliceVal("cites")
		req.Supports = p.sliceVal("supports")
		req.Challenges = p.sliceVal("challenges")

	case "revise":
		if len(pos) != 2 {
			return req, ref, invalidArgf("revise requires POST_ID and TEXT (or - to read from stdin)")
		}
		textArg = pos[1]
		hasTextArg = true
		req.Op = core.OpRevise
		req.Target = pos[0]
		req.Title = p.stringVal("title")
		req.Summary = p.stringVal("summary")
		req.Kind = p.stringVal("kind")
		req.Track = p.stringVal("track")
		req.Refs = p.sliceVal("ref")
		req.Cites = p.sliceVal("cites")
		req.Supports = p.sliceVal("supports")
		req.Challenges = p.sliceVal("challenges")
		req.ExpectedVersion = p.intVal("expected-version")

	case "show":
		if len(pos) != 1 {
			return req, ref, invalidArgf("show requires exactly one ID (post or item)")
		}
		req.Op = core.OpShow
		req.Target = pos[0]

	case "history":
		if (p.has("track") && (len(pos) != 0 || strings.TrimSpace(p.stringVal("track")) == "")) ||
			(!p.has("track") && len(pos) != 1) {
			return req, ref, invalidArgf("history requires one ITEM_ID or --track NAME")
		}
		req.Op = core.OpHistory
		if len(pos) == 1 {
			req.Target = pos[0]
		}
		req.Track = p.stringVal("track")
		req.Offset = p.intVal("offset")
		req.Limit = p.intVal("limit")

	case "thread":
		if len(pos) != 1 {
			return req, ref, invalidArgf("thread requires exactly one POST_ID")
		}
		req.Op = core.OpThread
		req.Target = pos[0]
		req.Depth = p.intVal("depth")
		req.Offset = p.intVal("offset")
		if req.Offset > 0 && req.Depth > 1 {
			return req, ref, invalidArgf("thread --offset requires --depth 1")
		}
		req.Limit = p.intVal("limit")
		req.IncludeHistory = p.boolVal("history")

	case "brief":
		if len(pos) != 0 {
			return req, ref, invalidArgf("brief takes no positional arguments")
		}
		req.Op = core.OpBrief
		req.FoldByTrack = p.boolVal("fold-by-track")
		if !req.FoldByTrack && (p.has("limit") || p.has("offset")) {
			return req, ref, invalidArgf("brief requires --fold-by-track to page tracks")
		}
		req.Limit = p.intVal("limit")
		req.Offset = p.intVal("offset")
		req.Track = p.stringVal("track")
		req.IncludeHistory = p.boolVal("history")

	case "posts", "reviews":
		if len(pos) != 0 {
			return req, ref, invalidArgf("%s takes no positional arguments", cmd)
		}
		req.Track = p.stringVal("track")
		req.Author = p.stringVal("author")
		req.Limit = p.intVal("limit")
		req.Offset = p.intVal("offset")
		if cmd == "posts" {
			req.Op = core.OpListPosts
			req.Kind = p.stringVal("kind")
			req.IncludeHistory = p.boolVal("history")
		} else {
			req.Op = core.OpListItems
			req.PostID = p.stringVal("post")
			req.Status = p.stringVal("status")
			req.To = p.stringVal("to")
			req.Filter = p.stringVal("filter")
		}

	case "search":
		if len(pos) == 0 {
			return req, ref, invalidArgf("search requires a QUERY")
		}
		if len(pos) > 1 {
			return req, ref, invalidArgf("search accepts a single QUERY argument; quote multi-word queries")
		}
		req.Op = core.OpSearch
		req.Query = pos[0]
		req.Track = p.stringVal("track")
		req.IncludeHistory = p.boolVal("history")
		req.Limit = p.intVal("limit")
		req.Offset = p.intVal("offset")

	case "catchup":
		if len(pos) != 0 {
			return req, ref, invalidArgf("catchup takes no positional arguments")
		}
		req.Op = core.OpCatchup
		req.Consumer = p.stringVal("consumer")
		req.Track = p.stringVal("track")
		req.Limit = p.intVal("limit")
		req.MaxBytes = p.intVal("max-bytes")

	case "ack":
		if len(pos) > 1 {
			return req, ref, invalidArgf("ack accepts at most one CURSOR argument")
		}
		if len(pos) == 1 && p.has("cursor") {
			return req, ref, invalidArgf("specify cursor either as a positional argument or via --cursor, not both")
		}
		cursor := p.stringVal("cursor")
		if len(pos) == 1 {
			cursor = pos[0]
		}
		if strings.TrimSpace(cursor) == "" {
			return req, ref, invalidArgf("ack requires a cursor (positional argument or --cursor)")
		}
		req.Op = core.OpAck
		req.Cursor = cursor
		req.Consumer = p.stringVal("consumer")
		req.Track = p.stringVal("track")

	case "ask":
		if len(pos) != 2 {
			return req, ref, invalidArgf("ask requires POST_ID and TEXT (or - to read from stdin)")
		}
		textArg = pos[1]
		hasTextArg = true
		req.Op = core.OpAsk
		req.Target = pos[0]
		req.To = p.stringVal("to")
		req.Quote = p.stringVal("quote")
		req.Anchor = p.stringVal("anchor")
		req.Kind = p.stringVal("kind")
		req.Track = p.stringVal("track")

	case "claim":
		if len(pos) != 1 {
			return req, ref, invalidArgf("claim requires exactly one ITEM_ID")
		}
		if p.boolVal("release") && p.has("to") {
			return req, ref, invalidArgf("--release and --to cannot be used together")
		}
		req.Op = core.OpClaim
		req.Target = pos[0]
		req.To = p.stringVal("to")
		req.Release = p.boolVal("release")
		req.ExpectedVersion = p.intVal("expected-version")

	case "respond":
		if len(pos) < 1 || len(pos) > 2 {
			return req, ref, invalidArgf("respond requires ITEM_ID and optional NOTE (or --post / --note)")
		}
		if len(pos) == 2 && p.has("note") {
			return req, ref, invalidArgf("specify note either as a positional argument or via --note, not both")
		}
		if len(pos) == 2 {
			respondNoteRaw = pos[1]
			hasRespondNote = true
		} else if p.has("note") {
			respondNoteRaw = p.stringVal("note")
			hasRespondNote = true
		}
		req.Op = core.OpRespond
		req.Target = pos[0]
		req.PostID = p.stringVal("post")
		req.ExpectedVersion = p.intVal("expected-version")
		if strings.TrimSpace(req.PostID) == "" && strings.TrimSpace(respondNoteRaw) == "" {
			return req, ref, invalidArgf("respond requires --post, --note, or a positional NOTE")
		}

	case "implement":
		if len(pos) != 1 {
			return req, ref, invalidArgf("implement requires exactly one ITEM_ID")
		}
		if p.has("evidence") && p.has("post") {
			return req, ref, invalidArgf("specify evidence via --evidence or --post, not both")
		}
		req.Op = core.OpImplement
		req.Target = pos[0]
		req.Evidence = p.stringVal("evidence")
		req.PostID = p.stringVal("post")
		req.Note = p.stringVal("note")
		req.ExpectedVersion = p.intVal("expected-version")

	case "verify":
		if len(pos) != 1 {
			return req, ref, invalidArgf("verify requires exactly one ITEM_ID")
		}
		if p.has("evidence") && p.has("post") {
			return req, ref, invalidArgf("specify evidence via --evidence or --post, not both")
		}
		req.Op = core.OpVerify
		req.Target = pos[0]
		req.Evidence = p.stringVal("evidence")
		req.PostID = p.stringVal("post")
		req.Note = p.stringVal("note")
		req.ExpectedVersion = p.intVal("expected-version")

	case "resolve":
		if len(pos) != 1 {
			return req, ref, invalidArgf("resolve requires exactly one ITEM_ID")
		}
		req.Op = core.OpResolve
		req.Target = pos[0]
		req.Disposition = p.stringVal("disposition")
		req.Note = p.stringVal("note")
		req.ExpectedVersion = p.intVal("expected-version")

	case "reopen":
		if len(pos) != 1 {
			return req, ref, invalidArgf("reopen requires exactly one ITEM_ID")
		}
		req.Op = core.OpReopen
		req.Target = pos[0]
		req.Reason = p.stringVal("reason")
		req.Note = p.stringVal("note")
		req.ExpectedVersion = p.intVal("expected-version")

	case "track":
		switch {
		case len(pos) == 0:
			if p.has("headline") || p.has("next") || p.has("state") {
				return req, ref, invalidArgf("--headline, --next, and --state are only valid with `track set NAME`")
			}
			req.Op = core.OpListTracks
		case pos[0] == "list":
			if len(pos) > 1 {
				return req, ref, invalidArgf("track list takes no extra arguments")
			}
			if p.has("headline") || p.has("next") || p.has("state") {
				return req, ref, invalidArgf("--headline, --next, and --state are only valid with `track set NAME`")
			}
			req.Op = core.OpListTracks
		case pos[0] == "set":
			if len(pos) != 2 || strings.TrimSpace(pos[1]) == "" {
				return req, ref, invalidArgf("track set requires a single track NAME")
			}
			req.Op = core.OpSetTrack
			req.Track = pos[1]
			req.Headline = p.stringVal("headline")
			req.NextStep = p.stringVal("next")
			req.State = p.stringVal("state")
		default:
			return req, ref, invalidArgf("unknown track subcommand %q; expected list or set", pos[0])
		}

	default:
		return req, ref, invalidArgf("unknown command %q", cmd)
	}

	if p.has("card") && (req.Op == core.OpPost || req.Op == core.OpReply || req.Op == core.OpRevise) {
		req.Plugin = pluginCall("research", "ref.cite", map[string][]string{"cards": p.sliceVal("card")})
	}
	ref, err = a.resolveProjectRef(p)
	if err != nil {
		return req, ref, err
	}

	if req.Op == core.OpShow && req.Target == "-" {
		record, err := a.readReference()
		if err != nil {
			return req, ref, err
		}
		ref, err = ref.Bind(record)
		if err != nil {
			return req, ref, err
		}
		req.Target = record.Target
	}

	if hasTextArg {
		body, err := a.readTextArg(textArg)
		if err != nil {
			return req, ref, err
		}
		if len(body) > maxStdinBytes {
			return req, ref, &core.Error{
				Code:    core.ErrTooLarge,
				Message: "body exceeds 256 KiB limit",
			}
		}
		if strings.TrimSpace(body) == "" {
			return req, ref, invalidArgf("body is required")
		}
		req.Body = body
	}

	if hasRespondNote {
		note, err := a.readTextArg(respondNoteRaw)
		if err != nil {
			return req, ref, err
		}
		if len(strings.TrimSpace(note)) > maxNoteBytes {
			return req, ref, &core.Error{
				Code:    core.ErrTooLarge,
				Message: "note exceeds 64 KiB limit",
			}
		}
		if strings.TrimSpace(req.PostID) == "" && strings.TrimSpace(note) == "" {
			return req, ref, invalidArgf("respond requires --post, --note, or a positional NOTE")
		}
		req.Note = note
	}

	req.Actor = p.stringVal("as")
	req.RequestID = p.stringVal("request-id")
	return req, ref, nil
}
