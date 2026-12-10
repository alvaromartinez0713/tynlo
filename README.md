# tynlo

A URL shortener: it mints a seven-character code for a destination and resolves that code
with a redirect, built in Go with Gin and PostgreSQL 18.

## What it does

| Method | Path | Response |
| --- | --- | --- |
| `POST` | `/api/v1/links` | `201 Created` — the short link, in the `data` envelope of §4 |
| `GET` | `/:code` | `302 Found` — `Location` set to the stored destination |

Three health routes sit beside them: `GET /livez` (the process is alive), `GET /readyz`
(ready for traffic: one database ping) and `GET /healthz` (the database is reachable, for a
human or a script). None of them is prefixed, and all three answer the same two shapes as
every other route, so a client needs one parser.

## Architecture

The code is cut by bounded context, not by technical layer: `internal/links` holds
`domain/` (the model, its value objects, the boundaries it declares inward, one file per use
case), `data/` (the pgx implementation of those boundaries) and `api/` (the Gin handlers and
their wire types in `api/dto/`). `internal/platform/` holds the framework-facing packages —
config, logging, server, postgres — and `internal/shared/` the small reusable ones (the
RFC 9457 encoder, the code generator). `internal/app` is the single composition root: it
builds the tree and registers every route, and `tests/acceptance` composes that same root
with one collaborator replaced. Two binaries: `cmd/api` serves, `cmd/migrate` changes the
schema and never runs on the service's boot path. `docs/design.md` is the authoritative
design, and `docs/diagrams/tynlo-system.svg` its system view.

## Quick start

Needs Docker, Go 1.26 and `psql` for the database targets.

```sh
docker compose up -d      # PostgreSQL 18; creates the two roles and the two databases
cp example.env .env       # the local values; .env is gitignored
make migrate              # apply db/migrations as tynlo_owner
make run                  # serve on :8080 as tynlo_app
```

Then, from another terminal, create a link:

```sh
curl -i -X POST http://localhost:8080/api/v1/links \
  -H 'Content-Type: application/json' \
  -d '{"url":"https://example.com/a/very/long/path?a=1","expires_in_seconds":86400}'
```

```text
HTTP/1.1 201 Created
Content-Type: application/json; charset=utf-8
Location: http://localhost:8080/Dsn2CIa
X-Request-Id: 01a2612a-233b-7686-b656-175531a1c800

{"data":{"code":"Dsn2CIa","short_url":"http://localhost:8080/Dsn2CIa","destination_url":"https://example.com/a/very/long/path?a=1","created_at":"2026-12-10T13:14:41.213298-05:00","expires_at":"2026-12-11T13:14:41.213298-05:00"}}
```

Follow the code it printed:

```sh
curl -i http://localhost:8080/Dsn2CIa
```

```text
HTTP/1.1 302 Found
Location: https://example.com/a/very/long/path?a=1
X-Request-Id: 01a2612a-2de9-74af-9239-616f974f25d0
Content-Length: 0
```

Ask for a code nobody issued:

```sh
curl -i http://localhost:8080/nosuchcode
```

```text
HTTP/1.1 404 Not Found
Content-Type: application/problem+json
X-Request-Id: 01a2612a-2df4-7389-a141-a0238aa12899

{"type":"https://tynlo.link/problems/not-found","title":"Not Found","status":404,"detail":"no short link exists for this code","instance":"/nosuchcode","code":"not_found"}
```

The `code`, the timestamps and the request id differ on every run; everything else — the
status, the headers, the members and their types, the problem `code` — does not. The
timestamps are the database's, rendered with its session's zone offset. `make migrate` needs
the owner credential from `.env`; nothing else in the walkthrough does.

## API

Two shapes, both standard. Errors are RFC 9457 problem details; every non-empty success body
is one object with the resource under `data`.

### `POST /api/v1/links`

```json
{ "url": "https://example.com/a/very/long/path?a=1", "expires_in_seconds": 86400 }
```

| Field | Type | Required | Rules |
| --- | --- | --- | --- |
| `url` | string | yes | absolute `http`/`https`, non-empty host, no credentials, at most 2048 bytes, no internal whitespace, no control character, host different from the `TYNLO_BASE_URL` host |
| `expires_in_seconds` | integer | no | 60 to 315,360,000 seconds; absent or `null` means no expiry |

