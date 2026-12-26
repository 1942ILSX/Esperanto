package runtime

import "io/fs"

// Modules holds the implementations selected by the executable. Each host
// receives its own set so parallel projects never share mutable defaults.
type Modules struct {
	// UI is rooted at index.html. A nil UI serves only the HTTP API.
	UI fs.FS
}
