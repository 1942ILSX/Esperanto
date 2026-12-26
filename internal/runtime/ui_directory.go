package runtime

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/web"
)

func uiDirectoryFlag(fs *flag.FlagSet) *string {
	var dir string
	fs.Func("ui-dir", "", func(value string) error {
		if strings.TrimSpace(value) == "" {
			return errors.New("expected a trusted public directory")
		}
		dir = value
		return nil
	})
	return &dir
}

// Mount only an explicitly selected public build. os.Root confines asset
// reads to this directory even when a nested symlink points outside it.
// The caller closes the root after the server has stopped serving requests.
func (m *Modules) mountUI(dir string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Message: fmt.Sprintf("open --ui-dir: %v", err)}
	}
	index, err := root.Stat("index.html")
	if err != nil || !index.Mode().IsRegular() || index.Size() == 0 || index.Size() > web.MaxAssetBytes {
		_ = root.Close()
		return nil, &core.Error{Code: core.ErrInvalid, Message: "--ui-dir requires a nonempty index.html within the asset size limit"}
	}
	m.UI = root.FS()
	return root, nil
}
