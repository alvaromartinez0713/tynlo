# tynlo — design

URL shortener. Go 1.26 + Gin + PostgreSQL 18. Clean Architecture dependency rule carried
inside vertical slices: the repository is cut by bounded context, never by technical
layer at the top, and each context keeps its layers visible (§2, ADR-13).

Status: design approved, no code written. Decisions marked **(frozen)** must not change
without a new entry in `odd/tasks/tynlo.md` → `## Log`.

---

## 1. Scope

### In the MVP

| Slice (vertical path) | Route | Purpose |
| --- | --- | --- |
| `create_link` | `POST /api/v1/links` | Validate a destination URL, mint a code, persist the link |
| `resolve_link` | `GET /:code` | Look up an active link and reply `302` |

A slice is named after its use case and keeps that prefix in every directory it occupies,
so `create_link` names `internal/links/domain/usecase/create_link_uc.go`,
`internal/links/api/dto/create_link_dto.go` and
`internal/links/api/create_link_handler.go` (§2 rules 3 and 8, §5).

Plus the walking skeleton every service needs: config, the Postgres pool, the migration
tool, `GET /livez` and `GET /readyz` (plus `GET /healthz` for local use), structured
logging, request IDs, panic recovery. The migration tool is a second binary with its own
lifecycle and its own connection shape, and its `down` subcommand works in production
exactly as it does locally — behind `--yes` and a printed plan, never behind an environment
check (§6, ADR-19).

### Explicitly out of the MVP

Deactivate endpoint, stats/click recording, authentication and ownership, custom aliases,
link listing, cache layer, rate limiting, QR codes, OpenTelemetry traces and metrics
(ADR-14).

Two of those are **not** optional polish: a public `POST` with no rate limit and no
ownership is abusable the moment it is exposed (see ADR-9), and click recording is what
makes the product worth anything (see ADR-8).

---

## 2. Architecture

```
client ──▶ gin router ──▶ links/api ──▶ links/domain/usecase ──▶ boundary
                          (handlers)    (use case)              (declared inward)
                                                  │             │
                                                  │             └──▶ links/data ──▶ postgres
                                                  └──▶ links/domain (Link ← valueobject)
```

The architecture is drawn in the repository: `docs/diagrams/tynlo-system.svg` for the system
view and `docs/diagrams/tynlo-context.svg` for the context, each with its `.dot` and `.mmd`
sources. The rules that make it Clean Architecture rather than a folder convention:

1. **The domain knows nothing.** Nothing under `internal/links/domain/` imports a
   third-party package, and nothing there imports a module path outside that subtree: no
   Gin, no pgx, no `config`, no logging. `domain/valueobject` imports only the standard
   library, `domain` may import `domain/valueobject`, and `domain/usecase` may import
   both. That covers the use cases and the `Input`/`Output` types they declare.
2. **Outbound boundaries are declared inward by the consumer (Dependency Inversion).**
   `internal/links/domain/boundaries.go` declares `LinkRepository` and `CodeGenerator`.
   `internal/links/data` and `shared/idgen` implement them, and `domain` imports none of
   its implementers. No boundary is declared "for" an adapter.
3. **One use case, one file per layer.** A use case is one file in `domain/usecase/`
   (`create_link_uc.go`), its wire types are `api/dto/create_link_dto.go` and the
   controller is `api/create_link_handler.go`. The use case's `Input` and `Output` types
   are declared in its own file in `domain/usecase/`; the handler translates the transport
   DTO into `Input` and the `Output` into the response type. If the use case took the
   transport DTO as its input, `domain` would import JSON tags and binding rules, and rule
   1 would be false the first day. No `LinkService` with twelve methods.
4. **A bounded context has one directory per transport, not three fixed directories.**
   `domain/` and `data/` always exist: `domain/` holds the model, its value objects in
   `valueobject/`, the repository interfaces and the use cases in `usecase/`, one file per
   use case; `data/` holds the implementations of the interfaces declared in `domain/`.
   `api/` exists because the use cases must not depend on a delivery mechanism: it is the
   package of the handlers, and the wire types live in its own `api/dto/` subpackage. The
   asymmetry is deliberate: the DTO is shared vocabulary that a second transport could
   reuse, while a handler is specific to its transport, which is why the handler lives in
   the transport package's root and the DTO does not. The dependency runs one way, `api`
   imports `api/dto`, never the reverse. One directory per additional entry point —
   `cli/`, `worker/` — is added the moment that entry point exists, with its own transport
   directory and its own suffix (rule 8), and adding it changes nothing in `domain/` or
   `data/`. A transport directory holds no business rules and no application logic: it
   translates the transport's vocabulary into a use case's `Input` and the `Output` back
   into the transport's response, and that is all. A directory inside the context that is
   neither a transport nor `domain`/`data` is either a new bounded context or belongs in
   `platform/`.

   The consequence is concrete: adding a CLI adds `cli/create_link_cli.go` and a second
   binary that composes through the same root (rule 9), and changes nothing in `domain/` or
   `data/`. If a use case held a `*gin.Context`, that day would force a rewrite of every use
   case instead.
5. **Use cases never call each other.** `create_link_uc.go` does not know
   `resolve_link_uc.go` exists. A use case calls the model and the boundaries it declares
   itself. All use cases share the `usecase` package, so nothing stops such a call from
   compiling: this rule is held in review, not by the compiler.
6. **Transport types never enter `domain`.** The conversion between a wire type and a use
   case's `Input`/`Output` happens in `api`, which is the only layer that knows both
   vocabularies. **Formatting and logging of a failure belong to the layer that turns it
   into a response**: the domain produces codes, the use case adds context, `api` renders
   the document and writes the single record, and `platform/server` does the same for the
   transport-level problems it owns. Reason: a failure that is logged in two layers cannot
   be counted, and a failure whose text is built in the domain cannot be reformatted for a
   different transport.
7. **The layer direction inside `domain/` is compiler-enforced.** `domain/usecase` may
   import `domain` and `domain/valueobject`; `domain` may import `domain/valueobject`;
   neither `domain` nor `domain/valueobject` may import `domain/usecase`. Because the use
   cases are a separate package, application code cannot touch an unexported field of `Link`
   and skip an invariant — only exported constructors and methods.
8. **The file name states the layer.** A file inside a context is named
   `<vertical path>_<suffix>.go`: the prefix is the vertical path, the suffix is the layer.
   `create_link` names the use case, and `_uc`, `_dto` and `_handler` name what kind of file
   it is, so `grep -r create_link` still prints the whole vertical path. `_uc` is a use case
   in `domain/usecase/`; `_pg_repository` is a repository implementation in `data/`, where
   `pg` names the technology — PostgreSQL — abbreviated so the file name stays short, and a
   later adapter for another technology uses its own abbreviation in the same slot; `_dto`
   is the wire types in `api/dto/` and `_handler` is the controller in `api/`. The model
   files and their colocated tests carry no suffix: `link.go`, `boundaries.go`,
   `shortcode.go`, `destination_url.go`. A reader locates a file by its role without opening
   it.
9. **One composition root per binary, and a test composes that root instead of a copy of
   it.** That root is `internal/app`, and nothing else constructs dependencies. It exports
   `New(ctx, cfg, opts) (*App, error)`: the returned `App` arrives with every route of
   `internal/app/routes.go` already registered, because that file is the only place a route
   is registered, and it hands the rest of the tree over through `Engine()`, `Server()` and
   `Shutdown()`. `cmd/api` calls it with zero options and receives the production adapters,
   so `domain`, `data` and `api` appear in `cmd/api` only through that call.
   `tests/acceptance/` calls the same `New` with the in-memory repository set in place of
   the adapter, so the pillar tests the tree production runs with one collaborator replaced.
   A second serving entry point adds `cmd/<name>` later and calls the same constructor, never
   wiring logic inside `domain`, `data` or a transport; `cmd/migrate` serves nothing, so it
   composes `internal/migrations` and `platform/config`, and never the application's tree
   (ADR-19).

Rules 1 and 5 are not enforced by a test. `make check` covers the edges rule 1 states,
and the two rule 7 forbids: it reads the module's import graph with `go list` and fails
on a forbidden edge. It is a make target, not a package test, so `go test` never runs it.
The two pillars of §7 stay black-box, so no test exists whose purpose is to inspect a
package's import list; the pillars import packages to call them, not to analyse them. Rule
5 is checked in review alone, because all use cases share the `usecase` package and no
import edge distinguishes one from another.

### Clean Architecture layers, as this tree maps them

| Clean Architecture layer | Where it lives here |
| --- | --- |
| Entities | `internal/links/domain/` — `link.go` and the sentinel errors — plus `internal/links/domain/valueobject/` for `ShortCode` and `DestinationURL` |
| Use Cases | `internal/links/domain/usecase/` — `create_link_uc.go`, `resolve_link_uc.go` |
| Interface Adapters | `internal/links/api/` (inbound); `internal/links/data/` plus `internal/shared/*` (outbound) |
| Frameworks & Drivers | `internal/platform/*` (Gin engine, pgxpool, config, logging), `cmd/api` |

The four layers are intact. Vertical Slice stops at the context boundary: inside `links`
the layers are three visible directories rather than one directory per use case, which is
the trade ADR-13 records.

A cross-cutting concern gets its own package, and where that package lives follows what it
faces: a framework-facing concern — config, logging, the Gin engine, pgxpool — gets an
`internal/platform/` package, while a reusable implementation with no domain knowledge
gets an `internal/shared/` one, which is where `problem` and `idgen` live. Nothing
cross-cutting lives inside a transport package, because the pool, the migration tool and
`cmd/api` all log and none of them is the HTTP server: a logger built inside `server/`
would invert the dependencies.

### Package layout

```
tynlo/
├── cmd/
│   ├── api/
│   │   └── main.go              # config load → app.New → serve → graceful shutdown
│   └── migrate/
│       └── main.go              # the CLI: up, down, status, validate, force, version
├── internal/
│   ├── app/                     # composition root: the only package that may know every layer
│   │   ├── app.go               # New(ctx, cfg, opts): builds the tree, returns the engine
│   │   ├── routes.go            # registers every route with Gin; the only place that does
│   │   └── reserved.go          # derives the words from engine.Routes() + metrics, favicon
│   ├── migrations/              # the tool: discovers db/migrations/*.sql, applies them
│   │                            # under an advisory lock, records schema_migrations — dirty
│   │                            # for a file that opted out of a transaction — and provides
│   │                            # up/down/status/validate/force/version. Single pgx.Conn,
│   │                            # no pool
│   ├── platform/                # framework-facing, imported by the composition root
│   │   ├── config/              # env parsing + fail-fast validation
│   │   ├── logging/             # builds the slog logger from the validated config
│   │   ├── server/              # gin engine, middleware chain, base routes, lifecycle
│   │   └── postgres/            # the application: pool construction with sizing,
│   │                            # readiness ping, database health. pgxpool, imported only
│   │                            # by the composition root
│   ├── shared/                  # tiny reusable implementations, no domain knowledge
│   │   ├── idgen/               # base62 code generator
│   │   └── problem/             # problem+json document: struct, writer, type URI builder
│   └── links/                   # bounded context: one directory per transport
│       ├── domain/                     # model, value objects, boundaries, use cases
│       │   ├── link.go                 # Link aggregate and its invariants
│       │   ├── link_test.go            # colocated: the aggregate's invariants
│       │   ├── boundaries.go           # LinkRepository, CodeGenerator
│       │   ├── valueobject/            # the value objects, each with its test
│       │   │   ├── shortcode.go             # ShortCode
│       │   │   ├── shortcode_test.go        # colocated
│       │   │   ├── destination_url.go       # DestinationURL
│       │   │   └── destination_url_test.go  # colocated
│       │   └── usecase/                # one file per use case, `_uc`
│       │       ├── create_link_uc.go   # CreateLink + CreateLinkInput + CreateLinkOutput
│       │       └── resolve_link_uc.go  # ResolveLink + its Input and Output
│       ├── data/                       # implementations of what domain declares
│       │   └── link_pg_repository.go   # domain.LinkRepository over pgx
│       └── api/                        # handlers: package `api`
│           ├── create_link_handler.go  # binds, translates, returns an error or writes 201
│           ├── handler_adapter.go      # api.Handler, and the adapter that renders it
│           ├── problem_handler.go      # sentinel → status, code, title; the error record
│           ├── resolve_link_handler.go # writes Location and returns nil, or the sentinel
│           └── dto/                    # wire types: package `dto`
│               ├── create_link_dto.go       # CreateLinkRequest / CreateLinkResponse
│               └── resolve_link_dto.go      # only if the redirect needs wire types
├── tests/                       # two pillars, never a mirror of the source tree
│   ├── e2e/                     # real server + real PostgreSQL; own fixtures
│   └── acceptance/              # in process, in-memory repository; no database at all
├── db/                          # everything that defines the schema: the roles, the
│                                # databases and the migrations. Nothing else in the
│                                # repository may change it
│   ├── initdb/
│   │   └── 01_roles.sql         # the two roles, the two databases, the default grants;
│   │                            # run once on the Postgres container's first start,
│   │                            # never by hand
│   └── migrations/
│       ├── 0001_create_links.up.sql
│       └── 0001_create_links.down.sql
├── docs/design.md
├── docker-compose.yml
├── Makefile
└── go.mod
```

