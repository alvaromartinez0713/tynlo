// Command api is the tynlo HTTP service.
//
// It loads the configuration, composes the tree through internal/app, serves
// the engine and shuts it down gracefully.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/alvaromartinez0713/tynlo/internal/app"
	"github.com/alvaromartinez0713/tynlo/internal/platform/config"
)

// version is the build's version. It is "dev" unless make build stamped a real
// one with -X main.version=…, so a local build says so instead of pretending to
// be a release.
var version = "dev"

func main() {
	os.Exit(run(os.LookupEnv, os.Stderr))
}

// run is main with its environment lookup and its diagnostic stream supplied, so
// it returns the exit code instead of calling os.Exit and can be read as the
// boot path docs/design.md §6 describes.
func run(lookup func(string) (string, bool), stderr io.Writer) int {
	cfg, err := config.Load(lookup)
	if err != nil {
		// Every problem Load found, one per line, before anything binds a port.
		reportf(stderr, "api: %v\n", err)

		return 1
	}

	// A signal cancels ctx, which is what starts the drain platform/server runs:
	// /readyz starts failing, the drain period passes, then the listener closes.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	application, err := app.New(ctx, cfg, app.Options{})
	if err != nil {
		reportf(stderr, "api: %v\n", err)

		return 1
	}

	// One record at boot: the build the process runs and the address it binds.
	// It carries no record attribute, because it is neither the access record of
	// a request nor a business event nor an error (docs/design.md §6).
	slog.Info("api listening", slog.String("version", version), slog.String("addr", cfg.HTTPAddr))

	serveErr := application.Server().Run(ctx)

	// Closing the pool is the last step of the shutdown order §6 pins, and it
	// runs whether the serve failed or the signal arrived. A cleanup failure is
	// logged and never changes the exit code of the primary failure.
	if shutdownErr := application.Shutdown(context.Background()); shutdownErr != nil {
		slog.Error("api: shut the tree down", slog.Any("error", shutdownErr))
	}

	if serveErr != nil {
		slog.Error("api: serve", slog.Any("error", serveErr))

		return 1
	}

	return 0
}

// reportf writes one diagnostic line to stderr. The caller already returns the
// exit code that reports the failure, so a stream that refuses the line leaves
// nothing else to signal.
func reportf(w io.Writer, format string, args ...any) {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return
	}
}
