// Command esperanto runs the Esperanto CLI for human and agent collaboration.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/runtime"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals()...)
	app := cli.NewApp(cli.AppOptions{
		Connector:   runtime.NewHybridConnector(nil),
		Lifecycle:   runtime.CLIHandlers(runtime.OpenBrowser),
		Maintenance: runtime.MaintenanceHandlers(),
	})
	code := app.Run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