The module is `github.com/alvaromartinez0713/tynlo`: `go.mod` carries exactly that path
and every internal import hangs from it, for example
`github.com/alvaromartinez0713/tynlo/internal/links/domain`.

In Go the directory name becomes the binary name, so `make build` must pass `-o bin/tynlo`
to keep the artifact named after the product. The binary name comes from the `cmd/api`
directory, not from the module path.

`internal/platform/postgres` knows how to connect, size the pool, ping and report the
database's health; `internal/links/data` knows the SQL for links and implements
`domain.LinkRepository`; `internal/migrations` knows how to discover, apply, reverse, list
and validate the schema's versions. The first two are imported by `internal/app`, the only
place that imports both, and the third by `cmd/migrate` alone. The application never imports
the migration tool, the tool never imports the application, and the tool never opens a pool
(ADR-19).

`internal/app` is three files, because it holds three responsibilities: `app.go`
constructs the tree and returns the engine, `routes.go` registers every route, and
`reserved.go` derives the reserved codes from what Gin registered. `routes.go` is the only
place a route is registered, and it uses Gin's own API — `r.POST("/api/v1/links", …)`,
`r.GET("/:code", …)`, `r.GET("/healthz", …)`. It registers `gin.HandlerFunc` values and
never a status: `app.go` wraps each `api.Handler` with `Problems.Wrap`, takes the three base
handlers from `platform/server` directly and hands the values over, so `livez`, `readyz` and
`healthz` are routes Gin registered like any other and reach the derivation. §6 states why
registration and derivation live together.

`analytics/` joins as a second bounded context (its stats slice reads clicks) in the
post-MVP plan; it is deliberately absent from this tree until then.

Allowed import direction:

```
cmd/api                  → internal/app, platform/config
cmd/migrate              → internal/migrations, platform/config
internal/app             → platform/*, links/{api,data,domain/...}, shared/*, gin
internal/migrations      → pgx, stdlib
tests/acceptance         → internal/app, links/domain
links/api                → links/api/dto, links/domain, links/domain/usecase, links/domain/valueobject, platform/logging, shared/problem
links/api/dto            → stdlib only
links/data               → links/domain, links/domain/valueobject, pgx
links/domain             → links/domain/valueobject, stdlib
links/domain/valueobject → stdlib only
links/domain/usecase     → links/domain, links/domain/valueobject
platform                 → shared
platform/server          → shared/problem
```

`internal/platform/postgres` and `internal/migrations` never import each other: the
application never imports the migration tool, and the tool never opens a pool.

`tests/acceptance` is the only package under `tests/` that imports production code, and it
does so for two reasons and no third: `internal/app`, to compose the tree production
composes — allowed for composition only, so the pillar reaches no adapter, no use case and
no handler — and `internal/links/domain`, because its in-memory `LinkRepository` implements
the boundary declared there and carries the aggregate's types. `tests/e2e/` imports nothing
from `internal/`: it speaks HTTP to the running process and SQL to the database.

Third-party imports live where the infrastructure is, and nowhere else:
`github.com/gin-gonic/gin` in `platform/server`, in `links/api`, whose `Handler` is
declared over the framework's context (§5), and in `internal/app`, whose `routes.go`
registers `gin.HandlerFunc` values and reads them back out of the engine (§6);
`github.com/jackc/pgx/v5` in `platform/postgres`, `internal/migrations` and `links/data`,
and `github.com/google/uuid` in `platform/server/request_id.go`, the only place a UUID is
generated (§6). `shared/*` stays standard-library only, like `domain` and
`domain/valueobject`, which is what rule 1 protects. A new dependency joins this list in
the same change that adds it.

---

## 3. Data model

```sql
CREATE TABLE links (
    id              uuid        PRIMARY KEY DEFAULT uuidv7(),
    code            text        NOT NULL,
    destination_url text        NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz,
    is_active       boolean     NOT NULL DEFAULT true,

    CONSTRAINT links_code_unique UNIQUE (code)
);

CREATE TABLE schema_migrations (
    version    text        PRIMARY KEY,
    checksum   text        NOT NULL,
    applied_at timestamptz NOT NULL DEFAULT now(),
    dirty      boolean     NOT NULL DEFAULT false
);
```

`uuidv7()` is a PostgreSQL 18 function, so it is verified on the target server with
`SELECT uuidv7();` before the migration is written. If the server lacks it, the value is
generated in Go and inserted explicitly, never falling back to v4.

Notes:

- `links_code_unique` is the collision detector. It is also the only index the hot path
  needs: `SELECT ... WHERE code = $1` is an index lookup, never a scan.
- **The schema holds identity and nothing else.** The primary key, the unique index on
  `code`, and a `NOT NULL` where an empty value would be meaningless: no column rule is
  expressed in SQL. `UNIQUE (code)` is not a validation but the collision detector and
  the only index the hot path reads.
- **The seven-character base62 format lives in `ShortCode`**
  (`internal/links/domain/valueobject/shortcode.go`), the only constructor of that
  value, so every code that reaches the table was already validated by the type that owns
  the rule.
- **What the schema no longer prevents, stated plainly.** A writer outside the
  application — an operator's `psql`, an import, a future worker — can store a code that
  no route can serve. The failure mode is benign and silent: `GET /:code` matches one
  segment, so such a row is a `404`, not a crash. That is the accepted cost of keeping
  policy in one place (ADR-22).
- **Why that is acceptable here.** `tynlo_app` holds `INSERT` with no DDL (§6, ADR-20)
  and the application is the only writer of a created link, so the validation runs on every
  test instead of being assumed: `tests/e2e/` creates every row its assertions read about
  creation through the API, writes only the expired row whose state the API cannot produce,
  through its own fixture helper, and cleans up per test with the owner credential (§7).
- Everything a product owner can change lives in
  `internal/links/domain/valueobject/destination_url.go` and in the use case: the 2048-byte
  limit, the allowed schemes, credentials in the URL, self-reference, control characters
  and the TTL bounds. Rewording one is a code change with tests, not a migration, and the
  message the client receives comes from there (§4).
- `expires_at > created_at` is not enforced by the database because it cannot be violated
  through the API: the TTL has a 60-second floor, and the `INSERT` computes
  `now() + make_interval(secs => $n)` against the same `created_at` default. An invariant
  the only writer cannot break does not belong in the schema.
- `id` is a surrogate key. `code` is a natural key but must stay mutable in a future
  "custom alias" feature without cascading foreign-key changes.
- **`id` is a UUIDv7, not a random UUID.** The hot path looks up by `code` and never by
  `id`, so the primary key costs no read latency at any size: an index lookup is O(log n)
  whichever value it is keyed on, and the table's growth does not change that. What a
  random key does cost is insert locality and index footprint: a v4 value lands on a
  random leaf page, dirties scattered pages, writes more WAL and caches worse, while a v7
  value carries a millisecond timestamp in its first 48 bits, so it inserts at the right
  edge of the tree the way a sequence would. The price kept in exchange is 16 bytes per
  key instead of 8, irrelevant for `links`, written once per link, and the reason the
  future `clicks` table — written once per visit — takes a
  `bigint GENERATED ALWAYS AS IDENTITY` primary key when it lands. The benefit already
  banked is the one §6 relies on: no sequence exists, so `tynlo_app` needs no `USAGE`
  grant on one.
- No unique constraint on `destination_url`: two people shortening the same page is
  legitimate and they may want different lifecycles.
- Clicks get their own table (`clicks`) when that slice lands; they are append-only and
  never updated.
- **Time is a database fact.** `created_at` is written by its column default `now()`, never
  by the application: several instances carry several clocks, and a timestamp written in Go
  orders by whichever machine served the request. An expiry is computed in the same
  statement from the database clock, `now() + make_interval(secs => $n)` with the TTL passed
  as an integer (§6), and never from `time.Now()` in Go; the `INSERT` fills both columns
  from the same `now()`, so one clock decides both. No clock boundary exists in the MVP,
  because every decision-time value comes from Postgres (ADR-17); it returns the day a
  rule needs "now" without persisting it.
- **`expires_at` is written only by the server, from a relative TTL.** The client sends a
  number of seconds, never a timestamp (§4), and the `INSERT` turns it into
  `now() + make_interval(secs => $n)`. A row whose expiry precedes its creation therefore
  cannot be produced through the API: both columns come from the same `now()` in the same
  statement. A client with a skewed clock cannot create an already-expired link, nor one
  that lasts forty years because a timestamp was mistyped.
- **`is_active` stays `true` until a deactivate use case exists.** Nothing in the MVP writes
  it: the deactivate endpoint is post-MVP (§1), the column is filled by its default and by
  nothing else, and `resolve_link` already enforces it (§6, S6), so the first deactivation
  is a write and not a redesign.
- **`schema_migrations` is the tool's state, not the domain's.** It holds one row per
  applied file: `version` (the file name's numeric prefix), `checksum` (the sha256 of the
  file as it was applied), `applied_at` and `dirty`, which is `false` for every row a
  transactional file wrote and `true` only while a file that declared
  `-- tynlo:no-transaction` is unconfirmed (§6). The application never reads it: no query in
  `internal/links/data` mentions it, `internal/app` does not compose it, and the HTTP
  contracts of §4 would answer the same with the table dropped. Only `internal/migrations`
  and an operator's `psql` touch it, and the `checksum` is what lets `validate` prove that
  an applied file was not edited afterwards (§6, ADR-19).

---

## 4. HTTP contracts

Two shapes, both standard: errors are RFC 9457 problem details, successes carry one
envelope.

### Errors: RFC 9457 problem details

`Content-Type: application/problem+json`. Members:

| Member | Required | Content |
| --- | --- | --- |
| `type` | yes | an absolute URI derived from the error code: `https://tynlo.link/problems/<code>`, where the segment is the `code` with `_` replaced by `-`, so `invalid_url` becomes `…/invalid-url` while the body keeps `code: "invalid_url"` |
| `title` | yes | a short, human, stable summary of the problem type |
| `status` | yes | the HTTP status code, repeated in the body |
| `detail` | yes | what went wrong in this occurrence, for a human; never internal state, never a stack trace, never user-provided text echoed back unescaped |
| `instance` | yes | the request URI path |
| `code` | yes | the stable machine-readable discriminator, the same value the `type` URI is built from |
| `reason` | no | the finer cause of a validation failure |

A request that can fail in more than one way at once carries one extension member, `errors`:
an array of `{ "pointer": "<JSON field or path>", "code": "<reason>", "detail": "<what is
wrong>" }`. The MVP has two input fields, so every element points at `/url` or
`/expires_in_seconds` today, and the shape is fixed now because it is the part that is
expensive to change later.

`code` is what clients branch on and `type` is what they read; `title` and `detail` may be
reworded without notice, `code` may not.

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

### Field-level validation, through extensions

A validation failure answers `422` with that `errors` array, one entry per violated rule,
and the rules that produce it are these:

- The domain collects **every** problem of a value object, not the first one it hits, and
  returns them as codes — the same discipline the configuration loader already follows.
- `pointer` is transport vocabulary: `api` derives it from the JSON field name (`url`,
  written as the JSON pointer `/url`), so the domain never sets it.
- `code` is the domain's reason code and `detail` is the human sentence from the catalog in
  `api`.
- Several problems produce several entries pointing at the same field when the input
  violates several rules at once.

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
    },
    {
      "pointer": "/url",
      "code": "too_long",
      "detail": "destination must be at most 2048 bytes"
    }
  ]
}
```

### Successes: one structure

Every non-empty success body is a JSON object with the resource under `data`:

```json
{
  "data": {
    "code": "aB3xK9z",
    "short_url": "http://localhost:8080/aB3xK9z",
    "destination_url": "https://example.com/a/very/long/path?a=1",
    "created_at": "2026-12-08T18:24:00Z",
    "expires_at": null
  }
}
```

A `204` has no body and no envelope. Nothing else is a bare payload at the top level.

### Correlation, for both

`X-Request-ID` on every response, success or error (§6). It is the only place the id
appears: not in the body, and not inside the problem object.

### `POST /api/v1/links`

Request:

```json
{ "url": "https://example.com/a/very/long/path?a=1", "expires_in_seconds": 86400 }
```

| Field | Type | Required | Rules |
| --- | --- | --- | --- |
| `url` | string | yes | absolute `http`/`https`, non-empty host, no credentials, at most 2048 bytes, no internal whitespace, no control character, host different from the `TYNLO_BASE_URL` host |
| `expires_in_seconds` | integer | no | 60 to 315,360,000 seconds; absent or `null` means no expiry |

`expires_in_seconds` is a **duration**, never a timestamp: the server turns it into
`now() + make_interval(secs => $n)` inside the `INSERT … RETURNING`, so the `expires_at`
the response carries is the one the database computed, never one Go computed. A value
outside the bound answers `422 invalid_expiry`; a value that is not an integer never reaches
the use case, because `ExpiresInSeconds *int` fails binding first, and it answers
`400 invalid_json` with the rest of the bodies binding refuses: one that is not a JSON
object, one with an unknown field, or one with no `url`.

`201 Created` with `Location: <TYNLO_BASE_URL>/<code>` and the `data` envelope above.
The header is absolute and built from configuration because the short link is the
resource the client wants to follow, it exists in the MVP as `GET /:code`, and the
host is a deployment value the code never hardcodes:

```json
{ "data": { "code": "aB3xK9z", "short_url": "http://localhost:8080/aB3xK9z", "destination_url": "https://example.com/a/very/long/path?a=1", "created_at": "2026-12-08T18:24:00Z", "expires_at": "2026-12-09T18:24:00Z" } }
```

That response's `Location` is `http://localhost:8080/aB3xK9z`, and `short_url` carries
the same value: both follow `TYNLO_BASE_URL`, which is `http://localhost:8080` in
development and the public domain chosen at deploy time.

