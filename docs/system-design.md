# tynlo — system design

Deployment-level companion to `docs/design.md`. Same service, seen from outside the process:
what it talks to, how it behaves when there is more than one of it, what happens when a part
of it fails.

Status: design approved, no code written. Every decision here is recorded in
`docs/design.md` (ADR-16 for the distributed ones) and named once, in the document that owns
it.

---

## 1. Purpose and scope

This document answers four questions and nothing else: where the service is deployed and
what surrounds it, how a request travels through it at runtime, what happens when one of its
parts fails, and what has to be true before it scales from one instance to several. It holds
the context and component diagrams, the two runtime sequences, the deployment topology, the
failure-mode table and the observability model. Code structure, package rules, HTTP
contracts, the data model and the reasoning behind every rejected alternative stay in
`docs/design.md`; where this document needs one of those, it points at the section
instead of restating it.

## 2. Context diagram

Six boxes, two of them planned. The service is the only box that runs our code; everything
else is infrastructure it is deployed with.

```mermaid
flowchart LR
    client["Cliente<br/>navegador · curl · servicio"]
    lb["Balanceador de carga<br/>(planeado)"]
    tynlo["Servicio tynlo<br/>binario Go sin estado<br/>N instancias"]
    pg[("PostgreSQL 18<br/>fuente de verdad")]
    sink["Colector de logs<br/>líneas JSON"]
    otel["OTel collector<br/>(planeado, ADR-14)"]

    client -->|"Envía HTTPS"| lb
    lb -->|"Reparte requests"| tynlo
    tynlo -.->|"Devuelve la respuesta"| lb
    tynlo -->|"Lee y escribe links"| pg
    tynlo -->|"Envía registros JSON"| sink
    tynlo -.->|"Exportará spans"| otel
```

Mermaid source: [`diagrams/tynlo-context.mmd`](diagrams/tynlo-context.mmd) · rendered image: [`diagrams/tynlo-context.svg`](diagrams/tynlo-context.svg) · Graphviz source: [`diagrams/tynlo-context.dot`](diagrams/tynlo-context.dot)

PostgreSQL is a single primary in the MVP and stays one until a measurement says otherwise
(§8). The log sink ships nothing back: logs are written to stdout and read by someone or
something else (§7). The OpenTelemetry collector is drawn because the shape is reserved and
because it explains what a trace would cross — it does not exist yet (ADR-14).

## 3. Component diagram

Inside the instance, the arrows follow the dependency rule of `docs/design.md` §2: transport
points inward, the domain points at nothing, and only `links/data` and `platform/postgres`
reach PostgreSQL. The migration tool is drawn as its own cluster because it is a separate
binary with a single connection, never part of the serving instance.

```mermaid
flowchart TB
    client["Cliente<br/>navegador · curl · servicio"]
    lb["Balanceador de carga<br/>(planeado)"]

    subgraph inst["Instancia tynlo (cmd/api) — stateless, reemplazable"]
        server["platform/server<br/>Gin engine · middlewares<br/>RequestID → AccessLog → Recovery<br/>/livez · /readyz · drenaje"]
        handler["links/api<br/>handler + dto<br/>problem_handler: formatea y registra el error una sola vez"]
        uc["domain/usecase<br/>create_link_uc · resolve_link_uc<br/>lógica de aplicación"]
        domain["domain + valueobject<br/>Link · ShortCode · DestinationURL<br/>invariantes del negocio"]
        data["links/data<br/>link_pg_repository<br/>SQL con ON CONFLICT + retry"]
        logging["platform/logging<br/>slog JSON<br/>request_id desde el contexto"]
        problem["shared/problem<br/>encoder problem+json<br/>RFC 9457 + type URI"]
        pgconf["platform/postgres<br/>pool · ping de readiness<br/>health de la base"]
    end

    subgraph tool["Herramienta de migraciones — nunca en el arranque"]
        cli["cmd/migrate<br/>up · down · status<br/>validate · force · version"]
        migrations["internal/migrations<br/>archivos .up/.down<br/>advisory lock · checksums"]
    end

    subgraph infra["Infraestructura"]
        pg[("PostgreSQL 18<br/>fuente de verdad<br/>now() del servidor")]
        sink["Colector de logs<br/>una línea JSON por registro"]
        otel["OTel collector<br/>spans y métricas<br/>(planeado, ADR-14)"]
    end

    client -->|"Envía HTTPS"| lb
    lb -->|"Reparte requests"| server
    server -->|"Despacha la ruta"| handler
    server -.->|"Pregunta readiness"| pgconf
    handler -->|"Llama Execute(ctx, Input)"| uc
    uc -->|"Construye y valida"| domain
    uc -->|"Pide y guarda vía LinkRepository"| data
    data -->|"SELECT / INSERT"| pg
    pgconf -->|"Pool · ping · health"| pg
    cli -->|"Despacha el subcomando"| migrations
    migrations -->|"Aplica .up y .down bajo advisory lock"| pg
    server -->|"access record"| logging
    handler -->|"error record"| logging
    uc -->|"eventos de negocio"| logging
    handler -->|"Codifica el problem doc"| problem
    logging -->|"JSON a stdout"| sink
    otel -.->|"Instrumentará spans"| server
```

