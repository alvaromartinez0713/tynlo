// Package domain holds the Link aggregate, its sentinel errors and the outbound
// boundaries its use cases declare.
//
// It imports only the standard library and its own valueobject subpackage: no
// Gin, no pgx, no configuration, no logging, and nothing under
// domain/valueobject or domain imports domain/usecase. The import guard of
// make check enforces those edges. Rules a client can be shown live in the
// value objects and the use cases, never in a SQL statement.
package domain