That `expires_at` is the answer to the request above: 86,400 seconds after `created_at`,
both read back by the same `RETURNING` and therefore from the same `now()`.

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

| Status | Body | When |
| --- | --- | --- |
| 302 | empty, `Location: <destination_url>` | link exists, active, not expired |
| 404 | problem+json, `code: "not_found"` | unknown code, inactive link, or expired link |
| 500 | problem+json, `code: "internal_error"` | the lookup itself failed; never a `404`, because a database outage must not look like an unknown code |

Every non-resolvable case answers `404` with the same body. A distinct `410 Gone` for
deactivated links would confirm that a code once existed, which is an enumeration oracle.
A failure to reach the database is not a non-resolvable case: it answers the same generic
`500` a failed create does, so a redirect fails closed instead of claiming a code was never
issued.

### Routes the engine does not know

Two contract gaps Gin leaves by default, registered once in `platform/server`:

| Case | Status | `code` | When |
| --- | --- | --- | --- |
| `NoRoute` | 404 | `not_found` | no registered route matches the path |
| `HandleMethodNotAllowed` | 405 | `method_not_allowed` | the path exists, the method does not |

Both answer in problem+json. Gin's defaults must not survive: an unknown path answers
`404 page not found` as text/plain, and a known path with the wrong method answers `404`
too, because `HandleMethodNotAllowed` is off unless it is turned on.

### Where the problem types live

`internal/shared/problem/` is the encoder, and it owns exactly that: the document struct
with the RFC 9457 members plus `code`, `reason` and `errors`, the writer that sets
`Content-Type: application/problem+json`, the `status` and the body, and the builder for
`https://tynlo.link/problems/<code>`. It knows no domain type and no domain sentinel, no
status decision beyond what the caller passes and no HTTP framework beyond writing a
response, which is exactly what keeps it in `shared/` rather than inside a context.

The mapping from each domain sentinel error to `{status, code, title}` lives in `links/api`,
one file, `problem_handler.go`, next to the handlers that use it: it is the only place that
knows both vocabularies, so a new sentinel adds one entry there and nothing anywhere else.
It carries rule 8's `_handler` suffix because that is the suffix of `api/`, and takes
`problem` as its prefix because it serves every vertical path in the package rather than
one of them. `platform/server` never imports `links/...` and never maps a domain error: it
writes the transport-level problems only — `not_found` for an unknown route,
`method_not_allowed` for a known path with the wrong method, `internal_error` from the
recovery middleware, `db_unavailable` from `/readyz` and `/healthz`, and `shutting_down`
while draining. The two sets share one encoder and one media type, which is why the
response structure is identical without a shared catalog.

### Formatting and logging an error

Three roles, one writer, and the rules that hold them apart:

- **The domain never formats prose and never logs.** It detects a failure, describes it as a
  code, wraps nothing and returns it. Reason: prose in the model turns into a translation
  problem and into control flow.
- **The use case wraps and does not log.** `fmt.Errorf("create link: %w", err)` adds the
  context a reader needs and keeps `errors.Is` and `errors.As` working through the chain.
  Reason: if both the use case and the handler logged, one request would produce two
  records with different correlation, and the same failure could not be counted.
- **A failure inside a handler is recorded by `api`, exactly one error record per failed
  request**, in `problem_handler.go`, next to the mapping. It is the only layer that knows
  the transport vocabulary. A transport-level problem that never reaches a handler —
  `Recovery`, `NoRoute`, `MethodNotAllowed`, `/readyz` and `/healthz` — is recorded by
  `platform/server`, which owns it (§6). Nothing else in the chain logs an error. The
  access record of §6 is a separate record, written for every request, not only for the
  failed ones.
- **One record carries both faces of the failure**: the full cause chain in the `error`
  attribute, the wrapped source included, and the `code` — plus `reason` — that was actually
  returned to the client, together with the `request_id` of §6. Reason: a support question
  is answered by knowing what the user saw and what really happened, from one search.
- **Level follows the status, not the mood.** `5xx` logs at `error` with the full cause;
  `400`, `422` and `405` log at `info`; the `404` of `GET /:code` logs at `debug`, because a
  mistyped short link is ordinary traffic. Reason: a log where every client mistake is an
  `error` stops being read, and its alerts stop being trusted.
- **The client never receives the application's error.** The body is always a problem
  document built from the catalog: `title` and `detail` are safe, stable, human text owned
  by `api`. For `5xx` the `detail` is generic and names nothing internal — no pgx message,
  no SQL, no stack, no file path. The cause exists only in the log record, joined to the
  response by `request_id`.

### `GET /livez`, `GET /readyz`, `GET /healthz`

Three literal routes, one envelope, and each answers a different question.

| Route | The question it answers | Reaches the database |
| --- | --- | --- |
| `GET /livez` | is this process alive | no |
| `GET /readyz` | should the load balancer send it traffic | one ping |
| `GET /healthz` | is the database reachable, for a human or a script | one ping |

`/livez` answers `200 {"data":{"status":"ok"}}` and nothing else: the process answered, so
it is alive by definition. Putting the pool on that path is the classic own goal — a brief
outage would make every instance look dead at once and turn a recoverable dependency
failure into a restart loop. A liveness check must fail for one reason: the process is
wedged.

`/readyz` answers `200 {"data":{"status":"ready","db":"ok"}}` only when the pool pings
and the instance is not draining, and `503` otherwise: `code: "db_unavailable"` when the
ping fails, `code: "shutting_down"` while it is draining. Both are problem documents built
in place through `shared/problem`, from the same builder, with no catalog entry and no
domain error. The load balancer reads the status code and does not parse the body, but the
body is the same shape as every other route, so a human debugging `curl` needs no second
parser.

`/healthz` keeps its current meaning and stays a database check: it answers
`{"data":{"status":"ok","db":"ok"}}` with a `200` when the pool pings, and otherwise
`503` with a problem document built in place through `shared/problem`, carrying
`code: "db_unavailable"` and a `type` from the same builder. It is the route the `README`
walkthrough uses and the one to `curl` from a laptop; it is not what the load balancer
reads, for the reason above.

All three answer the two shapes of §4, so no client needs a second parser. None of them is
prefixed, so each is registered as a literal route — see ADR-6.

A browser that mistypes a short code receives JSON, not a page; an HTML landing page would
need content negotiation on `Accept` and is out of the MVP.

---

## 5. Anatomy of the three layers

Rules 4 and 8 fix the directories and the names. One use case keeps the same prefix across
the places it occupies — `create_link` in `domain/usecase/`, as its `_dto` file in
`api/dto/` and its `_handler` file in `api/` — and the suffix states the layer, so
`grep -r create_link` prints its whole vertical path: the use case that runs, its wire types
and the transport that exposes it. `data/` is not part of any vertical path: one repository
adapter serves every use case.

`create_link`:

| File | Responsibility |
| --- | --- |
| `domain/usecase/create_link_uc.go` | the use case: `type CreateLink struct { repo LinkRepository; codes CodeGenerator }`, `type CreateLinkInput struct { DestinationURL string; ExpiresInSeconds *int }`, `type CreateLinkOutput struct { Code string; DestinationURL string; CreatedAt time.Time; ExpiresAt *time.Time }`, and `Execute(ctx, Input) (Output, error)`. No HTTP, no SQL, no logger. |
| `api/dto/create_link_dto.go` | `CreateLinkRequest` / `CreateLinkResponse` with JSON tags. No behaviour. |
| `api/create_link_handler.go` | written as `api.Handler`, so it returns an error instead of a status: the binding (`problem.ErrInvalidJSON`), the `CreateLinkRequest → usecase.CreateLinkInput` translation, the `Execute` call, the `CreateLinkOutput → CreateLinkResponse` translation, and the `201` written on success. Its constructor takes the `baseURL` that `internal/app` builds from `TYNLO_BASE_URL`, and the handler composes `<base>/<code>` for `short_url` and `Location`: a URL built from configuration is transport presentation, not policy, so the handler still holds no business rule. A failure leaves the document to the adapter. |

`Link` is built from `valueobject.ShortCode` and `valueobject.DestinationURL`, so an invalid
value object cannot reach the aggregate.

`ExpiresInSeconds` is a duration the use case validates and passes through: it never
computes a timestamp, so `ExpiresAt` reaches its `Output` only from the `INSERT … RETURNING`
(ADR-16, ADR-17).

The handler is the only place that knows both vocabularies: a change to a JSON field never
reaches `domain`.

### The handler returns an error; the adapter renders it

Every route of this context is written as one type, and one adapter turns it into what gin
registers:

```go
// Handler is what every route of this context is written as.
type Handler func(c *gin.Context) error

// Wrap turns a Handler into what gin registers: if the handler returns an error,
// problems.Render writes the document and the record, exactly once.
func (p *Problems) Wrap(h Handler) gin.HandlerFunc
```

The rules that come with the signature:

- **A handler never writes a problem document and never chooses a status for a failure.**
  It returns an error: `problem.ErrInvalidJSON` for a binding failure, and
  `fmt.Errorf("create link: %w", err)` for anything coming out of the use case.
- **The adapter calls `Problems.Render`**, the single place that maps a sentinel to
  `{status, code, title}`, writes the document through `shared/problem` and writes the one
  `error` record of the failed request (§4).
- **The edge that matters.** If `c.Writer.Written()` is already true, the adapter must not
  render: it logs the cause and aborts, because a problem document written over a started
  response corrupts the body. That is the only case where a failure has no document, and it
  is a defect by construction, not a client error.
- **The routes file stays free of status codes.** `internal/app/routes.go` therefore
  registers `gin.HandlerFunc` values, never `api.Handler`: `app.go` wraps each handler with
  this adapter and takes the three base handlers from `platform/server` directly, so a
  registration carries no status it could choose, and the derivation of §6 sees `livez`,
  `readyz` and `healthz` because Gin registered them.

`resolve_link` fills the same slots with `resolve_link_uc.go` and
`resolve_link_handler.go`, adding `resolve_link_dto.go` only if the redirect needs wire
types. Its `Input` is the code and its `Output` carries the destination; its handler writes
`Location` and returns `nil`, or returns the not-found sentinel and writes nothing, and the
use case honours `is_active` and `expires_at` (S6).

The vertical path is not required to occupy every directory, only the same prefix where it
does: a use case with no HTTP surface — a future `purge` job — keeps
`domain/usecase/<name>_uc.go` and skips `api/` entirely.

No test file joins the path: the use case and the handler are proven through the public
contract by `tests/e2e/` (§7). The outbound adapter is not part of a vertical path either:
`data/link_pg_repository.go` implements `domain.LinkRepository` for every use case that
needs a link, and a change there is felt by all of them.

Domain errors are sentinel values mapped with `errors.Is`. Error strings are never
compared.

---

## 6. Cross-cutting decisions

**Short code.** 7 characters from `[0-9A-Za-z]` (3.52×10¹² codes), sampled uniformly with
`crypto/rand` and rejection sampling (no modulo bias). Collisions are resolved by
`INSERT ... ON CONFLICT (code) DO NOTHING`, up to 5 attempts. Generated candidates are
rejected if they appear in the reserved list.

**Lifecycle.** A link is resolvable when `is_active` is true and `expires_at` is null or
later than the database's current time; that rule is `Link.IsResolvable(now)` in the
aggregate, never a `WHERE` clause the SQL duplicates, and inactive, expired and unknown
codes share the one `404` of §4. The clock is the database's: the lookup returns the row
together with `now() AS db_now` from the same query, so the comparison never reads the
application's clock (ADR-16, ADR-17).

**Reserved codes.** `GET /:code` sits at the root, so any generated code could shadow a
static route. The list is derived, never maintained: `internal/app/routes.go` registers
every route on the engine with Gin, and `internal/app/reserved.go` reads the engine's own
registry — `engine.Routes()` — keeping the literal path segments and skipping any segment
that starts with `:`. It adds the words that are not routes (`metrics`, `favicon`) and
passes the result into `shared/idgen` through an option of `idgen.New(options…)`. `idgen`
holds no hardcoded list of route words; it refuses exactly what it is given, plus whatever
a later caller adds. The reason the generator needs a list at all: a short link lives at
`/:code`, so any literal path word is also a valid 7-character code, and `healthz` is
exactly that; if the generator emitted it, the link and the health endpoint would claim the
same URL. Deriving the words from the real registry means nobody has to copy a list and
forget to update it, and the only way left to break this is to register a route outside
`internal/app/routes.go`, which is visible in one file.