Mermaid source: [`diagrams/tynlo-system.mmd`](diagrams/tynlo-system.mmd) · rendered image: [`diagrams/tynlo-system.svg`](diagrams/tynlo-system.svg) · Graphviz source: [`diagrams/tynlo-system.dot`](diagrams/tynlo-system.dot)

Two edges are worth reading twice. `platform/postgres` reaches PostgreSQL without going
through `links/data`, because the pool and the readiness ping are the application's business
and not the repository's; the migration tool reaches PostgreSQL through its own edge, drawn
in its own cluster, with a single connection; `links/data` reaches it on its own, because
the SQL for links belongs to the adapter that owns links. Both are wired by `internal/app`,
the composition root, which `cmd/api` calls and which is deliberately absent from the
diagram: it constructs, it is not a component any request touches. It is three files,
because it holds three responsibilities — `app.go` constructs the tree and returns the
engine, `routes.go` registers every route with Gin and nowhere else, and `reserved.go`
derives the reserved codes from `engine.Routes()`.

Maintenance: the `.dot` file is the source of the `.svg`, the `.mmd` file is the source of
the inline diagram above, and both describe the same graph. A change to one requires the
same change to the other plus a `dot -Tsvg` run over the `.dot` file that changed.

## 4. Runtime view

Two flows, numbered. Each step names what can fail there and how that failure surfaces — a
status plus the `code` the client receives (`docs/design.md` §4).

### `POST /api/v1/links`

| # | Step | What can fail here, and how it surfaces |
| --- | --- | --- |
| 1 | **Bind** — Gin binds the body into `CreateLinkRequest` with unknown fields disallowed | malformed JSON, unknown field, a missing `url` or a non-integer `expires_in_seconds` → `400 invalid_json`, no `errors` array |
| 2 | **Translate** — the handler copies the DTO into `usecase.CreateLinkInput` | nothing: a field copy cannot fail |
| 3 | **Use case** — `DestinationURL` is built and collects every rule it violates, and `expires_in_seconds` is checked against its bound | any validation failure → `422 invalid_url`, `reason` naming the first rule and one `errors` entry per violation; a TTL outside 60…315,360,000 seconds → `422 invalid_expiry`, `reason` `ttl_too_short` or `ttl_too_long`; the rejection happens here, before any insert, because the schema validates neither field (`docs/design.md` §3, ADR-22) |
| 4 | **Code generation** — `CodeGenerator` samples 7 base62 characters and refuses reserved words | after five consecutive collisions → `500 code_generation_exhausted` |
| 5 | **Aggregate** — `Link` is built from the two valid value objects | nothing: an invariant already held, so the constructor has no rejection left to make |
| 6 | **Repository** — `INSERT ... ON CONFLICT (code) DO NOTHING … RETURNING`, up to five attempts, with the expiry computed in that same statement as `now() + make_interval(secs => $n)` so `created_at` and `expires_at` are read back from the database clock | a conflict returns to step 4; an unreachable or exhausted pool → `500 internal_error` with a generic `detail` and the pgx cause only in the log record; the only constraint on the table is `UNIQUE (code)`, so any other constraint firing here is a `500 internal_error` defect and never a `422` (`docs/design.md` §6, ADR-22) |
| 7 | **Response** — the handler writes `201`, `Location: <TYNLO_BASE_URL>/<code>` and the `data` envelope | a write error after the headers are sent is not recoverable and is recorded by the access record, not by a second document |
| 8 | **Records** — the use case logs `created link` with the `code`, the middleware closes the access record | a panic anywhere above is caught by `Recovery` → `500 internal_error`, one access record with status `500`, one `error` record carrying the cause |

