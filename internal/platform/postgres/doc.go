// Package postgres owns the application's connection pool: construction sized
// by the pool ceiling, the readiness ping and the database health the base
// routes report.
//
// It is imported only by the composition root. It never imports the migration
// tool, because the application never migrates — the schema is applied by
// internal/migrations through cmd/migrate, before the instances start — and it
// holds no SQL about any bounded context.
package postgres