**Why registration and derivation live in `internal/app`.** Each alternative is barred by a
rule this design already holds. Registration cannot live in `platform/server`: associating
a pattern with a handler would force `platform` to import `links/api`, and the import
matrix of §2 forbids that edge. It cannot live in `cmd/api`: that is `package main` and is
therefore unimportable, while `tests/acceptance/` composes that same tree through
`internal/app` (ADR-18), so registration has to be reachable from a package a test imports.
And it belongs to no bounded context: the binary has one set of routes, and `links` is
only one of the contexts that may exist. The composition root is the only place that sees
the patterns and the handlers of every context at once, which is the reason the package
exists — `app.go` constructs, `routes.go` registers, `reserved.go` derives from the
registry that registration produced.

**URL validation.** Trim outer whitespace; reject any internal whitespace as `whitespace`
and any control character as `control_character`, a reason of its own; require scheme
`http`/`https`; require a non-empty host; reject `user:pass@host`; reject a host equal to
the configured `TYNLO_BASE_URL` host; limit to 2048 bytes. The
remaining input is stored as given: rewriting paths breaks signed URLs and pre-signed
storage links. `DestinationURL` reports every violation it finds as a code, never the first
one it hits and never a sentence: the text a client reads belongs to the catalog in `api`
(§4).

**Codes are case-sensitive.** `/aB3xK9z` and `/ab3xK9z` are different links. This is the
only choice consistent with a base62 alphabet.

**Config** (`fail fast, list every problem at once, exit 1`):

| Variable | Required | Default |
| --- | --- | --- |
| `TYNLO_DATABASE_URL` | yes | — |
| `TYNLO_MIGRATE_DATABASE_URL` | yes, for `cmd/migrate` only | — |
| `TYNLO_BASE_URL` | yes | — |
| `TYNLO_HTTP_ADDR` | no | `:8080` |
| `TYNLO_LOG_LEVEL` | no | `info` |
| `TYNLO_POOL_MAX_CONNS` | no | `10` |
| `TYNLO_DRAIN_PERIOD` | no | `15s` |

The last two are deployment parameters, not conveniences: `TYNLO_POOL_MAX_CONNS` is the
per-instance ceiling the fleet arithmetic below depends on, and `TYNLO_DRAIN_PERIOD` is how
long the instance keeps answering after `/readyz` starts failing, which must exceed the load
balancer's own check interval and removal timeout — that pair is what decides whether a
deploy cuts requests.

### Request correlation and logging

`log/slog`, JSON to stdout. The logger is built once in `internal/platform/logging` from the
validated `TYNLO_LOG_LEVEL`, JSON to stdout at that level, and installed as the default with
`slog.SetDefault`, so no package needs a logger injected to log and `logging` knows nothing
about HTTP. Correlation is the mechanism that turns those records into one request's story.

**Where the id is created.** `platform/server/request_id.go` is the first middleware in the
chain. It honours an incoming `X-Request-ID` when it matches `^[0-9A-Za-z_-]{8,64}$`,
otherwise it generates a UUIDv7 (RFC 9562): 48 bits of Unix milliseconds followed by 74
bits sampled from `crypto/rand`, rendered in the canonical 36-character form,
`0194f5c1-8f0e-7c3a-9b4d-1e2f3a4b5c6d`. It stores the id with
`logging.WithRequestID(ctx, id)`, replaces the request context with the derived one, and
echoes the id in the `X-Request-ID` response header. That header is what a client quotes in
a report; the id is also what a search on the logs starts from.

Two reasons for v7, and neither is taste. It sorts by creation time, so the logs of several
instances can be ordered by the id itself instead of by whichever machine's clock stamped
the line — the property a deployment behind a load balancer actually needs, and the one a
64-bit random string cannot offer. And 128 bits remove the collision question entirely,
where 64 bits only postponed it until the fleet counted more than one instance. UUIDv4 was
rejected: it sorts randomly, so it buys neither property while costing the same dependency.

**The request id is not a token.** Nothing is authorized by it: it names a request, and
guessing one grants nothing. No lookup and no access decision may ever depend on it, because
that would turn a diagnostic into a credential. The one attack it enables is log poisoning —
a client forging `X-Request-ID` to confuse a search or to join someone else's trail — and
the answer is the strict format check above plus regeneration of anything that does not
match: a value that is too long, too short or outside the alphabet is replaced, never
trusted. The id is echoed on every response (§4) and appears in no body.

**The dependency it costs.** `github.com/google/uuid` is now a runtime dependency, imported
by `platform/server` and by nothing under `internal/links/`, so the standard-library rule
for the domain (§2 rule 1) is untouched. §2 states where a third-party import may live and
T4 names the library; hand-rolling the bit layout is rejected because a well-tested encoder
is cheaper than proving one.

**How it reaches every record.** `platform/logging` owns the whole correlation vocabulary:
the private context key, `WithRequestID` and `RequestID(ctx)`, and a `slog.Handler` wrapper
that reads the id from the context and attaches `request_id` to every record it passes on.
Nothing threads the id as a parameter — no signature carries it, no struct stores it.
Producers call `log.InfoContext(ctx, …)` and `log.ErrorContext(ctx, …)` with the context they
already receive, the one the use cases and the adapters already take, and the handler puts
the id on the line. When OpenTelemetry lands (ADR-14) that same handler gains `trace_id` and
`span_id` and nothing else changes.

**Middleware order, and why it is not free.** `RequestID → AccessLog → Recovery → handlers`.
`AccessLog` sits outside `Recovery` because its record is deferred: if the panic were
recovered further in, `AccessLog` would already have closed with the wrong status, while
outside it sees the `500` that `Recovery` wrote. `Recovery` sits inside `RequestID` so the
`error` record a panic writes carries the id. The order is forced by those two constraints,
not chosen per middleware.

**What one request records.** Three record kinds, never more, and the access record is not
optional. A panic is not a fourth kind: it is an `error` record with the cause. Every record
carries a `record` attribute holding exactly one of `access`, `event` or `error`, because
the level cannot tell the three kinds apart — a `404` error record is `debug` while an
access record is `info` — and a collector that inferred the kind from the level would get
it wrong.

| `record` | Written by | Level | When |
| --- | --- | --- | --- |
| `access` | `platform/server`, the `AccessLog` middleware | `info` | every request, regardless of outcome, once, at completion |
| `event` | the use case | `info` | each domain action that succeeded |
| `error` | `api`, in `problem_handler.go`, for a failure inside a handler; `platform/server` for `Recovery`, `NoRoute`, `MethodNotAllowed`, `/readyz` and `/healthz` | by status (§4) | each failed request, once; a panic writes an `error` record carrying the cause |

A successful request produces one access record plus its business events: `created link` with
the `code` and never the destination, `resolved code` with the `code`. Nothing else.

A failed request produces one access record plus one error record carrying the cause chain
and the returned `code`.

The access record is not optional and is not replaced by the error record: it is written by
a deferred call in the middleware, so it exists even when a panic unwinds through it.

No request produces two access records and no error is recorded twice. If a record appears
missing, the bug is in the wiring of the middleware order (`RequestID → AccessLog →
Recovery`), not a reason to add a log call elsewhere.

The access record is what makes healthy traffic observable: counts, latency and status
distribution come from it, for `201`, `302`, `404` and `500` alike. An observability model
that only records failures measures nothing but failures.

The access record's fields, restated once here and not duplicated: `request_id`, `method`,
`path`, `route`, `status`, `duration_ms`, `bytes`, and `code` when the response carries
one. `route` is the registered pattern — `POST /api/v1/links`, `GET /:code` — never the raw
request path: on `GET /:code` the raw path carries the short code and inflates the
cardinality of every query on that field; `path` repeats the registered pattern on the
literal routes, where the two coincide.

**What is never logged.** Request and response bodies are never logged, in either direction.
The destination URL is user data: never log full destination URLs at `info`; only its host
and its length may appear there, and only when a defect needs them.

**The domain does not log.** The model and the value objects are the precise part: `Link`,
`ShortCode` and `DestinationURL` never log a line and never import `log/slog`, because every
refusal is a sentinel error the caller maps. The use cases in `domain/usecase/` log, with
the context they already receive, and the use case holds no logger field (§5); a use case
logs its business events and never an error. The adapters in `data/` log nothing. That is
not the claim that nothing is recorded when a request succeeds: `platform/server` writes
the access record of every request, success or failure, the use case writes one business
event per domain action that succeeded, and `api` writes the single error record of a
failed request (§4), as `platform/server` writes it for the problems that never reach a
handler. Three producers, three record kinds, and the model and the value objects log
nothing. The reason is one clause: otherwise logs become control flow and the model stops
being pure. It is also what keeps the import rule of §2 honest, because `log/slog` is a
standard package and a standard-library-only check would let it into `domain/valueobject`
unnoticed.

**Reconstruction contract.** Given one `request_id`, the logs yield, in order: the access
record of that request, every business event it logged, and the `error` record a panic wrote
if there was one. That is what "traceable from beginning to end" means for this MVP: the request line and
its outcome are reconstructible from the id alone, while the payloads are not, by the rule
above. Logs are not a substitute for traces: §1 and ADR-14 keep OpenTelemetry out of the
MVP, and ADR-14 records what it adds later — spans, and the same records joined to them,
neither of which changes a use case.

### Error capture

§4 states what an error looks like once it reaches the transport. That shape is worth
nothing if the error never arrives, so five guarantees keep it from being lost on the way,
each with the mechanism that delivers it and the thing that enforces it:

| Guarantee | Mechanism | Enforced by |
| --- | --- | --- |
| no error is discarded | every returned error is checked and wrapped with `%w` and context; `_ =` on a call that returns an error is a defect | `errcheck` inside `make check` |
| an unknown error has a destination, and no handler can skip it | the sentinel mapping in `links/api/problem_handler.go` keeps its mandatory `default` branch: no sentinel matches → `500 internal_error`, generic `detail`, cause logged at `error` with its chain. The adapter of §5 makes that destination unskippable: a handler that returns an error is rendered by one function, and a handler that forgets to return one cannot answer a `200` for a failure, because there is no branch left to omit | the code rule plus an e2e case that provokes a failure outside the catalog |
| a panic inside a request is contained | `Recovery` middleware answers `500` with a problem document and writes one `error` record carrying the cause | `make check` compilation plus the middleware order pinned in §6 |
| a panic outside a request is contained | any goroutine the service starts later wraps its entry in `defer recover`, logs the `error` record with the cause and keeps the process alive | the rule, recorded now, applied when the first goroutine appears |
| a failure at boot or shutdown is reported | `main` prints every problem to stderr and exits `1` before serving; a cleanup failure is logged at `error` and never changes the exit code of the primary failure | the boot path plus the config fail-fast rule |

**A constraint violation is a defect, never invalid client input.** The only constraint on
`links` is `UNIQUE (code)` (§3), so `23505` is the only one that can fire, and `create_link`
already treats it as a collision to retry rather than as an error. Any constraint raised at
runtime outside that retry means the application wrote a row its own rules forbid: the
adapter wraps it, `api` answers `500 internal_error` with the generic `detail` of the
`default` branch (§4), and the cause chain goes to the `error` record. It is never a `422`,
because a `422` would tell the client it sent something wrong while what is wrong is the
generator or a query. A `23514` — a `CHECK` — would itself be evidence that someone added a
constraint the schema does not have (§3, ADR-22).

**The swallowing sites it catches.** The errors a `defer` makes easy to lose are the ones
this rule is for: `defer tx.Rollback(ctx)`, `defer pool.Close()`,
`json.NewEncoder(w).Encode(...)` in a handler that already wrote its status,
`http.Server.Shutdown(ctx)` in the drain path, and `resp.Body.Close()` on a response the
application read. Each returns an error, each reads as boilerplate, and each hides a
half-finished write when it fails.

**One wrap per layer, naming the operation.** A wrapped error is only useful if each layer
wraps it once with the operation it was performing — `fmt.Errorf("create link: %w", err)` —
and never re-wraps it with the same message. A chain of identical prefixes is unreadable in
a log: the reader sees the same sentence four times and still cannot tell which layer
failed.

**Inspection is structural, never textual.** `errors.Is` and `errors.As` are the only way an
error is inspected, because a `%w` chain keeps the sentinel reachable while its text changes
at every layer. No code compares error strings, and none matches on a message: a comparison
against text breaks the first time a wrap adds a word.

### Running on several instances

The MVP runs one instance. Each item below is still a decision taken now rather than a
migration plan, because each one makes the second instance free and each one is expensive to
retrofit (ADR-16); `docs/system-design.md` is their deployment-level companion.

**Time comes from PostgreSQL.** `created_at` is written by the column default `now()`, never
by the application, because N instances carry N clocks (§3). An expiry is computed in the
same statement from the database clock — `now() + make_interval(secs => $n)`, with the TTL
passed as an integer — and never from `time.Now()` in Go. No clock boundary exists in the
MVP, because every decision-time value comes from Postgres (ADR-17); it returns the day a
rule needs "now" without persisting it. Resolving a link reads that same clock: the row and
`now() AS db_now` come from one query, and `Link.IsResolvable(dbNow)` decides (§3).

**Migrations never run on boot.** They are a separate deploy step: `make migrate` locally, a
job or an init container in a real deployment, run before the new instances start. N
replicas starting together would race on the schema, and the unlucky ones would answer with
the previous shape or fail to boot in a loop.

