package core

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"unicode/utf8"
)

const (
	OpPlugins      = "plugins"
	OpPluginSet    = "plugin_set"
	OpPluginRead   = "plugin_read"
	OpPluginWrite  = "plugin_write"
	PluginProtocol = 1
)

// PluginCall describes one opt-in action. A client cannot supply a binary,
// storage path, identity, or destination server in the dispatch envelope.
type PluginCall struct {
	Name    string          `json:"name"`
	Version int             `json:"version"`
	Action  string          `json:"action"`
	Input   json.RawMessage `json:"input,omitempty"`
}

// PluginManifest lists the capabilities installed by a trusted host.
// Version is the data version, independent of the dispatch protocol.
type PluginManifest struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Version     int      `json:"version"`
	Reads       []string `json:"reads,omitempty"`
	Writes      []string `json:"writes,omitempty"`
	Attachments []string `json:"attachments,omitempty"`
}

// PluginInfo describes both the host installation and the project's setting.
type PluginInfo struct {
	PluginManifest
	Enabled   bool `json:"enabled"`
	Available bool `json:"available"`
	Protocol  int  `json:"protocol"`
}

// PluginProject exposes the project lookups needed by a built-in action.
type PluginProject interface {
	GetPost(id string) (Post, bool, error)
	ListTracks() ([]Track, error)
}

// PluginView is valid only during the enclosing transaction.
type PluginView struct {
	Project PluginProject
	Records PluginReader
}

// PluginEdit includes the operation's author and timestamp. Post is present
// only when attaching records to a newly created post in the same write.
type PluginEdit struct {
	PluginView
	Writer      PluginWriter
	Actor, Time string
	Post        *Post
}

// Plugin implements trusted in-process actions. Callbacks must not start
// another transaction, perform network I/O, or retain the supplied view.
type Plugin struct {
	Manifest PluginManifest
	Read     func(PluginView, PluginCall) (any, error)
	Write    func(PluginEdit, PluginCall) (any, error)
	Preview  func(PluginView, Request, Result) (any, error)
}

var pluginName = regexp.MustCompile("^[a-z][a-z0-9_.-]{0,63}$")

// NewServiceWithPlugins installs a fixed registry on this service. Projects
// independently decide which installed plugins to enable.
func NewServiceWithPlugins(store Store, plugins ...Plugin) (*Service, error) {
	s := NewService(store)
	s.plugins = make(map[string]Plugin, len(plugins))
	for _, p := range plugins {
		m := p.Manifest
		if !pluginName.MatchString(m.Name) || m.Version < 1 || m.Title == "" || (len(m.Reads) > 0 && p.Read == nil) || (len(m.Writes)+len(m.Attachments) > 0 && p.Write == nil) {
			return nil, fmt.Errorf("invalid plugin manifest %q", m.Name)
		}
		if _, exists := s.plugins[m.Name]; exists {
			return nil, fmt.Errorf("duplicate plugin %q", m.Name)
		}
		seen := map[string]bool{}
		for _, a := range slices.Concat(m.Reads, m.Writes, m.Attachments) {
			if !pluginName.MatchString(a) || seen[a] {
				return nil, fmt.Errorf("invalid or duplicate action %q", a)
			}
			seen[a] = true
		}
		p.Manifest = m.clone()
		s.plugins[m.Name] = p
	}
	return s, nil
}

func (m PluginManifest) clone() PluginManifest {
	m.Reads = slices.Clone(m.Reads)
	m.Writes = slices.Clone(m.Writes)
	m.Attachments = slices.Clone(m.Attachments)
	return m
}

func validatePluginCall(r Request) error {
	c := r.Plugin
	switch r.Op {
	case OpPluginRead, OpPluginSet, OpPluginWrite:
		if c == nil {
			return invalidf("plugin action is required")
		}
	case OpPost, OpReply, OpRevise:
	default:
		if c != nil {
			return invalidf("this operation does not accept a plugin action")
		}
	}
	if c == nil {
		return nil
	}
	if !pluginName.MatchString(c.Name) || !pluginName.MatchString(c.Action) || c.Version != PluginProtocol {
		return invalidf("invalid plugin name, action or protocol version")
	}
	if len(c.Input) > 768<<10 || (len(c.Input) > 0 && (!utf8.Valid(c.Input) || !json.Valid(c.Input))) {
		return invalidf("invalid or oversized plugin input")
	}
	if r.Op == OpPluginSet && ((c.Action != "enable" && c.Action != "disable") || len(c.Input) > 0) {
		return invalidf("expected enable or disable without input")
	}
	return nil
}

func unavailablePlugin() *Error {
	return &Error{Code: ErrUnavailable, Message: "plugin disabled, unavailable or incompatible on the project host"}
}

