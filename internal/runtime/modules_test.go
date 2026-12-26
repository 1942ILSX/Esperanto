package runtime

import (
	"github.com/1942ILSX/Esperanto/config"
	"github.com/1942ILSX/Esperanto/config/fileconfig"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
	"github.com/1942ILSX/Esperanto/ui"
)

func testModules() Modules {
	return Modules{Backend: sqlite.Backend{}, UI: ui.Files(), Config: fileconfig.Provider{}}
}

func testConnector(paths config.Paths) *HybridConnector {
	m := testModules()
	m.Config = fileconfig.At(paths)
	return m.Connector()
}
