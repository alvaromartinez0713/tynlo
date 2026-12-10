// Package config owns the startup configuration: the environment variables of
// the table in docs/design.md §6, their defaults and their validation, read
// once before anything is bound or connected.
//
// Load validates every variable and reports every problem at once, one per
// line and in a fixed order, so the boot path prints all of them and exits
// non-zero before serving. DatabaseURL and MigrateDatabaseURL hand each binary
// only the connection string it may know, so cmd/api never reads the owner
// credential and cmd/migrate never reads the serving one.
//
// It reads no global state: the caller passes a lookup function, so the boot
// path validates the process environment and a test validates a map without
// either of them changing. It returns typed values and builds nothing: no HTTP
// server, no connection pool and no logger is created here.
package config
