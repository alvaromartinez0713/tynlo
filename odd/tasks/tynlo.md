# tynlo — URL shortener

Feature `tynlo`. Go 1.26 + Gin + PostgreSQL 18, clean architecture carried inside vertical
slices. Design reference: `docs/design.md` (authoritative for every technical detail).

State: design complete, first code task not started.

## Specs

**S1 — Stack.** Go 1.26, Gin, PostgreSQL 18, Docker Compose for local development.
> User: "con golang y el framework Gin, postgres"

**S2 — Architecture.** Code is cut by bounded context, never by technical layer at the top
level; inside each context three explicit layers make the dependency rule visible. Clean
Architecture appears as the dependency rule, not as top-level folders.
> User chose: "Feature-first con slices (recomendada)"

Requirement: `internal/links` is a bounded context with one directory per transport, not
three fixed directories. `domain/` and `data/` always exist: `domain/` holds the model, its
value objects in `valueobject/`, the repository interfaces, and one file per use case in
`usecase/`, and every use case declares its own `Input` and `Output` types there; `data/`
holds the implementations of the interfaces declared in `domain/`. `api/` exists because the
use cases must not depend on a delivery mechanism; it is the package holding the `_handler`
files, with its `_dto` files in an `api/dto/` subpackage of their own: `api` imports
`api/dto`, never the reverse, because the DTO is reusable vocabulary and the handler is
transport-specific. Every additional entry point (`cli/`,
`worker/`, …) adds exactly one directory the moment that entry point exists, without
touching `domain/` or `data/`; a transport directory holds no business rules and no
application logic, it translates. A directory inside the context that is neither a
transport nor `domain`/`data` is either a new bounded context or belongs in `platform/`. No
transport type enters `domain`. Nothing under `internal/links/domain/` imports a third-party
package, and nothing there imports a module path outside that subtree:
`domain/valueobject` imports only the standard library, `domain` may import
`domain/valueobject`, and `domain/usecase` may import both — never `platform`, `api` or
`data`. The layer direction inside `domain/` is compiler-enforced: `domain` and
`domain/valueobject` cannot import `domain/usecase`, so application code reaches `Link`
only through its exported constructors and methods. Use cases never call each other,
which sharing the `usecase` package does not prevent mechanically. Outbound boundaries are
declared by the consumer in `internal/links/domain/boundaries.go`; all wiring lives in
`internal/app`.
No god service: one use case, one type, one file per layer. Every
file states its layer in its suffix while the prefix stays the vertical path: `_uc` in
`domain/usecase/`, `_pg_repository` in `data/`, where `pg` abbreviates PostgreSQL and
another technology uses its own abbreviation in the same slot, `_dto` in `api/dto/` and
`_handler` in `api/`; the model files and their colocated tests carry no suffix, and a
later entry point adds its own transport directory with its own suffix.
`grep -r create_link` still prints the whole vertical path. A framework-facing
cross-cutting concern lives in its own `internal/platform/` package — `config`, `logging`,
`server`, `postgres` — while a reusable implementation with no domain knowledge lives in
`internal/shared/`, as `problem` and `idgen` do, and nothing cross-cutting lives inside a
transport package: the logger is built once in `internal/platform/logging` and installed
as the default, so the pool, the migration runner and `cmd/api` log without importing
`platform/server`. Cross-request correlation travels in
the context, never as a parameter: `internal/platform/logging` owns the id vocabulary —
`WithRequestID`, `RequestID(ctx)` and the handler that attaches `request_id` — and every
producer logs with `log.InfoContext` or `log.ErrorContext` on the context it already
receives.

**S3 — Short code.** 7 characters from `[0-9A-Za-z]`, sampled uniformly from `crypto/rand`
with rejection sampling, collisions handled by `ON CONFLICT` with at most 5 attempts.
> User chose: "Base62 aleatorio de 7 chars (recomendada)"
> The selected rationale: "No filtra volumen ni permite enumerar."

Requirement: the generator never emits a code whose length or alphabet differs, never
biases a character by modulo arithmetic, and rejects reserved words.

**S4 — MVP scope.** Two slices only: create a link and resolve a code.
> User chose: "Crear + resolver"
> Selected contract, verbatim:
> ```
> POST /api/v1/links  {url} → {code, short_url}
> GET  /:code         → 302 Location
>
> Schema: links(id, code, destination_url,
>   created_at, expires_at, is_active)
> ```

Requirement: `POST /api/v1/links` answers `201` with the JSON body in `docs/design.md` §4 and
accepts an optional integer `expires_in_seconds` (60 to 315,360,000 seconds) whose absolute
`expires_at` the database computes; `GET /:code` answers `302` with `Location` set to the
stored destination when the link is resolvable.

**S5 — Persistence contract.** The `links` table is exactly
`(id, code, destination_url, created_at, expires_at, is_active)` with a unique constraint on
`code` and no `CHECK` at all. `id` is a
surrogate `uuid` primary key filled by the column default `uuidv7()`,
verified on the target server with `SELECT uuidv7();` before the migration is written and
generated in Go and inserted explicitly if the server lacks it, never replaced by a v4
(L29). `code` values are never reused, and no link row is ever hard-deleted. The schema holds
identity and no rule a product owner can reword: the seven-character base62 format lives in
`ShortCode`, and the 2048-byte limit, the scheme list and the TTL bounds live in the domain
and the use case, so changing one is a code change with tests rather than a migration
(`docs/design.md` §3, ADR-22).
> Derived from the schema the user selected in S4.

**S6 — Non-resolvable codes.** `GET /:code` answers `404` with the same RFC 9457 problem
body in `application/problem+json`, `code: "not_found"`, when the code is unknown, the link
is inactive, or it has expired. No status code distinguishes those cases. That `404` produces
exactly one error record, written by `api` at `debug` with the cause and the returned `code`,
because a mistyped short link is ordinary traffic; no other layer logs that error, though
`platform/server` still writes the access record that every request has, `404` included.
A link is resolvable when `is_active` is true and `expires_at` is null or later than the
database's current time: the repository returns the row together with `now() AS db_now`
from the same query, and the aggregate answers `Link.IsResolvable(dbNow)` with that value,
so the rule is stated once and the comparison never reads the application's clock.

**S7 — Error contract.** Every error is an RFC 9457 problem document with
`Content-Type: application/problem+json` and the members `type` (the absolute URI
`https://tynlo.link/problems/<code>`, the segment is the error `code` with `_` replaced
by `-`, which is why `invalid_url` becomes `invalid-url` while the body keeps
`code: "invalid_url"`), `title`, `status`, `detail`, `instance` (the request path) and
`code` (the machine discriminator the `type` URI is built from), plus `reason` on a
validation failure and the extension member `errors` — an array of
`{pointer, code, detail}` — when one request can fail in several ways at once. `code` is
stable; `title` and `detail` may be reworded. A `204` has no body, and every other non-empty
success body is the one envelope `{"data": …}`, never a bare payload at the top level.
`X-Request-ID` is the only correlation channel on both shapes and never appears in a body.
The id is a UUIDv7 (RFC 9562) rendered in the canonical 36-character form, honoured from the
request only when it matches `^[0-9A-Za-z_-]{8,64}$` and regenerated otherwise, and it is
**not a token**: nothing is authorized by it, guessing one grants nothing, and no lookup or
access decision may depend on it. Internal causes are logged, never returned. One encoder
in `internal/shared/problem` writes every problem document and builds its `type` URI; the
mapping from each domain sentinel
error to `{status, code, title}` lives in `links/api`, beside the handlers that use it, and
`internal/platform/server` writes only the transport-level problems itself, with no
catalog. Formatting and logging of a failure belong to the layer that turns it into a
response: the domain returns codes and never prose, the use case wraps with `%w` for context
and does not log, and `api` renders the document and writes exactly one error record per
failed request that reaches a handler — carrying the full cause chain and the `code` the
client received, joined to the response by `request_id` — at `error` for `5xx` and at
`info` for `400` and `422`, and at `debug` for the `404` of `GET /:code`, while
`platform/server` writes that record for the transport-level problems it owns:
`Recovery`, `NoRoute`, `MethodNotAllowed` — the `405` never reaches a handler, so it is
recorded here at `info` — `/readyz` and `/healthz`. Every handler is written as
`api.Handler`, `func(*gin.Context) error`, so a handler never picks a status for a failure:
it returns the error — `problem.ErrInvalidJSON` for a binding failure, the wrapped use-case
error otherwise — and `Problems.Wrap` is the only thing gin registers, rendering the document
and writing that record; a failure after the response was started is the only case with no
document, and the adapter logs the cause and aborts instead of writing over it. Logging is
three record kinds and
no more: the access record, written once for every request by the `AccessLog` middleware in
`platform/server` at `info` regardless of outcome; the business events, written by the use
case at `info` for each domain action that succeeded — `created link` with the `code` and
never the destination, `resolved code` with the `code`; and the error record above, written
once per failed request — by `api` for a failure inside a handler, by `platform/server` for
the transport-level problems it owns — at the level the status dictates; a panic writes
that record with the cause, never a fourth kind. Every record carries
`record` with exactly one of `access`, `event` or `error`, because the level cannot tell the
three kinds apart — a `404` error record is `debug` while an access record is `info` — and a
collector that inferred the kind from the level would get it wrong. A successful request
therefore produces one access record plus its business events, a failed one produces one
access record plus one error record, and the access record is what makes healthy traffic
observable. The client never receives the application's
error: `title` and `detail` come from the catalog and a `5xx` `detail` names nothing
internal. A `422` carries one `errors` entry per violated rule: the domain collects every
violation of a value object and returns them as codes rather than the first one, `code` is
the domain's reason code, `detail` is the catalog sentence, and `pointer` is transport
vocabulary set by `api` from the JSON field name, so several violations of one field produce
several entries pointing at it.

**S8 — Reserved codes.** No generated code may collide with a registered literal route.
The list is derived, never maintained by hand: `internal/app/routes.go` registers every
route on the engine with Gin's own API — the three base routes included, with their
handlers supplied by `platform/server`, and each `api.Handler` wrapped by `Problems.Wrap`
in `app.go` — and it is the only place that registers one. `internal/app/reserved.go` then
reads what Gin actually registered, `engine.Routes()`, keeping the literal path segments
and skipping any segment that starts with `:`, adds the words that are not routes
(`metrics`, `favicon`) and passes the result into `shared/idgen` through an option of
`idgen.New`; `idgen` hardcodes no route word and refuses exactly what it is given. A route
registered outside `internal/app/routes.go` is the only way left to break it, and that is
visible in one file. The derivation needs no drift guard, because the list is derived; that
no reserved code is handed out in practice is proven by `tests/acceptance/`.

**S9 — URL validation.** Accept only absolute `http`/`https` URLs with a non-empty host,
no embedded credentials, at most 2048 bytes, no internal whitespace, no control character,
and a host different from the configured `TYNLO_BASE_URL` host. The path is stored as given,
never normalized.
`DestinationURL` reports every violation it finds as a code rather than the first one it
hits, and never builds a sentence: internal whitespace is `whitespace` and a control
character is `control_character`, a reason of its own. `expires_in_seconds` is validated as
an integer within `60` and `315,360,000`: an absent or `null` value means no expiry, a value
below the minimum or above the maximum is refused with `422 invalid_expiry` and `reason`
`ttl_too_short` or `ttl_too_long`, a value that is not an integer fails binding first and
answers `400 invalid_json`, and the server never accepts a timestamp from the client.

**S10 — Configuration fails fast.** Startup validates every environment variable, reports
all problems at once and exits non-zero before binding the port. Required:
`TYNLO_DATABASE_URL`, `TYNLO_BASE_URL`. Required only by `cmd/migrate`:
`TYNLO_MIGRATE_DATABASE_URL`, the owner role's connection string, which the serving binary
never reads and never requires, because the service connects as `tynlo_app` and the
migration tool as `tynlo_owner` (`docs/design.md` §6, ADR-20). Optional, with a default:
`TYNLO_HTTP_ADDR` (`:8080`), `TYNLO_LOG_LEVEL` (`info`), `TYNLO_POOL_MAX_CONNS` (`10`) and
`TYNLO_DRAIN_PERIOD` (`15s`). The last two are deployment parameters, not conveniences: the
per-instance pool ceiling the fleet arithmetic of ADR-16 depends on, and the window during
which the instance keeps answering after `/readyz` starts failing, longer than the load
balancer's health-check interval and its removal timeout.

