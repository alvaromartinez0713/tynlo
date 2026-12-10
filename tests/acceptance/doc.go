// Package acceptance proves the business stories of the links context.
//
// It composes the application in process through internal/app: a real Gin
// engine with its real routes, the real use cases and handlers, and an
// in-memory LinkRepository defined here in place of the pgx adapter. It needs
// no database, no server process and no environment variable, so it runs
// inside make test and never skips.
package acceptance