**The migration tool is a package and a binary of its own.** `internal/migrations` is the
tool and `cmd/migrate` is its CLI; the application's database access in
`internal/platform/postgres` does not contain it, and the two never import each other
(ADR-19). The CLI has six subcommands: `up` applies every pending file in file-name order;
`down` reverses files, either to a named version (`--to <version>`) or by a count
(`-n <steps>`); `status` prints the applied versions, the pending ones and which of them is
dirty; `validate` checks the applied files against their recorded checksums; `force` marks a
hand-repaired version applied and clean (below); `version` prints the tool's version and the
schema version it finds. It opens a single `pgx.Conn` and never a pool: a migration run
lasts seconds, needs exactly one connection, and a pool would compete for `max_connections`
with the replicas that are serving traffic. The files are paired,
`0001_create_links.up.sql` and `0001_create_links.down.sql`, discovered by file name.

A file is applied in one of two ways, and the file declares which. The default is
transactional: `BEGIN`, the file, the `schema_migrations` insert, `COMMIT`. A failure rolls
the whole file back and nothing is recorded, so the next run starts from the same place. A
file that cannot run inside a transaction declares it with `-- tynlo:no-transaction` as its
first line — `CREATE INDEX CONCURRENTLY` is the canonical case, and no file in this schema
needs it yet. For a declared file the tool inserts the row first with `dirty = true`, runs
the statements outside a transaction, and marks the row clean on success.

**A dirty row is a state only a human can leave.** When a declared file fails half-way the
row stays `dirty`, the statements may have applied, half-applied or not applied at all, and
every later `up` refuses to proceed until someone decides: the tool cannot read the database
better than the person looking at it. `migrate force <version>` is the repair hatch — a
human who fixed the database by hand marks that version applied and clean, behind `--yes`
and a printed warning — and `migrate down` refuses while the target version is dirty,
because reverting over a state the tool cannot read is how a schema becomes unreadable. The
cost is named where it is paid: `force` is a promise made by a human to the tool and the
tool verifies none of it. It exists because the alternative is worse — a database stuck in a
state nobody can advance.

`pg_advisory_lock(<fixed key>)` wraps the whole run — held across every
file, released at the end — so two concurrent deploys serialise instead of colliding.
`validate` compares the sha256 of each applied file with the `checksum` stored when it was
applied and fails when one was edited afterwards: the repository would then describe a
schema that no longer exists, every reader of the file would be reading a schema nobody
applied, and the next deploy would carry a change nobody reviewed.

**`down` is available in every environment, production included.** A migration that breaks
production has to be reversible, so no environment check and no extra flag stands between an
operator and the reversal, and the tool never refuses on the grounds that it is talking to a
production database. The guard is against the accident, not a veto by environment: `down`
prints the plan it is about to execute — every table and column it drops — and requires
`--yes` before it writes anything. **Schema rollback and data recovery are two different
things.** A `down` that drops a table does not bring its rows back, and restoring data is
`pg_restore` of a backup, not a migration; the tool reverses schema statements and promises
nothing about the rows a statement destroyed.

**Liveness and readiness are two endpoints.** `/livez` says the process is alive and touches
nothing; `/readyz` says this instance should receive traffic — a database ping passes and it
is not draining; `/healthz` keeps its database-check meaning for local use (§4). The
shutdown sequence on `SIGINT`/`SIGTERM` is: mark draining, so `/readyz` starts answering
`503` → wait the configured drain period (`TYNLO_DRAIN_PERIOD`) for the load balancer to
stop sending → stop accepting new connections → wait up to 10s for in-flight requests → close
the pool. The order is the whole point: stopping first, then telling the balancer, leaves it
routing to a dead process for one health-check interval, and every request in that window is
a client-visible error on a deploy that changed nothing.

**Pool sizing is a deployment constraint.** Each instance opens at most
`TYNLO_POOL_MAX_CONNS` connections, so the fleet must satisfy
`instances × pool_max_conns < max_connections`, with headroom left for the migration tool's
single connection and an operator's `psql`. The defaults make the arithmetic readable where
someone will actually read it: with `pool_max_conns=10` and `max_connections=100`, the fleet
supports nine instances with ten connections of headroom for migrations and an operator. A
tenth instance is a capacity decision, not a configuration one.

**No local state.** No sessions, no local cache, no sticky routing: anything that outlives a
request lives in PostgreSQL, so any instance answers any request and the balancer may treat
them as interchangeable. A cache, when one arrives, must be shared — a cache server — which
is the other half of the reason the MVP ships none (ADR-10).

**Short codes already survive distribution.** `crypto/rand` plus `links_code_unique` plus the
`ON CONFLICT` retry means two instances cannot hand out the same code and neither has to ask
the other. That is why the schema carries no sequence (ADR-2).

**Duplicate creation is possible and accepted.** With no idempotency key and no unique
constraint on `destination_url` (§3), a client that times out and retries creates two links.
Recorded as accepted MVP behaviour rather than hidden; the post-MVP answer is an
`Idempotency-Key` header, which needs a table of keys and their stored responses.

### Two database roles, and what the serving one may not do

The application and the migration tool do not connect as the same database user. One
credential that can `ALTER TABLE` is one leaked credential or one malformed query away from
a schema nobody designed (ADR-20), so the privileges are split along the concern:

| Role | Used by | Privileges |
| --- | --- | --- |
| `tynlo_owner` | `cmd/migrate` alone, and an operator's `psql` | owns the schema; creates, alters and drops objects, and issues the grants |
| `tynlo_app` | `cmd/api` and every replica | `CONNECT` on the database, `USAGE` on the schema, and `SELECT`, `INSERT`, `UPDATE` on `links` — no `DELETE`, no `TRUNCATE`, no DDL |

`tynlo_owner` reads its connection string from `TYNLO_MIGRATE_DATABASE_URL`; `tynlo_app`
reads `TYNLO_DATABASE_URL`, the only database URL the serving binary knows. No sequence is
granted, because there is none: `id` is a `uuid` filled by `uuidv7()`, so `links`
has nothing else to grant.

**Bootstrap is not a migration.** The roles and the two databases exist before the first
file runs: the Postgres container executes `db/initdb/01_roles.sql` on first start,
because `./db/initdb:/docker-entrypoint-initdb.d:ro` is mounted read-only: the
script creates roles, and nothing inside the container should be able to rewrite it. The
compose service sets `POSTGRES_DB=postgres` and `POSTGRES_USER=postgres`, so the container
creates only its own bootstrap database before the script runs, never `tynlo`. The script
creates `tynlo_owner` and `tynlo_app`, creates `tynlo` and `tynlo_test` owned by `tynlo_owner`,
grants `CONNECT`, and sets `ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT,
UPDATE ON TABLES TO tynlo_app`, so every table a future migration creates is writable by the
serving role without a second grant. It cannot be `0001`: creating a role needs
`CREATEROLE`, and a migration run must not hold that right.

`0001` still issues its explicit `GRANT`s for `links`, so the privilege is visible in the
migration that creates the table rather than only in the default privileges — a reader of
`0001` sees what the serving role may do to that table without opening the init script.

**The e2e pillar keeps the two apart on purpose.** The process it spawns gets the
application URL, and the harness works with the owner URL from `TYNLO_TEST_DATABASE_URL`:
the per-test cleanup and the one fixture insert of §7 use that credential, so the pillar
exercises the real serving privileges instead of a superuser in disguise, and a missing
grant fails the test rather than production.

**`make db-check` asserts the boundary instead of trusting it.** Connecting as `tynlo_app`,
`CREATE TABLE` must fail, `DELETE FROM links` must fail, and a `SELECT`/`INSERT`/`UPDATE`
round trip must succeed. It prints each result and exits non-zero on any deviation.

The targets that let a human hold either role are explicit: `make db-shell` opens `psql` as
`tynlo_owner` and `make db-shell-app` opens it as `tynlo_app`, so the limits are felt rather
than read.

---

## 7. Testing strategy

Two black-box pillars, and a colocated test in every package that holds logic. `tests/`
holds exactly two directories and neither mirrors the source tree: a test file is named
after the behaviour it pins (`shorten_test.go`, `redirect_test.go`), never after the file it
happens to exercise. They cover behaviour end to end and assert nothing about the shape of
the code: no test exists whose purpose is to inspect a package.

Everything HTTP cannot express is proven where it lives, beside the code: the domain still
gets one test file per type — `Link` in `internal/links/domain/`, `ShortCode` and
`DestinationURL` in `internal/links/domain/valueobject/` — because a `ShortCode` cannot be
built invalid from outside its package and only a test in that package can prove it is
refused. Every package that holds logic keeps the same arrangement: `internal/platform/config`
with one table-driven `config_test.go`, because a parser that silently mis-parses is the one
defect no pillar can catch (e2e hands the server process its environment and never reads a
default back, and acceptance opens no environment at all, so a wrong default, a required
variable the service boots without, or a malformed base URL would surface as a boot error in
an environment nobody tested); `internal/shared/problem`, `internal/shared/idgen`,
`internal/platform/logging`, `internal/platform/server`, `internal/platform/postgres`,
`internal/links/api`, `internal/links/data`, `internal/links/domain/usecase`,
`internal/app` and `internal/migrations` beside it. The list is not an exception list to
keep in step with a rule; the rule is that a package with logic carries its own test, and a
package with none — a `doc.go`, the wire types in `links/api/dto` — carries none.

| Pillar | Location | Runs against | What it asserts |
| --- | --- | --- | --- |
| End-to-end | `tests/e2e/` | the real server process (built binary or `go run ./cmd/api`) on a real PostgreSQL started by Docker Compose; needs `TYNLO_TEST_DATABASE_URL` | one test file per HTTP contract of §4: exact status, headers, `Content-Type`, JSON body, the `code` / `reason` pair, and the stored row state. Every creation row it asserts on was created by the API under test; the expired `404` is proven here too, through the pillar's own fixture helper, which inserts the one row the API cannot produce and is removed by that test's `t.Cleanup`. The inactive branch waits for the deactivate task and is tested nowhere (the rule below). |
| Acceptance | `tests/acceptance/` | the application composed in process through `internal/app` (ADR-18): the same tree production builds, with one collaborator replaced — a real Gin engine with its real routes, the real use cases and handlers, and an in-memory `LinkRepository` defined inside `tests/acceptance/` itself in place of the pgx adapter. No database, no server process. | business stories: shorten then follow; a rejected request leaves the repository unchanged and consumes no code; an unknown code and a never-created code are indistinguishable; and that no reserved word is handed out in practice. It observes HTTP responses and never observes storage through the production path: the "no code consumed" and "no row created" assertions read the double's own counters, which is why the double exposes them. |

**Test data belongs to the tests.** One rule set for the whole suite, e2e included:

1. Every test creates the data it needs and cleans up after itself, so no test depends on
   another, on their order, or on state a previous one left behind. Cleanup runs per test
   in `t.Cleanup`, not only at the end of the run, so a failing test leaves nothing behind
   either.
2. Rows for a creation path always come from the API under test: the `201`, the row it
   wrote and the `302` that later reads it are the same row, and no other writer touched
   it.
3. A state the API cannot produce is the one exception, and an expired link is the only
   one: expiry is settable through `POST` but its minimum is 60 seconds, so a test cannot
   wait for it. That fake data lives inside `tests/e2e/` as an explicit fixture helper in
   the pillar's own package (`fixtures_test.go`) — it inserts exactly the row that test
   needs, with the owner connection, and the per-test cleanup of rule 1 removes it. Never
   a shared seed file, never a `db/` artifact, never something the compose service loads.
4. `db/` carries nothing for tests. If production ever needs initial data, that is a
   separate decision with its own artifact; replicating it for tests means copying it
   beside the tests or loading it from the test container's own startup, never pointing a
   test at the production seed.

The reason is unchanged and the exception does not soften it: a black-box pillar that
manufactures state stops testing the system and starts testing the shortcut, so the one
row a test manufactures is written by a helper a reader can find and removed by the test
that asked for it, while every other row still comes from the API. What follows from the
rules: the resolvability rule is proven in `link_test.go` (the aggregate, no database), the
uniform `404` it produces is proven in `tests/acceptance/` (whose in-memory repository can
hold an expired link because that double is ours and not the database), and `tests/e2e/`
now proves that same `404` end to end through the fixture helper. `is_active = false` stays
out of every pillar: it has no endpoint, because deactivating is post-MVP, so that branch
is not tested anywhere until its use case exists and its own task adds it.

### Test data

**The pattern is Object Mother as a thin façade over a Test Data Builder.** An Object
Mother alone needs one method per variant (`aValidLink`, `anExpiredLink`,
`anInactiveLink`, `aLinkWithALongURL`), and variants are combinatorial: with four
independent fields that is fourteen methods, most of them differing in one line. A builder
carries one default per field and one override per test, so a test names only what it
asserts.

The shape:

```go
func aLink() *linkBuilder {                     // the mother: a named entry point
    return &linkBuilder{code: "aB3xK9z", destination: "https://example.com/page", active: true}
}

func (b *linkBuilder) expired() *linkBuilder    { b.expiresIn = -60; return b }
func (b *linkBuilder) withCode(c string) *linkBuilder { b.code = c; return b }
func (b *linkBuilder) build(t *testing.T) domain.Link  // t.Helper(); real constructors only
```

The test reads as a sentence and only mentions the field it is about:
`aLink().expired().build(t)`.

**The principles that go with it**, one line each:

- irrelevant values: every field has a named default, and only the field the assertion is
  about is overridden;