**S11 — Test contract.** `tests/` holds exactly two pillars, and they do not overlap; they
split on whether the database in Docker is needed, not on who may look at it. `tests/e2e/`
drives the real server process (built binary or `go run ./cmd/api`) against a real
PostgreSQL started by Docker Compose, one test file per HTTP contract of `docs/design.md`
§4: exact status, headers, `Content-Type`, JSON body, the `code`/`reason` pair, and the
stored row state; it needs `TYNLO_TEST_DATABASE_URL`; every test creates the data it needs
and cleans up after itself in `t.Cleanup`, so no test depends on another or on state a
previous one left; creation rows always come from the API under test; and the one state
the API cannot produce — an expired link — comes from an explicit fixture helper in the
pillar's own package, `tests/e2e/fixtures_test.go`, which inserts exactly that row with the
owner connection and is removed by the per-test cleanup, never a seed under `db/`, which
carries nothing for tests. The expired branch is therefore proven here as well as in
`link_test.go` and `tests/acceptance/`, and the inactive branch waits for the deactivate
task (`docs/design.md` §7). `tests/acceptance/` runs with no database at all: the application
is wired in process with a real Gin engine, the real use cases and the real handlers, plus
an in-memory
`LinkRepository` defined inside `tests/acceptance/` itself: a map keyed by `code`, whose
`Save` returns the same conflict sentinel the pgx adapter returns when the code is already
present — never an error type of its own, or `errors.Is` in the create use case would not
see it — and whose `FailNextSaves(n)` forces the next `n` saves to collide, which is how the
retry up to five and its exhaustion are proven with no database. It needs no Docker, sets no
`TYNLO_TEST_DATABASE_URL`, and never skips for a missing database; it asserts business
stories — shorten then follow, a rejected request leaves the repository unchanged and
consumes no code, an unknown code and a never-created code are indistinguishable, and no
reserved word is handed out in practice — and it observes HTTP responses, never storage
through the production path: the "no code consumed" and "no row created" assertions read
the double's own counters, which is why the double exposes them. The colocated exceptions
are three: one file per domain type and value object — `link_test.go` in
`internal/links/domain/`, `shortcode_test.go` and `destination_url_test.go` in
`internal/links/domain/valueobject/` — and the configuration parser, one table-driven
`config_test.go` in `internal/platform/config`, because no pillar reads those variables
back, so a mis-parse would only ever appear as a boot failure in an environment nobody
tested (`docs/design.md` §7, ADR-12).
Each pillar keeps its own helpers in its own package; there is
no shared fixture package. Only `tests/e2e/` skips, naming `TYNLO_TEST_DATABASE_URL`, when
that variable is unset. `make test` runs `go test ./internal/... ./tests/acceptance/` with
no Docker; `make test-integration` starts the compose service, requires
`TYNLO_TEST_DATABASE_URL` — failing with `TYNLO_TEST_DATABASE_URL is required` when it is
unset, because a skipped pillar that reports success is invisible — and runs
`go test ./...`, which is the only way `tests/e2e/` runs. Every negative case asserts that
the stored data is unchanged and that no code was consumed. No double is shipped in a
production package; the in-memory repository lives inside `tests/acceptance/`, and the
repository ships no test double at all — the acceptance double is the only one, and it
lives in its test package. The import direction of S2 is guarded by `make check`, a make
target and not a test, whose one allowed internal edge inside `domain/` is `domain` →
`domain/valueobject`; rule 5 stays review-only; and the reserved list of S8 needs no drift
guard, because the list is derived. That target runs three checks — `go vet ./...`,
`go tool errcheck ./...` and the import-edge grep — and `errcheck` is a tool dependency of
the module through Go's `tool` directive, so CI installs nothing separately.

**S12 — Artifacts in English.** Code, comments, commit messages, tests and repository
documentation are written in English.

## Tasks