### `GET /:code`

| # | Step | What can fail here, and how it surfaces |
| --- | --- | --- |
| 1 | **Route** — the literal routes (`/livez`, `/readyz`, `/healthz`) are matched first, then `GET /:code` | no route at all → `404 not_found` from `NoRoute`; a known path with the wrong method → `405 method_not_allowed` |
| 2 | **Use case** — `ResolveLink.Execute` receives the code | nothing at this step: the route pattern already bounds it to one path segment |
| 3 | **Repository** — `SELECT ..., now() AS db_now WHERE code = $1`, an index lookup on `links_code_unique`, so the row and the clock arrive from one statement | no row → the uniform `404 not_found`; an unreachable pool → `500 internal_error`, never a `404`, because "the database is down" must not look like "the code never existed" |
| 4 | **Resolvability rule** — `is_active` must be true and `expires_at` must be later than the `now()` the query itself returned | inactive or expired → the same `404 not_found`, byte for byte; distinguishing them would confirm that a code once existed |
| 5 | **Response** — `302` with `Location` set to the stored destination | nothing: the destination was validated at creation, so the read path re-validates nothing and rewrites nothing |
| 6 | **Records** — the use case logs `resolved code` with the `code`; the `404` writes one error record at `debug`, the access record is written either way | a panic is caught by `Recovery` → `500 internal_error`, same records as above |

The `404` of step 3 and the `404` of step 4 are the same response because they are the same
decision from the client's side: this code does not resolve.

## 5. Deployment topology

**Today.** One instance, `docker-compose.yml`, PostgreSQL in a container, logs on
stdout. The `Makefile` drives it: `make migrate` (`cmd/migrate up`), `make migrate-down`
(`cmd/migrate down`), `make migrate-status` (`cmd/migrate status`), `make run`, `make test`,
`make test-integration`, `make check`. `cmd/migrate` is the CLI of `internal/migrations`, a
package of its own that opens one connection and never a pool; neither it nor
`internal/platform/postgres` imports the other. This is the shape the e2e pillar of
`docs/design.md` §7 runs against.

**Two roles, two secrets.** The service connects as `tynlo_app`, which can read and write
`links` and cannot change the schema, using the secret behind `TYNLO_DATABASE_URL`. The
migration tool connects as `tynlo_owner`, which owns the schema and issues the grants, using
the secret behind `TYNLO_MIGRATE_DATABASE_URL`; the rollout job that runs `cmd/migrate up` is
the only holder of that owner credential. The instance never reads it, so a compromised
replica finds a role that cannot drop a table (`docs/design.md` §6, ADR-20).
`make db-shell` opens `psql` as the owner and `make db-shell-app` as the serving role;
`make db-check` asserts the boundary by connecting as `tynlo_app` and expecting
`CREATE TABLE` and `DELETE FROM links` to fail.

**Target.** N stateless instances behind a load balancer, one PostgreSQL, logs shipped to a
sink. Nothing about the code changes; the differences are configuration, ordering and
operations, and each one is already a decision in `docs/design.md` §6:

