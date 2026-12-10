// Package app is the composition root: the only package that may know every
// layer of the application.
//
// It constructs the tree (app.go), registers every route of the binary
// (routes.go) and derives the reserved codes from what Gin actually registered
// (reserved.go). It holds no business rule, no SQL and no handler body: a
// handler is written as an api.Handler elsewhere and only wrapped here. One
// constructor serves cmd/api and tests/acceptance, so a test composes the same
// tree production runs; New returns an App whose Engine carries every route and
// whose Server runs and drains the lifecycle, and the caller closes what the
// tree opened with Shutdown after that.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alvaromartinez0713/tynlo/internal/links/api"
	"github.com/alvaromartinez0713/tynlo/internal/links/data"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/usecase"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
	"github.com/alvaromartinez0713/tynlo/internal/platform/config"
	"github.com/alvaromartinez0713/tynlo/internal/platform/logging"
	"github.com/alvaromartinez0713/tynlo/internal/platform/postgres"
	"github.com/alvaromartinez0713/tynlo/internal/platform/server"
	"github.com/alvaromartinez0713/tynlo/internal/shared/idgen"
)

// Options are the collaborators a caller replaces instead of the production
// ones. The zero value composes the tree production runs.
type Options struct {
	// Links, when set, replaces the pgx adapter and the tree then opens no
	// database pool at all, because nothing in it would reach a database.
	// tests/acceptance sets it, so the pillar composes this same root in
	// process with no connection and never skips for a missing one
	// (docs/design.md §7); cmd/api leaves it empty and gets the adapter over
	// the pool built from the configuration.
	Links domain.LinkRepository
}

// App is the wired tree: the engine with every route registered, the server
// that serves and drains it, and the pool it was built on.
//
// It holds no business rule: it is the one package that may see every layer of
// the application together (docs/design.md §2 rule 9).
type App struct {
	srv  *server.Server
	pool *pgxpool.Pool
}

// New constructs the tree and returns it with every route of routes.go already
// registered.
//
// The order is fixed, because each step needs the one before it:
//
//  1. the process logger from the validated level, installed with
//     slog.SetDefault, so the pool, the use cases and cmd/api log through it
//     without one being injected;
//  2. the pool from TYNLO_DATABASE_URL, capped at TYNLO_POOL_MAX_CONNS, unless
//     Options.Links supplies the repository;
//  3. the repository: Options.Links when set, the pgx adapter over the pool
//     otherwise;
//  4. the server, which builds the engine and its middleware chain and
//     registers no application route;
//  5. the routes, registered on that engine through routes.go — before the
//     generator exists, because the reserved words are derived from what Gin
//     registered and the use cases need the generator (docs/design.md §6);
//  6. the code generator, holding the reserved list reserved.go derived from
//     that registry;
//  7. the use cases, which the already-registered handlers are then given.
//
// The two-phase wiring between steps 5 and 7 is the point of splitting them:
// deriving the reserved codes needs the registry, the registry needs the
// handlers, and the handlers need the generator, so the handlers are built
// without their use cases, registered, and filled once the generator exists.
// Nothing can serve a request before New returns, so no request can observe the
// half-wired state.
//
// A failure anywhere before the return closes what was already opened, so a
// boot path that prints the error and exits leaks no connection.
func New(ctx context.Context, cfg config.Config, opts Options) (*App, error) {
	// 1. The logger, built from the validated level and installed as the
	// default, so every package logs through it without importing it.
	logger := logging.New(cfg.LogLevel)
	slog.SetDefault(logger)

	// 2. The pool, and 3. the repository. A caller-supplied repository needs no
	// pool: data.New would be the only user of one, and opening it anyway would
	// make every test that composes this root require a database.
	repo := opts.Links
	var pool *pgxpool.Pool
	if repo == nil {
		opened, err := postgres.Open(ctx, cfg.DatabaseURL, cfg.PoolMaxConns)
		if err != nil {
			return nil, fmt.Errorf("app: open the database pool: %w", err)
		}
		pool = opened

		repo, err = data.New(pool)
		if err != nil {
			pool.Close()

			return nil, fmt.Errorf("app: build the links repository: %w", err)
		}
	}

	// 4. The server: the engine and the chain RequestID → AccessLog → Recovery.
	srv := server.New(server.Config{
		HTTPAddr:    cfg.HTTPAddr,
		Logger:      logger,
		Ping:        ping(pool),
		DrainPeriod: cfg.DrainPeriod,
	})
	engine := srv.Engine()

	// 5. The handlers and the routes. Each api.Handler is wrapped here, so a
	// registration carries no status and no problem document; the three base
	// handlers arrive from platform/server unchanged.
	problems := &api.Problems{Log: logger}
	createHandler := &api.CreateLinkHandler{BaseURL: cfg.BaseURL}
	resolveHandler := &api.ResolveLinkHandler{}
	Register(engine, RouteHandlers{
		Livez:       srv.Livez,
		Readyz:      srv.Readyz,
		Healthz:     srv.Healthz,
		CreateLink:  problems.Wrap(createHandler.Handle),
		ResolveLink: problems.Wrap(resolveHandler.Handle),
	})

	// 6. The generator, refusing the words the registry just made literal.
	codes := codeGenerator{gen: idgen.New(idgen.Options{Reserved: Reserved(engine)})}

	// 7. The use cases. The registered routes hold the two handlers, so filling
	// their use cases here is what wires the routes registered above.
	createHandler.UC = &usecase.CreateLink{
		Repo:     repo,
		Codes:    codes,
		BaseHost: cfg.BaseURL.Host,
	}
	resolveHandler.UC = &usecase.ResolveLink{Repo: repo}

	return &App{srv: srv, pool: pool}, nil
}