| ID | Task | Specs | Depends on | Route | State |
| --- | --- | --- | --- | --- | --- |
| T1 | `docs/design.md` and this feature document: the specs, the data model, the HTTP contracts, the cross-cutting decisions, the testing strategy, the ADRs and this task list. | S1-S12 | — | parent | done |
| T2 | `docs/system-design.md` and `docs/diagrams/{tynlo-context,tynlo-system}.{dot,mmd,svg}`: the system-level companion to `docs/design.md` — the context diagram with the planned collector, the component diagram, the two numbered runtime flows with what fails where, the deployment topology today versus N instances behind a balancer, the failure-mode table, observability across instances, and what is deliberately absent with its trigger. The `.dot` is the source of the rendered `.svg` and the `.mmd` of the inline diagram, so the three files describe one graph. | S2, S12 | — | parent | done |
| T3 | Bootstrap: `go.mod` declaring module `github.com/alvaromartinez0713/tynlo` with `go 1.26.0`, `toolchain go1.26.2`, and `github.com/kisielk/errcheck` as a tool dependency recorded through Go's `tool` directive, so `make check` runs `go tool errcheck ./...` with no separate install step and no `tools.go` file; `.gitignore` ignoring `.env` and `bin/`; a committed `env.example` carrying both `TYNLO_DATABASE_URL` and `TYNLO_MIGRATE_DATABASE_URL` plus `TYNLO_BASE_URL`, because it is the file a new checkout copies; `tests/{e2e,acceptance}/doc.go`, one per pillar, so `go test ./internal/... ./tests/acceptance/` is green before either pillar has a test; the `Makefile` with the twenty targets; `docker-compose.yml` running only `postgres:18` with `POSTGRES_DB=postgres` and `POSTGRES_USER=postgres`, a named volume, a `pg_isready` healthcheck and `./db/initdb:/docker-entrypoint-initdb.d:ro` mounted read-only, because the script creates roles and nothing inside the container should be able to rewrite it; `db/initdb/01_roles.sql` creating `tynlo_owner`, `tynlo_app`, the `tynlo` and `tynlo_test` databases owned by `tynlo_owner`, `CONNECT` and the default privileges, so no migration needs `CREATEROLE`; `db/migrations/`; `cmd/api/main.go` and `cmd/migrate/main.go` stubs; and a `doc.go` in every package §2 lists, including `internal/app/{app,routes,reserved}.go` — the three files created as stubs that hold their exported declarations only, registering no route and deriving no word — and `internal/links/api/handler_adapter.go` with their exported declarations only. Proven by `go build ./...`, `make check`, `docker compose up -d` plus a successful `db/initdb` run, and `make db-check`. | S1, S2, S10, S11 | — | writer | pending |
| T4 | `internal/platform/config`: `Load(lookup)` validating every environment variable and returning every problem at once, so the boot path prints all of them and exits non-zero before binding the port; `DatabaseURL(lookup)` and `MigrateDatabaseURL(lookup)` for the two binaries, so `cmd/api` never reads the owner credential and `cmd/migrate` never reads the serving one; `TYNLO_BASE_URL` parsed to a `*url.URL`, because the create handler composes the short link from it; and the defaults for `TYNLO_HTTP_ADDR`, `TYNLO_LOG_LEVEL`, `TYNLO_POOL_MAX_CONNS` and `TYNLO_DRAIN_PERIOD`. Proven by its own boot-path behaviour — a missing variable and a malformed base URL each exit 1 listing every problem — and by `make check`. It also carries one colocated table-driven `config_test.go` — the second colocated exception of §7, beside the domain — pinning the whole §6 table: the four defaults, the three required variables, every rejected value with its exact message, and that a refusal returns no half-built `Config`; a config parser that silently mis-parses is the one defect no pillar can catch, because e2e never reads a default back and acceptance opens no environment at all (§7, ADR-12). | S10 | T3 | writer | pending |
| T5 | `internal/shared/problem`: the RFC 9457 document struct carrying `type`, `title`, `status`, `detail`, `instance` and `code` plus `reason` and the `errors[]` of `{pointer, code, detail}`; the writer that sets `Content-Type: application/problem+json` with the caller's status and body; and the `type` URI builder that renders `https://tynlo.link/problems/<code>` with `_` replaced by `-`, which is why `invalid_url` becomes `invalid-url` while the body keeps `code: "invalid_url"`. It also owns `ErrInvalidJSON` for a binding failure. It knows no domain type, no sentinel and no status decision, and stays standard-library only. Proven by `make check` and by the documents the later pillars assert. | S7 | T3 | writer | pending |
| T6 | `internal/platform/logging`: the JSON `slog` logger built from the validated `TYNLO_LOG_LEVEL` and installed as the default with `slog.SetDefault`, so the pool, the migration tool and `cmd/api` log without importing `platform/server`; the correlation vocabulary `WithRequestID(ctx, id)` and `RequestID(ctx)` over a private context key; and the `slog.Handler` wrapper that reads the id from the context and attaches `request_id` to every record it passes on, plus the `record` discriminator (`access`, `event`, `error`) each producer sets. Nothing threads the id as a parameter, and nothing in this package knows about HTTP. Proven by `make check` and by the records the e2e pillar asserts. | S2, S7 | T3, T4 | writer | pending |
| T7 | `internal/platform/server`: the gin engine and the chain `RequestID → AccessLog → Recovery` in that order, because the deferred access record must close with the status `Recovery` writes while the panic record must carry the id; `RequestID` generating a UUIDv7 through `github.com/google/uuid` — 48 bits of Unix milliseconds plus 74 bits from `crypto/rand`, canonical 36-character form — and honouring an incoming `X-Request-ID` only when it matches `^[0-9A-Za-z_-]{8,64}$`, never treating the id as a token; `AccessLog` writing one access record per request at completion with `request_id`, `method`, `path`, `route`, `status`, `duration_ms`, `bytes` and `code` when the response carries one; the base routes `GET /livez`, `GET /readyz` and `GET /healthz` provided as `gin.HandlerFunc` values for `internal/app/routes.go` to register, the first answering `200` without touching the database and the other two pinging the pool; the draining flag that makes `/readyz` answer `503 shutting_down`; and the lifecycle on `SIGINT`/`SIGTERM` in the order §6 pins — mark draining, wait `TYNLO_DRAIN_PERIOD`, stop accepting, wait 10s for in-flight requests, close the pool. The transport-level problems (`not_found`, `method_not_allowed`, `internal_error` from recovery, `db_unavailable`, `shutting_down`) are written through `shared/problem`, with `NoRoute` and `MethodNotAllowed` registered so Gin's text/plain defaults never reach a client, and each writes its own single error record. Proven by `make check` and by the e2e pillar. | S2, S7, S10 | T3, T5, T6 | writer | pending |
| T8 | `internal/links/domain` and `internal/links/domain/valueobject`: `Link` with its `expiresAt` and `IsResolvable(now)` — active, and not expired against the `now` the caller passes, so the rule lives in the aggregate and never in a `WHERE` clause; `ShortCode` as the only constructor of the seven-character base62 format; `DestinationURL` carrying the only definition of the 2048-byte limit, the scheme list, the credentials ban, the self-reference rule and the `whitespace` and `control_character` reasons, each reporting every violation it finds as a code rather than the first one and never building a sentence; and the sentinel errors every layer above maps with `errors.Is`. Colocated `link_test.go`, `shortcode_test.go` and `destination_url_test.go` are the proof: they are the domain half of the colocated exceptions of §7 — the configuration parser is the third, in T4 — their valid aggregates come from a builder over the real constructors and their invalid value objects from a table of `input → reason code` (§7, Test data), and `make test` runs them with no Docker and no database. | S3, S5, S6, S9, S11 | T3 | writer | pending |
| T9 | `internal/shared/idgen`: the base62 generator, 7 characters from `[0-9A-Za-z]`, sampled with `crypto/rand` under rejection sampling so no character is biased by modulo arithmetic, refusing a candidate that appears in the reserved list it receives as an option of `idgen.New` and hardcoding no route word of its own — the list is derived once in `internal/app/reserved.go` from `engine.Routes()` (§6). No clock boundary exists here or anywhere in the MVP, because every decision-time value comes from Postgres (§3 and §6, ADR-17). Proven through the e2e pillar, which creates codes over HTTP and reads the stored row back, and by `make check`. | S3, S8 | T3 | writer | pending |
| T10 | `internal/migrations` and `internal/platform/postgres`, two packages that never import each other. The tool: discovery of `db/migrations/*.sql` in pairs by file name, `pg_advisory_lock(4820193)` around the whole run, `schema_migrations (version, checksum, applied_at, dirty)` created when absent, one transaction per file together with the row that records it unless the first line is `-- tynlo:no-transaction`, in which case the row is inserted first with `dirty = true` and marked clean on success, so a failure blocks every later `up` until a human repairs the database and runs `force`; the sha256 of each applied file recorded and re-checked by `validate`; the six subcommands `up`, `down`, `status`, `validate`, `force` and `version`, where `down` prints the tables and columns it drops, requires `--yes` and refuses over a dirty target; and a single `pgx.Conn` connecting as `tynlo_owner` through `TYNLO_MIGRATE_DATABASE_URL`. `cmd/migrate/main.go` becomes its CLI and is never on the boot path. The application side: the `pgxpool` sized by `TYNLO_POOL_MAX_CONNS` with its readiness ping, imported only by the composition root. Plus `db/migrations/0001_create_links.up.sql` and `0001_create_links.down.sql` — the structure of §3 and no `CHECK` at all, with `id` filled by the column default `uuidv7()` after `SELECT uuidv7();` verified on the target server, `created_at` by the column default `now()`, any expiry as `now() + make_interval(secs => $n)` and never `time.Now()`, and the explicit `GRANT`s for `links` to `tynlo_app` — and the make targets `migrate`, `migrate-down`, `migrate-status`, `migrate-validate`, `migrate-force` and `db-reset-test`. Proven by `make migrate` against the compose service, by the `migrate status` and `migrate validate` output, and by `migrate down --yes` followed by `up` again. | S5, S10 | T3, T4 | writer | pending |
| T11 | `internal/links/domain/boundaries.go` and `internal/links/data/link_pg_repository.go`: `LinkRepository` declared by the consumer beside the use cases that call it, and the pgx adapter implementing it — `INSERT … ON CONFLICT (code) DO NOTHING` returning the conflict sentinel the retry then tests with `errors.Is` and never compares by text, the lookup returning the row together with `now() AS db_now` from the same query, the expiry computed in SQL with `make_interval` and read back by `RETURNING`, and `expires_at` carried as a `NULL`-able `*time.Time`. The adapter logs nothing. Proven by the e2e pillar, which reads the stored row a create wrote, and by `link_test.go` and the acceptance double for the expiry branch it cannot reach (§7). | S3, S5, S6 | T8, T10 | writer | pending |
| T12 | `internal/links/api`: `problem_handler.go` with the sentinel → `{status, code, title}` table, its mandatory `default` branch answering `500 internal_error` with a generic `detail` for anything the catalog does not know, and the single error record of a failed request at the level the status dictates; and the bodies behind the declarations T3 left in `handler_adapter.go`, so `Problems.Wrap` is the only thing gin registers — it renders the document and the record, and at the `c.Writer.Written()` edge it logs the cause and aborts instead of writing over a started response. Proven by the e2e pillar's error cases, including the out-of-catalog failure that reaches the `default` branch, and by `make check`. | S7 | T5, T6, T8 | writer | pending |
| T13 | The `create_link` vertical: `internal/links/domain/usecase/create_link_uc.go` with `CreateLink` and its `Input` and `Output`, validating `ExpiresInSeconds *int` against 60 and 315,360,000 seconds as `ttl_too_short` or `ttl_too_long` and never computing a timestamp, retrying a collision up to five times before `code_generation_exhausted`, and logging the `created link` event with the `code` and never the destination; `internal/links/api/dto/create_link_dto.go`; and `internal/links/api/create_link_handler.go` written as `api.Handler` — it binds, translates, calls the use case, composes `<base>/<code>` from the `baseURL` that `internal/app` builds from `TYNLO_BASE_URL` for both `short_url` and `Location`, and returns an error or writes the `201`, never a status of its own. Proven by the `POST /api/v1/links` contract in the e2e pillar and by the acceptance story. | S4, S7, S9 | T11, T12 | writer | pending |
| T14 | The `resolve_link` vertical: `internal/links/domain/usecase/resolve_link_uc.go` and `internal/links/api/resolve_link_handler.go`, written as `api.Handler` so it writes `Location` set to the stored destination and returns `nil`, or returns the not-found sentinel and writes nothing; the use case decides with `Link.IsResolvable(dbNow)` on the `db_now` the repository returned and never `time.Now()`, so an inactive and an expired link answer the same `404` as an unknown one, and logs the `resolved code` event with the `code`. No `resolve_link_dto.go` is created: the input is the path parameter and the output is a header. Proven by the e2e pillar, whose `302` and unknown-code `404` both read rows the API created; the expired case is proven there too, through the fixture helper in `tests/e2e/fixtures_test.go` that inserts the one expired row and lets the per-test cleanup remove it, and by `link_test.go` and `tests/acceptance/`, whose double can hold an expired link; the inactive case waits for the deactivate task because no endpoint can set it (§7). | S4, S6 | T11, T12 | writer | pending |
| T15 | `internal/app`: `New(ctx, cfg, opts)` building the tree and returning the engine with its shutdown function; `routes.go` registering every route on that engine with Gin's own API — `r.POST("/api/v1/links", …)`, `r.GET("/:code", …)`, `r.GET("/healthz", …)` — as the only place a route is registered, the three base routes included, with their handlers taken from `platform/server` directly and each `api.Handler` wrapped by `Problems.Wrap` in `app.go`, so a registration carries no status; and `reserved.go` reading what Gin actually registered (`engine.Routes()`), keeping the literal path segments and skipping any segment that starts with `:`, adding the words that are not routes (`metrics`, `favicon`) and passing the result into `idgen.New`; the stub declarations T3 left in those three files are filled in here. `cmd/api/main.go` wires config, pool, app and shutdown, is the only caller of `New`, and prints every problem to stderr and exits `1` before serving when the boot path fails. Proven by `make run` against the compose service answering `GET /livez`, `GET /readyz` and `GET /healthz`. | S2, S4, S8, S10 | T4, T7, T9, T10, T12, T13, T14 | writer | pending |
| T16 | `tests/e2e/`: `TestMain` building the binary once into a temp directory, reserving a port on `127.0.0.1:0`, starting the process with the application URL, waiting for `GET /livez` and terminating it after the run; the harness that cleans up per test in `t.Cleanup`, truncating `links` with the owner URL from `TYNLO_TEST_DATABASE_URL`, so no test depends on another or on state a previous one left and every creation row an assertion reads was created by the API under test; `fixtures_test.go` with the one fixture helper — an expired link — that inserts exactly that row with the owner connection and lets the same cleanup remove it, never a shared seed and nothing under `db/` for tests; `builders_test.go` with the JSON payload builder for the create request (`aCreateRequest().withDestination(...).build()`) that every contract test uses, which is not the fixture helper and does not replace it; `shorten_test.go` and `redirect_test.go` asserting the exact status, headers, `Content-Type`, body, `code`/`reason` pair and stored row of each §4 contract, plus the three health routes, the `302`, the expired `404` through the fixture helper, the `404` of an unknown code, the `405` and the case that provokes a failure outside the sentinel catalog to prove the `default` branch answers `500`. The inactive branch waits for the deactivate task and is tested nowhere, because no endpoint can set it (§7). The pillar skips naming `TYNLO_TEST_DATABASE_URL` when it is unset and never calls `t.Parallel()`. Proven by `make test-integration` passing with the compose service up and skipping without the variable. | S4, S6, S7, S11 | T3, T10, T15 | writer | pending |
| T17 | `tests/acceptance/`: the harness that composes through `internal/app` with an in-memory `LinkRepository` in place of the pgx adapter — a map keyed by `code`, whose `Save` returns the adapter's conflict sentinel and never an error type of its own, counters the assertions read, and `FailNextSaves(n)` to force the next `n` saves to collide — plus the pillar's own `Link` builder over the real constructors, which can hold any valid state including an expired one, beside the story `POST` → `GET`, the uniform `404` for an unknown and a never-created code, the rejected request that leaves the repository unchanged and consumes no code, the retry that exhausts five colliding saves into `code_generation_exhausted`, and the assertion that no reserved word is handed out in practice. It opens no connection, reads no environment variable and never skips. Proven by `make test`, which runs it with no database. | S3, S4, S6, S8, S11 | T11, T15 | writer | pending |
| T18 | `README.md`: the run, migrate and test instructions — the compose service, `.env` copied from `env.example`, `make migrate`, `make run`, `make test`, `make test-integration` — and the `curl` examples of §4, the success envelope and the problem document alike, so the first walkthrough after a clean checkout needs nothing the file omits. Proven by following it from a clean checkout. | S12 | T3, T10, T15 | writer | pending |

Commits follow work units of about 400 authored lines on a `feat/tynlo-mvp` branch, tests
and docs alongside the behaviour. No task is checked off before its commands were observed.

**Lesson: a pillar is built where its first route answers, not last.** T16 built the whole
`tests/e2e/` pillar at once, after every vertical existed, so black-box feedback on the
routes arrived only at the end of the sequence and the harness had to work around a config
defect generously instead of failing on it. The harness and its `/livez` case belong with
the task that first makes a route answer (T15), and each vertical's contract cases belong
with that vertical (T13, T14), so the pillar grows as the routes do and a future project
never waits for the last task to see whether the contract holds end to end.

## Implementation mechanics

Pinned once, before T3, so a writer reads an answer instead of inventing one.

**Binaries.** Two: `cmd/api` (the service) and `cmd/migrate` (the CLI of the migration
tool). `cmd/migrate` calls `internal/migrations` and `platform/config`, and nothing else.

**Composition root.** `internal/app` is the only package that may know every layer, and
it is three files: `app.go` constructs the tree and returns the engine, `routes.go`
registers every route with Gin, `reserved.go` derives the reserved codes from what Gin
registered. `routes.go` is the only place a route is registered, and it registers
`gin.HandlerFunc` values: `app.go` wraps each `api.Handler` with `Problems.Wrap` and takes
the three base handlers from `platform/server` directly, so `routes.go` holds no status
code and the derivation reads `livez`, `readyz` and `healthz` out of `engine.Routes()`
because they are registered there. `routes.go` cannot move to `platform/server`,
because pairing a pattern with a handler
would make `platform` import `links/api` and the import matrix forbids that edge; it
cannot move to `cmd/api`, because that is `package main` and unimportable, while
`tests/acceptance/` composes the same tree through `internal/app` (ADR-18); and it
belongs to no bounded context, because the binary has one set of routes and `links` is
only one of the contexts that may exist. The composition root is the only place that
sees the patterns and the handlers of every context together
(`docs/design.md` §2 and §6).