| Concern | Today (one instance) | Target (N instances) |
| --- | --- | --- |
| `TYNLO_BASE_URL` | one value everywhere | must be the balancer's public URL, identical on every instance, because it both builds `short_url` and is rejected as a destination host |
| Pool sizing | whatever one process opens | `TYNLO_POOL_MAX_CONNS` per instance, with `instances × pool_max_conns < max_connections` and headroom (§6) |
| Migrations | `make migrate` (`cmd/migrate up`) by hand; `make migrate-status` prints applied and pending versions | a job or init step that runs `cmd/migrate up` to completion before the rollout starts — the only place the `tynlo_owner` credential is used — never on boot, always under `pg_advisory_lock`; the runner is the separate `internal/migrations` package with one connection, `cmd/migrate down --yes` reverses a bad migration in production exactly as it does locally, and `cmd/migrate force <version> --yes` marks a hand-repaired version applied and clean when a declared non-transactional file failed half-way |
| Instance removal | the process gets a signal | the balancer stops sending once `/readyz` fails, then the drain period elapses before connections close |
| Sticky sessions | not used | still not used, and not needed: nothing that matters is in the instance |
| Health checks | `curl /healthz` | the balancer polls `/readyz`; the orchestrator polls `/livez` for liveness and restarts only that |
| Logs | read on the terminal | shipped to a sink, ordered by `request_id` because the id sorts by creation time |

What does not change, and this is the point of the table being this long: the code, the
schema, the HTTP contracts, the domain invariants and the three record kinds. The second
instance is a configuration change because the seven decisions of ADR-16 were taken while
there was one.

## 6. Failure modes

| Failure | Detection | Effect on a client | Mitigation |
| --- | --- | --- | --- |
| PostgreSQL unreachable | `/readyz` answers `503 db_unavailable`; pool acquisition errors appear in the error records; the instance drops out of rotation | create answers `500 internal_error`, resolve answers `500 internal_error` — never a `404`, because a redirect must fail closed and must not claim a code never existed; the `detail` is generic and names nothing internal, because no sentinel matches, so the `default` branch of the mapping in `links/api/problem_handler.go` answers and the pgx cause lands only in the `error` record, joined to the response by `request_id` | the primary restarts under its own policy; readiness removes the instance from the balancer so it stops taking traffic it cannot serve; migrations wait for the lock instead of competing |
| One instance killed (`SIGKILL`, OOM, a panic in code the service did not wrap) | the balancer's health check fails and connections are reset; the access record of the last request on that instance simply ends | in-flight requests fail with a connection reset, not a `5xx`; nothing else notices, and no data is lost because nothing lives in the instance. A panic inside a request is not this row: `Recovery` contains it, answers `500 internal_error` with a problem document and writes the one `error` record carrying the cause | run at least two instances; retry at the balancer only connection-level failures, and only for `GET`, because a retried `POST` creates a second link |
| Slow query | `duration_ms` in the access record and `pg_stat_activity`; the lookup is an index read, so a slow one means a lock or a saturated primary | latency rises until the client times out, and a timed-out create retried by the client leaves a duplicate (§8) | `statement_timeout` on the pool, a bounded pool so waiting requests queue instead of piling connections onto the database, and one query on the hot path |
| Health check flapping | alternating `200` and `503` on `/readyz` samples, access records from the same instance at irregular intervals | some requests fail while the balancer decides; the strict format check on the id means a retried request is still traceable | require consecutive failures before removal, set the drain period longer than the balancer's interval and removal timeout, and check the database with one ping rather than a query |
| A create request the domain refuses | one `error` record at `info` carrying the returned `code` and `reason`, plus the access record whose status is `422` | the client receives `422 invalid_url` or `422 invalid_expiry` and nothing is written: the rejection happens in the domain, before any insert, so no constraint can refuse a request the API accepted — a constraint firing at runtime is a `500 internal_error` defect, never a `422` | nothing for the client's mistake; that the schema validates nothing of its own is held by the e2e pillar, which creates every creation row through the API and proves the expired `404` with the one row its own fixture helper inserts and removes per test, and by `link_test.go` and the acceptance double for the resolvability rule (`docs/design.md` §6, §7, ADR-22) |
| Client retry after timeout | two rows with the same destination within seconds, two `created link` events with different codes | the client ends up with two links, both valid | accepted MVP behaviour, recorded in ADR-16; the post-MVP answer is an `Idempotency-Key` header with a table of stored responses |
| Migration failure | the migrate job (`cmd/migrate up`) exits non-zero and the advisory lock is released; the rollout does not start | none: the previous instances keep serving the previous schema | migrations run before the rollout, each transactional file in its own transaction together with its `schema_migrations` row, so a failed transactional file leaves nothing recorded and no dirty row; a file that declared `-- tynlo:no-transaction` is the one case that can leave one, and the row below covers it; a migration that breaks production is reversed with `cmd/migrate down --yes`, which prints its plan first and reverses the schema, not the data; no instance boots a half-migrated schema because no instance migrates |
| A non-transactional migration failed half-way (`-- tynlo:no-transaction`) | `cmd/migrate status` shows that version `dirty`, and every later `up` refuses to advance past it | none: the deploy stops, and the running instances keep serving the previous schema, which they never migrated | a human inspects the half-applied statements, repairs the database by hand, then runs `cmd/migrate force <version> --yes`, which records it as applied and clean; `down` refuses while the version is dirty, because reverting over a state the tool cannot read is how a schema becomes unreadable (`docs/design.md` §6, ADR-19) |
| Clock skew inside one node | `created_at` values and request-id order disagree for the same period, or logs of one instance drift against the sink's timestamps | none | every persisted timestamp comes from the database clock and request ids sort by their own creation time, so ordering never depends on an instance clock; NTP stays an operations duty for TLS validity, not for data |