// Engine returns the engine every route is registered on.
func (a *App) Engine() *gin.Engine {
	return a.srv.Engine()
}

// Server returns the server that serves and drains that engine, so a caller
// runs the lifecycle in the order docs/design.md §6 pins.
func (a *App) Server() *server.Server {
	return a.srv
}

// Shutdown closes the database pool, which is the last step of the sequence
// §6 pins: the listener has already stopped accepting and the in-flight
// requests have already drained when Server().Run returned.
//
// The pool closes synchronously and reports nothing, so this returns no error
// today; the context and the error are in the signature because they are what a
// caller of a shutdown path expects, and a later step that can fail adds none of
// its own. A tree composed with a caller-supplied repository opened no pool, so
// this is a no-op for it.
func (a *App) Shutdown(_ context.Context) error {
	if a.pool != nil {
		a.pool.Close()
	}

	return nil
}

// ping returns the readiness check platform/server runs for /readyz and
// /healthz.
//
// A tree composed around a caller-supplied repository has no pool, and it
// answers with the reason instead of claiming a database it does not have: an
// instance that cannot reach storage must not be sent traffic.
func ping(pool *pgxpool.Pool) func(context.Context) error {
	return func(ctx context.Context) error {
		if pool == nil {
			return errors.New("app: this tree was composed without a database pool")
		}

		return postgres.Ping(ctx, pool)
	}
}

// codeGenerator adapts shared/idgen to the domain's CodeGenerator boundary.
//
// idgen samples a string and knows no domain type, while the domain owns what a
// valid code is; the composition root is the one package that may import both,
// so the conversion happens here and the use case receives the validated value
// object. A generated string the model refused would be a defect, and it is
// returned instead of being persisted.
type codeGenerator struct {
	gen *idgen.Generator
}

// New returns one candidate code, validated by the domain's own constructor.
func (g codeGenerator) New() (valueobject.ShortCode, error) {
	raw, err := g.gen.New()
	if err != nil {
		return valueobject.ShortCode{}, fmt.Errorf("generate short code: %w", err)
	}

	code, err := valueobject.NewShortCode(raw)
	if err != nil {
		return valueobject.ShortCode{}, fmt.Errorf("generate short code: %w", err)
	}

	return code, nil
}