**Migrations.** `internal/migrations` is the migration tool, a package of its own and not
part of the application's database access; `cmd/migrate` is its CLI. The two packages never
import each other, the application never imports the tool, and the tool opens a single
`pgx.Conn` and never a pool, because a migration run needs one connection and a pool would
compete for `max_connections` with the replicas serving traffic. It connects as `tynlo_owner`
with `TYNLO_MIGRATE_DATABASE_URL`; the application connects as `tynlo_app` with
`TYNLO_DATABASE_URL` and can read and write `links` without being able to change the schema
(`docs/design.md` §6, ADR-20). Six subcommands: `up` applies every pending file in file-name
order; `down` reverses files, to a named version (`--to <version>`) or by a count
(`-n <steps>`), prints the plan it is about to execute — the tables and columns it drops —
requires `--yes`, and refuses while the target version is dirty; it is available in every
environment, production included, and it reverses the schema only, never data, because
recovering rows is `pg_restore`; `status` prints applied and pending versions and marks a
dirty one; `validate` recomputes the sha256 of every applied file and fails when one was
edited after being applied, since the repository and the real schema would then disagree;
`force <version>` marks a hand-repaired version applied and clean behind `--yes` and a
printed warning; `version` prints the tool's version and the schema version it finds. The
tool discovers `db/migrations/*.sql` in pairs, `0001_create_links.up.sql` and
`0001_create_links.down.sql`, takes `pg_advisory_lock(4820193)` around the whole run, creates
`schema_migrations (version text primary key, checksum text not null, applied_at timestamptz
not null default now(), dirty boolean not null default false)` when absent, and applies a
pending file in one of two ways, declared by its first line: transactional by default, so
`BEGIN`, the file, the row and `COMMIT` leave nothing recorded when it fails; or
`-- tynlo:no-transaction`, which inserts the row with `dirty = true` first, runs the
statements outside a transaction and marks the row clean on success, so a failure leaves the
row dirty and every later `up` refuses until a human repairs the database and runs
`make migrate-force V=<version>`. `make migrate` runs `go run ./cmd/migrate up` with
`TYNLO_MIGRATE_DATABASE_URL`; `make migrate-down` runs `go run ./cmd/migrate down` and
passes `--yes` through only when the caller supplied it; `make migrate-status` runs
`go run ./cmd/migrate status`; `make migrate-validate` runs `go run ./cmd/migrate validate`;
`make migrate-force` runs `go run ./cmd/migrate force $(V) --yes` and refuses when `V` is
empty.

**Compose.** `docker-compose.yml` runs only `postgres:18` with `POSTGRES_DB=postgres`,
`POSTGRES_USER=postgres`, `POSTGRES_PASSWORD=tynlo`, port `5432:5432`, a named volume, the
mount `./db/initdb:/docker-entrypoint-initdb.d:ro` and a `pg_isready` healthcheck.
The mount is read-only because the script creates roles and nothing inside the container
should be able to rewrite it.
`POSTGRES_DB=postgres` and `POSTGRES_USER=postgres` keep the container's bootstrap database
out of the way: it creates `postgres` and nothing else, so `tynlo` never exists before
`01_roles.sql` runs, and the script is the only thing that creates it. The container's
bootstrap user is the superuser the init script runs as; the two roles the binaries use are
`tynlo_owner` and `tynlo_app`, created by `01_roles.sql` on first start, which also creates
`tynlo` and `tynlo_test` owned by `tynlo_owner`. The application is not a compose service:
it runs with `make run`.

**Local environment.** `.env` is gitignored, `env.example` is committed and carries both
`TYNLO_DATABASE_URL` (the serving role) and `TYNLO_MIGRATE_DATABASE_URL` (the owner).
`make run`, `make migrate`, `make migrate-down`, `make migrate-status`,
`make migrate-validate`, `make migrate-force`, `make db-shell`, `make db-shell-app`,
`make db-check` and `make db-reset-test` load it with `set -a; . ./.env; set +a`; nothing
else knows where variables come from, and a missing required variable still exits 1 listing
every problem.

**Test database.** `tynlo_test` is created by `db/initdb/01_roles.sql` on first start,
owned by `tynlo_owner`, and `make db-reset-test` drops and recreates it as the owner when a
run needs a clean schema. Only `tests/e2e/` reaches it, through `TYNLO_TEST_DATABASE_URL`,
which carries the owner credential the harness needs to clean up `links` after each case
and to write the one expired row its fixture helper declares; the spawned binary gets the
application URL instead. `tests/acceptance/` never opens a connection.

**e2e boot.** `TestMain` builds the binary once into a temp directory
(`go build -o … ./cmd/api`), reserves a free port by listening on `127.0.0.1:0` and
closing it, starts the process with `TYNLO_HTTP_ADDR=127.0.0.1:<port>` and the application
role's `TYNLO_DATABASE_URL`, waits until `GET /livez` answers 200, and terminates it after
the run. The harness keeps `TYNLO_TEST_DATABASE_URL` — the owner — for its own writes. No
shell wrappers, no fixed port.

**Serialization.** `make test-integration` runs the compose service, waits for
`pg_isready`, requires `TYNLO_TEST_DATABASE_URL` and runs `go test ./...`. No test calls
`t.Parallel()`: the e2e pillar truncates `links` between cases, so its own tests must
stay sequential, and acceptance needs no database and stays sequential for the same
simplicity, not for a shared table.

**`test-integration` refuses a silent pass.** The target fails when the variable is unset,
instead of letting the e2e pillar skip and the target exit 0. The guard opens its recipe:

```
test-integration:
	@test -n "$(TYNLO_TEST_DATABASE_URL)" || { echo "TYNLO_TEST_DATABASE_URL is required"; exit 1; }
	go test ./...
```

A skipped pillar that reports success is worse than a failed target, because it is
invisible. The rest of the recipe is unchanged: the compose service and `pg_isready`;
`tynlo_test` comes from the init script, and `make db-reset-test` recreates it when a run
needs a clean one. The tests themselves still skip when
`go test ./...` is invoked directly without the variable: the guard belongs to the target,
the `t.Skip` to the pillar.

**`make check`.** Three checks: `go vet ./...`, `go tool errcheck ./...` and a
dependency-graph guard. `errcheck` is a **tool dependency of the module**, not a binary
somebody installs: `go get -tool github.com/kisielk/errcheck` records it in `go.mod`
through Go's `tool` directive, so it runs as `go tool errcheck ./...`, CI needs no separate
`go install` step and the repository needs no `tools.go` file, and the version that fails a
build is the version the module pins. It fails on any returned error that nobody checked —
`_ =` on such a call is a defect. The honest limit: it sees an error returned to a caller
that ignores it, never one a function swallows internally, which is why the rule exists
beside the tool. The dependency-graph guard is built on
`go list -f '{{.ImportPath}} {{join .Imports " "}}' ./...` piped through a grep that
fails on the forbidden edges of §2 rules 1 and 7: nothing under `internal/links/domain/`
importing a third-party package or another `tynlo/` path, with one allowed internal edge,
`domain` → `domain/valueobject` (the reverse is forbidden by rule 1, because `valueobject`
imports only the standard library), and neither `domain` nor `valueobject` importing
`usecase`. It is not a test: it does not
run under `go test`, it reports nothing to either pillar, and it fails the build only
when someone runs it — so the pre-commit hook or the CI step must run `make check`. Rule
5 stays review-only, because all use cases share one package and no import edge tells
them apart.

**Record kinds.** Every log record carries `record` with exactly one of `access`, `event` or
`error`, so the collector groups the three without reading the level, which cannot
distinguish them: a `404` error record is `debug` and an access record is `info`. The
`AccessLog` middleware writes `access`, the use case writes `event`, and the `error` record
is written by `api` for a failure inside a handler and by `platform/server` for the
transport-level problems it owns: `Recovery`, `NoRoute`, `MethodNotAllowed`, `/readyz`
and `/healthz`, each as that one record, with a panic's cause and never a fourth kind
(`docs/design.md` §6, S7).

**Drain period.** `TYNLO_DRAIN_PERIOD` defaults to `15s`, longer than the load balancer's
health-check interval and its removal timeout, which is the pair of values that decides
whether a deploy cuts requests (`docs/design.md` §6, S10). The shutdown waits it between
marking draining and closing the listener.

**No resolve DTO.** `api/dto/resolve_link_dto.go` is not created: the input is the path
parameter and the output is the `Location` header, so the file would hold nothing.

**`go.mod`.** Module `github.com/alvaromartinez0713/tynlo`, `go 1.26.0`, and a
`toolchain go1.26.2` line so the local patch version cannot change another machine's
build.

**Make targets, final.** Twenty: `build`, `run`, `test`, `test-integration`, `vet`, `fmt`,
`tidy`, `clean`, `check`, `db-up`, `db-down`, `db-shell` (psql as `tynlo_owner`),
`db-shell-app` (psql as `tynlo_app`, to feel the limits), `db-check` (the privilege
assertions), `db-reset-test` (drop and recreate `tynlo_test` as the owner), `migrate` (up),
`migrate-down`, `migrate-status`, `migrate-validate`, `migrate-force` (takes `V=<version>`).
`make db-up` starts the compose service and `make db-down` stops it. `make migrate` runs
`cmd/migrate up`; `make migrate-down` passes `--yes` through to
`cmd/migrate down` only when the caller supplies the explicit flag, so the target never
bypasses the guard, and `down` prints its plan either way; `make migrate-status` prints
applied and pending versions and marks a dirty one; `make db-check` connects as `tynlo_app`
and fails unless `CREATE TABLE` and `DELETE FROM links` are refused and a
`SELECT`/`INSERT`/`UPDATE` round trip succeeds, printing each result. No lint target in the
MVP: `make check` runs `go vet`, `go tool errcheck` and the import-edge grep above, and
that is the check.

## Log

**L1 — original request (verbatim).**
> bueno este proyecto sera para crear un acortador de url usando clean architecture + vertical slice vamos hacerlo paso por paso con golang y el framework Gin, postgres, vamos paso a paso primero diseñando los servicios y vamos de a poco configurando el proyecto o prefieres mejor configurar el skeleton de Go que seria lo adecuado y dame el diagrama de como se haria el proyecto

**L2 — sequencing decision.** Asked whether to design every service first or configure the
Go skeleton first. Answer: neither extreme. Thin design (domain + the first two slice
contracts) → walking skeleton with one slice running end to end → then slice by slice,
because in vertical slices the architecture is discovered by the second slice and
up-front service design produces speculative abstractions. The expensive-to-change parts
are the domain model, the published HTTP contracts and the wiring — those are designed
first.

**L3 — decisions taken** (user answers to the four-question form, verbatim labels):
structure "Feature-first con slices (recomendada)"; code strategy "Base62 aleatorio de 7
chars (recomendada)"; MVP scope "Crear + resolver"; first step "Primero el documento de
diseño", described as: "odd/tasks/tynlo.md con specs numeradas, modelo de datos, contratos
HTTP y ADRs. Código después."

**L4 — environment verified.** `go1.26.2`, `docker 29.4.2`, `docker compose 5.1.2`,
`psql 18.3`, `make 4.4.1`. Project directory was empty except `.atl/` and is not yet a git
repository.

**L5 — structural review by the user (verbatim).**
> hay ajuste que toca hacer en la estructura del proyecto que no me  gustan, quitar la palabra tynlo de la carpeta dentro de cmd dejar solo api y dentro todo los arhivos, link no creo que sea una buena forma de separar las features en vertical slice porque estarias dentro de ella poniendo la creacion la eliminacion o crees que si es la forma correcta explicame? falta la carpeta de tests recuerda que usamos pruebas por pilares no pruebas por archivo lo unico que lleva una prueba por archivo es solo el dominio y los value objetcs

Resolutions: (1) the binary directory is `cmd/api`; because in Go the directory name becomes
the binary name, `make build` passes `-o bin/tynlo` to keep the artifact named after the
product. (2) `links` stays as the bounded context, not a feature: it hosts the model and the
slices inside it, with the vocabulary fixed and a rule forbidding a shared `usecase.go`,
`handlers/` or `usecases/` inside the context. (3) a `tests/` pillar tree (`usecase`, `http`,
`persistence`, `acceptance`, `support`) replaces per-file colocated tests, except the domain
and its value objects, which keep one test file per type.

**L6 — structural corrections (verbatim).**
> los test solo vamos a crear e2e y los de aceptacion el resto borra todas esas carpetas dentro de tests, no me gusta el nombre httpserver no lo veo acorde con todo lo que hace, el de pgpool tampoco se supone que es todo lo de postgres no solo la pool  eso de clock no entiendo porque dices que real y fake lo fake debe ir dentro de tests

