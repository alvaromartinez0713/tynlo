// Package server owns the Gin engine, its middleware chain, the base routes and
// the shutdown lifecycle.
//
// It registers no route of a bounded context: pairing a pattern with a handler
// would make this package import links/api, which the dependency rule forbids,
// so the composition root does that. It writes the transport-level problems it
// owns through shared/problem, and it knows nothing about the links domain.
package server
