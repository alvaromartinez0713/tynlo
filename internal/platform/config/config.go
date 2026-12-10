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

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The variables of the table in docs/design.md §6. The names live here and
// nowhere else: a caller asks for a value through Config, DatabaseURL or
// MigrateDatabaseURL and never builds one of these names itself.
const (
	envDatabaseURL        = "TYNLO_DATABASE_URL"
	envMigrateDatabaseURL = "TYNLO_MIGRATE_DATABASE_URL"
	envBaseURL            = "TYNLO_BASE_URL"
	envHTTPAddr           = "TYNLO_HTTP_ADDR"
	envLogLevel           = "TYNLO_LOG_LEVEL"
	envPoolMaxConns       = "TYNLO_POOL_MAX_CONNS"
	envDrainPeriod        = "TYNLO_DRAIN_PERIOD"
)

// The defaults of the four optional variables.
const (
	defaultHTTPAddr     = ":8080"
	defaultLogLevel     = "info"
	defaultPoolMaxConns = "10"
	defaultDrainPeriod  = "15s"
)

// Config is the validated startup configuration.
//
// Every field already holds a value Load accepted: a caller never parses a raw
// environment string twice, and it never holds a Config unless Load returned
// no error.
type Config struct {
	// HTTPAddr is the host:port the HTTP server binds.
	HTTPAddr string

	// DatabaseURL is the connection string of the serving role, tynlo_app.
	DatabaseURL string

	// BaseURL is the absolute base the short links are composed from.
	BaseURL *url.URL

	// LogLevel is the validated level of the process logger.
	LogLevel slog.Level

	// PoolMaxConns is the per-instance ceiling of the database pool.
	PoolMaxConns int32

	// DrainPeriod is how long the instance keeps answering after /readyz
	// starts failing, so the load balancer removes it before the listener
	// closes.
	DrainPeriod time.Duration
}

// Load reads every variable the serving binary needs through lookup, validates
// it, and returns the configuration together with every problem it found.
//
// It reads no owner credential: TYNLO_MIGRATE_DATABASE_URL belongs to
// MigrateDatabaseURL alone, which only cmd/migrate calls, because the serving
// process must never receive the role that can change the schema
// (docs/design.md §6, ADR-20).
//
// The problems are reported together instead of one per run, one per line, in
// the order of the table in docs/design.md §6 — TYNLO_DATABASE_URL,
// TYNLO_BASE_URL, TYNLO_HTTP_ADDR, TYNLO_LOG_LEVEL, TYNLO_POOL_MAX_CONNS,
// TYNLO_DRAIN_PERIOD — so the boot path prints all of them at once and the same
// environment always produces the same message. The error is built from a
// slice, never from a map, for that reason. An unset variable and one set to an
// empty value are the same problem.
//
// lookup is supplied by the caller, so this package reads no global state: the
// boot path passes the process environment and a test passes a map.
func Load(lookup func(string) (string, bool)) (Config, error) {
	var problems []string
	var cfg Config

	if value, err := DatabaseURL(lookup); err != nil {
		problems = append(problems, err.Error())
	} else {
		cfg.DatabaseURL = value
	}
	if value, err := baseURL(lookup); err != nil {
		problems = append(problems, err.Error())
	} else {
		cfg.BaseURL = value
	}
	if value, err := httpAddr(lookup); err != nil {
		problems = append(problems, err.Error())
	} else {
		cfg.HTTPAddr = value
	}
	if value, err := logLevel(lookup); err != nil {
		problems = append(problems, err.Error())
	} else {
		cfg.LogLevel = value
	}
	if value, err := poolMaxConns(lookup); err != nil {
		problems = append(problems, err.Error())
	} else {
		cfg.PoolMaxConns = value
	}
	if value, err := drainPeriod(lookup); err != nil {
		problems = append(problems, err.Error())
	} else {
		cfg.DrainPeriod = value
	}

	if len(problems) > 0 {
		return Config{}, errors.New(strings.Join(problems, "\n"))
	}

	return cfg, nil
}

// DatabaseURL reads and validates TYNLO_DATABASE_URL, the serving role's
// connection string, and reads no other variable.
//
// cmd/api calls only this reader, so the serving binary never looks at the
// owner credential it may not use.
func DatabaseURL(lookup func(string) (string, bool)) (string, error) {
	return databaseURL(lookup, envDatabaseURL)
}

