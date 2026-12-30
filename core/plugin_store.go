package core

import "encoding/json"

// PluginState is retained when the plugin is disabled or unavailable.
type PluginState struct {
	Version int
	Enabled bool
}

// PluginRecord stores a small structured index separately from the optional
// full text. IDs are unique within one plugin and collection. Each write
// appends an immutable revision.
type PluginRecord struct {
	ID                              string
	Version                         int
	Actor, Time                     string
	Data                            json.RawMessage
	Body                            string
	Track, Tag, State, Link, Search string
}

// PluginQuery selects current records before filtering. History includes
// every revision, newest first. List results omit Body and Search.
type PluginQuery struct {
	ID, Track, Tag, State, Link, Query string
	History                            bool
	Limit, Offset                      int
}

// PluginReader is scoped to one plugin on one project.
type PluginReader interface {
	Get(collection, id string, version int) (PluginRecord, bool, error)
	List(collection string, q PluginQuery) ([]PluginRecord, int, error)
}

// PluginWriter can append revisions only inside the host's write transaction.
type PluginWriter interface {
	NextID(collection, prefix string) (string, error)
	Append(collection string, r PluginRecord) error
}

// PluginStorage is optional on ReadTx. A backend with no plugin support
// can still implement all core operations without changing its schema.
type PluginStorage interface {
	PluginStates() (map[string]PluginState, error)
	PluginReader(name string) PluginReader
}

// PluginStorageWriter extends PluginStorage on WriteTx.
type PluginStorageWriter interface {
	PluginStorage
	SetPluginState(name string, state PluginState) error
	PluginWriter(name string) PluginWriter
}