Answers given when asked: the HTTP package is `internal/platform/server`, delegated to the
agent, reason "engine, middlewares, rutas base y ciclo de vida"; the Postgres package is
`internal/platform/postgres`; tests are the two pillars (`tests/e2e/`, `tests/acceptance/`)
plus one colocated file per domain type and value object.

**L7 — internal layout (verbatim).**
> bueno quiero arreglar algo que no me gusta mucho y es que quiero que en cada bounde context este ordenado asi una carpeta llamada domain donde en esta van a ir el archivo de dominio los value object los casos de uso individuales, las interfaces del repositorio, otra llamada data donde va la implementacion de los repositorios, otra carpeta llamada api donde van a ir los dto en su propia carpeta y los handlers que seria los controllers

**L8 — context layout, final (verbatim + decision).**
> bueno segun todo esto que señala entonces cual seria la mejor forma o la mas adecuado pensando en la simplicidad de Go y sin romper eso de carpetas de capas  y tomando lo mejor de las dos lo que tenias antes y lo que te pedi

Decision: the three layer directories stay. `api/` is one package holding, per use case, its
wire types and its handler; it is not split into `dto/` and `handler/` subpackages. Each use
case declares its `Input` and `Output` in its own `domain/` file. Transport types never
enter `domain`; the translation between wire type and use case `Input`/`Output` happens in
`api`. The split point when `domain` exceeds roughly ten files is `domain/<use case>/`.

**L9 — rule 4 and the test model (verbatim).**
> ajusta lo de la regla 4, lo de los test no es que se sobre cargue en domain es que los test estan pensando para probar todo con base de datos en docker que serian los e2e y sin ella los de aceptacion y si en el futuro aparece algo de cli entonces las pruebas que tenemos quedaria dentro de otra carpeta api, y otra de cli para probar cosas especificas si se necesitas

Applied: rule 4 of §2 now fixes one directory per transport instead of three fixed
directories — `domain/` and `data/` always exist, `api/` exists because the use cases must
not depend on a delivery mechanism, and each further entry point adds one directory without
touching `domain/` or `data/`. The pillars split on the database in Docker, not on who may
look at it: `tests/e2e/` needs the real PostgreSQL from Compose and skips when
`TYNLO_TEST_DATABASE_URL` is unset; `tests/acceptance/` needs no database, wires the
application in process with a real Gin engine, the real use cases and the real handlers, and
installs an in-memory `LinkRepository` defined inside its own package. A future CLI adds
`tests/cli/` beside `tests/api/`, one directory per transport, to prove each transport's
specifics where they live.

**L10 — domain subpackages (verbatim + decision).**
> es correcto lo unico que se hacen mock son cosas externar como la base de datos, ahora que pasa si dentro de domain creamos una carpeta usecases y valueobjets se puede sin problemas?

Applied: only the collaborator that crosses a boundary is doubled, and the double lives in
`tests/` — `tests/acceptance/` defines the in-memory `LinkRepository` inside its own
package, and the production `Clock` has no fake in the repository. Both subpackages were
added: `domain/valueobject/` holds `ShortCode` and `DestinationURL` with their colocated
tests, and `domain/usecase/` holds one file per use case with its `Input` and `Output`.
The package names are singular — `usecase`, not `usecases`, and `valueobject` — per Go
convention. The layer direction inside `domain/` is compiler-enforced: `domain` and
`domain/valueobject` cannot import `domain/usecase`, so application code reaches `Link`
only through its exported constructors and methods and cannot skip an invariant.

**L11 — file naming and the dto/handler split (verbatim).**
> los casos deberia tener la siguiente convencion de nombre ejemplo create_link_uc.go y asi, los repositorios deberias ser link_pg_repository.go el pg es la tecnologia en este caso postgres para no escribir una palabra tan larga y los dto deberia tambien tener el _dto al final del archivo y separar los dtos de los handlers

Applied: the prefix is the vertical path and the suffix is the layer. `_uc` is a use case
in `domain/usecase/`; `_pg_repository` is a repository implementation in `data/`, where
`pg` names the technology (PostgreSQL) abbreviated so the file name stays short, and a
later adapter for another technology uses its own abbreviation in the same slot; `_dto` is
the wire types in `api/dto/`; `_handler` is the controller in `api/handler/`. The model
files and their colocated tests carry no suffix. `api/` is two packages again, `dto/` and
`handler/`, reversing the single-package choice of L8. `grep -r create_link` still prints
the whole vertical path.

**L12 — dto and handler are files, not directories (verbatim).**
> cuando dije separar los dto de los handler no era crear 2 carpetas si no separar en archivos

`api/` is one package.
One `_dto` file and one `_handler` file per use case.
The file name carries the role.
No directory split.

**L13 — dto folder only (verbatim).**
> bueno aunque por orden solo crearia la carpeta de dto y ya pero no la de handlers

`api/dto/` holds the `_dto` files as its own package.
The `_handler` files stay in `api/`.
`api` imports `dto`, never the reverse, because the DTO is reusable vocabulary and the
handler is transport-specific.

**L14 — logging and observability placement (verbatim + decision).**
> bueno como vamos a manejar el logger para crear logs, y la parte de observabilidad debemos usar Open telemetry, ademas no si si dentros de platform/server estaria bien meter todo eso o mejor sacar cosas a la raiz de platform

Decision: logging gets its own package, `internal/platform/logging/`, which builds the
`*slog.Logger` from the validated config, JSON to stdout at the configured level. It knows
nothing about HTTP and does not import `platform/server`; `platform/server` uses it for the
access-log middleware.

`internal/platform/server` stays a transport package: engine, middleware chain (recovery,
request id, access log), base routes, lifecycle. It constructs no logger and owns no
exporters.

OpenTelemetry is deferred, not dropped. ADR-14 records the choice and reserves the shape:
`internal/platform/telemetry/` owns the providers, the resource, the exporters and the
shutdown flush, and `internal/platform/logging/` gains one handler that attaches `trace_id`
and `span_id` from the context. Two conditions are recorded with it: with no endpoint
configured `telemetry.New` returns no-op providers, and the shutdown order is server, then
pool, then the tracer provider. The directory does not exist until that task lands.

**L15 — request correlation (verbatim).**
> y como se incluye lo del request_id por cada peticion para identificar cada request recuerda que hay que empezar a incluir temas de como digamos saber que paso de principio a fin con una request y poder recosntruir las resquest y las respuestas de todo

Applied: the request id travels in the request context, never as a parameter.
`X-Request-ID` is honoured when it matches `^[0-9A-Za-z_-]{8,64}$` and always echoed.
Generated from `crypto/rand` as 16 hex characters when no valid one arrives.
A `slog.Handler` in `internal/platform/logging` injects `request_id` into every record.
The middleware order is `RequestID → AccessLog → Recovery`.
Request and response bodies are never logged; the destination URL stays out of `info`
beyond its host and length.
The model and the value objects never log; they return sentinel errors.
A request is reconstructed by searching its `request_id`, which yields the access record,
every business event of that request, and the panic record if there was one.

**L16 — RFC 9457 and one response structure (verbatim).**
> como se van a realizar el manejo de errores dentro de la api debemos usar el estandard de problema details y las response correctas tambien deben tener la misma estructura de respuestas

Applied: errors are RFC 9457 problem details in `application/problem+json`, with `code`,
`reason` and the per-field `errors` array as extension members.
Every non-empty success body carries the resource under `data`; a `204` has no body.
`X-Request-ID` is the only correlation channel, on both shapes, and never enters a body.
One catalog in a single file maps each sentinel domain error to `{status, code, title}`.
`NoRoute` and `MethodNotAllowed` answer in problem+json, so Gin's plain-text defaults never
reach a client.

**L17 — where the problem document lives (decision).** The encoder is
`internal/shared/problem/`: the document struct with the RFC 9457 members plus `code`,
`reason` and `errors`, the writer that sets the media type, the status and the body, and the
`type` URI builder. It knows no domain type, no sentinel error and no status decision.
The mapping from each domain sentinel error to `{status, code, title}` is one file in
`links/api`, beside the handlers that use it, because that is the only place that knows both
vocabularies. `internal/platform/server` writes only the transport-level problems itself —
`not_found`, `method_not_allowed`, `internal_error`, `db_unavailable` — through the same
encoder, and never maps a domain error.
Reason: `platform/*` is imported only by `cmd`, so a catalog living in `platform/server`
would have inverted the matrix of §2 and forced `links/api` to import `platform/server`.
The two sets share one encoder and one media type, which is why both answer with the same
structure without a shared catalog.

**L18 — error formatting, logging and field validation (verbatim + decisions).**
> varias cosas a un usuario final nunca se le muestran los errores de la aplicacion siempre deben estar formateados, internamente si loggeamos nuestros errores para poder buscar las casuas incluido el error que se le envia al cliente, esto toca buscar en que capa deberia ser la encargada de hacer esto, en problem detail debemos usar las extension por ejemplo para retornar los errores de validacion especificos de cada campo

`api` formats the problem document and writes the error record, exactly once per failed
request, in `problem_handler.go` beside the sentinel mapping.
The record carries the full cause chain and the `code` actually returned to the client,
joined to the response by `request_id`.
The level follows the status: `error` for `5xx`, `info` for `400`, `422` and `405`, and
`debug` for the `404` of `GET /{code}`, which is resolved as ordinary traffic because a
mistyped short link is not a defect.
The domain collects every validation violation and returns all of them as codes, never
prose, and the use case wraps with `%w` without logging.
`pointer` is transport vocabulary set by `api` from the JSON field name, so a field that
violates several rules produces several entries pointing at it.

**L19 — every request is recorded, not only the failures (verbatim).**
> bien yo te indico cuando vamos a resolver los pendientes, por ahora digamos que no solo se deben logguear los errores las peticiones que son correctas tambien si no entonces como vamos a tener visibilidad u observabilidad de las request que si son correctas

Logging is three record kinds and no more: the access record, written by the `AccessLog`
middleware in `internal/platform/server` at `info` for every request regardless of outcome,
once, at completion; the business events, written by the use case at `info` for each domain
action that succeeded — `created link` with the `code` and never the destination,
`resolved code` with the `code`; and the error record, written by `api` in
`problem_handler.go` once per failed request, at `debug` for the `404` of `GET /{code}`, as
L18 recorded it.
The access record is written for every request and is not replaced by the error record: it
exists even when a panic unwinds through it, because it is a deferred call in the
middleware. It is the source of traffic observability: counts, latency and status
distribution come from it for `201`, `302`, `404` and `500` alike, so no request is
invisible for having succeeded. A missing record is a defect in the middleware order
(`RequestID → AccessLog → Recovery`), never a reason to add a log call in another layer.

**L20 — UUIDv7 request id, distributed readiness, system design (verbatim + decisions).**
> y esto del request asi generado con rand no podria ser peligroso que un usuario lo pueda llegar adivinar porque no usar un uuid? y que pasa si digamos en un futuro la aplicacion se despliega en varios servidores y se usa delante un balanceadro de cargar debes pensar en sistemas distriuidos y debes crear el system design de este proyecto y guardar tambien el diagrama que creaste generalo de nuevo con todos estos nuevos ajustes

Applied: the request id is a UUIDv7 (RFC 9562) — 48 bits of Unix milliseconds followed by
74 bits from `crypto/rand`, canonical 36-character form — generated in
`platform/server/request_id.go` through `github.com/google/uuid`, the only new dependency and
the only place a UUID is made. An incoming `X-Request-ID` is honoured only when it matches
`^[0-9A-Za-z_-]{8,64}$` and regenerated otherwise. v7 wins over the 16-hex string because it
sorts by creation time, which orders logs from several instances without trusting any
machine's clock, and because 128 bits end the collision question; v4 was rejected because it
sorts randomly and buys neither property.

**The request id is not a token.** Nothing is authorized by it, guessing one grants nothing,
and no lookup or access decision may depend on it. The only attack it enables is log
poisoning through a forged header, which the strict format check and regeneration prevent.

