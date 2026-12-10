// This package keeps a colocated test as §7's second exception, recorded in
// ADR-12 Revision L44: the black-box decision's exception grows from "domain
// types and value objects" to "domain types, value objects, and the
// configuration parser".
//
// The exception exists because a config parser that silently mis-parses is the
// one defect no pillar can catch: e2e hands the server process its environment
// and never reads a default, a missing required variable or a malformed base
// URL back, and acceptance opens no environment at all. Nothing else in the
// project reads these variables, so a wrong default or a required variable the
// service boots without surfaces as a boot error in an environment nobody
// tested — an image built from a chart the repository does not see. Parsing the
// table of docs/design.md §6 is cheap to pin here and expensive to discover
// there, so this file pins it.
//
// The test never touches the process environment: every case supplies an
// explicit lookup over a map.
package config

import (
	"log/slog"
	"net/url"
	"testing"
	"time"
)

const (
	testDatabaseURL        = "postgres://tynlo_app:secret@localhost:5432/tynlo?sslmode=disable"
	testMigrateDatabaseURL = "postgres://tynlo_owner:secret@localhost:5432/tynlo?sslmode=disable"
	testBaseURL            = "http://localhost:8080"
)

// TestLoad pins the whole table of docs/design.md §6 that the serving binary
// reads: the defaults of the four optional variables, the two required ones,
// the whole list of invalid values, and the message the boot path prints.
//
// TYNLO_MIGRATE_DATABASE_URL is deliberately absent from every case here. It is
// the owner credential, and Load runs on the serving binary's boot path, which
// must never receive it (docs/design.md §6, ADR-20).
func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string // overrides on the minimal valid environment
		missing []string          // variables removed from it
		want    *Config           // nil when the environment must be refused
		wantErr string            // exact message, one line per problem
	}{
		{
			name: "minimal valid environment applies every default",
			want: &Config{
				DatabaseURL:  testDatabaseURL,
				BaseURL:      mustParseURL(t, testBaseURL),
				HTTPAddr:     ":8080",
				LogLevel:     slog.LevelInfo,
				PoolMaxConns: 10,
				DrainPeriod:  15 * time.Second,
			},
		},
		{
			name: "every optional variable is honoured when set",
			env: map[string]string{
				"TYNLO_HTTP_ADDR":      "127.0.0.1:9090",
				"TYNLO_LOG_LEVEL":      "debug",
				"TYNLO_POOL_MAX_CONNS": "25",
				"TYNLO_DRAIN_PERIOD":   "45s",
				"TYNLO_BASE_URL":       "https://tynlo.link",
				"TYNLO_DATABASE_URL":   "postgres://tynlo_app:secret@db:5432/tynlo",
			},
			want: &Config{
				DatabaseURL:  "postgres://tynlo_app:secret@db:5432/tynlo",
				BaseURL:      mustParseURL(t, "https://tynlo.link"),
				HTTPAddr:     "127.0.0.1:9090",
				LogLevel:     slog.LevelDebug,
				PoolMaxConns: 25,
				DrainPeriod:  45 * time.Second,
			},
		},
		{
			name: "postgresql scheme is accepted",
			env:  map[string]string{"TYNLO_DATABASE_URL": "postgresql://tynlo_app@localhost:5432/tynlo"},
			want: &Config{
				DatabaseURL:  "postgresql://tynlo_app@localhost:5432/tynlo",
				BaseURL:      mustParseURL(t, testBaseURL),
				HTTPAddr:     ":8080",
				LogLevel:     slog.LevelInfo,
				PoolMaxConns: 10,
				DrainPeriod:  15 * time.Second,
			},
		},
		{
			// The owner credential is not part of the serving configuration: a
			// value that no reader would accept is ignored, not rejected, because
			// Load never looks it up at all.
			name: "a foreign owner credential is not read and not refused",
			env:  map[string]string{"TYNLO_MIGRATE_DATABASE_URL": "mysql://tynlo_owner@localhost:3306/tynlo"},
			want: &Config{
				DatabaseURL:  testDatabaseURL,
				BaseURL:      mustParseURL(t, testBaseURL),
				HTTPAddr:     ":8080",
				LogLevel:     slog.LevelInfo,
				PoolMaxConns: 10,
				DrainPeriod:  15 * time.Second,
			},
		},
		{
			name:    "TYNLO_DATABASE_URL missing",
			missing: []string{"TYNLO_DATABASE_URL"},
			wantErr: "TYNLO_DATABASE_URL is required and was not set",
		},
		{
			name:    "TYNLO_BASE_URL missing",
			missing: []string{"TYNLO_BASE_URL"},
			wantErr: "TYNLO_BASE_URL is required and was not set",
		},
		{
			name:    "TYNLO_DATABASE_URL present but empty",
			env:     map[string]string{"TYNLO_DATABASE_URL": ""},
			wantErr: "TYNLO_DATABASE_URL is required and was not set",
		},
		{
			name:    "TYNLO_BASE_URL present but empty",
			env:     map[string]string{"TYNLO_BASE_URL": ""},
			wantErr: "TYNLO_BASE_URL is required and was not set",
		},
		{
			name:    "TYNLO_DATABASE_URL with a foreign scheme",
			env:     map[string]string{"TYNLO_DATABASE_URL": "mysql://tynlo_app@localhost:3306/tynlo"},
			wantErr: `TYNLO_DATABASE_URL must use the postgres or postgresql scheme, got "mysql"`,
		},
		{
			name:    "TYNLO_BASE_URL not absolute",
			env:     map[string]string{"TYNLO_BASE_URL": "tynlo.link/short"},
			wantErr: "TYNLO_BASE_URL must be an absolute URL with a scheme and a host, for example https://tynlo.link",
		},
		{
			name:    "TYNLO_BASE_URL without a host",
			env:     map[string]string{"TYNLO_BASE_URL": "http:///short"},
			wantErr: "TYNLO_BASE_URL must name a host, for example https://tynlo.link",
		},
		{
			name:    "TYNLO_BASE_URL with a foreign scheme",
			env:     map[string]string{"TYNLO_BASE_URL": "ftp://tynlo.link"},
			wantErr: `TYNLO_BASE_URL must use the http or https scheme, got "ftp"`,
		},
		{
			name:    "TYNLO_HTTP_ADDR without a colon",
			env:     map[string]string{"TYNLO_HTTP_ADDR": "8080"},
			wantErr: `TYNLO_HTTP_ADDR "8080" must be host:port, for example :8080`,
		},
		{
			name:    "TYNLO_LOG_LEVEL unknown",
			env:     map[string]string{"TYNLO_LOG_LEVEL": "loud"},
			wantErr: `TYNLO_LOG_LEVEL "loud" is not a log level: use debug, info, warn or error`,
		},
		{
			name:    "TYNLO_POOL_MAX_CONNS not a number",
			env:     map[string]string{"TYNLO_POOL_MAX_CONNS": "ten"},
			wantErr: `TYNLO_POOL_MAX_CONNS "ten" is not an integer that fits in 32 bits`,
		},
		{
			name:    "TYNLO_POOL_MAX_CONNS not positive",
			env:     map[string]string{"TYNLO_POOL_MAX_CONNS": "0"},
			wantErr: `TYNLO_POOL_MAX_CONNS "0" must be positive`,
		},
		{
			name:    "TYNLO_DRAIN_PERIOD unparsable",
			env:     map[string]string{"TYNLO_DRAIN_PERIOD": "fifteen"},
			wantErr: `TYNLO_DRAIN_PERIOD "fifteen" is not a duration, for example 15s`,
		},
		{
			name:    "every problem at once, one per line in table order",
			missing: []string{"TYNLO_DATABASE_URL"},
			env: map[string]string{
				"TYNLO_BASE_URL":  "tynlo.link/short",
				"TYNLO_LOG_LEVEL": "loud",
			},
			wantErr: "TYNLO_DATABASE_URL is required and was not set\n" +
				"TYNLO_BASE_URL must be an absolute URL with a scheme and a host, for example https://tynlo.link\n" +
				`TYNLO_LOG_LEVEL "loud" is not a log level: use debug, info, warn or error`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := minimalEnv()
			for key, value := range tt.env {
				env[key] = value
			}
			for _, key := range tt.missing {
				delete(env, key)
			}

			got, err := Load(lookupFrom(env))

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Load() = %+v, nil; want the error %q", got, tt.wantErr)
				}
				if err.Error() != tt.wantErr {
					t.Fatalf("Load() error =\n%s\nwant\n%s", err.Error(), tt.wantErr)
				}
				if got != (Config{}) {
					t.Errorf("Load() returned a half-built Config beside its error: %+v", got)
				}
				return
			}

			if err != nil {
				t.Fatalf("Load() error = %q, want no error", err)
			}
			assertConfig(t, got, *tt.want)
		})
	}
}

