// Package app is the composition root: the only package that may know every
// layer of the application.
//
// It constructs the tree (app.go), registers every route of the binary
// (routes.go) and derives the reserved codes from what Gin actually registered
// (reserved.go). It holds no business rule, no SQL and no handler body: a
// handler is written as an api.Handler elsewhere and only wrapped here. One
// constructor serves cmd/api and tests/acceptance, so a test composes the same
// tree production runs; New returns an App whose Engine carries every route and
// whose Server runs and drains the lifecycle, and the caller closes what the
// tree opened with Shutdown after that.
package app
