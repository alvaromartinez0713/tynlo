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

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/usecase"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
	"github.com/alvaromartinez0713/tynlo/internal/platform/logging"
	"github.com/alvaromartinez0713/tynlo/internal/shared/problem"
)

// The JSON pointers the two validating fields carry.
//
// The pointer is transport vocabulary: api derives it from the JSON field name,
// so the domain never sets it (docs/design.md §4).
const (
	urlPointer    = "/url"
	expiryPointer = "/expires_in_seconds"
)

// errorRecordMessage is the message of the one error record a failed request
// writes. The fields that identify the failure are its attributes, not its
// message.
const errorRecordMessage = "request failed"

// The attribute names this package puts on that record. request_id and record
// are not here because they belong to platform/logging, whose handler attaches
// them from the record's own context.
const (
	attrError      = "error"
	attrCode       = "code"
	attrReason     = "reason"
	attrWriteError = "write_error"
)

// problemType is one row of the catalog: the status, the stable code, and the
// two human members of the document. A problem that renders a validation
// failure also carries the pointer of the field it validates, because the
// errors[] entry of that failure is written against it.
//
// title and detail may be reworded; code may not, because it is what a client
// branches on and what the type URI is built from (docs/design.md §4).
type problemType struct {
	status  int
	code    string
	title   string
	detail  string
	pointer string
}

// The problem types of this context. They are the only text a client reads, so
// a 5xx detail names nothing internal: no driver message, no SQL, no stack, no
// file path (docs/design.md §4).
var (
	problemNotFound = problemType{
		status: http.StatusNotFound,
		code:   "not_found",
		title:  "Not Found",
		detail: "no short link exists for this code",
	}
	problemInvalidURL = problemType{
		status:  http.StatusUnprocessableEntity,
		code:    "invalid_url",
		title:   "Invalid destination URL",
		detail:  "destination must be an absolute http or https URL",
		pointer: urlPointer,
	}
	problemInvalidExpiry = problemType{
		status:  http.StatusUnprocessableEntity,
		code:    "invalid_expiry",
		title:   "Invalid Expiry",
		detail:  "expires_in_seconds must be between 60 and 315,360,000 seconds",
		pointer: expiryPointer,
	}
	problemInvalidJSON = problemType{
		status: http.StatusBadRequest,
		code:   "invalid_json",
		title:  "Invalid JSON",
		detail: "request body must be a JSON object matching this endpoint's contract",
	}
	problemCodeGenerationExhausted = problemType{
		status: http.StatusInternalServerError,
		code:   "code_generation_exhausted",
		title:  "Code Generation Exhausted",
		detail: "no unique short code could be allocated; retry the request",
	}
	problemInternal = problemType{
		status: http.StatusInternalServerError,
		code:   "internal_error",
		title:  "Internal Server Error",
		detail: "an unexpected error occurred",
	}
)

// catalogEntry is one row of the sentinel → document mapping: the sentinel, the
// problem it renders as, and, for a validation failure, the reason code and the
// sentence that entry carries.
type catalogEntry struct {
	sentinel error
	problem  problemType
	reason   string
	detail   string
}