// TestLoadNeverAsksForTheOwnerCredential pins the defect this package shipped
// with: Load required TYNLO_MIGRATE_DATABASE_URL, so the serving binary refused
// to boot without the owner credential — the opposite of ADR-20, which says the
// serving process must never receive it. The variable belongs to
// MigrateDatabaseURL alone, which is cmd/migrate's reader.
func TestLoadNeverAsksForTheOwnerCredential(t *testing.T) {
	env := minimalEnv()

	var asked []string
	lookup := func(key string) (string, bool) {
		asked = append(asked, key)
		value, ok := env[key]
		return value, ok
	}

	if _, err := Load(lookup); err != nil {
		t.Fatalf("Load() error = %q, want no error from an environment without the owner credential", err)
	}

	for _, key := range asked {
		if key == "TYNLO_MIGRATE_DATABASE_URL" {
			t.Fatalf("Load() read TYNLO_MIGRATE_DATABASE_URL: the serving binary must never receive the owner credential (docs/design.md §6, ADR-20)")
		}
	}
}

// TestConnectionReadersReadOnlyTheirOwnVariable pins the split that keeps the
// two credentials apart: cmd/api asks for TYNLO_DATABASE_URL and never learns
// the owner credential exists, cmd/migrate asks for
// TYNLO_MIGRATE_DATABASE_URL and never learns the serving one.
func TestConnectionReadersReadOnlyTheirOwnVariable(t *testing.T) {
	tests := []struct {
		name     string
		variable string
		value    string
		read     func(func(string) (string, bool)) (string, error)
	}{
		{name: "DatabaseURL", variable: "TYNLO_DATABASE_URL", value: testDatabaseURL, read: DatabaseURL},
		{name: "MigrateDatabaseURL", variable: "TYNLO_MIGRATE_DATABASE_URL", value: testMigrateDatabaseURL, read: MigrateDatabaseURL},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := minimalEnv()
			env[tt.variable] = tt.value
			var asked []string
			lookup := func(key string) (string, bool) {
				asked = append(asked, key)
				value, ok := env[key]
				return value, ok
			}

			got, err := tt.read(lookup)
			if err != nil {
				t.Fatalf("%s() error = %q, want no error", tt.name, err)
			}
			if got != tt.value {
				t.Errorf("%s() = %q, want %q", tt.name, got, tt.value)
			}
			if len(asked) != 1 || asked[0] != tt.variable {
				t.Errorf("%s() read %v, want only %s", tt.name, asked, tt.variable)
			}
		})

		t.Run(tt.name+"/missing", func(t *testing.T) {
			env := minimalEnv()
			delete(env, tt.variable)

			_, err := tt.read(lookupFrom(env))
			want := tt.variable + " is required and was not set"
			if err == nil || err.Error() != want {
				t.Fatalf("%s() error = %v, want %q", tt.name, err, want)
			}
		})

		t.Run(tt.name+"/foreign scheme", func(t *testing.T) {
			env := minimalEnv()
			env[tt.variable] = "mysql://tynlo@localhost:3306/tynlo"

			_, err := tt.read(lookupFrom(env))
			want := tt.variable + ` must use the postgres or postgresql scheme, got "mysql"`
			if err == nil || err.Error() != want {
				t.Fatalf("%s() error = %v, want %q", tt.name, err, want)
			}
		})
	}
}