- table-driven tests for a pure rule: the value objects' invalid inputs are a table of
  `input → reason code`, with no builder at all, because the test is the table;
- custom assertions: the duplication moves to the assertions if it is not answered there
  too, so the problem documents and the success envelope are asserted through one helper
  per shape;
- `t.Helper()` in every helper, so a failure points at the test's line;
- a builder per test: a builder reused across tests is hidden mutable state and an order
  dependency;
- **the builder goes through the real constructors** (`NewDestinationURL`, `NewShortCode`,
  `NewLink`), because a builder that fills the struct directly proves a state production
  cannot create. For `Link`, whose fields are unexported, this is forced by the language,
  and that is the reason a builder cannot accidentally bypass a rule here.

**Where each builder lives**:

| Location | What it holds |
| --- | --- |
| `internal/links/domain/*_test.go` | the domain builders, colocated with the types they build, used by the aggregate tests |
| `tests/acceptance/` | the `Link` builder that seeds the in-memory repository, which can hold any valid state including an expired one |
| `tests/e2e/` | two things that are not interchangeable: a JSON payload builder for the create request (`aCreateRequest().withDestination(...).build()`), used by every contract test, and the single fixture helper for the expired row |

**The antipatterns, named.** One mother method per variant, and combinatorics returns;
magic defaults nobody can see, which make the test stop saying what it proves; a builder
that assembles the struct without validation, which tests an impossible object.

**Builders are not shared across pillars.** A common fixtures package couples the two
pillars and is the `tests/support/` package this design deliberately does not have. The
small duplication between an e2e payload builder and an acceptance entity builder is
cheaper than that coupling.

When a second entry point exists, `tests/` gains one directory per entry point —
`tests/api/` and `tests/cli/` — so each transport's specifics are proven where they live,
while the two pillars keep asserting behaviour, not transports.

The two pillars do not overlap, and the difference is exactly one thing: e2e needs the real
database in Docker, acceptance needs no database at all. That is why there is no shared
fixture package — each pillar keeps its own helpers in its own package, in a
`harness_test.go` inside the pillar, with e2e's one fixture helper beside them in
`fixtures_test.go`, and acceptance keeps its in-memory repository there too.

**No double ships in a production package.** Nothing under `internal/` exists to serve a
test: no fake, stub or spy lives in a production package. The one double in the suite is the
in-memory `LinkRepository` that `tests/acceptance/` defines inside its own package; the e2e
pillar needs none, because it exercises the real pgx adapter against a real database. The
repository ships no test double at all: the acceptance double is the only one, and it lives
in its test package.

**The acceptance double is built to collide.** Its repository is a map keyed by `code`, and
`Save` returns the same conflict sentinel `data/link_pg_repository.go` returns when
`ON CONFLICT` skips the row, never an error type of its own, because the create use case
branches with `errors.Is` and would not see a look-alike. It also exposes
`FailNextSaves(n)`, which forces the next `n` saves to return that sentinel before one
succeeds; that knob, not the map, is the reason the double exists at all, because it is how
the retry up to five and the `code_generation_exhausted` it ends in are proven with no
database. A double that never collides leaves that branch untested.

Only `tests/e2e/` needs the database, so only it skips: it calls `t.Skip` naming
`TYNLO_TEST_DATABASE_URL` when that variable is unset. `tests/acceptance/` runs as part of
`make test`, with no Docker, no `TYNLO_TEST_DATABASE_URL`, and never skips for a missing
database.

`make test` runs `go test ./internal/... ./tests/acceptance/` with no Docker.
`make test-integration` starts the compose service, requires `TYNLO_TEST_DATABASE_URL`
and runs `go test ./...`, which is the only way `tests/e2e/` runs. It refuses to pass
without a database: the target fails with `TYNLO_TEST_DATABASE_URL is required` when the
variable is unset, because a skipped pillar that reports success is worse than a failed
target — it is invisible. The pillar itself still skips when `go test ./...` is invoked
directly without the variable. There is no other test target. Coverage is attributed
across the module with `go test ./... -coverpkg=./internal/...`.

**What `make check` holds shut.** Three checks, and the shape of the first two is the
contract. `go vet ./...` catches what the compiler tolerates. `go tool errcheck ./...`
fails on any returned error nobody checked, which is the machine half of the first
guarantee in §6: `_ =` on a call that returns an error is a defect, not a style choice.
`errcheck` is provided as a **tool dependency of the module** through Go's `tool`
directive — `go get -tool github.com/kisielk/errcheck` records it in `go.mod` — and it runs
as `go tool errcheck ./...`, with no separate `go install` step in CI and no `tools.go`
file, so the version that fails a build is the version the module pins. The third check is
the dependency-graph grep in the list below.

The honest limit: `errcheck` sees an error returned to a caller that ignores it. It cannot
see an error that a function swallows internally, which is why the rule exists beside the
tool: the checker holds the easy half, review and the code rule hold the rest.

**What this costs**, stated plainly because the earlier pillar layout claimed coverage this
one does not have:

- The import direction of §2 is not pinned by a test. `make check`'s dependency-graph
  step fails on the forbidden edges of rules 1 and 7 by piping
  `go list -f '{{.ImportPath}} {{join .Imports " "}}' ./...` through a grep. Its one
  allowed internal edge inside `domain/` is `domain` → `domain/valueobject`, and the
  reverse is forbidden by rule 1, because `valueobject` imports only the standard library.
  It is a target, not a package test: `go test` never runs it, and it fails the build only
  when someone runs `make check`, which the pre-commit hook or the CI step must do. Rule 5
  stays review-only, because all use cases share one package and no import edge tells
  them apart.
- The reserved-code list cannot drift from the literal routes: `internal/app` derives it
  from `engine.Routes()` at construction and hands it to `shared/idgen` as an option, so
  `healthz`, `livez` and `readyz` are refused because Gin registered them and `metrics`
  and `favicon` because they are named beside the derivation. What the derivation cannot
  catch is a route registered outside `internal/app/routes.go`, and that is visible in one
  file. `healthz` is seven base62 characters, so it is a code the generator could
  otherwise produce.
- The e2e pillar needs Docker and a running PostgreSQL, so it is the slow one and cannot
  run in `make test`. Acceptance proves behaviour only against an in-memory repository, so
  a defect that lives in the SQL is invisible there: it shows up in e2e, or not at all.

ADR-12 records the choice and the costs the black-box decision carried.

---

## 8. ADRs

**ADR-1 — Feature-first slices over layered packages.** *(accepted)*
`internal/domain`, `internal/usecase`, `internal/handler` is Clean Architecture by layer;
it forces every feature to spread across three shared folders and rebuilds the god service
the pattern was meant to avoid. Cutting by feature keeps a use case readable in one
screen and lets an adapter change without touching other features. Cost: some
`platform` imports repeat in each slice, and a genuinely shared invariant needs an
explicit home (`links/link.go`). Two levels, not one: a bounded context hosts the model and
its slices, and `links` is a context, not a feature. Accepted.

**Revision (ADR-13).** The tree is still cut by feature rather than by layer; ADR-13
replaces only the per-use-case slice directories inside the context.

**ADR-2 — Random base62 codes over a database sequence.** *(accepted)*
A sequence-derived code (Sqids) is shorter and collision-free, but it publishes volume and
lets anyone walk the code space. Random 7-char codes leak nothing; the cost is a
collision retry, which is a unique constraint plus five lines. Accepted.

**ADR-3 — `is_active` + `expires_at` instead of `DELETE`.** *(accepted)*
Hard deletes destroy history and let a code be silently reissued to a different
destination — the worst failure mode a shortener has. The columns exist from the first
migration even though the deactivate endpoint is out of the MVP, and `resolve` already
honours them. Accepted.

**Revision (ADR-17).** `expires_at` is now settable through `POST` with a relative TTL, and
`resolve_link` enforces both columns from the first release, so the earlier "no endpoint
sets them yet" caveat is closed. `is_active` still waits for its deactivate use case:
enforced on every lookup, set by nobody.

**ADR-4 — Surrogate `uuid` primary key with `code` unique.** *(accepted)*
Keeps `code` mutable for a future custom-alias feature without cascading changes.

**Revision (L29).** The surrogate key stays; it is a UUIDv7 now instead of a random UUID.
The reason is insert locality, and a sequence is still not the answer: a time-ordered
key lands at the right edge of the `links` index the way a sequence would, so its inserts
write WAL and dirty pages in order, while the reads are untouched because the hot path
looks up by `code` and never by `id`. Rejected alternative:
`bigint GENERATED ALWAYS AS IDENTITY`, cheaper per row and per foreign key, which loses
because it needs a `USAGE` grant on its sequence for `tynlo_app` and gives up opaque
identifiers across contexts, where an integer key leaks volume and invites enumeration.
Cost, named: 8 extra bytes per key and per foreign key, and the `uuidv7()` call verified
on the target server with `SELECT uuidv7();` before the migration is written (§3).

**ADR-5 — Same `404` for every non-resolvable code.** *(accepted)*
Uniformity beats diagnostic detail on a public endpoint.

**ADR-6 — Reserved-code blocklist.** *(accepted)*
`GET /:code` at the root makes route shadowing a real bug, not a theoretical one: `healthz`
is a valid 7-character base62 string. The generator refuses reserved words; keeping the
list tied to the registered routes is a review duty, not a test (§7, ADR-12).

**Revision (L26, L40).** The list is derived, not kept. `internal/app/routes.go` registers
every route on the engine with Gin's own API, and `internal/app/reserved.go` reads what Gin
actually registered — `engine.Routes()` — keeping the literal path segments and skipping
any segment that starts with `:`, plus the words that are not routes (`metrics`,
`favicon`). The result reaches `shared/idgen` through an option of `idgen.New`, and `idgen`
hardcodes no route word: it refuses exactly what it is given, plus whatever a later caller
adds. The review duty above is replaced by a construction that cannot desynchronise, and
the one way left to break it — a route registered outside `internal/app/routes.go` — is
visible in one file.

**ADR-7 — `pgx/v5` native pool, plain SQL, no ORM.** *(accepted)*
Three queries do not justify an ORM, and `pgxpool` gives explicit pool limits and
context propagation. Migrations are `.sql` files applied by a runner, never generated.

**ADR-8 — Click recording is deferred but designed now.** *(accepted)*
Recording clicks inline would put a write on the redirect hot path and double its
latency. When it lands it is asynchronous (bounded queue → batch insert), and the redirect
never waits for it. Not building it now, only reserving the shape.

**ADR-9 — Rate limiting is the first post-MVP task.** *(accepted)*
A public unauthenticated `POST` without a limit is an invitation to fill the table.
MVP ships to local/staging only; the limit lands before any public exposure.

**ADR-10 — No cache in the MVP.** *(accepted)*
A code lookup on a unique index is ~0.2 ms. Add a cache when a measurement asks for one,
not before; a cache would also complicate the `is_active` check.

**ADR-11 — Clean Architecture vocabulary, not hexagonal.** *(accepted)*
This project is Clean Architecture + Vertical Slice, as the user asked (L1, S2). The
interfaces in `internal/links/boundaries.go` are Clean Architecture boundaries
implemented by interface adapters, and the boundary is crossed by Dependency Inversion:
the domain and the use cases never import the adapter that serves them. "Ports and
adapters" is Alistair Cockburn's hexagonal vocabulary and is deliberately not used here;
it names the same idea, and borrowing it made these documents claim an architecture nobody
chose. `LinkRepository` keeps its name because "repository" is what Clean Architecture and
DDD call that instance. Two deviations from the book, stated plainly: there is no explicit
input-boundary interface for a use case, because in Go the consumer declares the interfaces
it needs and the concrete use case already imports nothing from the delivery layer, so the
interface would add ceremony without inverting anything; and controller and presenter are
collapsed into one file per use case in `api/`, because the project has one transport and
splitting them would only duplicate the error mapping.

**Revision (ADR-13).** The boundaries moved to `internal/links/domain/boundaries.go` and the
collapsed controller to `internal/links/api/`; the vocabulary and the inversion
argument are unchanged.

**ADR-12 — Black-box testing only: end-to-end plus acceptance.** *(accepted)*
The user chose concrete, tested outcomes over per-layer unit tests: every behaviour is
proven through the public HTTP contract against the real stack — `tests/e2e/` for the
contracts of §4, `tests/acceptance/` for the stories — plus one colocated file per domain
type and value object for the invariants HTTP cannot express, because a `ShortCode` cannot
be built invalid from outside its package and only a test in that package can prove it is
refused. The rejected alternative was the six-pillar pyramid with in-memory fakes
(`tests/usecase`, `tests/http`, `tests/persistence`, `tests/codegen`, `tests/support`): it
tested the shape of the code instead of the behaviour of the product, and it let a slice
pass green while the real SQL failed. Accepted costs, each named: slower feedback, because
every behaviour test needs a database; no automated guard on the import direction of §2; no
automated sync check between the reserved-code list and the routes registered in
`internal/app/routes.go`; no isolated test for config parsing, which only the boot path
exercises; and no fake-clock unit test for expiry, which is proven instead by
`link_test.go` against the aggregate and by the acceptance double, whose repository can
hold an expired link that the uniform `404` of §4 is asserted through (§7).