## 7. Observability

Three record kinds, and the same three whether there is one instance or ten
(`docs/design.md` §6): the **access record**, written by `platform/server` for every
request, once, at completion, with `request_id`, `method`, `path`, `route`, `status`,
`duration_ms`, `bytes` and `code` when one was returned; the **business event**, written
by the use case for each domain action that succeeded — `created link` with the code,
`resolved code` with the code, never the destination; and the **error record**, written once
per failed request — by `links/api` for a failure inside a handler and by `platform/server`
for the transport-level problems it owns: `Recovery`, `NoRoute`, `MethodNotAllowed`,
`/readyz` and `/healthz` — and that record carries the full cause chain and the `code`
the client actually received. A panic writes it with the cause, never a fourth kind.

Correlation across instances is the request id. A client quotes the `X-Request-ID` it
received, one search on the sink returns that request's records, and because the id is a
UUIDv7 it also orders them by creation time without trusting any instance's clock. That is
the whole distributed story the MVP needs: no local state to collect, no session to follow,
nothing to reconcile between instances.

What OpenTelemetry adds later (ADR-14) is the part logs cannot carry: a trace that crosses
hops. The `otelgin` middleware would accept an incoming `traceparent`, start a span per
request and pass the context down; `otelpgx` would turn each query into a child span; the
handler in `platform/logging` would attach `trace_id` and `span_id` to the same three record
kinds, so a log line and a span are two views of one event. The collector in §2 and §3 is
that shape, drawn but not built: the MVP ships `log/slog` and no exporter, and two
conditions are already recorded — with no endpoint configured the providers are no-ops, and
the shutdown order is server, pool, tracer provider. None of it changes a use case.

## 8. Deliberately absent

Each of these is absent on purpose, with the trigger that would make it necessary.
"Post-MVP" is not a trigger.

| Absent | Why it is absent now | The trigger that makes it necessary |
| --- | --- | --- |
| Cache in front of the lookup | an index read of about 0.2 ms does not need one, and a per-instance cache would serve a stale `is_active` after a deactivation lands elsewhere (ADR-10, ADR-16) | `duration_ms` on `GET /:code` becomes a measured problem, or the primary saturates on reads; when it lands it is a shared cache server, never process memory |
| Shared rate limiting | the MVP is deployed locally and in staging only, and a limiter needs shared state to mean anything behind a balancer (ADR-9) | the first public exposure: a per-instance limiter divides the budget by the instance count and is therefore not a limiter |
| Click recording | it would put a write on the redirect hot path and double its latency (ADR-8) | the product needs clicks, which is the next slice: it lands asynchronous, through a bounded queue and a batch insert, and the redirect never waits for it |
| Read replicas | one primary serves two queries, and a replica adds lag to the `is_active` and `expires_at` decision, which is a correctness problem, not a performance one | read volume exceeds what one primary serves, and the resolve path can tolerate a stated lag budget — the resolvability decision then has to move before the replica read |
| Idempotency keys | no client sends them, and the duplicate they prevent is a second link to the same page, not corrupted data (ADR-16) | a client reports duplicates from its own retries, or a machine caller needs exactly-once creation: then an `Idempotency-Key` header plus a table of keys and their stored responses |