// minimalEnv is the smallest environment Load accepts: the three required
// variables and nothing else, so every optional one falls back to its default.
func minimalEnv() map[string]string {
	return map[string]string{
		"TYNLO_DATABASE_URL": testDatabaseURL,
		"TYNLO_BASE_URL":     testBaseURL,
	}
}

// lookupFrom turns a map into the lookup Load takes. The process environment is
// never read.
func lookupFrom(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := env[key]
		return value, ok
	}
}

func assertConfig(t *testing.T, got, want Config) {
	t.Helper()

	if got.DatabaseURL != want.DatabaseURL {
		t.Errorf("DatabaseURL = %q, want %q", got.DatabaseURL, want.DatabaseURL)
	}
	switch {
	case got.BaseURL == nil && want.BaseURL == nil:
	case got.BaseURL == nil || want.BaseURL == nil:
		t.Errorf("BaseURL = %v, want %v", got.BaseURL, want.BaseURL)
	case got.BaseURL.String() != want.BaseURL.String():
		t.Errorf("BaseURL = %q, want %q", got.BaseURL.String(), want.BaseURL.String())
	}
	if got.HTTPAddr != want.HTTPAddr {
		t.Errorf("HTTPAddr = %q, want %q", got.HTTPAddr, want.HTTPAddr)
	}
	if got.LogLevel != want.LogLevel {
		t.Errorf("LogLevel = %v, want %v", got.LogLevel, want.LogLevel)
	}
	if got.PoolMaxConns != want.PoolMaxConns {
		t.Errorf("PoolMaxConns = %d, want %d", got.PoolMaxConns, want.PoolMaxConns)
	}
	if got.DrainPeriod != want.DrainPeriod {
		t.Errorf("DrainPeriod = %v, want %v", got.DrainPeriod, want.DrainPeriod)
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()

	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}
	return u
}
