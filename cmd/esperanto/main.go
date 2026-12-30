// Command esperanto runs the Esperanto CLI for human and agent collaboration.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/1942ILSX/Esperanto"
	"github.com/1942ILSX/Esperanto/backend/sqlite"
	"github.com/1942ILSX/Esperanto/config/fileconfig"
	"github.com/1942ILSX/Esperanto/internal/runtime"
	"github.com/1942ILSX/Esperanto/plugins/research"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals()...)
	app := esperanto.App{
		Config:      fileconfig.Provider{},
		Backend:     sqlite.WithPlugins(research.New()),
		UI:          bundledUI(),
		OpenBrowser: runtime.OpenBrowser,
	}
	code := app.Run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