`expires_in_seconds` is a duration, never a timestamp: the `INSERT` turns it into
`now() + make_interval(secs => $n)` from the database clock and returns the absolute value
in the response, so a client with a skewed clock can create neither an already-expired link
nor one that lasts forty years.

```text
HTTP/1.1 201 Created
Location: http://localhost:8080/Dsn2CIa

{"data":{"code":"Dsn2CIa","short_url":"http://localhost:8080/Dsn2CIa","destination_url":"https://example.com/a/very/long/path?a=1","created_at":"2026-12-10T13:14:41.213298-05:00","expires_at":"2026-12-11T13:14:41.213298-05:00"}}
```

| Status | `code` | When |
| --- | --- | --- |
| 400 | `invalid_json` | body is not a JSON object, unknown fields, `url` missing, or `expires_in_seconds` not an integer; no `errors` array |
| 422 | `invalid_url` | URL fails validation; `reason` names the first rule and `errors` carries one entry per violated rule |
| 422 | `invalid_expiry` | `expires_in_seconds` is present and outside 60…315,360,000; `reason` names the rule, `ttl_too_short` or `ttl_too_long`, and `errors` carries the entry |
| 500 | `code_generation_exhausted` | five colliding candidates in a row |
| 500 | `internal_error` | anything else; a generic `detail` that names nothing internal |

`reason` values: `missing_scheme`, `unsupported_scheme`, `missing_host`,
`credentials_in_url`, `self_reference`, `too_long`, `whitespace`, `control_character`,
`ttl_too_short`, `ttl_too_long`.

### `GET /:code`

```sh
curl -i http://localhost:8080/Dsn2CIa
```

```text
HTTP/1.1 302 Found
Location: https://example.com/a/very/long/path?a=1
```

| Status | Body | When |
| --- | --- | --- |
| 302 | empty, `Location: <destination_url>` | link exists, active, not expired |
| 404 | problem+json, `code: "not_found"` | unknown code, inactive link, or expired link |
| 500 | problem+json, `code: "internal_error"` | the lookup itself failed; never a `404`, because a database outage must not look like an unknown code |

Codes are case-sensitive: `/aB3xK9z` and `/ab3xK9z` are different links.

### Problem documents

Every failure answers `Content-Type: application/problem+json` with the RFC 9457 members —
`type` (built from the code: `https://tynlo.link/problems/not-found`), `title`, `status`,
`detail`, `instance` — plus the extension members this API adds: `code`, the stable
machine-readable discriminator clients branch on, and `reason`, the finer cause of a
validation failure. A request that can fail in more than one way at once carries `errors`: an
array of `{pointer, code, detail}`, one entry per violated rule, pointing at `/url` or
`/expires_in_seconds`. `title` and `detail` may be reworded without notice; `code` may not.

```json
{
  "type": "https://tynlo.link/problems/invalid-url",
  "title": "Invalid destination URL",
  "status": 422,
  "detail": "destination must be an absolute http or https URL",
  "instance": "/api/v1/links",
  "code": "invalid_url",
  "reason": "missing_scheme",
  "errors": [
    {
      "pointer": "/url",
      "code": "missing_scheme",
      "detail": "destination must start with http:// or https://"
    }
  ]
}
```

`X-Request-ID` is on every response, success or failure, and is the one place the id
appears: not in the body, not inside the problem object. A client quotes it in a report and
a search on the logs starts from it.

Two contract gaps Gin leaves by default are filled once, in the same shape:

| Case | Status | `code` | When |
| --- | --- | --- | --- |
| `NoRoute` | 404 | `not_found` | no registered route matches the path |
| `HandleMethodNotAllowed` | 405 | `method_not_allowed` | the path exists, the method does not |

## Testing

Two black-box pillars prove behaviour end to end, and every package that holds logic keeps
a colocated test beside it.

