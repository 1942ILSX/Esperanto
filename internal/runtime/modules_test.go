package runtime

import (
	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/config/fileconfig"
	"github.com/1942ILSX/Esperanto/internal/ui"
)

func testModules() Modules {
	return Modules{UI: ui.Files(), Config: fileconfig.Provider{}}
}

func testConnector(paths config.Paths) *HybridConnector {
	m := testModules()
	m.Config = fileconfig.At(paths)
	return m.Connector()
}
