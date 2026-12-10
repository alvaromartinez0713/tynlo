// Package logging builds the JSON slog logger from the validated log level and
// installs it as the process default, so the pool, the migration tool and
// cmd/api all log without a logger injected.
//
// It also owns the correlation vocabulary: the request id travels in the
// context, never as a parameter of a use case, and the handler wrapper attaches
// it to every record it passes on. Nothing in this package knows about HTTP.
package logging

import (
	"context"
	"log/slog"
	"os"
)

// The attribute names the handler attaches. They are unexported because a
// producer never writes them itself: it calls WithRequestID and WithRecord, or
// it logs on a context that already carries them.
const (
	attrRequestID = "request_id"
	attrRecord    = "record"
)

// The three record kinds, and only three (docs/design.md §6): the access record
// every request has, the business events a use case writes for an action that
// succeeded, and the error record of a failed request. A collector cannot infer
// the kind from the level — a 404 error record is debug while an access record
// is info — so every record carries one of these in the record attribute.
const (
	// RecordAccess marks the access record platform/server writes once per
	// request, at info, regardless of outcome.
	RecordAccess = "access"

	// RecordEvent marks a business event a use case writes at info for each
	// domain action that succeeded.
	RecordEvent = "event"

	// RecordError marks the single error record of a failed request, written at
	// the level its status dictates.
	RecordError = "error"
)

// contextKey is the private type of this package's context keys. A string key
// would let any package read, overwrite or collide with the values, and this
// package owns that vocabulary; a struct type no other package can name keeps
// the two keys its own.
type contextKey struct{ name string }

// The keys the correlation and record vocabulary travel under.
var (
	requestIDKey = contextKey{name: attrRequestID}
	recordKey    = contextKey{name: attrRecord}
)

// WithRequestID returns a copy of ctx carrying id as the request id.
//
// The id is not a token: nothing is authorized by it, and no lookup or access
// decision may depend on it. It names a request in a log search, nothing else.
// An empty id is stored but never attached to a line: the handler skips it.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

// RequestID returns the request id ctx carries, or the empty string when it
// carries none. A caller never has to ask whether the value is there: an absent
// id reads as "", and the handler then attaches no request_id attribute.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)

	return id
}

// WithRecord returns a copy of ctx carrying record as the kind of every record
// written with it, which is one of RecordAccess, RecordEvent or RecordError.
//
// The producer sets the kind with this call instead of passing it as an
// argument, so a use case or an adapter still logs on the context it already
// receives and nothing threads a kind through a signature.
func WithRecord(ctx context.Context, record string) context.Context {
	return context.WithValue(ctx, recordKey, record)
}

// recordKind returns the record kind ctx carries, or the empty string.
func recordKind(ctx context.Context) string {
	kind, _ := ctx.Value(recordKey).(string)

	return kind
}

// New returns the process logger: JSON to stdout at level, wrapped in Handler.
//
// It installs nothing. The caller calls slog.SetDefault with the result, which
// is what makes the pool, the migration tool and cmd/api log through one logger
// without injecting it; New stays a constructor a test can call twice.
func New(level slog.Level) *slog.Logger {
	inner := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})

	return slog.New(&Handler{next: inner})
}

// Handler is a slog.Handler that attaches the request id and the record kind to
// every record it forwards.
//
// Both come from the record's own context, which is the one the producer already
// receives: nothing is threaded as a parameter and nothing is stored in a
// struct. A value the context does not carry is not attached, so a record
// written outside a request has neither attribute rather than an empty one.
//
// It wraps any handler, so WithAttrs and WithGroup return a Handler over the
// derived one and the injection survives; New wraps the JSON handler, and a test
// wraps one writing to a buffer.
type Handler struct {
	next slog.Handler
}

// Enabled reports whether the wrapped handler handles records at level.
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

// Handle attaches request_id and record to r, when its context carries them,
// and forwards r to the wrapped handler.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	if id := RequestID(ctx); id != "" {
		r.AddAttrs(slog.String(attrRequestID, id))
	}
	if kind := recordKind(ctx); kind != "" {
		r.AddAttrs(slog.String(attrRecord, kind))
	}

	return h.next.Handle(ctx, r)
}

// WithAttrs returns a Handler over the wrapped handler with attrs, so a logger
// built with .With still injects.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &Handler{next: h.next.WithAttrs(attrs)}
}

// WithGroup returns a Handler over the wrapped handler with the named group
// open, so a logger built with .WithGroup still injects.
func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{next: h.next.WithGroup(name)}
}
