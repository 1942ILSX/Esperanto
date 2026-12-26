package runtime

import "github.com/1942ILSX/Esperanto/internal/ui"

func testModules() Modules {
	return Modules{UI: ui.Files()}
}