**Revision (L26, L40).** Two of the costs above are closed here rather than rewritten in the
body: the import direction of §2 has a guard now — `make check`, which runs `go vet`
plus a `go list` grep that fails on a forbidden edge, a make target and not a test — and
the reserved-code list can no longer drift from `internal/app/routes.go`, because the
derivation reads `engine.Routes()` after that file registered the routes. The other costs
stand as written.

**Revision (L44).** The config cost above is closed, not rewritten in the body: what it
recorded is now carried by one colocated test, `internal/platform/config/config_test.go`, a
table over the whole variable table of §6, driven by an explicit lookup so the process
environment is never read. The exception the black-box decision made grows from "domain
types and value objects" to "domain types, value objects, and the configuration parser",
for the reason §7 now gives: a parser that silently mis-parses is the one defect no pillar
can catch, because e2e hands the server process its environment and never reads a value
back and acceptance opens no environment at all, so the failure surfaces as a boot error in
an environment nobody tested. The remaining costs above stand as written.

**ADR-13 — Three explicit layers inside a bounded context.** *(accepted)*
The user chose explicit `domain/`, `data/` and `api/` directories inside every bounded
context over per-use-case slice directories (L7), because the three layers must be visible
without opening a folder, and because a use case's vertical path is greppable by its file
name: `create_link.go` in `domain/` and in `api/`. The decision replaces this rule, quoted
verbatim from the earlier §2: "The context is a namespace, not a layer.
`internal/links` holds the context's model and boundaries at its root; each child
directory is one complete slice owned by one use case. A shared `usecase.go`, a `handlers/`
or a `usecases/` directory inside the context reintroduces horizontal layers under another
name and is forbidden." Accepted costs, each named: the `domain` package holds every use
case, so nothing stops one use case from calling another — rule 5 of §2 is held by review,
not by the compiler; `domain` grows with every use case and becomes the largest package;
and the split point is a rule, not a promise — when `domain` exceeds roughly ten files, the
use cases move to `domain/<use case>/` while the model and the boundaries stay at the root
of `domain/`.

**Revision (L8).** `api/` is a single package rather than `dto/` plus `handler/`, and each
use case declares its own `Input` and `Output` in `domain/` so that no transport type enters
the domain package (§2 rules 3 and 6). `domain/`, `data/` and `api/` always exist, and rule
4 of §2 governs any further transport directory; every cost recorded above is unchanged.

**Revision (L10).** `domain/` gained two subpackages: `valueobject/`, holding `ShortCode`
and `DestinationURL` with their colocated tests, and `usecase/`, holding one file per use
case with its `Input` and `Output`. The seam this buys is real and compiler-enforced:
`domain` and `domain/valueobject` cannot import `domain/usecase`, and the use cases reach
`Link` only through its exported constructors and methods, so an invariant cannot be
skipped from application code. The split of the value objects adds nesting without a new
seam — a value object is already unconstructable in an invalid state thanks to private
fields and its constructor — and it is recorded as a deliberate grouping choice, not as a
protection. Rule 5 stays review-held: all use cases still share one package.

**Revision (L11).** File names state their layer through a suffix: `_uc` in
`domain/usecase/`, `_pg_repository` in `data/`, `_dto` in `api/dto/` and `_handler` in
`api/`, while the prefix stays the vertical path, so `grep -r create_link` still prints the
use case's whole path. `api/` holds the handlers, and its `dto/` subpackage holds the wire
types: the DTO is shared vocabulary that a second transport could reuse, a handler is
specific to its transport, so the handler lives in the transport package's root and the DTO
does not. The dependency runs one way, `api` imports `api/dto`, never the reverse. The file
names quoted in the body above, `create_link.go` in `domain/` and in `api/`, predate this
convention, and rule 8 of §2 supersedes them. `domain/`, `data/` and `api/` always exist,
and rule 4 of §2 governs any further transport directory; every cost recorded above is
unchanged.

**ADR-14 — Structured logs now, OpenTelemetry deliberately deferred.** *(accepted)*
The MVP ships `log/slog` with JSON output, a configured level and request ids, and no
tracing or metrics. OpenTelemetry is the chosen answer for observability when it lands, and
it is deferred because it is not one package but a set of pieces: a `TracerProvider` and
`MeterProvider` with a resource and exporters, a collector service in `docker-compose`, an
`otelgin` middleware in the request chain and an `otelpgx` tracer in the pool, plus the
sampling and endpoint configuration. None of that changes a single use case, and all of it
can be added without touching `domain/`, `data/` or `api/` if the layers stay honest.

Recorded now, deliberately, so that the shape is reserved: `internal/platform/telemetry/`
owns the providers, the resource, the exporters and the shutdown flush;
`internal/platform/logging/` gains one handler that reads the span from the context and
attaches `trace_id` and `span_id` to every record, importing the OpenTelemetry API only,
never our `telemetry` package.

Two traps are named so they are not discovered in an incident: with no endpoint configured,
`telemetry.New` must return no-op providers, otherwise the e2e and acceptance pillars try
to export to a collector that is not there; and the shutdown order is server, then pool,
then the tracer provider, because flushing the provider before the server stops loses the
spans of the last requests. Rejected alternative: instrumenting now, in the MVP, for a
service with no traffic to observe.

**ADR-15 — RFC 9457 problem details, one envelope for successes.** *(accepted)*
The user asked how errors would be handled inside the API and required the problem-details
standard, with correct responses sharing one structure too (L16). Errors are therefore
`application/problem+json` carrying the members §4 tabulates, and every non-empty success
body is `{"data": …}`. Rejected alternatives, each with the reason it lost: the previous
`{"error":{"code","message","reason"}}` shape, and bare response bodies. One standard and
one client parser beat two vocabularies on one origin, and the two things this project
needs beyond the standard's core — a stable `code` and the per-field `errors` array — are
exactly what RFC 9457 extension members exist for, so the standard carries them without a
fork. `code` is the discriminator, `type` its documentation URI, and `title` and `detail`
are free to be reworded.

Three costs, named honestly: problem+json is verbose for a CLI or a `curl` session, where a
flat one-line error would have read faster; the `data` envelope adds a level every client
must unwrap, including this repository's own tests; and a browser that mistypes a short
code receives a JSON problem document instead of a page, because content negotiation on
`Accept` is out of the MVP.

**ADR-16 — Distributed-ready decisions taken in the MVP.** *(accepted)*
The user asked what happens when the service runs on several servers behind a load
balancer (L20). The answer is not a second design: it is seven decisions taken now, while
there is one instance, because each one is expensive to retrofit and cheap to honour from
the first commit. `docs/system-design.md` is their deployment-level companion.

1. **Time is the database's, not each instance's.** `created_at` comes from the column
   default, and an expiry is computed in the same statement as
   `now() + make_interval(secs => $n)` (ADR-17).
   Rejected: application-generated timestamps, which order by whichever machine served the
   request and disagree across instances by however much their clocks do. Cost: the use
   case cannot stamp a row, so `created_at` reaches its `Output` only through the
   `INSERT … RETURNING`.
2. **Migrations are a deploy step, never a boot step.** A separate `make migrate` or an
   init job, guarded by `pg_advisory_lock` so concurrent runners serialise. Rejected:
   migrating on boot, because N replicas starting together race on the schema and the
   losers boot-loop. Cost: a deploy has two steps that can be run in the wrong order, so
   the ordering is a documented release procedure rather than a property of the binary.
   *Revision (ADR-19).* The runner is not part of `platform/postgres`: it lives in
   `internal/migrations` with a single connection, and `down` exists and is available in
   every environment behind `--yes` and a printed plan. The decision recorded above —
   migrations never run on boot — is unchanged.
3. **Liveness and readiness are two endpoints**, `/livez` and `/readyz`, with `/healthz`
   kept as the local database check; shutdown marks draining, waits the drain period, then
   stops. Rejected: one combined health endpoint, which cannot distinguish "this process
   is wedged, restart it" from "the database is briefly away, do not restart anything" and
   so turns a dependency blip into a fleet-wide restart. Cost: two more routes, one more
   draining flag, and a drain period that has to be tuned against the balancer's check
   interval.
4. **Pool sizing is a deployment constraint**: the fleet has to satisfy
   `instances × pool_max_conns < max_connections` with headroom, and the defaults `10` and
   `100` make that arithmetic readable where someone will read it. Rejected: leaving the
   pool at the driver default, which is sized for one process and exhausts a server at five
   replicas. Cost: one more environment variable, and a capacity ceiling computed per
   deployment instead of assumed.
5. **No local state**, so no sessions, no sticky routing, and the cache the MVP does not
   have must be shared when it arrives. Rejected: a local cache, which silently serves
   stale `is_active` after a deactivation lands on a different instance. Cost: the cache
   cannot be cheap per-process memory, which is precisely why ADR-10 waits for a
   measurement.
6. **Short codes need no coordination**: `crypto/rand` plus the unique constraint plus the
   retry is already safe across instances, which is why there is no sequence. Cost: a
   collision retry that stays in the code forever, and a code space wide enough to make it
   vanishingly rare — 7 base62 characters are.
7. **Duplicate creation is accepted**: no idempotency key, no unique constraint on the
   destination, so a timed-out client that retries gets two links. Recorded, not hidden;
   the post-MVP answer is an `Idempotency-Key` header. Cost: an occasional duplicate row
   and two codes pointing at one page, which is harmless and cheaper than the table the
   alternative needs now.

The single request-id decision belongs to the same shift: the id is a UUIDv7, so logs from
N instances sort by creation time without trusting any clock, and it is never a token (§6).

**ADR-17 — Expiry set by relative TTL, decided with the database clock.** *(accepted)*
The two open questions of §9 were answered together (L23). `resolve_link` enforces the
lifecycle from the first release: a link is resolvable when `is_active` is true and
`expires_at` is null or later than the database's current time, the rule lives in the
aggregate as `Link.IsResolvable(now)` and is not duplicated in the `WHERE` clause, and the
comparison uses the database's clock because the repository returns the row together with
`now() AS db_now` from the same query (ADR-16). Inactive, expired and unknown codes keep
the one `404` of §4, for the enumeration reason ADR-5 records.

`POST /api/v1/links` accepts an optional integer `expires_in_seconds`, bounded to 60
seconds and 315,360,000 seconds (ten years), with absent or `null` meaning no expiry. The
server computes the absolute value as `now() + make_interval(secs => $n)` inside the
`INSERT … RETURNING`, so the `expires_at` the response carries is the database's. Below the
minimum or above the maximum answers `422 invalid_expiry` with `reason` `ttl_too_short` or
`ttl_too_long`; a value that is not an integer fails binding before the use case runs and
answers `400 invalid_json`.

Rejected alternatives, each with the reason it lost: an absolute `expires_at` sent by the
client, which makes the field's correctness depend on a clock the server does not own — a
skewed client creates an already-expired link or one that lasts forty years and never
notices; and no expiry field at all in the MVP, which would leave the columns reachable
only through `psql`, so `expires_at`, the TTL bound that sets it and the redirect rule
that honours it would all ship unproven against real traffic.

Four costs, named: one more request field to validate, with two reasons and a bound
that belongs to the product rather than to HTTP; a client cannot pin a calendar date,
only a duration, so "expires on the first of January" is arithmetic the client does and a
race the server owns; the response has to return the computed absolute value, because the
client cannot derive it from its own clock; and `resolve` reads the clock from the
database on every lookup, one more column on an index read the query was already doing.

Revision to ADR-16 item 1: the interval is now `make_interval(secs => $n)`, with the TTL
bound as an integer instead of an interval handed in as a parameter. The decision
itself — time comes from Postgres — is unchanged.

**ADR-18 — The composition root is a package, not `main`.** *(accepted)*
The tree is assembled in `internal/app`, which exports `New(ctx, cfg, opts) (*App, error)`
and returns an `App` with every route of `internal/app/routes.go` already registered and its
`Engine()`, `Server()` and `Shutdown()` available. `cmd/api` calls it with zero options and
gets the production adapters; `tests/acceptance/` calls it with the in-memory
`LinkRepository` set. Nothing else constructs a dependency.

The reason is mechanical: `cmd/api` is `package main`, and a `package main` cannot be
imported. While the wiring lived there, the acceptance pillar had two ways to obtain a
working application, and both were wrong. Run the real process: that needs the database, so
it is `tests/e2e/` under another name and the pillar stops being the one that needs no
Docker. Copy the wiring into the test: that is a second composition root, it drifts from
the first one, and it proves a tree production never builds. A package the binary can import
removes the choice — the pillar composes the tree production composes, with one collaborator
replaced.

Rejected alternatives, each with the reason it lost: acceptance through a real process and a
real database, which duplicates e2e and destroys the "no database at all" property the two
pillars split on (§7); deleting the pillar, which leaves the business stories — shorten then
follow, a rejected request consuming no code, an unknown code indistinguishable from a
never-created one — proven nowhere; and duplicating the wiring inside `tests/acceptance/`,
which compiles green while the production wiring is broken, the exact failure this pillar
exists to catch.

Three costs, named: `internal/app` is one more `internal/` entry that is not a bounded
context, so a reader of the tree finds a package holding no domain knowledge next to the
ones that hold it; the options struct must stay small, because the moment it grows a field
per adapter it becomes a second configuration surface, competing with `platform/config` and
winning, since only part of it is validated; and the production wiring path is exercised by
tests through one substituted field, so an error in the collaborators around it — the pool,
the code generator — is invisible to the pillar and surfaces in e2e or in production.