| Pillar | Location | Needs | Proves |
| --- | --- | --- | --- |
| Acceptance | `tests/acceptance/` | nothing: no Docker, no database, no environment | the business stories, against the tree production composes through `internal/app` with an in-memory repository in place of the pgx adapter: shorten then follow, a rejected request consuming no code, an unknown code indistinguishable from a never-created one, the retry that ends in `code_generation_exhausted` |
| End-to-end | `tests/e2e/` | Docker, a running PostgreSQL, `TYNLO_TEST_DATABASE_URL` and `TYNLO_DATABASE_URL` | every contract of §4 against the real binary and the real database: exact status, headers, `Content-Type`, body, `code`/`reason`, and the stored row — including the expired `404`, written by the pillar's own fixture helper and removed by that test's cleanup |

```sh
make test                 # every test that needs no database
```

```sh
set -a; . ./.env; set +a
make test-integration     # the whole suite, database included
```

`make test-integration` starts the compose service, waits for it and runs `go test ./...`.
It fails with `TYNLO_TEST_DATABASE_URL is required` when that variable is unset rather than
letting the e2e pillar skip and the target report success, because a skipped pillar that
exits 0 is invisible. Invoked directly, `go test ./...` still skips `tests/e2e/` and names
the variable.

The test database needs the schema once — point the migration tool at it, not at `tynlo`,
because the e2e pillar serves and cleans only that database:

```sh
TYNLO_MIGRATE_DATABASE_URL='postgres://tynlo_owner:tynlo_owner@localhost:5432/tynlo_test?sslmode=disable' \
  go run ./cmd/migrate up
```

`make db-reset-test` drops and recreates `tynlo_test` when a run needs a clean schema; run
the command above again afterwards to put the schema back.

## Make targets

| Target | What it does |
| --- | --- |
| `build` | build the API binary into `bin/tynlo` |
| `run` | serve the API against the local database |
| `test` | run every test that needs no database |
| `test-integration` | run every test against the compose database; requires `TYNLO_TEST_DATABASE_URL` |
| `vet` | run `go vet ./...` |
| `fmt` | run `go fmt ./...` |
| `tidy` | keep `go.mod` and `go.sum` in sync with the code |
| `clean` | remove the build artifacts |
| `check` | `go vet`, `go tool errcheck` and the dependency-graph guard |
| `db-up` | start the compose database |
| `db-down` | stop the compose database |
| `db-shell` | open `psql` as `tynlo_owner` |
| `db-shell-app` | open `psql` as `tynlo_app`, to feel the limits |
| `db-check` | assert what the serving role can and cannot do |
| `db-reset-test` | drop and recreate `tynlo_test` as the owner |
| `migrate` | apply every pending migration |
| `migrate-down` | reverse migrations; pass `YES=1` to add `--yes` to the printed plan |
| `migrate-status` | print applied and pending versions, marking a dirty one |
| `migrate-validate` | verify the checksum of every applied migration |
| `migrate-force` | mark `V=<version>` applied and clean after a manual repair |

The targets that need the local credentials load `.env` with
`set -a; . ./.env; set +a`; nothing else knows where variables come from.

## Configuration

| Variable | Read by | Required | Default |
| --- | --- | --- | --- |
| `TYNLO_DATABASE_URL` | `cmd/api`, every replica | yes | — |
| `TYNLO_MIGRATE_DATABASE_URL` | `cmd/migrate` only | yes, for `cmd/migrate` | — |
| `TYNLO_TEST_DATABASE_URL` | the `tests/e2e` harness and `make test-integration` | yes, for the e2e pillar | — |
| `TYNLO_BASE_URL` | `cmd/api` — the base of every short URL | yes | — |
| `TYNLO_HTTP_ADDR` | `cmd/api` | no | `:8080` |
| `TYNLO_LOG_LEVEL` | `cmd/api` | no | `info` |
| `TYNLO_POOL_MAX_CONNS` | `cmd/api` | no | `10` |
| `TYNLO_DRAIN_PERIOD` | `cmd/api` | no | `15s` |

The configuration fails fast and lists every problem at once, one per line, then exits `1`
before anything binds a port. The serving binary never reads the owner credential, and the
migration tool never reads the serving one: `config.Load` validates only what `cmd/api`
uses, so an environment without `TYNLO_MIGRATE_DATABASE_URL` serves normally. The base URL
is parsed to a URL, because the create handler composes `short_url` and `Location` from it.

