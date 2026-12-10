// Package e2e proves the HTTP contracts of the links API end to end.
//
// It drives the real binary against a real PostgreSQL started by Docker
// Compose, so it needs TYNLO_TEST_DATABASE_URL and skips, naming that variable,
// when it is unset. Every row it asserts on was created by the API under test:
// the process is started as the serving role on the database that variable names,
// with the credential of TYNLO_DATABASE_URL, while the harness keeps the owner
// connection for its own per-test TRUNCATE and for tests/e2e/fixtures_test.go,
// which stores the one expired link the API cannot create.
package e2e
