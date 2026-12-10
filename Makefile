# tynlo — the local development entry points.
#
# The targets that need the local credentials load .env with
# `set -a; . ./.env; set +a`; every other target stays independent of it and a
# missing required variable still exits 1 naming it.

SHELL := /bin/sh

.DEFAULT_GOAL := build

# The one place that knows where the local variables come from.
ENV = set -a; . ./.env; set +a;

.PHONY: build run test test-integration vet fmt tidy clean check db-up db-down \
	db-shell db-shell-app db-check db-reset-test migrate migrate-down \
	migrate-status migrate-validate migrate-force

build: ## build the api binary into bin/tynlo
	@mkdir -p bin
	@if grep -q '^var version' ./cmd/api/main.go; then \
		go build -ldflags "-X main.version=$$(git describe --tags --always --dirty)" -o bin/tynlo ./cmd/api; \
	else \
		go build -o bin/tynlo ./cmd/api; \
	fi

run: ## serve the api against the local database
	@$(ENV) go run ./cmd/api

test: ## run every test that needs no database
	go test ./internal/... ./tests/acceptance/

test-integration: ## run every test against the compose database
	@test -n "$(TYNLO_TEST_DATABASE_URL)" || { echo "TYNLO_TEST_DATABASE_URL is required"; exit 1; }
	docker compose up -d --wait
	go test ./...

vet: ## run go vet on every package
	go vet ./...

fmt: ## format every Go file
	go fmt ./...

tidy: ## keep go.mod and go.sum in sync with the code
	go mod tidy

clean: ## remove the build artifacts
	rm -rf bin

check: ## vet, errcheck and the dependency-graph guard
	go vet ./...
	go tool errcheck ./...
	@forbidden=$$(go list -f '{{.ImportPath}} {{join .Imports " "}}' ./... \
		| grep -E '^github\.com/alvaromartinez0713/tynlo/internal/links/domain( |/|$$)' \
		| cut -d' ' -f2- | tr ' ' '\n' | grep -v '^$$' \
		| grep -vE '^[a-z0-9_]+(/[a-z0-9_]+)*$$|^github\.com/alvaromartinez0713/tynlo/internal/links/domain$$|^github\.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject$$' \
	); \
	test -z "$$forbidden" || { echo "internal/links/domain imports a forbidden package:"; printf '%s\n' "$$forbidden"; exit 1; }
	@forbidden=$$(go list -f '{{.ImportPath}} {{join .Imports " "}}' ./... \
		| grep -E '^github\.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject( |$$)' \
		| cut -d' ' -f2- | tr ' ' '\n' | grep -v '^$$' \
		| grep -vE '^[a-z0-9_]+(/[a-z0-9_]+)*$$' \
	); \
	test -z "$$forbidden" || { echo "internal/links/domain/valueobject imports more than the standard library:"; printf '%s\n' "$$forbidden"; exit 1; }

db-up: ## start the compose database
	docker compose up -d --wait

db-down: ## stop the compose database
	docker compose down

db-shell: ## open psql as tynlo_owner
	@$(ENV) psql "$$TYNLO_MIGRATE_DATABASE_URL"

db-shell-app: ## open psql as tynlo_app, to feel the limits
	@$(ENV) psql "$$TYNLO_DATABASE_URL"

db-check: ## assert what the serving role can and cannot do
	@$(ENV) \
	test -n "$$TYNLO_DATABASE_URL" || { echo "TYNLO_DATABASE_URL is required"; exit 1; }; \
	test -n "$$TYNLO_MIGRATE_DATABASE_URL" || { echo "TYNLO_MIGRATE_DATABASE_URL is required"; exit 1; }; \
	status=0; \
	expect_ok() { desc=$$1; shift; \
		if out=$$("$$@" 2>&1); then echo "ok   $$desc"; \
		else echo "FAIL $$desc"; printf '%s\n' "$$out"; status=1; fi; }; \
	expect_denied() { desc=$$1; shift; \
		if out=$$("$$@" 2>&1); then echo "FAIL $$desc"; status=1; \
		else echo "ok   $$desc"; printf '     %s\n' "$$(printf '%s\n' "$$out" | head -1)"; fi; }; \
	psql "$$TYNLO_MIGRATE_DATABASE_URL" -q -v ON_ERROR_STOP=1 \
		-c "SET client_min_messages = warning" \
		-c "DROP TABLE IF EXISTS db_check_probe" \
		-c "CREATE TABLE db_check_probe (id integer PRIMARY KEY, note text NOT NULL)" \
		|| { echo "cannot prepare the probe table as tynlo_owner"; exit 1; }; \
	trap 'psql "$$TYNLO_MIGRATE_DATABASE_URL" -q -c "DROP TABLE IF EXISTS db_check_probe" >/dev/null 2>&1' EXIT; \
	expect_denied "tynlo_app cannot CREATE TABLE" psql "$$TYNLO_DATABASE_URL" -q -c "CREATE TABLE db_check_forbidden (id integer)"; \
	expect_ok "tynlo_app can INSERT" psql "$$TYNLO_DATABASE_URL" -q -c "INSERT INTO db_check_probe (id, note) VALUES (1, 'created')"; \
	expect_ok "tynlo_app can SELECT" psql "$$TYNLO_DATABASE_URL" -q -c "SELECT id, note FROM db_check_probe WHERE id = 1"; \
	expect_ok "tynlo_app can UPDATE" psql "$$TYNLO_DATABASE_URL" -q -c "UPDATE db_check_probe SET note = 'updated' WHERE id = 1"; \
	expect_ok "tynlo_app reads its UPDATE back" test "$$(psql "$$TYNLO_DATABASE_URL" -tAc "SELECT note FROM db_check_probe WHERE id = 1")" = updated; \
	expect_denied "tynlo_app cannot DELETE" psql "$$TYNLO_DATABASE_URL" -q -c "DELETE FROM db_check_probe"; \
	if [ "$$(psql "$$TYNLO_DATABASE_URL" -tAc "SELECT coalesce(to_regclass('public.links')::text, '')")" != "" ]; then \
		expect_denied "tynlo_app cannot DELETE FROM links" psql "$$TYNLO_DATABASE_URL" -q -c "DELETE FROM links"; \
	fi; \
	test $$status -eq 0 || { echo "make db-check: the serving role deviates from the contract"; exit 1; }

db-reset-test: ## drop and recreate tynlo_test as tynlo_owner
	@$(ENV) psql "$$TYNLO_MIGRATE_DATABASE_URL" -v ON_ERROR_STOP=1 \
		-c "DROP DATABASE IF EXISTS tynlo_test" \
		-c "CREATE DATABASE tynlo_test OWNER tynlo_owner"

migrate: ## apply every pending migration
	@$(ENV) go run ./cmd/migrate up

migrate-down: ## reverse migrations; pass YES=1 to add --yes to the plan
	@$(ENV) go run ./cmd/migrate down $(if $(YES),--yes)

migrate-status: ## print applied and pending versions
	@$(ENV) go run ./cmd/migrate status

migrate-validate: ## verify the checksum of every applied migration
	@$(ENV) go run ./cmd/migrate validate

migrate-force: ## mark V=<version> applied and clean after a manual repair
	@test -n "$(V)" || { echo "V is required: make migrate-force V=<version>"; exit 1; }
	@$(ENV) go run ./cmd/migrate force $(V) --yes