`TYNLO_POOL_MAX_CONNS` and `TYNLO_DRAIN_PERIOD` are deployment parameters: the fleet must
satisfy `instances × pool_max_conns < max_connections`, and the drain period must exceed the
load balancer's own check interval and removal timeout.

## Database

Two roles, split along the concern, so one leaked credential cannot rewrite the schema:

| Role | Used by | May |
| --- | --- | --- |
| `tynlo_owner` | `cmd/migrate` and an operator's `psql` | create, alter and drop objects; issue grants |
| `tynlo_app` | `cmd/api` and every replica | `CONNECT`, `USAGE` on the schema, and `SELECT`, `INSERT`, `UPDATE` on `links` — no `DELETE`, no `TRUNCATE`, no DDL |

**Migrations are a command, never a boot step.** `make migrate` or an init job runs them
before the new instances start; N replicas starting together would race on the schema and
the unlucky ones would boot-loop. The tool opens one connection, takes an advisory lock,
records a checksum per applied file, and treats a file that declares
`-- tynlo:no-transaction` as `dirty` until it completes. `down` is available in every
environment, production included: it prints the tables and columns it drops and requires
`--yes`, and it reverses the schema only — recovering rows is `pg_restore` of a backup.

The roles and the databases are bootstrap, not a migration: the Postgres container runs
`db/initdb/01_roles.sql` on first start, because creating a role needs `CREATEROLE` and a
migration run must not hold that right. `make db-check` asserts the boundary instead of
trusting it.

## Design decisions

The full record, with rejected alternatives and named costs, is in `docs/design.md` §8. The
ones a reader will question:

- **Random base62 codes, not a sequence** (ADR-2): a sequential code publishes volume and
  lets anyone walk the code space; a collision retry is the price.
- **UUIDv7 primary keys** (ADR-4): the hot path looks up by `code`, so a time-ordered key
  costs no read latency and inserts at the right edge of the index the way a sequence would.
- **One `404` for every non-resolvable code** (ADR-5): a distinct `410` for a deactivated
  link would confirm the code once existed, which is an enumeration oracle.
- **No `CHECK` constraints** (ADR-22): the schema holds identity — the key, `UNIQUE (code)`,
  `NOT NULL` — and every rule a product owner will reword lives in the domain, in one place,
  with tests. The application is the only writer of `links`.
- **A relative TTL, never a timestamp** (ADR-17): the database computes `expires_at` from
  `now()`, so a client's clock cannot create an expired link or a forty-year one.
- **RFC 9457 problem details** (ADR-15): one standard and one client parser, with `code` and
  `errors` as extension members rather than a forked body.
- **Black-box tests only** (ADR-12): behaviour is proven through the HTTP contract against
  the real stack, with a colocated file per package that holds logic for what HTTP cannot
  express.

## Roadmap

Post-MVP, and honestly labelled as not built — nothing here ships in 0.1.0:

- **Rate limiting first** (ADR-9): a public unauthenticated `POST` with no limit is an
  invitation to fill the table. The MVP is meant for local and staging only until it lands.
- **Click recording** (ADR-8, ADR-14): asynchronous, batch-inserted, never on the redirect's
  hot path. It is what makes the product worth anything.
- **Deactivate endpoint**: `is_active` is enforced on every lookup and set by nobody yet.
- **Authentication and ownership** (ADR-9): the other half of exposing the `POST` publicly.
- **Custom aliases**: `code` stays mutable for this reason (ADR-4); it needs no schema
  cascade.
- **`Idempotency-Key`** (ADR-16): a timed-out client that retries creates two links today,
  recorded as accepted behaviour rather than hidden.
- **Link listing and an `analytics/` bounded context** (§1, §2): stats read clicks, so they
  follow the click table.
- **A shared cache** (ADR-10): only when a measurement asks for one; it must be shared, not
  per-instance, or an `is_active` change is served stale.
- **QR codes and OpenTelemetry traces and metrics** (ADR-14): the tracing shape is reserved
  in the design, and no use case changes when it lands.
- **A license** — see below.

## License

No license file exists yet. Until the owner adds one, this code is unlicensed: all rights
reserved, and nobody may copy, modify or redistribute it. Do not read this repository as
granting a license it does not carry.
