package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/usecase"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
	"github.com/alvaromartinez0713/tynlo/internal/platform/logging"
	"github.com/alvaromartinez0713/tynlo/internal/shared/problem"
)

// testRequestID is the id the harness puts on the request context, in the
// canonical UUIDv7 form platform/server stores.
const testRequestID = "0194f5c1-8f0e-7c3a-9b4d-1e2f3a4b5c6d"

// testPath is the request path of the harness, and therefore the instance
// member every document carries.
const testPath = "/api/v1/links"

// capturedRecord is one record a handler saw, with the context the producer
// wrote it on.
type capturedRecord struct {
	ctx   context.Context
	level slog.Level
	msg   string
	attrs map[string]any
}

// captureHandler is a slog.Handler that keeps every record and its context, so
// a test asserts the level and the fields of the one error record without
// writing to stdout. The handler platform/logging wraps records in is what
// attaches request_id and record; its colocated test pins those attributes, and
// here the context they come from is asserted instead.
type captureHandler struct {
	records *[]capturedRecord
}

// Enabled reports every level as handled, so a record written at debug is
// captured too.
func (h captureHandler) Enabled(context.Context, slog.Level) bool { return true }

// Handle keeps r with its context.
func (h captureHandler) Handle(ctx context.Context, r slog.Record) error {
	attrs := make(map[string]any, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()

		return true
	})
	*h.records = append(*h.records, capturedRecord{ctx: ctx, level: r.Level, msg: r.Message, attrs: attrs})

	return nil
}

// WithAttrs returns the same capturing handler: no producer here logs through a
// derived logger.
func (h captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

// WithGroup returns the same capturing handler, for the same reason.
func (h captureHandler) WithGroup(string) slog.Handler { return h }

// serve runs one POST through Problems.Wrap over h on a real gin engine and
// returns the recorded response with the records the request wrote.
func serve(t *testing.T, h Handler) (*httptest.ResponseRecorder, []capturedRecord) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	records := &[]capturedRecord{}
	problems := &Problems{Log: slog.New(captureHandler{records: records}), Instance: testPath}

	engine := gin.New()
	engine.POST(testPath, problems.Wrap(h))

	req := httptest.NewRequest(http.MethodPost, testPath, nil)
	req = req.WithContext(logging.WithRequestID(req.Context(), testRequestID))

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	return rec, *records
}

// renderError serves one request whose handler returns err wrapped the way a
// use case wraps it, and returns the response with the decoded document and the
// records of that request.
func renderError(t *testing.T, err error) (*httptest.ResponseRecorder, problem.Document, []capturedRecord) {
	t.Helper()

	rec, records := serve(t, func(*gin.Context) error {
		return fmt.Errorf("create link: %w", err)
	})

	var doc problem.Document
	if decErr := json.Unmarshal(rec.Body.Bytes(), &doc); decErr != nil {
		t.Fatalf("decode problem document %q: %v", rec.Body.String(), decErr)
	}

	return rec, doc, records
}

// assertProblemDocument checks the members every problem document of this
// context carries, whatever the failure was.
func assertProblemDocument(t *testing.T, rec *httptest.ResponseRecorder, doc problem.Document, wantStatus int, wantCode string) {
	t.Helper()

	if rec.Code != wantStatus {
		t.Errorf("status = %d, want %d", rec.Code, wantStatus)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Errorf("Content-Type = %q, want application/problem+json", got)
	}
	if doc.Status != wantStatus {
		t.Errorf("document status = %d, want %d", doc.Status, wantStatus)
	}
	if doc.Code != wantCode {
		t.Errorf("code = %q, want %q", doc.Code, wantCode)
	}
	if want := problem.TypeURI(wantCode); doc.Type != want {
		t.Errorf("type = %q, want %q", doc.Type, want)
	}
	if doc.Title == "" {
		t.Error("title is empty")
	}
	if doc.Detail == "" {
		t.Error("detail is empty")
	}
	if doc.Instance != testPath {
		t.Errorf("instance = %q, want %q", doc.Instance, testPath)
	}
}

