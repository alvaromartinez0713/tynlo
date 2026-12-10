# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- The module skeleton: `go.mod` declares `github.com/alvaromartinez0713/tynlo` with
  `go 1.26.0`, `toolchain go1.26.2` and `github.com/kisielk/errcheck` as a tool
  dependency, so `make check` runs `go tool errcheck` with no separate install step.
- `.gitignore` and the committed `.env.example` carrying both database credentials and
  every other environment variable with its local default.
- The `Makefile` with the twenty targets: build, run, test, test-integration, vet, fmt,
  tidy, clean, check, db-up, db-down, db-shell, db-shell-app, db-check, db-reset-test,
  migrate, migrate-down, migrate-status, migrate-validate and migrate-force.
- `docker-compose.yml` running only `postgres:18`, with a named volume, a `pg_isready`
  healthcheck and `db/initdb` mounted read-only, plus `db/initdb/01_roles.sql`: the
  `tynlo_owner` and `tynlo_app` roles, the `tynlo` and `tynlo_test` databases they use,
  and the grants that let the serving role read and write without being able to change the
  schema.
- The package skeleton of the planned tree: a `doc.go` stating the purpose and the
  constraint of every package of `docs/design.md` §2, the declarations of the composition
  root and of the `links/api` handler adapter, and the `cmd/api` and `cmd/migrate`
  stubs. No business logic, no config parsing, no logging, no server and no SQL yet.