// catalog is the only place that knows both vocabularies. A new domain sentinel
// adds one row here and nothing anywhere else (docs/design.md §4).
//
// The rows for the destination URL follow the order NewDestinationURL appends
// its violations, but the order of this table never decides the response: the
// reason and the errors[] array follow the order the error itself states.
var catalog = []catalogEntry{
	// An unknown code and a malformed one answer the same document: a 404 that
	// distinguished them would tell a client which codes exist (§6).
	{sentinel: valueobject.ErrInvalidShortCode, problem: problemNotFound},
	{sentinel: domain.ErrLinkNotFound, problem: problemNotFound},

	// The binding failure of a handler, the transport-level sentinel.
	{sentinel: problem.ErrInvalidJSON, problem: problemInvalidJSON},

	// The eight refusals of DestinationURL: one problem, one entry per refusal.
	{sentinel: valueobject.ErrWhitespace, problem: problemInvalidURL, reason: "whitespace", detail: "destination must not contain whitespace"},
	{sentinel: valueobject.ErrControlCharacter, problem: problemInvalidURL, reason: "control_character", detail: "destination must not contain a control character"},
	{sentinel: valueobject.ErrMissingScheme, problem: problemInvalidURL, reason: "missing_scheme", detail: "destination must start with http:// or https://"},
	{sentinel: valueobject.ErrUnsupportedScheme, problem: problemInvalidURL, reason: "unsupported_scheme", detail: "destination scheme must be http or https"},
	{sentinel: valueobject.ErrMissingHost, problem: problemInvalidURL, reason: "missing_host", detail: "destination must name a host"},
	{sentinel: valueobject.ErrCredentialsInURL, problem: problemInvalidURL, reason: "credentials_in_url", detail: "destination must not contain credentials"},
	{sentinel: valueobject.ErrSelfReference, problem: problemInvalidURL, reason: "self_reference", detail: "destination must not point at this service"},
	{sentinel: valueobject.ErrTooLong, problem: problemInvalidURL, reason: "too_long", detail: "destination must be at most 2048 bytes"},

	// ErrCodeConflict is mapped but must never be rendered: Save reports it to
	// the create use case, which retries with a fresh code up to five times and
	// ends in code_generation_exhausted. An escaping conflict is a wiring
	// defect, so it answers the generic 500 like any unrecognised failure.
	{sentinel: domain.ErrCodeConflict, problem: problemInternal},

	// The expiry bounds of the same create use case: one problem, one entry per
	// end the duration can fall outside of, pointing at the field it names.
	{sentinel: usecase.ErrTTLTooShort, problem: problemInvalidExpiry, reason: "ttl_too_short", detail: "expires_in_seconds must be at least 60 seconds"},
	{sentinel: usecase.ErrTTLTooLong, problem: problemInvalidExpiry, reason: "ttl_too_long", detail: "expires_in_seconds must be at most 315,360,000 seconds"},

	// The retry ceiling: five colliding candidates in a row are the service's
	// own failure, so it answers its own 500 rather than the generic one, and
	// its detail still names nothing internal.
	{sentinel: usecase.ErrCodeGenerationExhausted, problem: problemCodeGenerationExhausted},

	// The aggregate's invariants. The API cannot produce them — the TTL has a
	// floor and the database computes both instants from one now() — so they
	// only reach here as a defect and answer the same generic 500.
	{sentinel: domain.ErrExpiryBeforeCreation, problem: problemInternal},
	{sentinel: domain.ErrZeroCreatedAt, problem: problemInternal},
}

// Problems owns the catalog that maps a sentinel error to a status, a code and
// a title, renders every failed request of this context exactly once, and
// writes its one error record.
type Problems struct {
	// Log is the logger every error record goes through. It is the process
	// logger platform/logging builds; its handler attaches request_id and
	// record from the record's context, which is why nothing here sets them as
	// attributes.
	Log *slog.Logger

	// Instance is the document's instance member when the request carries no
	// path of its own. A request's URI path always wins.
	Instance string
}

// Render writes the problem document of err and the one error record of the
// failed request, at the level the status dictates: error for a 5xx, info for a
// 400 or 422, and debug for a not_found, because a mistyped short link is
// ordinary traffic (docs/design.md §4).
//
// The document never carries the application's error. An error the catalog does
// not know answers 500 internal_error with a generic detail, and the cause
// exists only in the record, joined to the response by request_id.
func (p *Problems) Render(c *gin.Context, err error) {
	doc := p.document(c, err)

	// The record is written even when the document could not be, and the write
	// failure joins it as an attribute: a second record would break the
	// one-error-record-per-failed-request rule (§4).
	writeErr := problem.Write(c.Writer, doc)
	p.record(c, doc, err, writeErr)
}

// recordStartedResponse records a failure that arrived after the response had
// already started, which is the one case where no document is written.
//
// It is a defect by construction, not a client error, so the record is at error
// and names the cause the client never saw (§5).
func (p *Problems) recordStartedResponse(c *gin.Context, err error) {
	ctx := logging.WithRecord(c.Request.Context(), logging.RecordError)
	p.Log.ErrorContext(ctx, "handler failed after the response started", slog.Any(attrError, err))
}