// MigrateDatabaseURL reads and validates TYNLO_MIGRATE_DATABASE_URL, the owner
// role's connection string, and reads no other variable.
//
// cmd/migrate calls only this reader, so the migration tool never looks at the
// serving role's credential.
func MigrateDatabaseURL(lookup func(string) (string, bool)) (string, error) {
	return databaseURL(lookup, envMigrateDatabaseURL)
}

// databaseURL validates one connection string. Both roles' strings are checked
// by the same code, so neither binary accepts a value the other rejects.
func databaseURL(lookup func(string) (string, bool), name string) (string, error) {
	raw, err := required(lookup, name)
	if err != nil {
		return "", err
	}

	parsed, parseErr := url.Parse(raw)
	if parseErr != nil {
		// The reason url.Parse gives quotes the value, which carries the
		// password, so it is not repeated here.
		return "", fmt.Errorf("%s is not a parsable URL", name)
	}
	if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
		return "", fmt.Errorf("%s must use the postgres or postgresql scheme, got %q", name, parsed.Scheme)
	}

	return raw, nil
}

// required reads a variable that has no default. An unset variable and one set
// to an empty or blank value are the same problem: neither names a value to
// use.
func required(lookup func(string) (string, bool), name string) (string, error) {
	value, _ := lookup(name)
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("%s is required and was not set", name)
	}

	return value, nil
}

// optional reads a variable that has a default. An unset, empty or blank value
// means the default applies.
func optional(lookup func(string) (string, bool), name, fallback string) string {
	value, _ := lookup(name)
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}

	return value
}

// baseURL parses the absolute base of the short links. The create handler
// composes <BaseURL>/<code> from it, so it must be a URL a client can follow:
// absolute, http or https, and naming a host.
func baseURL(lookup func(string) (string, bool)) (*url.URL, error) {
	raw, err := required(lookup, envBaseURL)
	if err != nil {
		return nil, err
	}

	parsed, parseErr := url.Parse(raw)
	if parseErr != nil {
		return nil, fmt.Errorf("%s is not a parsable URL", envBaseURL)
	}
	if !parsed.IsAbs() {
		return nil, fmt.Errorf("%s must be an absolute URL with a scheme and a host, for example https://tynlo.link", envBaseURL)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("%s must use the http or https scheme, got %q", envBaseURL, parsed.Scheme)
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("%s must name a host, for example https://tynlo.link", envBaseURL)
	}

	return parsed, nil
}

// httpAddr reads the address the HTTP server binds, which must be host:port.
func httpAddr(lookup func(string) (string, bool)) (string, error) {
	value := optional(lookup, envHTTPAddr, defaultHTTPAddr)
	if !strings.Contains(value, ":") {
		return "", fmt.Errorf("%s %q must be host:port, for example :8080", envHTTPAddr, value)
	}

	return value, nil
}

// logLevel parses the level of the process logger with slog's own parser, so
// this package accepts exactly what the logger understands.
func logLevel(lookup func(string) (string, bool)) (slog.Level, error) {
	raw := optional(lookup, envLogLevel, defaultLogLevel)

	var level slog.Level
	if err := level.UnmarshalText([]byte(raw)); err != nil {
		return slog.LevelInfo, fmt.Errorf("%s %q is not a log level: use debug, info, warn or error", envLogLevel, raw)
	}

	return level, nil
}

// poolMaxConns reads the per-instance ceiling of the connection pool, the value
// the fleet arithmetic of ADR-16 depends on.
func poolMaxConns(lookup func(string) (string, bool)) (int32, error) {
	raw := optional(lookup, envPoolMaxConns, defaultPoolMaxConns)

	value, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%s %q is not an integer that fits in 32 bits", envPoolMaxConns, raw)
	}
	if value <= 0 {
		return 0, fmt.Errorf("%s %q must be positive", envPoolMaxConns, raw)
	}

	return int32(value), nil
}

// drainPeriod reads the window during which the instance keeps answering after
// /readyz starts failing.
func drainPeriod(lookup func(string) (string, bool)) (time.Duration, error) {
	raw := optional(lookup, envDrainPeriod, defaultDrainPeriod)

	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s %q is not a duration, for example 15s", envDrainPeriod, raw)
	}

	return value, nil
}