The distributed decisions now hold in the design, not in a future plan (ADR-16):
`created_at` and any expiry come from the Postgres clock, never from the application;
migrations are a separate step under `pg_advisory_lock`, never on boot; liveness (`/livez`,
no database) and readiness (`/readyz`, ping plus not draining) are two endpoints, with
`/healthz` kept for local use, and shutdown drains before it stops accepting;
`pool_max_conns=10` against `max_connections=100` makes the fleet arithmetic visible; nothing
that matters lives in an instance, so no sessions, no local cache and no sticky routing; the
base62 code plus the unique constraint plus the retry needs no coordination; and duplicate
creation after a client timeout is accepted, with an `Idempotency-Key` header named as the
post-MVP answer.

`docs/system-design.md` is the new artifact: context and component diagrams (the
OpenTelemetry collector marked planned with a dashed edge), the two runtime flows step by
step with what fails where, deployment topology today versus N instances behind a load
balancer, the failure-mode table, observability across instances, and what is deliberately
absent with the trigger that would make it necessary. The general diagram was regenerated
there with these decisions in it; `docs/design.md` §6 and ADR-16 own the reasoning.

**L21 — diagrams saved as Mermaid and SVG (verbatim).**
> quiero que guardes el diagrama que creaste tanto el mermaid como sl svg en docs

Both diagrams now live as files under `docs/diagrams/`, each in two representations of the
same graph: the context diagram as `tynlo-context.dot`, `tynlo-context.mmd` and
`tynlo-context.svg`, and the system diagram as `tynlo-system.dot`, `tynlo-system.mmd` and
`tynlo-system.svg`. The `.dot` file is the Graphviz source and the `.svg` next to it is
rendered from that source with `dot -Tsvg`, never hand-edited. The `.mmd` file is the
Mermaid source, and it is what `docs/system-design.md` embeds inline in §2 and §3, each
diagram followed by its links to the `.mmd`, the `.svg` and the `.dot`.
Maintenance rule: the `.dot` is the source of the `.svg`, the `.mmd` is the source of the
inline diagram in `docs/system-design.md`, both describe the same graph, and a change to one
requires the same change to the other plus a new `dot -Tsvg` run over the `.dot` file.

**L22 — module path fixed (decision).** The module is
`github.com/alvaromartinez0713/tynlo`, and every internal import hangs from it, for
example `github.com/alvaromartinez0713/tynlo/internal/links/domain`; `go.mod` carries
exactly that path. The binary is still `bin/tynlo` because Go names the artifact after
the directory, the directory is `cmd/api`, and `make build` passes `-o bin/tynlo`; the
module path has no part in it. No repository remote exists yet, so the path is a
decision recorded now to avoid rewriting every import later.

**L23 — lifecycle enforced and TTL expiry (verbatim + decision).**
> si recomiendas mirarlas entonces si

`resolve_link` enforces `is_active` and `expires_at` from the first release. The rule is
`Link.IsResolvable(now)`, declared in the aggregate, never duplicated in a `WHERE` clause.
The clock is the database's: the repository returns the row together with `now() AS db_now`
from the same query.
`POST /api/v1/links` accepts an optional integer `expires_in_seconds` with bounds 60 to
315,360,000 seconds, and an absent or `null` value means no expiry.
The absolute `expires_at` is computed in SQL as `now() + make_interval(secs => $n)` and
returned by `RETURNING`, never computed in Go.
The user also chose the relative TTL over an absolute timestamp when asked, because a client
with a skewed clock can then neither create an already-expired link nor one that lasts forty
years by mistake.

**L24 — composition root and implementation mechanics (decision).** The user approved the
shape the parent proposed, with no quoted request behind it: `internal/app` as the
composition root (ADR-18) and one pinned answer to each mechanical question. They were
written before T2 on purpose, so every writer task reads them instead of inventing its
own; without them the acceptance pillar had nowhere to build the tree, and the migration
runner, the test database, the e2e boot, the environment loading and the make targets had
no stated shape. The pins, one line each:

- **Binaries:** two, `cmd/api` for the service and `cmd/migrate` for migrations, which
  calls `platform/postgres` and nothing else.
- **Migrations:** `make migrate` runs `go run ./cmd/migrate`, `migrations/*.sql` in
  file-name order under `pg_advisory_lock(4820193)`, with `schema_migrations`, one
  transaction per file, forward-only.
- **Compose:** only `postgres:18` (`tynlo`/`tynlo`/`tynlo`, `5432:5432`, named volume,
  `pg_isready` healthcheck); the application runs with `make run`.
- **Local environment:** `.env` gitignored and `.env.example` committed, loaded by
  `make run` and `make migrate` with `set -a; . ./.env; set +a`.
- **Test database:** `tynlo_test`, created by `make test-integration` tolerating
  "already exists".
- **e2e boot:** `TestMain` builds into a temp directory, reserves a port on
  `127.0.0.1:0`, waits for `GET /livez`, then terminates the process.
- **Serialization:** `make test-integration` runs `go test ./tests/... -p 1` and no test
  calls `t.Parallel()`.
- **No resolve DTO:** `api/dto/resolve_link_dto.go` is not created; the path parameter in
  and the `Location` header out leave it empty.
- **`go.mod`:** `github.com/alvaromartinez0713/tynlo`, `go 1.26.0`, `toolchain go1.26.2`.
- **Make targets:** `build`, `run`, `test`, `test-integration`, `migrate`, `vet`, `fmt`,
  `tidy`, `clean`; no lint target, `go vet` is the check.

**L25 — mechanics corrections (decision).** Four corrections to the mechanics of L24 and
to S2, with no user request behind them: the text had drifted from the design it
summarises. The `-p 1` claim was wrong, and so was the reason given for it: only
`tests/e2e/` uses the database, and that is a single package, so `go test ./...` already
runs it and nothing needed cross-package serialisation. "Both pillars" contradicted
the acceptance design of S11 and `docs/design.md` §7, where acceptance runs in process
with an in-memory repository, never opens a connection and reads no environment
variable. S2 and `docs/system-design.md` still named `cmd/api` as the wiring site after
ADR-18 moved the composition root to `internal/app`, so both now name `internal/app`,
with `cmd/api` the binary that calls it. L24 keeps the superseded wording as history.

**L26 — derived reserved codes, make check, integration guard (verbatim + decision).**
> vamos arreglar todo segun lo recomendado para el proyecto y como lo tenemos ahora sin romper nada

The reserved list is derived from the route table of `internal/app/routes.go` — every
literal path segment of that table plus the words that are not routes, `metrics` and
`favicon` — and passed into `shared/idgen` through an option of `idgen.New`, so `idgen`
holds no route word and no hand-kept list exists to drift. Registering a literal route
outside the table is the only way left to break it, and that is visible in one file.

`make check` joins the make targets: `go vet ./...` plus a `go list` grep that fails on
the forbidden import edges of §2 rules 1 and 7. It is not a test — `go test` never runs
it, and it fails the build only when the pre-commit hook or the CI step runs it; rule 5
stays review-only because all use cases share one package.

`make test-integration` fails with `TYNLO_TEST_DATABASE_URL is required` when the variable
is unset, instead of letting the e2e pillar skip and the target exit 0, because a skipped
pillar that reports success is invisible. The pillar still skips under a direct
`go test ./...`.

`internal/platform/config` still has no test by decision: it is exercised only by the boot
path.

**L27 — migrations are a tool, not part of the app's database access (verbatim + decision).**
> entiende que un rollback se puede hacer tanto en desarrollado como en prod en caso de errores debemos poder tener la capacidad de volver atras, ahora debemos entender que son dos cosas separadas que creo que las estas mezclando una cosa es el manejo y control de las migraciones y otra es el uso de la base de datos la conexion y las pool en la app y siento que esto esta como mezclado

- `internal/migrations` is its own package, with a single `pgx.Conn` and never a pool: it
  discovers `migrations/*.sql`, applies them under `pg_advisory_lock`, records
  `schema_migrations`, and provides `up`, `down`, `status`, `validate` and `version`;
  `cmd/migrate` is its CLI.
- `internal/platform/postgres` is reduced to the application's database access: pool
  construction with sizing, readiness ping and database health. The two packages never
  import each other.
- `down` is available in every environment, production included, behind `--yes` and a plan
  printed first that names the tables and columns it drops — a guard against the accident,
  not a veto by environment.
- Schema rollback is not data recovery: a `down` that drops a table does not bring the rows
  back, and restoring data is `pg_restore`.
- `schema_migrations` carries `checksum` beside `version` and `applied_at`, and `validate`
  fails when an applied file was edited afterwards, because the repository and the real
  schema would then disagree.

These supersede the `Binaries` and `Migrations` pins of L24: the runner is not part of
`platform/postgres`, and the schema is not forward-only.

**L28 — two database roles and dirty repair (verbatim + decision).**
> ahora debemos aprender a usar usuario con privilegios diferentes por seguridad una cosa es un usuario que tiene acceso por medio de la app para ejecutar ciertos comandos en la base de datos, pero no son los mismo que debe tener el usuario que ejecuta las migraciones, pero lo que dices de reparar manual eso de dirty tambien se debe permitir y tratar de manejar todo esto con comando en el makefile

- `tynlo_owner` runs the migrations and owns the schema, from `TYNLO_MIGRATE_DATABASE_URL`;
  `tynlo_app` serves, from `TYNLO_DATABASE_URL`, with `CONNECT`, `USAGE` and
  `SELECT`/`INSERT`/`UPDATE` on `links` — no DDL, no `DELETE`, no `TRUNCATE`. No sequence is
  granted because there is none: `id` is a `uuid` filled by `gen_random_uuid()`.
- `deploy/initdb/01_roles.sql` is executed by the Postgres container on first start, from
  `/docker-entrypoint-initdb.d`: it creates both roles, creates `tynlo` and `tynlo_test`
  owned by `tynlo_owner`, grants `CONNECT`, and sets `ALTER DEFAULT PRIVILEGES IN SCHEMA
  public GRANT SELECT, INSERT, UPDATE ON TABLES TO tynlo_app`, so a table a future migration
  creates needs no second grant. It is not `0001` because creating a role needs
  `CREATEROLE`, which a migration run must not hold; `0001` still issues its own `GRANT`s
  for `links`, so the privilege is visible where the table is created.
- A migration file may declare `-- tynlo:no-transaction` on its first line. The row is
  inserted first with `dirty = true`, the statements run outside a transaction, and the row
  is marked clean on success; a failure leaves it dirty and every later `up` refuses to
  proceed. `schema_migrations` therefore gains `dirty boolean not null default false`.
- `migrate force <version>` is the repair hatch for a human who fixed the database by hand:
  `--yes`, a printed warning, and a promise the tool does not verify. `migrate down` refuses
  while the target version is dirty, because reverting over a state the tool cannot read is
  how a schema becomes unreadable.
- The e2e pillar spawns the binary with the application URL and truncates `links` with the
  owner URL from `TYNLO_TEST_DATABASE_URL`, so it exercises the real serving privileges and
  a missing grant fails the test rather than production. `make db-check` asserts the same
  boundary; `make db-shell-app` exists so the limits can be felt.
- Twenty make targets: `build`, `run`, `test`, `test-integration`, `vet`, `fmt`, `tidy`,
  `clean`, `check`, `db-up`, `db-down`, `db-shell`, `db-shell-app`, `db-check`,
  `db-reset-test`, `migrate`, `migrate-down`, `migrate-status`, `migrate-validate`,
  `migrate-force`.

**L29 — UUIDv7 primary key (verbatim + decision).**
> tengo unas dudas sobre el uso de uuid como identificadores de las tablas o llaves primarias las cuales señalan que esto al principio puede ser bueno pero a medida que crezca la tabla se va a volver lento encontrar algo en la tabla y otras cosas esto podria ser cierto y como esto nos afectaria nuestra app?

The concern is real for the lookup, but it does not land on this schema:

- The reads are by `code`, never by `id`. `links_code_unique` serves
  `SELECT ... WHERE code = $1`, so the primary key type does not change lookup latency
  at any table size: an index lookup is O(log n) either way.
- What random keys cost is insert locality and index footprint. A v4 value lands on a
  random leaf page and dirties scattered pages, writing more WAL and caching worse; a
  v7 value carries a millisecond timestamp in its first 48 bits and inserts at the right
  edge of the tree.
