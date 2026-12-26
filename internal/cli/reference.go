package cli

import (
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/core"
)

// readReference accepts data, never a command, host or alias from the sender.
// The receiver's selected project must match before the lookup can proceed.
func (a *App) readReference() (core.Reference, error) {
	text, err := a.readTextArg("-")
	if err != nil {
		return core.Reference{}, err
	}
	var ref core.Reference
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if !utf8.ValidString(text) || dec.Decode(&ref) != nil || dec.Decode(new(any)) != io.EOF {
		return core.Reference{}, invalidArgf("show - expects one JSON reference with project.id, project.name and target")
	}
	return ref, nil
}
