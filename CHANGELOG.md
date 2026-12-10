# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

### Changed

### Fixed

## [0.1.0] - 2026-12-10

The MVP: two routes, a contract both of them share, and the plumbing a service needs to be
deployed without surprises.

### Added

- `POST /api/v1/links` — validates a destination URL, mints a seven-character base62 code
  and stores the link, answering `201 Created` with `Location` and the created resource
  under `data`. Accepts an optional `expires_in_seconds` duration, which the database turns
  into an absolute `expires_at`.
- `GET /:code` — answers `302 Found` with `Location` set to the destination for a link that
  exists, is active and has not expired, and the same `404` for every code that is not
  resolvable, so the endpoint cannot be used to enumerate issued codes.
- Health routes `GET /livez`, `GET /readyz` and `GET /healthz`, each answering a different
  question: the process is alive, the instance should receive traffic, the database is
  reachable.
- One error contract for the whole service: RFC 9457 problem details
  (`application/problem+json`) with the `code`, `reason` and `errors` extension members, and
  one `data` envelope for every non-empty success body. Gin's plain-text defaults are
  replaced, including `404` for an unknown path and `405` for a known path with the wrong
  method.
- Structured JSON logs with three record kinds (`access`, `event`, `error`), a validated log
  level, and `X-Request-ID` correlation on every request: the id is generated or strictly
  validated, echoed in the response header and attached to every record of that request, so
  one id reconstructs a request's story. Request execution follows a graceful drain on
  `SIGINT`/`SIGTERM`.
- A migration tool and its own binary, `cmd/migrate`: `up`, `down`, `status`, `validate`,
  `force` and `version`, paired `.sql` files discovered by name, an advisory lock around a
  run, one transaction per file, a recorded checksum per applied file, `dirty` for a file
  that declares `-- tynlo:no-transaction`, and a `down` that prints its plan and requires
  `--yes` in every environment.
- Two database roles, created by `db/initdb/01_roles.sql` on the container's first start:
  `tynlo_owner` owns the schema and is used only by `cmd/migrate`, and `tynlo_app` serves
  with `SELECT`, `INSERT` and `UPDATE` on `links` — no `DELETE`, no `TRUNCATE`, no DDL.
  `make db-check` asserts the boundary instead of trusting it.
- Two black-box test pillars: `tests/acceptance/` proves the business stories in process
  against the composed application with an in-memory repository and needs no database, and
  `tests/e2e/` proves every HTTP contract against the real binary and a real PostgreSQL.
  `make test-integration` refuses to pass when its database variable is unset rather than
  letting the e2e pillar skip.
- The local development surface: `docker-compose.yml` with PostgreSQL 18, the committed
  `example.env`, the twenty `make` targets, and the configuration loader that reads each
  binary only the connection string it may know and reports every problem at once before
  anything binds a port.
- `README.md` with the walkthrough a new checkout needs, and the design record in
  `docs/design.md` and `docs/system-design.md` with the rendered diagrams.