- UUIDv7 solves the insert side without a sequence, so `tynlo_app` still needs no
  `USAGE` grant on one (`docs/design.md` §3, §6, ADR-4).
- The future `clicks` table uses `bigint identity` —
  `bigint GENERATED ALWAYS AS IDENTITY` — because it is written once per visit, which is
  exactly where 8 bytes instead of 16 per row and per foreign key stop being irrelevant.
- `SELECT uuidv7();` must be verified on the server before the migration is written,
  because `uuidv7()` is a PostgreSQL 18 function; if the target server lacks it, the
  value is generated in Go and inserted explicitly, never falling back to v4.

**L30 — schema artifacts live under db/ (verbatim + decision).**
> esa carpeta deploy no me gusta el nombre no seria mejor como scripts

> creo que es mejor lo que señalaste de la carpeta db/ y dentro todo lo demas

`deploy/` was rejected as a name because it suggests a deployment pipeline, which is not
what the directory holds.
`scripts/` was the user's proposal and was adopted briefly; `db/` superseded it so that
everything defining the schema has one home.
The final structure is `db/initdb/01_roles.sql` and
`db/migrations/<version>_<name>.up.sql` plus its `.down.sql`, replacing the
`deploy/initdb/01_roles.sql` of L28.
The compose mount is `./db/initdb:/docker-entrypoint-initdb.d:ro`, read-only because the
script creates roles.
`scripts/` does not exist in the tree and is reserved for operations tooling that a
human runs by hand.

**L31 — closing the last gaps before T2 (decision).** Five corrections found by review just
before implementation, none of them a user request:

- `Location` on `201` pointed at `/api/v1/links/<code>`, a route the MVP never registers, so
  a client following the header got a `404`. It now carries the absolute short URL,
  `<TYNLO_BASE_URL>/<code>`, and the example shows `http://localhost:8080/aB3xK9z`
  (`docs/design.md` §4, `docs/system-design.md` §4 step 7).
- The host is deferred to configuration rather than decided in code, which answers the
  fourth open question: `TYNLO_BASE_URL` is `http://localhost:8080` in development and in
  `.env.example`, and the real domain is chosen at deploy time (`docs/design.md` §9).
- Every log record carries `record` with exactly one of `access`, `event` or `error`, so a
  collector groups the three without inferring the kind from the level, which gets it wrong:
  a `404` error record is `debug` and an access record is `info` (`docs/design.md` §6, S7).
- The acceptance double is a map keyed by `code` whose `Save` returns the adapter's conflict
  sentinel and whose `FailNextSaves(n)` forces `n` collisions; without that knob the
  `ON CONFLICT` retry and its exhaustion could not be proven without a database
  (`docs/design.md` §7, S11).
- `TYNLO_DRAIN_PERIOD` defaults to `15s`, longer than the load balancer's health-check
  interval and its removal timeout, the pair that decides whether a deploy cuts requests
  (`docs/design.md` §6, S10).

**L32 — consistency audit and sixteen corrections (decision).** A full read of
`docs/design.md`, `docs/system-design.md` and this document found sixteen contradictions,
each corrected where it lives; the Log stays append-only, so every entry above stands as
history. One line each, in the order they were found:

- The non-integer TTL reason is gone: `ExpiresInSeconds *int` fails binding, so a value
  that is not an integer answers `400 invalid_json` and `422 invalid_expiry` covers only
  out-of-range values (`docs/design.md` §4, ADR-17, `docs/system-design.md` §4, S9, T9).
- The `error` record has a writer for transport-level failures: `api` for a failure inside a
  handler, `platform/server` for `Recovery`, `NoRoute`, `MethodNotAllowed` and `/readyz`,
  and a panic writes that record with the cause rather than a fourth kind
  (`docs/design.md` §4 and §6, `docs/system-design.md` §4 and §7, S7, mechanics).
- The pool arithmetic now matches its own inequality: `pool_max_conns=10` against
  `max_connections=100` supports nine instances with ten connections of headroom for
  migrations and an operator, and a tenth instance is a capacity decision (`docs/design.md`
  §6).
- The compose service sets `POSTGRES_DB=postgres` and `POSTGRES_USER=postgres`, so the
  container creates no `tynlo` of its own and `db/initdb/01_roles.sql` is the only thing
  that creates both databases, owned by `tynlo_owner` (`docs/design.md` §6, ADR-20, T2,
  mechanics).
- No clock boundary exists in the MVP, because every decision-time value comes from Postgres
  (ADR-17), so `domain/boundaries.go`, the §2 tree, the `CreateLink` struct, the §3 and §6
  Time paragraphs, §7, ADR-18's cost list and T7 no longer carry `Clock` or `shared/clock`.
- L28's `gen_random_uuid()` bullet is superseded by L29's `uuidv7()`: `id` is filled by
  `uuidv7()`, and no v4 value is ever generated (`docs/design.md` §3, ADR-4, S5).
- The success envelope example carries `http://localhost:8080/aB3xK9z`, matching the
  `TYNLO_BASE_URL` rule of §4 and the §9 decision, not a host configuration forbids
  (`docs/design.md` §4).
- Acceptance never observes storage through the production path: its "no code consumed" and
  "no row created" assertions read the double's own counters, which is why the double
  exposes them (`docs/design.md` §7, S11).
- Rule 4's directory test is scoped to the inside of a context, matching S2, so
  `internal/app`, `internal/shared` and `internal/migrations` stay legal (`docs/design.md`
  §2).
- ADR-13's two revision paragraphs now say that `domain/`, `data/` and `api/` always exist
  and that rule 4 governs any further transport directory, instead of claiming an invariant
  about three fixed directories (`docs/design.md` §8).
- Rule 7 forbids two edges, not three, and the guard's one allowed edge is `domain` →
  `domain/valueobject`; the reverse is forbidden by rule 1, since `valueobject` imports
  stdlib only (`docs/design.md` §2 and §7, S11, mechanics).
- Route patterns use Gin syntax everywhere they are named — `GET /:code` and
  `POST /api/v1/links` — and `{code}` survives only in the earlier Log entries, which stay
  as written (`docs/design.md` §1, §2, §4, §6, §8, §9, S4, S6, S7).
- The test database comes from `db/initdb/01_roles.sql` and `make db-reset-test` recreates
  it, so L24's "created by `make test-integration`" is superseded (mechanics, S11).
- `control_character` is a reason of its own, distinct from `whitespace`, in the catalog,
  the `url` field rules, the §6 URL validation and S9 (`docs/design.md` §4 and §6).
- The reserved-code guarantee has one owner per claim: the acceptance pillar asserts that no
  reserved word is handed out in practice, and both S8 and S11 say the derivation needs no
  drift guard because the list is derived, while T7 keeps pointing at acceptance
  (`docs/design.md` §7, S8, S11, T7).
- The §2 pointer names files instead of an editor document:
  `docs/diagrams/tynlo-system.svg` for the system view and
  `docs/diagrams/tynlo-context.svg` for the context, each with its `.dot` and `.mmd` sources
  (`docs/design.md` §2).

**L33 — internal/app is three files, and the tree says so (verbatim + decision).**
> bueno quiero que analices porque en esa carpeta app solo esta el archivo routes y si se puede mejor ubicar en otro directorio

The package holds three files: `app.go`, which constructs the tree, `routes.go`, which
declares the route table, and `reserved.go`, which derives the reserved codes from that
table.
The table cannot move to `platform/server`, because pairing a pattern with a handler
would make `platform` import `links/api` and the import matrix forbids that edge.
It cannot move to `cmd/api`, which is `package main` and unimportable, while
`tests/acceptance/` composes the same tree through `internal/app` (ADR-18).
It does not belong to a context, because the binary has one set of routes and `links` is
only one of the contexts that may exist.
The composition root is the only place that sees the patterns and the handlers of every
context together (`docs/design.md` §2 and §6).

**L34 — error capture and its guarantees (verbatim + decision).**
> perfecto veo que falta algo fundamental en la aplicacion y es la captura de errores de la app no veo un manejo de los errores algo que capture todo lo errores como podemos hacer esto?

Five guarantees, each with its mechanism and its enforcer, in a new §6 subsection,
`Error capture`: no error is discarded, by checking and wrapping every returned error with
`%w` and context and treating `_ =` on an error-returning call as a defect, enforced by
`errcheck` inside `make check`; an unknown error has a destination, through the mandatory
`default` branch of the sentinel mapping in `links/api/problem_handler.go`, which answers
`500 internal_error` with a generic `detail` and logs the cause chain at `error`, proven by
an e2e case that provokes a failure outside the catalog; a panic inside a request is
contained by `Recovery`, which answers `500` with a problem document and one `error` record
carrying the cause; a panic outside a request is contained by a `defer recover` at the entry
of every goroutine the service starts; and a boot or shutdown failure is reported, because
`main` prints every problem to stderr and exits `1` before serving and a cleanup failure is
logged at `error` without changing the exit code of the primary failure. The prose names the
swallowing sites the rule catches — `defer tx.Rollback(ctx)`, `defer pool.Close()`,
`json.NewEncoder(w).Encode(...)`, `http.Server.Shutdown(ctx)`, `resp.Body.Close()` — and
fixes two rules: one wrap per layer with the operation named, never the same message twice,
and `errors.Is`/`errors.As` as the only inspection, never a comparison of error strings.

`make check` gains its third check: `go vet ./...`, `go tool errcheck ./...` and the
dependency-graph grep, in §7 and in the mechanics. `errcheck` is a tool dependency of the
module through Go's `tool` directive — `go get -tool github.com/kisielk/errcheck` records it
in `go.mod` — so it runs as `go tool errcheck ./...` with no separate `go install` step in
CI and no `tools.go` file. The limit is recorded beside it: it sees an error returned to a
caller that ignores it, never one a function swallows internally, which is why the rule
exists beside the tool.

Rejected: a `c.Errors` Gin channel, which would be a second path building the same response
and the two would diverge; and a central error middleware that renders responses, which
duplicates `problem_handler.go` without adding a guarantee (ADR-21).

The goroutine rule lands before the first goroutine exists: the MVP starts none, so no code
enforces it yet, and it is applied at that goroutine's entry when one appears.

**L35 — validation in the domain, structure in the schema (verbatim + decision).**
> es que me parece que tener eso en la base de datos va tender a hacerla muy estatica no te parece y dificil de cambiar y si hay que hacer algun ajuste tocaria modificar la tabla cuando ya tenda demasiados datos y practicamente estamos poniendo logica de negocio o de aplicacion o validaciones que deberian estan en codigo y en el negocio no te parece que esto esconde logica

Only `links_code_format` survives, because an unservable code is unreachable data rather
than policy.
`destination_url` length and shape move wholly to `domain/valueobject`.
`expires_at > created_at` is unenforceable through the API and therefore not in the schema.
A constraint violation at runtime is a `500` defect, not a `422`.
`NOT VALID` + `VALIDATE CONSTRAINT` was the rejected mitigation for the constraint-changing
cost.

The schema keeps `NOT NULL`, `UNIQUE (code)` and the one `CHECK`; the 2048-byte limit, the
scheme list and the TTL bounds live in `internal/links/domain/valueobject/destination_url.go`
and in `create_link`, where rewording one is a code change with tests rather than a
migration on a populated table (`docs/design.md` §3, ADR-22). S5 now names the single
`CHECK`, T5 states that `0001` creates it and none of the three removed ones, and T6 gives
`DestinationURL` the only definition of the byte limit and the scheme list.

**L36 — no validation in the schema at all (verbatim + decision).**
> tampoco el formato eso sigue siendo validaciones y logica de negocio que deberia estar en codigo en los value objects

`links_code_format` goes, and with it the last `CHECK`.
The table keeps only `id`, the `NOT NULL`s and `UNIQUE (code)`.
The seven-character base62 format moved entirely to `ShortCode`, the only constructor of
that value, so no code reaches the table unvalidated.
A row written outside the application is a code that no route can serve, and the failure
mode is a one-segment `404`, not a crash.
ADR-22's body was corrected in place rather than superseded, because it was one turn old.

