package server

import (
	"fmt"
	"log/slog"
	"regexp"
	"runtime/debug"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/alvaromartinez0713/tynlo/internal/platform/logging"
	"github.com/alvaromartinez0713/tynlo/internal/shared/problem"
)

// requestIDHeader is the only correlation channel on both response shapes
// (docs/design.md §4): the id never appears in a body.
const requestIDHeader = "X-Request-ID"

// requestIDPattern is the shape an incoming X-Request-ID must have to be
// honoured. Anything else is regenerated, because the one attack the header
// enables is log poisoning: a forged value could join someone else's trail or
// confuse a search (docs/design.md §6).
var requestIDPattern = regexp.MustCompile(`^[0-9A-Za-z_-]{8,64}$`)

// The messages of the records this package writes. The fields that identify a
// request or a failure are its attributes, not its message.
const (
	accessRecordMessage = "request completed"
	errorRecordMessage  = "request failed"
)

// The attribute names this package puts on its records. request_id and record
// are not here: platform/logging's handler attaches them from the record's own
// context, which is why nothing here sets them as attributes.
const (
	attrMethod     = "method"
	attrPath       = "path"
	attrRoute      = "route"
	attrStatus     = "status"
	attrDurationMS = "duration_ms"
	attrBytes      = "bytes"
	attrCode       = "code"
	attrError      = "error"
	attrStack      = "stack"
	attrWriteError = "write_error"
)

// requestID is the first middleware of the chain: it honours a well-formed
// incoming X-Request-ID, generates a UUIDv7 otherwise, stores the id in the
// request context with the vocabulary platform/logging owns, and echoes it.
//
// The id is not a token. Nothing is authorized by it and no lookup may depend on
// it; it names a request in a log search and nothing else. UUIDv7 is used
// because it sorts by creation time and carries 128 bits of entropy, so the
// records of several instances can be ordered by the id itself (docs/design.md
// §6).
func (s *Server) requestID(c *gin.Context) {
	id := c.GetHeader(requestIDHeader)
	if !requestIDPattern.MatchString(id) {
		// NewV7 fails only when crypto/rand fails, which leaves the process no
		// safe id to hand out; Must is the honest answer, and Recovery contains
		// the panic in a 500 like any other.
		id = uuid.Must(uuid.NewV7()).String()
	}

	c.Request = c.Request.WithContext(logging.WithRequestID(c.Request.Context(), id))
	c.Header(requestIDHeader, id)

	c.Next()
}

// accessLog is the second middleware: it writes exactly one access record per
// request, at info, regardless of outcome, from a deferred call so the record
// exists even when a panic unwinds through it.
//
// It sits outside Recovery, which is why the status it closes with is the 500
// Recovery wrote rather than whatever the handler had reached (docs/design.md
// §6). It logs on the request context, so the handler attaches request_id and
// record: access.
func (s *Server) accessLog(c *gin.Context) {
	start := time.Now()

	defer func() {
		size := c.Writer.Size()
		if size < 0 {
			// Gin reports -1 for a response with no body; a byte count is what
			// the record promises, so nothing written is zero bytes.
			size = 0
		}

		attrs := []slog.Attr{
			slog.String(attrMethod, c.Request.Method),
			slog.String(attrPath, c.Request.URL.Path),
			slog.String(attrRoute, c.FullPath()),
			slog.Int(attrStatus, c.Writer.Status()),
			slog.Int64(attrDurationMS, time.Since(start).Milliseconds()),
			slog.Int(attrBytes, size),
		}
		if code := c.GetString(problem.CodeKey); code != "" {
			attrs = append(attrs, slog.String(attrCode, code))
		}

		ctx := logging.WithRecord(c.Request.Context(), logging.RecordAccess)
		s.log.LogAttrs(ctx, slog.LevelInfo, accessRecordMessage, attrs...)
	}()

	c.Next()
}

// recovery is the third middleware: it contains a panic inside a request as the
// internal_error problem of docs/design.md §4 and writes the one error record of
// that failure, carrying the panic and its stack.
//
// It is the innermost of the three so the record it writes carries the id
// RequestID stored, and so the access record AccessLog defers closes with the
// status written here.
func (s *Server) recovery(c *gin.Context) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}

		cause := fmt.Errorf("panic recovered: %v", recovered)
		s.writeProblem(c, problemInternal, cause, slog.String(attrStack, string(debug.Stack())))
		c.Abort()
	}()

	c.Next()
}
