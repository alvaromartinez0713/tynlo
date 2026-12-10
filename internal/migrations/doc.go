// Package migrations is the migration tool behind cmd/migrate.
//
// It discovers the pairs in db/migrations, holds an advisory lock for the whole
// run, records every applied file in schema_migrations with its checksum and
// its dirty flag, and offers up, down, status, validate, force and version over
// a single connection as the owner role. It never opens a pool, never imports
// the application's tree or its pool package, and the application never imports
// it.
package migrations
