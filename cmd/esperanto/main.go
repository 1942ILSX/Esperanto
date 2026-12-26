// Command esperanto runs the Esperanto CLI for human and agent collaboration.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/runtime"
	"github.com/1942ILSX/Esperanto/internal/ui"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals()...)
	modules := runtime.Modules{UI: ui.Files()}
	app := cli.NewApp(cli.AppOptions{
		Connector:   runtime.NewHybridConnector(nil),
		Lifecycle:   modules.CLIHandlers(runtime.OpenBrowser),
		Maintenance: runtime.MaintenanceHandlers(),
	})
	code := app.Run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
