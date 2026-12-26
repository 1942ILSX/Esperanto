// Command esperanto runs the Esperanto CLI for human and agent collaboration.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/config/fileconfig"
	"github.com/1942ILSX/Esperanto/internal/runtime"
	sqlitecli "github.com/1942ILSX/Esperanto/internal/sqlite/cli"
	"github.com/1942ILSX/Esperanto/internal/ui"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals()...)
	modules := runtime.Modules{
		Config:  fileconfig.Provider{},
		Backend: sqlitecli.Backend{},
		UI:      ui.Files(),
	}
	app := cli.NewApp(modules.AppOptions(runtime.OpenBrowser))
	code := app.Run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
