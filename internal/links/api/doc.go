// Package api holds the HTTP handlers of the links context.
//
// It translates only: it binds the request into a dto, calls one use case with
// its Input and turns the Output into the transport's response. Its handlers
// are written as api.Handler, so a failure is returned as an error and the
// adapter — never the handler — renders the problem document and chooses the
// status. It imports links/api/dto, links/domain, links/domain/usecase,
// links/domain/valueobject, platform/logging and shared/problem, holds no
// business rule and no SQL, and is never imported by domain or data.
package api