// document builds the problem document of err, in the order err states its
// sentinels: the first one names the reason, and each validation failure
// becomes one element of errors[].
func (p *Problems) document(c *gin.Context, err error) problem.Document {
	matches := matchedEntries(err)
	if len(matches) == 0 {
		// The mandatory default branch: an error the catalog does not know
		// still has a destination, and its body names nothing internal
		// (ADR-21).
		return p.newDocument(c, problemInternal)
	}

	first := matches[0]
	doc := p.newDocument(c, first.problem)
	doc.Reason = first.reason

	// Every entry that carries a reason is a validation failure, so it is also
	// one element of errors[], at the pointer of the field its problem
	// validates (§4).
	for _, match := range matches {
		if match.reason == "" {
			continue
		}
		doc.Errors = append(doc.Errors, problem.FieldError{
			Pointer: match.problem.pointer,
			Code:    match.reason,
			Detail:  match.detail,
		})
	}

	return doc
}

// newDocument renders one catalog row as the document of this request.
func (p *Problems) newDocument(c *gin.Context, t problemType) problem.Document {
	return problem.Document{
		Type:     problem.TypeURI(t.code),
		Title:    t.title,
		Status:   t.status,
		Detail:   t.detail,
		Instance: p.instance(c),
		Code:     t.code,
	}
}

// instance returns the document's instance member: the request's URI path, and
// the configured Instance only when the request carries no path (§4).
func (p *Problems) instance(c *gin.Context) string {
	if c.Request != nil && c.Request.URL != nil && c.Request.URL.Path != "" {
		return c.Request.URL.Path
	}

	return p.Instance
}

// record writes the one error record of the failed request: the full cause
// chain, the code — and the reason — the client was answered with, and the
// document write failure when there was one (§4).
func (p *Problems) record(c *gin.Context, doc problem.Document, cause, writeErr error) {
	ctx := logging.WithRecord(c.Request.Context(), logging.RecordError)

	attrs := []slog.Attr{
		slog.Any(attrError, cause),
		slog.String(attrCode, doc.Code),
	}
	if doc.Reason != "" {
		attrs = append(attrs, slog.String(attrReason, doc.Reason))
	}
	if writeErr != nil {
		attrs = append(attrs, slog.Any(attrWriteError, writeErr))
	}

	p.Log.LogAttrs(ctx, levelFor(doc.Status), errorRecordMessage, attrs...)
}

// levelFor returns the level a status dictates (§4): a 5xx is an error with the
// full cause, 400 and 422 are info, and a 404 is debug because a mistyped short
// link is ordinary traffic. A 405 never reaches here, because platform/server
// owns that one and logs it itself; were one to arrive, info is its level too.
func levelFor(status int) slog.Level {
	switch {
	case status >= http.StatusInternalServerError:
		return slog.LevelError
	case status == http.StatusNotFound:
		return slog.LevelDebug
	default:
		return slog.LevelInfo
	}
}

// matchedEntries returns the catalog rows err states, in the order err states
// them: the first row is the first joined sentinel, so a validation failure's
// reason is its code. A sentinel named twice is listed once.
func matchedEntries(err error) []catalogEntry {
	var entries []catalogEntry
	seen := make([]bool, len(catalog))

	for _, leaf := range leaves(err) {
		for i, entry := range catalog {
			if seen[i] || !errors.Is(leaf, entry.sentinel) {
				continue
			}
			seen[i] = true
			entries = append(entries, entry)
		}
	}

	return entries
}

// leaves returns err's sentinels in the order the chain states them: a joined
// error's children first, left to right, then the error a single wrapper
// carries, and an error that wraps nothing as itself.
//
// Walking is what makes the order the producer's and not the catalog's: the
// reason of a validation failure is the first joined sentinel's code, whatever
// order the catalog lists the rows in.
func leaves(err error) []error {
	if err == nil {
		return nil
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var all []error
		for _, child := range joined.Unwrap() {
			all = append(all, leaves(child)...)
		}

		return all
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return leaves(wrapped.Unwrap())
	}

	return []error{err}
}
