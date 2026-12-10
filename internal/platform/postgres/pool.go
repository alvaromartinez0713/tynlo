// Package postgres owns the application's connection pool: construction sized
// by the pool ceiling, the readiness ping and the database health the base
// routes report.
//
// It is imported only by the composition root. It never imports the migration
// tool, because the application never migrates — the schema is applied by
// internal/migrations through cmd/migrate, before the instances start — and it
// holds no SQL about any bounded context.
package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Open parses connString, caps the pool at maxConns connections and verifies it
// with one ping, so a bad credential or an unreachable server fails the boot
// path instead of the first request.
//
// maxConns is the per-instance ceiling of docs/design.md §6: the fleet must keep
// instances × maxConns below the server's max_connections, with headroom for the
// migration tool's single connection and an operator's psql.
func Open(ctx context.Context, connString string, maxConns int32) (*pgxpool.Pool, error) {
	if maxConns <= 0 {
		return nil, fmt.Errorf("postgres: the pool ceiling must be positive, got %d", maxConns)
	}

	cfg, err := pgxpool.ParseConfig(connString)
	if err != nil {
		// The reason pgx gives may quote the connection string, which carries the
		// password, so it is not repeated here.
		return nil, fmt.Errorf("postgres: the connection string is not parsable")
	}
	cfg.MaxConns = maxConns

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: open the pool: %w", err)
	}
	if err := Ping(ctx, pool); err != nil {
		pool.Close()

		return nil, err
	}

	return pool, nil
}

// Ping reports whether the database answers, which is what /readyz checks.
func Ping(ctx context.Context, pool *pgxpool.Pool) error {
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("postgres: ping: %w", err)
	}

	return nil
}
