// Package server owns the Gin engine, its middleware chain, the base routes and
// the shutdown lifecycle.
//
// It registers no route of a bounded context: pairing a pattern with a handler
// would make this package import links/api, which the dependency rule forbids,
// so the composition root does that. It writes the transport-level problems it
// owns through shared/problem, and it knows nothing about the links domain.
//
// The chain is RequestID → AccessLog → Recovery, and the order is forced: the
// deferred access record must close with the status Recovery writes, and the
// panic record must carry the id RequestID stored (docs/design.md §6). The three
// base routes are handler values for internal/app/routes.go to register, so the
// reserved words the generator refuses are derived from a registry that contains
// them. Run serves and drains in the order §6 pins: mark draining, wait the
// configured period, stop accepting, then wait up to ten seconds for in-flight
// requests.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

// shutdownTimeout is how long the drain waits for in-flight requests after the
// listener stops accepting new ones (docs/design.md §6). It is a constant, not a
// configuration value: the deployment parameter is the drain period, the window
// the load balancer needs to remove the instance, and a request still running
// ten seconds later has already outlived every timeout in the chain.
const shutdownTimeout = 10 * time.Second

// Config is what the server needs from the composition root.
//
// It carries the collaborators instead of reading them from a global, so a test
// builds the same chain the process builds with a fake Ping.
type Config struct {
	// HTTPAddr is the host:port the listener binds, TYNLO_HTTP_ADDR.
	HTTPAddr string

	// Logger is the process logger platform/logging builds. Its handler
	// attaches request_id and record from the record's own context, which is
	// why the records here supply no such attribute themselves. A nil logger
	// falls back to slog.Default, which is the logger platform/logging
	// installs.
	Logger *slog.Logger

	// Ping reports whether the database answers; /readyz and /healthz call it
	// once each. /livez never does: a liveness probe that depends on Postgres
	// turns one database outage into a restart loop (docs/design.md §4).
	Ping func(context.Context) error

	// DrainPeriod is how long the instance keeps answering after /readyz
	// starts failing, so the load balancer removes it before the listener
	// closes, TYNLO_DRAIN_PERIOD.
	DrainPeriod time.Duration
}

// Server owns the Gin engine, its middleware chain and the shutdown lifecycle.
//
// It registers no application route: the composition root does that, because
// pairing a pattern with a handler here would make this package import
// links/api. The three base routes are exposed as handler values for the same
// reason.
type Server struct {
	cfg      Config
	engine   *gin.Engine
	log      *slog.Logger
	draining atomic.Bool
}

// New builds the engine with the middleware chain installed and no application
// route registered.
//
// The chain is RequestID → AccessLog → Recovery, and the order is forced, not
// chosen (docs/design.md §6): AccessLog sits outside Recovery because its record
// is deferred and must close with the 500 Recovery wrote, and Recovery sits
// inside RequestID so the error record a panic writes carries the id.
func New(cfg Config) *Server {
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}

	s := &Server{cfg: cfg, log: log}

	engine := gin.New()
	// Gin answers a known path with the wrong method as 404 and both gaps as
	// text/plain unless these two are set; §4 requires the problem shape for
	// both (docs/design.md §4).
	engine.HandleMethodNotAllowed = true
	engine.NoRoute(s.NotFound)
	engine.NoMethod(s.MethodNotAllowed)

	engine.Use(s.requestID)
	engine.Use(s.accessLog)
	engine.Use(s.recovery)

	s.engine = engine

	return s
}

// Engine returns the engine the composition root registers its routes on.
func (s *Server) Engine() *gin.Engine {
	return s.engine
}

// Draining reports whether the instance has started its shutdown, which is what
// makes /readyz answer 503 shutting_down.
func (s *Server) Draining() bool {
	return s.draining.Load()
}

// Run serves until ctx is cancelled, then drains: it marks the instance draining
// so /readyz starts failing, waits DrainPeriod for the load balancer to stop
// routing, stops accepting new connections, and waits up to shutdownTimeout for
// the in-flight requests.
//
// The pool is not closed here: the composition root owns it and closes it after
// Run returns, which is the last step of the sequence §6 pins. A failure to
// listen is returned; a failure to shut down is returned once the drain has run.
func (s *Server) Run(ctx context.Context) error {
	httpServer := &http.Server{Addr: s.cfg.HTTPAddr, Handler: s.engine}

	serveErr := make(chan error, 1)
	go func() {
		err := httpServer.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- fmt.Errorf("serve: %w", err)
		}
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
		s.draining.Store(true)

		// The wait is deliberately not tied to ctx: ctx is already cancelled,
		// and the drain period exists to let the balancer remove the instance
		// before the listener closes.
		time.Sleep(s.cfg.DrainPeriod)

		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}

		return nil
	}
}