// TestRenderCatalog walks every row of the catalog and asserts the document it
// produces: the status, the code, the reason the rule names, the pointer and
// length of errors[] and the media type.
func TestRenderCatalog(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		wantReason string
		wantErrors int
		// wantPointer is the pointer of that one entry; empty means the
		// destination-URL pointer, which every reason row but the expiry ones
		// carries.
		wantPointer string
	}{
		{"invalid short code", valueobject.ErrInvalidShortCode, http.StatusNotFound, "not_found", "", 0, ""},
		{"link not found", domain.ErrLinkNotFound, http.StatusNotFound, "not_found", "", 0, ""},
		{"invalid json", problem.ErrInvalidJSON, http.StatusBadRequest, "invalid_json", "", 0, ""},
		{"whitespace", valueobject.ErrWhitespace, http.StatusUnprocessableEntity, "invalid_url", "whitespace", 1, ""},
		{"control character", valueobject.ErrControlCharacter, http.StatusUnprocessableEntity, "invalid_url", "control_character", 1, ""},
		{"missing scheme", valueobject.ErrMissingScheme, http.StatusUnprocessableEntity, "invalid_url", "missing_scheme", 1, ""},
		{"unsupported scheme", valueobject.ErrUnsupportedScheme, http.StatusUnprocessableEntity, "invalid_url", "unsupported_scheme", 1, ""},
		{"missing host", valueobject.ErrMissingHost, http.StatusUnprocessableEntity, "invalid_url", "missing_host", 1, ""},
		{"credentials in url", valueobject.ErrCredentialsInURL, http.StatusUnprocessableEntity, "invalid_url", "credentials_in_url", 1, ""},
		{"self reference", valueobject.ErrSelfReference, http.StatusUnprocessableEntity, "invalid_url", "self_reference", 1, ""},
		{"too long", valueobject.ErrTooLong, http.StatusUnprocessableEntity, "invalid_url", "too_long", 1, ""},
		{"code conflict", domain.ErrCodeConflict, http.StatusInternalServerError, "internal_error", "", 0, ""},
		{"ttl too short", usecase.ErrTTLTooShort, http.StatusUnprocessableEntity, "invalid_expiry", "ttl_too_short", 1, "/expires_in_seconds"},
		{"ttl too long", usecase.ErrTTLTooLong, http.StatusUnprocessableEntity, "invalid_expiry", "ttl_too_long", 1, "/expires_in_seconds"},
		{"code generation exhausted", usecase.ErrCodeGenerationExhausted, http.StatusInternalServerError, "code_generation_exhausted", "", 0, ""},
		{"expiry before creation", domain.ErrExpiryBeforeCreation, http.StatusInternalServerError, "internal_error", "", 0, ""},
		{"zero created at", domain.ErrZeroCreatedAt, http.StatusInternalServerError, "internal_error", "", 0, ""},
		{"unknown error", errors.New("pool closed"), http.StatusInternalServerError, "internal_error", "", 0, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, doc, records := renderError(t, tt.err)

			assertProblemDocument(t, rec, doc, tt.wantStatus, tt.wantCode)

			if doc.Reason != tt.wantReason {
				t.Errorf("reason = %q, want %q", doc.Reason, tt.wantReason)
			}
			if len(doc.Errors) != tt.wantErrors {
				t.Fatalf("len(errors) = %d, want %d", len(doc.Errors), tt.wantErrors)
			}
			wantPointer := tt.wantPointer
			if wantPointer == "" {
				wantPointer = "/url"
			}
			for i, fieldErr := range doc.Errors {
				if fieldErr.Pointer != wantPointer {
					t.Errorf("errors[%d].pointer = %q, want %q", i, fieldErr.Pointer, wantPointer)
				}
				if fieldErr.Code == "" || fieldErr.Detail == "" {
					t.Errorf("errors[%d] = %+v, want a code and a detail", i, fieldErr)
				}
			}
			if tt.wantErrors == 1 && doc.Errors[0].Code != tt.wantReason {
				t.Errorf("errors[0].code = %q, want %q", doc.Errors[0].Code, tt.wantReason)
			}
			if len(records) != 1 {
				t.Errorf("records = %d, want exactly 1 error record", len(records))
			}
		})
	}
}

// TestRenderJoinedSentinels pins that one request can fail in several ways at
// once: errors[] carries one entry per joined sentinel and the reason is the
// first one the error states, whatever order the catalog lists its rows in.
func TestRenderJoinedSentinels(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantCodes []string
	}{
		{
			name:      "as the value object joins them",
			err:       mustInvalidDestination(t, "ftp://exa mple.com"),
			wantCodes: []string{"whitespace", "unsupported_scheme"},
		},
		{
			name:      "joined in the opposite order",
			err:       errors.Join(valueobject.ErrUnsupportedScheme, valueobject.ErrWhitespace),
			wantCodes: []string{"unsupported_scheme", "whitespace"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, doc, records := renderError(t, tt.err)

			assertProblemDocument(t, rec, doc, http.StatusUnprocessableEntity, "invalid_url")

			if doc.Reason != tt.wantCodes[0] {
				t.Errorf("reason = %q, want the first joined reason %q", doc.Reason, tt.wantCodes[0])
			}
			if len(doc.Errors) != len(tt.wantCodes) {
				t.Fatalf("len(errors) = %d, want %d", len(doc.Errors), len(tt.wantCodes))
			}
			for i, wantCode := range tt.wantCodes {
				if doc.Errors[i].Code != wantCode {
					t.Errorf("errors[%d].code = %q, want %q", i, doc.Errors[i].Code, wantCode)
				}
				if doc.Errors[i].Pointer != "/url" {
					t.Errorf("errors[%d].pointer = %q, want /url", i, doc.Errors[i].Pointer)
				}
			}
			if len(records) != 1 {
				t.Errorf("records = %d, want exactly 1 error record", len(records))
			}
		})
	}
}

