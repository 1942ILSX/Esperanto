package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/1942ILSX/Esperanto/internal/core"
)

type flagKind int

const (
	flagString flagKind = iota
	flagStringSlice
	flagInt
	flagBool
)

type flagSpec struct {
	name  string
	short string
	kind  flagKind
}

var globalFlagSpecs = []flagSpec{
	{name: "project", short: "p", kind: flagString},
	{name: "as", kind: flagString},
	{name: "json", kind: flagBool},
	{name: "request-id", kind: flagString},
	{name: "help", short: "h", kind: flagBool},
}

type parsedArgs struct {
	positionals []string
	strings     map[string]string
	slices      map[string][]string
	ints        map[string]int
	bools       map[string]bool
	seen        map[string]bool
}

func newParsedArgs() *parsedArgs {
	return &parsedArgs{
		strings: make(map[string]string),
		slices:  make(map[string][]string),
		ints:    make(map[string]int),
		bools:   make(map[string]bool),
		seen:    make(map[string]bool),
	}
}

func (p *parsedArgs) has(name string) bool {
	return p != nil && p.seen[name]
}

func (p *parsedArgs) stringVal(name string) string {
	if p == nil {
		return ""
	}
	return p.strings[name]
}

func (p *parsedArgs) sliceVal(name string) []string {
	if p == nil {
		return nil
	}
	return p.slices[name]
}

func (p *parsedArgs) intVal(name string) int {
	if p == nil {
		return 0
	}
	return p.ints[name]
}

func (p *parsedArgs) boolVal(name string) bool {
	if p == nil {
		return false
	}
	return p.bools[name]
}

func invalidArgf(format string, args ...any) *core.Error {
	return &core.Error{
		Code:    core.ErrInvalid,
		Message: fmt.Sprintf(format, args...),
	}
}

func buildFlagMaps(specs []flagSpec) (map[string]flagSpec, map[string]flagSpec) {
	byLong := make(map[string]flagSpec, len(specs))
	byShort := make(map[string]flagSpec, len(specs))
	for _, s := range specs {
		byLong[s.name] = s
		if s.short != "" {
			byShort[s.short] = s
		}
	}
	return byLong, byShort
}

// detectJSONFlag scans args up to "--" to determine whether --json was
// requested, so parse errors can still be formatted as JSON on stderr.
func detectJSONFlag(args []string) bool {
	return detectJSONFlagWithSpecs(args, globalFlagSpecs)
}

// detectJSONFlagWithSpecs scans args up to "--" while skipping values consumed
// by known value-taking flags in specs, so values like "--token --json" never
// flip JSON error formatting.
func detectJSONFlagWithSpecs(args []string, specs []flagSpec) bool {
	byLong, byShort := buildFlagMaps(specs)
	jsonMode := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if arg == "--json" {
			jsonMode = true
			continue
		}
		if val, ok := strings.CutPrefix(arg, "--json="); ok {
			if b, err := strconv.ParseBool(val); err == nil {
				jsonMode = b
			}
			continue
		}
		if arg != "-" && strings.HasPrefix(arg, "-") {
			spec, hasEq, ok, err := lookupFlag(arg, byLong, byShort)
			if err == nil && ok && spec.kind != flagBool && !hasEq {
				i++
			}
		}
	}
	return jsonMode
}

// splitCommand locates the first subcommand token while allowing global flags
// before the subcommand. Bare "-" is strictly treated as a positional token,
// never as a flag.
func splitCommand(args []string) (cmd string, combined []string, err error) {
	byLong, byShort := buildFlagMaps(globalFlagSpecs)
	var prefix []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				cmd = args[i+1]
				combined = make([]string, 0, len(prefix)+1+len(args)-(i+2))
				combined = append(combined, prefix...)
				combined = append(combined, "--")
				combined = append(combined, args[i+2:]...)
				return cmd, combined, nil
			}
			return "", prefix, nil
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			cmd = arg
			combined = make([]string, 0, len(prefix)+len(args)-(i+1))
			combined = append(combined, prefix...)
			combined = append(combined, args[i+1:]...)
			return cmd, combined, nil
		}

		spec, hasEq, ok, flagErr := lookupFlag(arg, byLong, byShort)
		if flagErr != nil {
			return "", nil, flagErr
		}
		if !ok {
			return "", nil, invalidArgf("unknown flag %s", flagLabel(arg))
		}
		prefix = append(prefix, arg)
		if spec.kind != flagBool && !hasEq {
			if i+1 >= len(args) {
				return "", nil, invalidArgf("flag --%s requires a value", spec.name)
			}
			i++
			prefix = append(prefix, args[i])
		}
	}

	return "", prefix, nil
}