**ADR-19 — Migration tooling is its own package, and `down` exists everywhere.** *(accepted)*
The user drew the line the earlier design had blurred (L27): controlling the migrations and
using the database are two concerns, and a production incident has to be reversible. So the
application's database access and the migration tool are two packages with two connection
shapes, and rollback is not a development-only affordance.

`internal/platform/postgres` is the application: pool construction sized by
`TYNLO_POOL_MAX_CONNS`, the readiness ping, database health, `pgxpool`, imported only by the
composition root. `internal/migrations` is the tool: it discovers `db/migrations/*.sql`,
applies them under `pg_advisory_lock`, records `schema_migrations`, provides `up`, `down`,
`status`, `validate` and `version`, and `cmd/migrate` is its CLI. Neither imports the other:
the application never imports the migration tool, and the tool never opens a pool. It opens
one `pgx.Conn`, and the reason is arithmetic before it is taste: a migration run lasts
seconds and needs exactly one connection, while a pool opened by the CLI competes for
`max_connections` with the replicas that are serving traffic — the exact resource the fleet
budget of ADR-16 item 4 already spends on requests.

`down` is available in every environment, production included, because a migration that
breaks production has to be reversible and the alternative — restore the whole database for
one bad `DROP INDEX` — is far more expensive than the reversal. It requires `--yes` and
prints its plan first, naming the tables and columns it drops: that is a guard against the
accident, never a veto by environment, and nothing in the tool inspects what it is connected
to. It is also honest about what it cannot do: schema rollback and data recovery are
different things, a `down` that drops a table does not bring the rows back, and restoring
data is `pg_restore` of a backup. The tool promises a reversible schema statement by
statement and promises nothing about the rows a statement destroyed.

Rejected alternatives, each with the reason it lost: the runner inside `platform/postgres`,
as it was, which forces `cmd/migrate` to import the application's infrastructure and hands a
one-connection CLI the shape of a serving process; migrations run on boot, because N
replicas starting together race on the schema and the losers boot-loop (ADR-16 item 2); and
forward-only with restore as the only way back, which makes every small mistake an incident
of the size of the database.

Two costs, named honestly: paired files double the SQL to maintain, so every schema change
is written twice and reviewed twice, and the `down` of a migration can be wrong or
data-losing even when it runs cleanly — a `DROP COLUMN` succeeds whether or not anyone
needed those values. That is why it prints its plan and demands `--yes` rather than trusting
the reviewer to remember what a file does.

**Revision (L28).** Three corrections to the body above, which stands as written. A file may
declare itself non-transactional with `-- tynlo:no-transaction` as its first line, and then
`schema_migrations` gains `dirty`: the row is inserted first with `dirty = true`, the
statements run outside a transaction, and the row is marked clean on success, so a declared
file that fails half-way leaves a dirty row that every later `up` refuses to advance past.
That adds a sixth subcommand, `force <version>`, which marks a hand-repaired version applied
and clean behind `--yes` and a printed warning, and it makes `down` refuse while the target
version is dirty. And the tool no longer shares the application's role: `cmd/migrate`
connects as `tynlo_owner` with `TYNLO_MIGRATE_DATABASE_URL`, while `cmd/api` and every
replica connect as `tynlo_app` with `TYNLO_DATABASE_URL` and cannot change the schema
(ADR-20). The single connection, the advisory lock, the checksums, the plan and `--yes`
before `down`, and the package boundary the body draws are unchanged.

**ADR-20 — Two database roles: the serving role cannot change the schema.** *(accepted)*
The user asked for the application and the migrations to connect with different privileges
(L28): one user that runs the published statements, another that changes the schema.
`tynlo_owner` owns the schema and is used by `cmd/migrate` alone, from
`TYNLO_MIGRATE_DATABASE_URL`; `tynlo_app` is the serving role, used by `cmd/api` and every
replica from `TYNLO_DATABASE_URL`, with `CONNECT` on the database, `USAGE` on the schema and
`SELECT`, `INSERT` and `UPDATE` on `links` — no `DELETE`, no `TRUNCATE`, no DDL (§6). The
compose service sets `POSTGRES_DB=postgres` and `POSTGRES_USER=postgres`, so it creates
only its own bootstrap database; the roles and the two databases are created by
`db/initdb/01_roles.sql`, which the Postgres container runs on first start, and never by a
migration: creating a role needs `CREATEROLE`,
and a migration run must not hold that right. `0001` still issues the explicit `GRANT`s for
`links`, so the privilege is visible in the migration that creates the table, and the init
script's default privileges mean a future table needs no second grant.

Rejected alternative: one role with DDL, which is simpler — one secret, one URL, and no
grant to remember when a migration adds a table. It loses because it makes any injection or
any leaked credential a schema-wide incident: the serving role could `DROP TABLE links`, and
the only thing between a defect and a destroyed schema would be the care with which the
application assembles its SQL. Splitting the roles does not stop an injection; it bounds
what one costs.

The cost, named: two secrets to rotate instead of one, two connection strings in every
environment, and a grant to remember whenever a migration adds a table — which is why the
default privileges are set for tables and why `make db-check` exists. `db-check` connects as
`tynlo_app` and asserts the boundary rather than trusting it: `CREATE TABLE` must fail,
`DELETE FROM links` must fail, and a `SELECT`/`INSERT`/`UPDATE` round trip must succeed,
printing each result and exiting non-zero on any deviation. A grant that silently disappears
is a production incident; a failing `db-check` is a red target before the deploy.

**ADR-21 — Errors are captured by construction, not by discipline.** *(accepted)*
The user asked where the application captures its errors, because the design described how
an error is formatted once it reaches the transport and said nothing that keeps it from
being lost on the way. The answer is five guarantees, each with a mechanism and something
that enforces it (§6): no error is discarded, held by `errcheck` inside `make check`; an
unknown error has a destination, because the sentinel mapping of `links/api` carries a
mandatory `default` branch that answers `500 internal_error` with a generic `detail` and
logs the cause chain; a panic inside a request is contained by `Recovery`, which answers
`500` and writes the one `error` record with the cause; a panic outside a request is
contained by a `defer recover` at the entry of every goroutine the service starts, which
logs the cause and keeps the process alive; and a failure at boot or shutdown is reported,
because `main` prints every problem to stderr and exits `1` before serving, while a cleanup
failure is logged and never changes the exit code of the primary failure.

Rejected alternative: a `c.Errors` Gin channel, the framework's own error collector. It is
a second path building the same response — a transport that renders from `c.Errors` beside
the one that renders from the sentinel mapping — and two paths for one document diverge:
the `default` branch, the level rule and the single record per failed request would each
exist twice, and the day the two disagree the client sees whichever one the handler took.

Rejected alternative: a central error middleware that renders responses. It duplicates
`problem_handler.go` without adding a guarantee: the mapping from sentinel to
`{status, code, title}` is already one file beside the handlers that use it, the middleware
would need the same table and the same record call, and the only thing it buys — one place
to forget the `default` branch instead of another — is not a guarantee.

The costs, named: a tool dependency in the module, `github.com/kisielk/errcheck` recorded
in `go.mod` through the `tool` directive and run by `make check` as
`go tool errcheck ./...`; a `default` branch that must be remembered whenever the catalog
grows, with an e2e case that provokes a failure outside it so forgetting shows up as a
wrong document rather than as nothing; and a rule for goroutines that no code enforces yet,
because the MVP starts none — it lands before the first goroutine exists, when the cost of
adding it is one line at that goroutine's entry.

**Revision (L37).** The single writer is now an adapter over a handler type that returns an
error, so the guarantee moved from "the handler remembers to call it" to "the signature
gives it no choice": every route of `links/api` is written as
`Handler func(c *gin.Context) error`, `Problems.Wrap` is the only thing gin registers, and
a returned error reaches `Problems.Render` — the document and the one `error` record — with
no handler holding a status to choose. The rejected alternatives above stand as written, and
`c.Errors` is even less attractive now, because the adapter already is the one place: a
second path would be the only other one, and the divergence the body names would start on
its first day.

**ADR-22 — The schema holds identity; every validation lives in the domain.**
*(accepted)*
The user read the `CHECK` constraints as business logic hidden in a migration (L35), and
then the code format with them: a seven-character pattern is validation like any other
(L36). Rules a product owner will want to reword were nailed into a table that will
already hold data, so every adjustment became a migration on a populated table instead of a
code change with tests. The decision is that the schema holds identity and nothing else:
the primary key, the unique index on `code`, and `NOT NULL` where an empty value would be
meaningless. No column rule is expressed in SQL.

Kept: `NOT NULL` on every column with no meaningful empty value, and `UNIQUE (code)`,
which is not a validation but the collision detector and the only index the hot path reads.

Removed, each with what replaced it:

| Removed constraint | What replaced it |
| --- | --- |
| `links_destination_len` — `char_length(destination_url) BETWEEN 1 AND 2048` | the 2048-byte bound of `internal/links/domain/valueobject/destination_url.go`, reported as the `too_long` reason of §4 |
| `links_destination_shape` — `destination_url ~* '^https?://[^[:space:]]+$'` | the scheme, host, credential, self-reference, whitespace and control-character rules of that same value object, each with its own reason |
| `links_code_format` — `code ~ '^[0-9A-Za-z]{7}$'` | `ShortCode` in `internal/links/domain/valueobject/shortcode.go`, the only constructor of that value, so every code that reaches the table was already validated by the type that owns the rule |
| `links_expires_after_created` — `expires_at IS NULL OR expires_at > created_at` | the TTL bounds of `create_link` (60…315,360,000 seconds) plus a single-statement `INSERT` that computes `now() + make_interval(secs => $n)` against the same `now()` which fills `created_at`, so the ordering cannot be violated through the API (ADR-17) |

Rejected alternative: keeping those rules in SQL. `octet_length` instead of `char_length`
would have made the length check agree with the domain's byte count, which `char_length`
does not — a multi-byte destination passes 2048 characters and exceeds 2048 bytes — and
`NOT VALID` plus a later `VALIDATE CONSTRAINT` would have added a rule to a populated
table without taking a long lock. It loses because both refinements optimise the migration
this decision removes: every rule kept in SQL must also exist in Go for the message the
client reads, the two drift the day one is reworded, and the constraint is the copy that
cannot be tested by the pillar that owns the behaviour. `NOT VALID` also leaves a window
where the constraint is declared and not enforced, which is a schema that lies about what
it guarantees.

The costs, named: the database rejects nothing the application would refuse, so anything
that writes outside the application — an operator's `psql`, an import, a future worker —
can store a 5 MB destination, an `ftp://` one, or a code outside the seven-character base62
format. The failure mode of that last one is benign and silent, because `GET /:code`
matches one segment, so such a row is a `404` and never a crash. Every rule now exists in
exactly one place, so tests rather than the schema keep them honest, and a rule nobody
tests is a rule nobody enforces. Adding a constraint later on a populated table is still a
migration, which this decision makes the rare case rather than the reflex.

What makes the split safe is who writes. The application is the only writer of `links`:
`tynlo_app` holds `INSERT` and no DDL (ADR-20), so the validation that matters runs on
every test run instead of being assumed.
`tests/e2e/` creates every row a create-path assertion reads through the API; its only own
write is the expired row a fixture helper declares and the test's `t.Cleanup` removes, so a
row written outside the application is an operator's `psql`, a future worker's, or that
declared fixture, and never a test's shortcut. A constraint that fires at runtime is
therefore a defect and not client input. The only one that can fire is `23505`, the unique
code, which `create_link` treats as a collision and retries; anything raised past that
retry is wrapped by `links/data`, answered as `500 internal_error` with a generic `detail`
and recorded with its cause chain (§6). A `23514` would itself be evidence that someone
added a `CHECK` this decision does not allow.

---

## 9. Open questions

1. `resolve` honours `is_active` and `expires_at` even though no endpoint sets them yet.
   Keep that, or defer the columns to the deactivate use case?
   **Decided: keep them, and enforce them from the first release.** A link is resolvable
   when `is_active` is true and `expires_at` is null or later than the database's current
   time; the rule is `Link.IsResolvable(now)`, fed by `now() AS db_now` from the same
   query, and the uniform `404` of §4 answers inactive, expired and unknown codes alike
   (ADR-17).
2. Should `POST /api/v1/links` accept an optional `expires_at` from the caller? The column
   exists and the redirect already enforces it, so this is nearly free — but it is a
   contract others will consume.
   **Decided: yes, as a relative TTL, never a timestamp.** The request takes an optional
   integer `expires_in_seconds` between 60 and 315,360,000, the `INSERT … RETURNING`
   computes `now() + make_interval(secs => $n)`, and the response carries the absolute
   value the database produced (ADR-17).
3. Rate limit identity for anonymous callers: per IP, per API key (future), or a signed
   cookie?
4. Product domain for short links: `tynlo.link` or the same host under `GET /:code`?
   **Decided: deferred to configuration, not decided in code.** `TYNLO_BASE_URL` carries the
   domain per environment — `http://localhost:8080` in development and in `example.env`,
   the file a new checkout copies to `.env`, named without the leading dot so tooling that
   refuses to write dotenv paths can still maintain it, and the real domain chosen at
   deploy time — and every short URL, the `Location` of §4 included, is built from it.
