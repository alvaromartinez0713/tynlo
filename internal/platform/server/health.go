package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/alvaromartinez0713/tynlo/internal/platform/logging"
	"github.com/alvaromartinez0713/tynlo/internal/shared/problem"
)

// healthEnvelope is the success body of the three base routes: the one envelope
// of docs/design.md §4, never a bare payload. The fields are declared in the
// documented order so the serialized body is the one §4 prints.
type healthEnvelope struct {
	Data healthStatus `json:"data"`
}

// healthStatus is the resource of that envelope.
type healthStatus struct {
	Status string `json:"status"`
	DB     string `json:"db,omitempty"`
}

// transportProblem is one problem document this package owns: the status, the
// stable code and the two human members. The code is what a client branches on,
// the title and detail may be reworded.
type transportProblem struct {
	status int
	code   string
	title  string
	detail string
}

// The transport-level problems of §4. They are written in place, from the same
// encoder the handlers use, and they share no catalog with links/api: this
// package knows no domain sentinel and no domain error.
var (
	problemNotFound = transportProblem{
		status: http.StatusNotFound,
		code:   "not_found",
		title:  "Not Found",
		detail: "the requested path does not exist",
	}
	problemMethodNotAllowed = transportProblem{
		status: http.StatusMethodNotAllowed,
		code:   "method_not_allowed",
		title:  "Method Not Allowed",
		detail: "the method is not allowed for this path",
	}
	problemInternal = transportProblem{
		status: http.StatusInternalServerError,
		code:   "internal_error",
		title:  "Internal Server Error",
		detail: "an unexpected error occurred",
	}
	problemDBUnavailable = transportProblem{
		status: http.StatusServiceUnavailable,
		code:   "db_unavailable",
		title:  "Database Unavailable",
		detail: "the database is not reachable",
	}
	problemShuttingDown = transportProblem{
		status: http.StatusServiceUnavailable,
		code:   "shutting_down",
		title:  "Shutting Down",
		detail: "the instance is draining and no longer accepts traffic",
	}
)

// Livez answers whether this process is alive, and nothing else: the process
// answered, so it is alive by definition. It never touches the database, because
// a liveness probe that depends on Postgres makes one outage restart every
// instance at once (docs/design.md §4).
func (s *Server) Livez(c *gin.Context) {
	c.JSON(http.StatusOK, healthEnvelope{Data: healthStatus{Status: "ok"}})
}

// Readyz answers whether the load balancer should send this instance traffic: it
// answers 200 only when the instance is not draining and the pool pings, and 503
// otherwise — shutting_down while draining, db_unavailable when the ping fails.
//
// The draining flag is checked first, so an instance already on its way out
// answers without reaching a pool it is about to close.
func (s *Server) Readyz(c *gin.Context) {
	if s.draining.Load() {
		s.writeProblem(c, problemShuttingDown, nil)

		return
	}

	if err := s.pingDatabase(c.Request.Context()); err != nil {
		s.writeProblem(c, problemDBUnavailable, err)

		return
	}

	c.JSON(http.StatusOK, healthEnvelope{Data: healthStatus{Status: "ready", DB: "ok"}})
}

// Healthz answers whether the database is reachable, for a human or a script. It
// is the route the README walkthrough curls and not what the balancer reads:
// /readyz is that one.
func (s *Server) Healthz(c *gin.Context) {
	if err := s.pingDatabase(c.Request.Context()); err != nil {
		s.writeProblem(c, problemDBUnavailable, err)

		return
	}

	c.JSON(http.StatusOK, healthEnvelope{Data: healthStatus{Status: "ok", DB: "ok"}})
}

// NotFound is the NoRoute handler: it answers the not_found problem, so Gin's
// text/plain page never reaches a client, and writes the one error record of
// that request.
func (s *Server) NotFound(c *gin.Context) {
	s.writeProblem(c, problemNotFound, nil)
}

// MethodNotAllowed is the HandleMethodNotAllowed handler: it answers the
// method_not_allowed problem, so Gin's 404-for-a-known-path default never
// reaches a client.
func (s *Server) MethodNotAllowed(c *gin.Context) {
	s.writeProblem(c, problemMethodNotAllowed, nil)
}

// pingDatabase runs the one ping the two database checks share, and names the
// operation the pool did not.
func (s *Server) pingDatabase(ctx context.Context) error {
	if err := s.cfg.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}

	return nil
}

// writeProblem renders one transport-level problem through shared/problem,
// publishes its code for the access record, and writes the one error record of
// the request.
//
// The document is skipped when the response has already started: a problem
// document written over a started body would corrupt it, so the failure is
// recorded and the caller aborts instead (the same rule the handler adapter
// follows, docs/design.md §5).
func (s *Server) writeProblem(c *gin.Context, p transportProblem, cause error, extra ...slog.Attr) {
	doc := problem.Document{
		Type:     problem.TypeURI(p.code),
		Title:    p.title,
		Status:   p.status,
		Detail:   p.detail,
		Instance: c.Request.URL.Path,
		Code:     p.code,
	}

	c.Set(problem.CodeKey, p.code)

	var writeErr error
	if !c.Writer.Written() {
		writeErr = problem.Write(c.Writer, doc)
	}

	s.recordError(c, p.status, p.code, cause, writeErr, extra...)
}

// recordError writes the one error record of a failed transport-level request:
// the cause, the code the client received, the document write failure when there
// was one, and any extra attribute the producer needs.
//
// The level follows the status, not the mood (§4): a 5xx is an error with the
// full cause, and a 4xx is info. The 404 of GET /:code is the one exception and
// it belongs to links/api, which owns that handler.
func (s *Server) recordError(c *gin.Context, status int, code string, cause, writeErr error, extra ...slog.Attr) {
	attrs := make([]slog.Attr, 0, 4+len(extra))
	if cause != nil {
		attrs = append(attrs, slog.Any(attrError, cause))
	}
	attrs = append(attrs, slog.String(attrCode, code))
	if writeErr != nil {
		attrs = append(attrs, slog.Any(attrWriteError, writeErr))
	}
	attrs = append(attrs, extra...)

	ctx := logging.WithRecord(c.Request.Context(), logging.RecordError)
	s.log.LogAttrs(ctx, levelForStatus(status), errorRecordMessage, attrs...)
}

// levelForStatus returns the level a status dictates (docs/design.md §4).
func levelForStatus(status int) slog.Level {
	if status >= http.StatusInternalServerError {
		return slog.LevelError
	}

	return slog.LevelInfo
}