// parseArgs parses interspersed flags and positional arguments according to
// specs. Bare "-" is always treated as a positional argument, and "--" ends
// flag parsing so all subsequent arguments are positional.
func parseArgs(args []string, specs []flagSpec) (*parsedArgs, error) {
	byLong, byShort := buildFlagMaps(specs)
	out := newParsedArgs()

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			out.positionals = append(out.positionals, args[i+1:]...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			out.positionals = append(out.positionals, arg)
			continue
		}

		spec, eqVal, hasEq, ok, flagErr := matchFlag(arg, byLong, byShort)
		if flagErr != nil {
			return out, flagErr
		}
		if !ok {
			return out, invalidArgf("unknown flag %s", flagLabel(arg))
		}

		nextIdx, err := applyFlag(out, spec, eqVal, hasEq, args, i)
		if err != nil {
			return out, err
		}
		i = nextIdx
	}

	return out, nil
}

// reconstructLifecycleArgs serializes parsed command-specific flags and
// positionals in normalized order (flags first, then positionals) so
// lifecycle hooks can parse them cleanly with stdlib flag or simple logic.
func reconstructLifecycleArgs(p *parsedArgs, cmdSpecs []flagSpec) []string {
	var out []string
	for _, spec := range cmdSpecs {
		if !p.has(spec.name) {
			continue
		}
		flagName := "--" + spec.name
		switch spec.kind {
		case flagString:
			out = append(out, flagName, p.stringVal(spec.name))
		case flagStringSlice:
			for _, v := range p.sliceVal(spec.name) {
				out = append(out, flagName, v)
			}
		case flagInt:
			out = append(out, flagName, strconv.Itoa(p.intVal(spec.name)))
		case flagBool:
			if p.boolVal(spec.name) {
				out = append(out, flagName)
			} else {
				out = append(out, flagName+"=false")
			}
		}
	}

	needsDelim := false
	for _, pos := range p.positionals {
		if len(pos) > 1 && strings.HasPrefix(pos, "-") {
			needsDelim = true
			break
		}
	}
	if needsDelim {
		out = append(out, "--")
	}
	out = append(out, p.positionals...)
	return out
}

func lookupFlag(arg string, byLong, byShort map[string]flagSpec) (flagSpec, bool, bool, error) {
	spec, _, hasEq, ok, err := matchFlag(arg, byLong, byShort)
	return spec, hasEq, ok, err
}

func matchFlag(arg string, byLong, byShort map[string]flagSpec) (spec flagSpec, eqVal string, hasEq bool, ok bool, err error) {
	if strings.HasPrefix(arg, "--") {
		body := arg[2:]
		name, val, cut := strings.Cut(body, "=")
		if name == "" {
			return flagSpec{}, "", false, false, invalidArgf("invalid flag %q", arg)
		}
		s, found := byLong[name]
		return s, val, cut, found, nil
	}
	body := arg[1:]
	name, val, cut := strings.Cut(body, "=")
	if name == "" {
		return flagSpec{}, "", false, false, invalidArgf("invalid flag %q", arg)
	}
	s, found := byShort[name]
	return s, val, cut, found, nil
}

func flagLabel(arg string) string {
	name, _, _ := strings.Cut(arg, "=")
	return name
}

func applyFlag(out *parsedArgs, spec flagSpec, eqVal string, hasEq bool, args []string, idx int) (int, error) {
	if spec.kind != flagStringSlice && spec.name != "help" && out.seen[spec.name] {
		return idx, invalidArgf("duplicate flag --%s", spec.name)
	}

	switch spec.kind {
	case flagBool:
		val := true
		if hasEq {
			parsed, err := strconv.ParseBool(eqVal)
			if err != nil {
				return idx, invalidArgf("invalid boolean %q for --%s", eqVal, spec.name)
			}
			val = parsed
		}
		out.bools[spec.name] = val
		out.seen[spec.name] = true
		return idx, nil

	case flagString, flagStringSlice, flagInt:
		var raw string
		if hasEq {
			raw = eqVal
		} else {
			if idx+1 >= len(args) {
				return idx, invalidArgf("flag --%s requires a value", spec.name)
			}
			idx++
			raw = args[idx]
		}

		switch spec.kind {
		case flagString:
			out.strings[spec.name] = raw
		case flagStringSlice:
			out.slices[spec.name] = append(out.slices[spec.name], raw)
		case flagInt:
			n, err := strconv.Atoi(raw)
			if err != nil {
				return idx, invalidArgf("invalid integer %q for --%s", raw, spec.name)
			}
			if n < 0 {
				return idx, invalidArgf("flag --%s must be non-negative", spec.name)
			}
			out.ints[spec.name] = n
		}
		out.seen[spec.name] = true
		return idx, nil

	default:
		return idx, invalidArgf("unsupported flag kind for --%s", spec.name)
	}
}

func withGlobalSpecs(cmdSpecs ...flagSpec) []flagSpec {
	out := make([]flagSpec, 0, len(globalFlagSpecs)+len(cmdSpecs))
	out = append(out, globalFlagSpecs...)
	out = append(out, cmdSpecs...)
	return out
}
