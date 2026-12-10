// Package server owns the Gin engine, its middleware chain, the base routes and
// the shutdown lifecycle.
//
// It registers no route of a bounded context: pairing a pattern with a handler
// would make this package import links/api, which the dependency rule forbids,
// so the composition root does that. It writes the transport-level problems it
// owns through shared/problem, and it knows nothing about the links domain.
//
// The chain is RequestID → AccessLog → Recovery, and the order is forced: the
// deferred access record must close with the status Recovery writes, and the
// panic record must carry the id RequestID stored (docs/design.md §6). The three
// base routes are handler values for internal/app/routes.go to register, so the
// reserved words the generator refuses are derived from a registry that contains
// them. Run serves and drains in the order §6 pins: mark draining, wait the
// configured period, stop accepting, then wait up to ten seconds for in-flight
// requests.
package server
