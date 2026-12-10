// Package e2e proves the HTTP contracts of the links API end to end.
//
// It drives the real binary against a real PostgreSQL started by Docker
// Compose, so it needs TYNLO_TEST_DATABASE_URL and skips, naming that variable,
// when it is unset. Every row it asserts on was created by the API under test.
package e2e