// mustInvalidDestination builds the joined error NewDestinationURL returns for
// raw, through the real constructor.
func mustInvalidDestination(t *testing.T, raw string) error {
	t.Helper()

	_, err := valueobject.NewDestinationURL(raw, "")
	if err == nil {
		t.Fatalf("NewDestinationURL(%q) accepted the value", raw)
	}

	return err
}

// TestRenderUnknownError pins the mandatory default branch: an error the
// catalog does not know answers a generic 500 that names nothing internal, and
// the cause exists only in the record.
func TestRenderUnknownError(t *testing.T) {
	cause := errors.New("pgx: connection refused by 10.0.0.5:5432")
	_, doc, records := renderError(t, cause)

	if doc.Detail != problemInternal.detail {
		t.Errorf("detail = %q, want the generic %q", doc.Detail, problemInternal.detail)
	}
	if strings.Contains(doc.Detail, "pgx") || strings.Contains(doc.Detail, "10.0.0.5") {
		t.Errorf("detail = %q, want no internal state", doc.Detail)
	}
	if strings.Contains(doc.Title, "pgx") {
		t.Errorf("title = %q, want no internal state", doc.Title)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d, want exactly 1 error record", len(records))
	}
	if got, _ := records[0].attrs[attrError].(error); !strings.Contains(fmt.Sprint(got), "connection refused") {
		t.Errorf("record error = %v, want the cause chain", records[0].attrs[attrError])
	}
}

// TestWrapStartedResponse pins the edge of the adapter: when the response has
// already started, a returned error is logged and nothing is written over the
// body.
func TestWrapStartedResponse(t *testing.T) {
	rec, records := serve(t, func(c *gin.Context) error {
		c.String(http.StatusCreated, `{"data":{"code":"aB3xK9z"}}`)

		return errors.New("failed after the response started")
	})

	if rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want the handler's 201", rec.Code)
	}
	if got, want := rec.Body.String(), `{"data":{"code":"aB3xK9z"}}`; got != want {
		t.Errorf("body = %q, want the handler's body %q", got, want)
	}
	if strings.Contains(rec.Body.String(), "internal_error") {
		t.Error("body carries a problem document written over the started response")
	}
	if len(records) != 1 {
		t.Fatalf("records = %d, want exactly 1 error record", len(records))
	}
	if records[0].level != slog.LevelError {
		t.Errorf("level = %v, want error: a failure after the response started is a defect", records[0].level)
	}
	if got, _ := records[0].attrs[attrError].(error); !strings.Contains(fmt.Sprint(got), "failed after the response started") {
		t.Errorf("record error = %v, want the cause", records[0].attrs[attrError])
	}
}

// TestWrapSuccess pins that a handler which returns nil gets nothing from the
// adapter: no document and no record.
func TestWrapSuccess(t *testing.T) {
	rec, records := serve(t, func(c *gin.Context) error {
		c.String(http.StatusCreated, `{"data":{}}`)

		return nil
	})

	if rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want 201", rec.Code)
	}
	if len(records) != 0 {
		t.Errorf("records = %d, want none for a successful request", len(records))
	}
}

// TestErrorRecordLevels pins the level policy by capturing the slog output: a
// 5xx is an error with the full cause, a 422 is info, and the not_found of the
// resolve route is debug because a mistyped short link is ordinary traffic.
func TestErrorRecordLevels(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode string
		want     slog.Level
	}{
		{"5xx", errors.New("pool closed"), "internal_error", slog.LevelError},
		{"422", valueobject.ErrMissingHost, "invalid_url", slog.LevelInfo},
		{"400", problem.ErrInvalidJSON, "invalid_json", slog.LevelInfo},
		{"404", domain.ErrLinkNotFound, "not_found", slog.LevelDebug},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, records := renderError(t, tt.err)

			if len(records) != 1 {
				t.Fatalf("records = %d, want exactly 1 error record", len(records))
			}
			record := records[0]

			if record.level != tt.want {
				t.Errorf("level = %v, want %v", record.level, tt.want)
			}
			if got := record.attrs[attrCode]; got != tt.wantCode {
				t.Errorf("record code = %v, want %q", got, tt.wantCode)
			}
			if got := logging.RequestID(record.ctx); got != testRequestID {
				t.Errorf("record request id = %q, want %q", got, testRequestID)
			}
		})
	}
}

// TestRenderInstanceFallback pins how the instance member is chosen: the
// request's URI path when it has one, and the configured Instance when the
// context carries no path.
func TestRenderInstanceFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = &http.Request{URL: &url.URL{}}

	records := &[]capturedRecord{}
	problems := &Problems{Log: slog.New(captureHandler{records: records}), Instance: "/configured"}
	problems.Render(c, domain.ErrLinkNotFound)

	var doc problem.Document
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode problem document %q: %v", rec.Body.String(), err)
	}
	if doc.Instance != "/configured" {
		t.Errorf("instance = %q, want the configured value", doc.Instance)
	}
}