§3 shows `UNIQUE (code)` and no other constraint, §6 keeps its constraint-violation rule for
`23505` alone and calls a `23514` evidence of an added check, and S5 and T5 now say that
`0001` creates the structure and no `CHECK` (`docs/design.md` §3, ADR-22).

**L37 — the error handler is an adapter, not a call every handler remembers (verbatim + decision).**
> bueno y como quedo lo del manejo de errores dentro de toda la aplicacion? no hay como una especie de excepcion handler centralizado?

`Handler = func(*gin.Context) error`.
`Problems.Wrap` renders the document and the record.
The `c.Writer.Written()` edge logs and aborts instead of rendering.
The route table stores `api.Handler`.
Panics stay the only exception mechanism, for real panics only.

**L38 — fifteen coherence corrections (decision).** A second full read of `docs/design.md`,
`docs/system-design.md` and this document found fifteen contradictions, each corrected where
it lives; the Log stays append-only, so every entry above stands as history. One line per
correction, in the order they were found:

- The e2e pillar's row creation is qualified where it is used as a warrant: every row a
  create-path assertion reads is created through the API, the expired and inactive rows the
  redirect tests need are written directly, and that is why the redirect path is the one
  that reads a row it did not create (`docs/design.md` §3 and ADR-22,
  `docs/system-design.md` §6).
- Decided: the route table stores `gin.HandlerFunc` values and the three base routes are
  rows of it like any other, with their handlers supplied by `platform/server`; `app.go`
  wraps each `api.Handler` with `Problems.Wrap` and takes the base handlers directly, so
  `routes.go` holds no status code and the reserved derivation sees `livez`, `readyz` and
  `healthz` because they are patterns of the table (`docs/design.md` §2 and §5, S8, T11,
  mechanics).
- `data/` logs nothing: the use case logs the business event, `api` the error record and
  `platform/server` the access record, and the adapters were removed from the sentence that
  claimed they log (`docs/design.md` §6).
- Decided: `BaseURL` moves to the `api` handler, because the short URL had no owner and the
  use case's field had no consumer. `internal/app` builds it from `TYNLO_BASE_URL`, the
  handler composes `<base>/<code>` for `short_url` and `Location`, the use case loses its
  `baseURL` field, `CreateLinkOutput` keeps code, destination, created and expiry, and a URL
  built from configuration is transport presentation rather than policy (`docs/design.md`
  §5, T9).
- `/healthz` joins the owner lists of the `error` record beside `/readyz`, in all five
  enumerations, because its `503` is a problem document built in place
  (`docs/design.md` §4 and §6, `docs/system-design.md` §7, S7, mechanics).
- The `type` URI segment is the error `code` with `_` replaced by `-`, which is why
  `invalid_url` becomes `invalid-url` while the body keeps `code: "invalid_url"`, instead of
  a claim of kebab-case (`docs/design.md` §4, S7).
- The migrations tree comment lists six subcommands, adding `version` to
  up/down/status/validate/force and matching §6, the mechanics and the diagram
  (`docs/design.md` §2).
- `405` is filed under `platform/server` alone, because a wrong-method request never reaches
  a handler; `api` keeps `400` and `422` at `info` (S7).
- S3 says "at most 5 attempts", matching the five colliding candidates the design describes,
  instead of "5 retries" (S3).
- T2 ignores only `.env` and commits `.env.example`, which carries both connection URLs
  (T2).
- The cross-cutting rule is scoped: a framework-facing concern gets `internal/platform/` and
  a reusable implementation with no domain knowledge gets `internal/shared/`, where
  `problem` and `idgen` live (`docs/design.md` §2, S2).
- `shared/problem` knows no domain type and no domain sentinel, which is what the sentence
  meant; the package owns `problem.ErrInvalidJSON` for the binding and nothing of the domain
  (`docs/design.md` §4).
- Rule 1's ban covers what leaves the `domain/` subtree rather than every module path, so
  the allowed `domain` → `domain/valueobject` edge no longer contradicts it
  (`docs/design.md` §2, S2).
- The `api/` subtree lists `problem_handler.go`, the file four sections already name as the
  home of the sentinel mapping (`docs/design.md` §2).
- T7 points at §3's "Time is a database fact" bullet and at §6 for the absence of a clock
  boundary, not at rule 2, which is about inbound and outbound boundaries (T7).

**L39 — the task list is redefined (decision).** The old table had accreted patches across
thirty-eight log entries, so it no longer described the design it points at: one row
bundled a whole migration tool, another three packages, and five requirements of the design
had no task at all — the e2e pillar itself, the acceptance double's collision seam, the
out-of-catalog case that proves the `default` branch answers `500`, the content of the
committed `.env.example`, and `platform/logging`'s request-id vocabulary. Every row is
replaced, not amended: eighteen tasks in dependency order, each with one owner, a `Specs`
column mapped to the sections that own the behaviour, and a `Depends on` column so two
writers can tell whether their surfaces are disjoint before either starts. T1 and T2 stay
`done` — the design document and this feature document, and `docs/system-design.md` with
its diagrams — and every other row is `pending`, because none of its commands has been
observed.

**L40 — e2e fabricates nothing; routes live in routes.go and the words come from Gin (verbatim + decision).**
> en los e2e no se debe crear ningun registro en la base de datos directamente a menos que decidamos tener alguna especie de seed inital para los datos que necesiten las pruebas, porque dice que rutas en la tabla no entiendo porque las rutas deben estar en una tabla?

> cuales palabras no entiendo de que hablas, las rutas deben ir en el archivo routes que se usa del framework Gin donde mas van a ir?

e2e never inserts a row; it only truncates `links` between tests with the owner credential,
and every row an assertion reads about creation was created by the API under test.
A state the product cannot produce is not tested there: the expiry branch is proven in
`link_test.go` against the aggregate and in `tests/acceptance/`, whose in-memory repository
can hold an expired link, and the inactive branch waits for the deactivate task, because no
endpoint can set `is_active = false`.
A future fixture is a versioned seed under `db/seed/` applied by the harness, never a stray
insert in a test.
Routes are registered in `internal/app/routes.go` with Gin and nowhere else.
`internal/app/reserved.go` derives the forbidden words from `engine.Routes()`, keeping the
literal path segments and skipping any segment that starts with `:`, plus `metrics` and
`favicon`, and passes them into `idgen.New`.

**L41 — test data belongs to the tests (verbatim + decision).**
> los test crear sus propios datos durante la ejecucion de las pruebas y al finalizar limpian la base de datos nunca un test depende de otro, si necesita datos fake busca de que forma se debe hacer eso, o usar alguna estrategias para que se uso para esto pero no con un seed en db ahi seria si queremos crear datos iniciales en la base de datos de prod y si queremos replicar eso para los test pues debe ir en los test o cuando se levante el docker de pruebas

Four rules, and they replace the answer the previous round gave:

1. Every test creates the data it needs and cleans up after itself, so no test depends on
   another, on their order, or on state a previous one left. Cleanup runs per test in
   `t.Cleanup`, not only at the end of the run, so a failing test leaves nothing behind
   either.
2. Rows for a creation path always come from the API under test.
3. A state the API cannot produce — an expired link is the only one — is fake data inside
   `tests/e2e/`: an explicit fixture helper in the pillar's own package, inserting exactly
   the row that test needs with the owner connection, and the per-test cleanup removes it.
   Not a shared seed file, not a `db/` artifact, not something the compose service loads.
4. `db/` carries nothing for tests. Initial data in production would be a separate decision
   with its own artifact; replicating it for tests means copying it beside the tests or
   loading it from the test container's own startup, never pointing a test at the
   production seed.

`db/seed/` is dropped as the answer for data a test needs.
The fixture lives in `tests/e2e/fixtures_test.go`.
Cleanup runs in `t.Cleanup`, per test.
`is_active = false` stays untested everywhere until the deactivate task adds the endpoint,
and the case with it.

**L42 — test data: Object Mother over a builder (verbatim + decision).**
> recuerda que las pruebas deben usar buenas practicas como object mother en combinacion con otros principios tambien ya que object mother suele repetir tambien bastente codigo investiga como mejorar esto?

The pattern is Object Mother as a thin façade over a Test Data Builder: the mother is the
named entry point (`aLink()`) and the builder carries one default per field and one override
per test, so a test names only the field it asserts.
A mother alone is combinatorial: one method per variant multiplies with the fields, so four
independent fields already mean fourteen methods differing in one line.
The six principles: irrelevant values, so only the asserted field is overridden; a plain
table of `input → reason code` for a pure rule such as an invalid value object, with no
builder at all; custom assertions, one helper per shape, for the problem documents and the
success envelope; `t.Helper()` in every helper, so a failure points at the test's line; a
builder per test, because a shared one is hidden mutable state and an order dependency; and
the builder through the real constructors.
Where each builder lives: `internal/links/domain/*_test.go` for the domain builders;
`tests/acceptance/` for the `Link` builder that seeds the in-memory repository;
`tests/e2e/` for the JSON payload builder of the create request
(`aCreateRequest().withDestination(...).build()`) and for the single fixture helper of the
expired row, which are not interchangeable.
Builders are not shared across pillars: a common fixtures package is the `tests/support/`
package this design deliberately does not have, and the small duplication is cheaper than
that coupling.
A builder passes through the real constructors — `NewDestinationURL`, `NewShortCode`,
`NewLink` — because one that fills the struct directly proves a state production cannot
create; for `Link`, whose fields are unexported, that is forced by the language.

**L43 — the env template is example.env (decision).** The harness safety policy blocks writing
any `.env*` path, so the committed template is `example.env`: a new checkout copies it to
`.env`, which stays gitignored, and the name without the leading dot is the one tooling that
refuses dotenv paths can still maintain. T3 also gained `tests/{e2e,acceptance}/doc.go`, one
package file per pillar, so `make test` is green at the skeleton before either pillar has a
test.

**L44 — the config parser gets a colocated test (decision).** §7 and ADR-12 previously said
`internal/platform/config` had no test of its own, because only the boot path exercises it.
It has one now: a single colocated table-driven `config_test.go`, because no pillar reads
those variables back — e2e hands the server process its environment and never reads a
default, a missing required variable or a malformed base URL back, and acceptance opens no
environment at all — so a silent mis-parse would surface only as a boot failure in an
environment nobody tested, an image built from a chart the repository never sees. The
colocated exception list grows from "domain types and value objects" to three: the domain
types, the value objects and the configuration parser. The reversal is recorded in §7, in
ADR-12's revision paragraph and in S11.

**L45 — release 0.1.0 and the sweep it forced (decision).** The release pass found a real
defect and a set of stale statements, so it fixes them rather than shipping around them. The
serving binary required `TYNLO_MIGRATE_DATABASE_URL` at boot, because `config.Load` read
both connection strings — the opposite of ADR-20, which says the serving process must never
receive the owner credential. The e2e harness had worked around it by handing the spawned
process an unroutable placeholder; `Load` no longer reads or requires the variable, which
belongs to `MigrateDatabaseURL` alone, the `Config` field that existed only to carry it is
gone, the harness's placeholder is deleted, and `config_test.go` pins that `Load` succeeds
without the variable and never looks it up. `README.md` is written for the reader who
clones the repository rather than for the writer who built it, and `CHANGELOG.md` gains
`[0.1.0] - 2026-12-10` above an empty `[Unreleased]`. Three corrections in `docs/design.md`:
rule 9 of §2 states the composition root's real shape — `New(ctx, cfg, opts) (*App, error)`
with `Engine()`, `Server()` and `Shutdown()` — instead of an earlier
`(*gin.Engine, shutdown, error)` signature (ADR-18's statement of it is corrected with it);
§7's "two pillars plus exceptions" framing is replaced by the truth that the two black-box
pillars cover behaviour end to end and every package that holds logic keeps a colocated
test, with the domain still getting one file per type and the cost list untouched; and the
task table carries the sequencing lesson above so no future project repeats it.