func (s *Service) pluginList(tx ReadTx) (Result, error) {
	storage, ok := tx.(PluginStorage)
	var states map[string]PluginState
	if ok {
		var err error
		states, err = storage.PluginStates()
		if err != nil {
			return Result{}, err
		}
	}
	var res Result
	for name, p := range s.plugins {
		state := states[name]
		res.Plugins = append(res.Plugins, PluginInfo{PluginManifest: p.Manifest.clone(), Protocol: PluginProtocol,
			Enabled: state.Enabled, Available: ok && (state.Version == 0 || p.Manifest.Version == state.Version)})
	}
	for name, state := range states {
		if _, installed := s.plugins[name]; !installed {
			res.Plugins = append(res.Plugins, PluginInfo{PluginManifest: PluginManifest{Name: name, Title: name, Version: state.Version}, Enabled: state.Enabled, Protocol: PluginProtocol})
		}
	}
	sort.Slice(res.Plugins, func(i, j int) bool { return res.Plugins[i].Name < res.Plugins[j].Name })
	res.Total = len(res.Plugins)
	return res, nil
}

func (s *Service) pluginFor(tx ReadTx, name string) (Plugin, PluginView, error) {
	p, found := s.plugins[name]
	storage, ok := tx.(PluginStorage)
	if !found || !ok {
		return Plugin{}, PluginView{}, unavailablePlugin()
	}
	states, err := storage.PluginStates()
	if err != nil {
		return Plugin{}, PluginView{}, err
	}
	state := states[name]
	if !state.Enabled || state.Version != p.Manifest.Version {
		return Plugin{}, PluginView{}, unavailablePlugin()
	}
	return p, PluginView{tx, storage.PluginReader(name)}, nil
}

func (s *Service) setPlugin(tx WriteTx, c PluginCall) (Result, error) {
	storage, ok := tx.(PluginStorageWriter)
	if !ok {
		return Result{}, unavailablePlugin()
	}
	states, err := storage.PluginStates()
	if err != nil {
		return Result{}, err
	}
	state := states[c.Name]
	if c.Action == "enable" {
		p, found := s.plugins[c.Name]
		if !found || (state.Version != 0 && state.Version != p.Manifest.Version) {
			return Result{}, unavailablePlugin()
		}
		state = PluginState{Version: p.Manifest.Version, Enabled: true}
	} else {
		if state.Version == 0 {
			return Result{}, unavailablePlugin()
		}
		state.Enabled = false
	}
	if state != states[c.Name] {
		if err := storage.SetPluginState(c.Name, state); err != nil {
			return Result{}, err
		}
	}
	return s.pluginList(tx)
}

func (res *Result) putExtension(name string, value any) error {
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > 8<<20 {
		return &Error{Code: ErrTooLarge, Message: "plugin result too large, reduce page size"}
	}
	if res.Extensions == nil {
		res.Extensions = make(map[string]json.RawMessage)
	}
	res.Extensions[name] = data
	return nil
}

func (s *Service) pluginRead(tx ReadTx, c PluginCall) (Result, error) {
	p, v, err := s.pluginFor(tx, c.Name)
	if err != nil {
		return Result{}, err
	}
	if !slices.Contains(p.Manifest.Reads, c.Action) {
		return Result{}, invalidf("unknown plugin read %q", c.Action)
	}
	data, err := p.Read(v, c)
	if err != nil {
		return Result{}, err
	}
	var res Result
	err = res.putExtension(c.Name, data)
	return res, err
}

func (s *Service) pluginWrite(tx WriteTx, c PluginCall, actor, now string, res *Result) error {
	p, v, err := s.pluginFor(tx, c.Name)
	if err != nil {
		return err
	}
	store, ok := tx.(PluginStorageWriter)
	if !ok {
		return unavailablePlugin()
	}
	actions := p.Manifest.Writes
	if res.Post != nil {
		actions = p.Manifest.Attachments
	}
	if !slices.Contains(actions, c.Action) {
		return invalidf("unknown plugin write or attachment %q", c.Action)
	}
	edit := PluginEdit{PluginView: v, Writer: store.PluginWriter(c.Name), Actor: actor, Time: now, Post: res.Post}
	data, err := p.Write(edit, c)
	if err != nil {
		return err
	}
	return res.putExtension(c.Name, data)
}

// A failed preview cannot block ordinary discussion. Explicit plugin
// operations propagate their errors instead.
func (s *Service) previewPlugins(tx ReadTx, req Request, res *Result) {
	if len(s.plugins) == 0 || (req.Op != OpBrief && req.Op != OpShow) {
		return
	}
	store, ok := tx.(PluginStorage)
	if !ok {
		return
	}
	states, err := store.PluginStates()
	if err != nil {
		res.PluginWarnings = []string{"plugin status unavailable"}
		return
	}
	for name, state := range states {
		if !state.Enabled {
			continue
		}
		p, installed := s.plugins[name]
		if !installed || p.Manifest.Version != state.Version {
			res.PluginWarnings = append(res.PluginWarnings, name)
			continue
		}
		if p.Preview == nil {
			continue
		}
		value, err := p.Preview(PluginView{tx, store.PluginReader(name)}, req, *res)
		if err != nil || res.putExtension(name, value) != nil {
			res.PluginWarnings = append(res.PluginWarnings, name)
		}
	}
	sort.Strings(res.PluginWarnings)
}
