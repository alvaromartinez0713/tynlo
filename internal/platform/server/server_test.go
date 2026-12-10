// The transport rules of docs/design.md §4 and §6 are pinned here rather than
// in a pillar: the three health bodies, the request-id contract, the two
// problem documents Gin would otherwise answer as text/plain, and the access
// record. The logger is a JSON handler over a buffer, so a record is asserted as
// a decoded line instead of a hand-built struct.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/alvaromartinez0713/tynlo/internal/platform/logging"
	"github.com/alvaromartinez0713/tynlo/internal/shared/problem"
)

// errPing is the failure the fake database answers with.
var errPing = errors.New("database is down")

// requestIDAttacher is the one behaviour of platform/logging's Handler a test in
// this package can reproduce: it reads the id from the record's context and
// attaches request_id.
//
// It exists because logging.Handler keeps its wrapped handler private, so a
// caller outside that package cannot point it at a buffer. The id it adds is the
// id the middleware stored, which is exactly what the access record asserts; the
// record kind is injected by logging.Handler itself and is pinned by that
// package's colocated test.
type requestIDAttacher struct{ next slog.Handler }

func (h requestIDAttacher) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h requestIDAttacher) Handle(ctx context.Context, r slog.Record) error {
	if id := logging.RequestID(ctx); id != "" {
		r.AddAttrs(slog.String("request_id", id))
	}

	return h.next.Handle(ctx, r)
}

func (h requestIDAttacher) WithAttrs(attrs []slog.Attr) slog.Handler {
	return requestIDAttacher{next: h.next.WithAttrs(attrs)}
}

func (h requestIDAttacher) WithGroup(name string) slog.Handler {
	return requestIDAttacher{next: h.next.WithGroup(name)}
}

// fakePing counts its calls and answers with err, so a test proves /livez never
// reaches the database and /readyz and /healthz ping exactly once.
type fakePing struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (p *fakePing) ping(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.calls++

	return p.err
}

func (p *fakePing) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.calls
}

// harness is a server whose engine carries the three base routes, plus the
// buffer its records land in.
type harness struct {
	server *Server
	ping   *fakePing
	logs   *bytes.Buffer
}

// newHarness builds a server exactly as the composition root will, and registers
// the three base routes the way internal/app/routes.go registers them.
func newHarness(t *testing.T) *harness {
	t.Helper()

	gin.SetMode(gin.TestMode)

	buf := &bytes.Buffer{}
	logger := slog.New(requestIDAttacher{
		next: slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}),
	})
	ping := &fakePing{}

	s := New(Config{
		HTTPAddr:    "127.0.0.1:0",
		Logger:      logger,
		Ping:        ping.ping,
		DrainPeriod: 0,
	})
	s.Engine().GET("/livez", s.Livez)
	s.Engine().GET("/readyz", s.Readyz)
	s.Engine().GET("/healthz", s.Healthz)

	return &harness{server: s, ping: ping, logs: buf}
}

// serve runs one request through the engine.
func (h *harness) serve(t *testing.T, method, target string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	h.server.Engine().ServeHTTP(rec, req)

	return rec
}

// records returns the lines the buffer holds since the previous call and empties
// it, so each request of a test is asserted on its own records.
func (h *harness) records(t *testing.T) []map[string]any {
	t.Helper()

	var lines []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(h.logs.Bytes()), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var got map[string]any
		if err := json.Unmarshal(line, &got); err != nil {
			t.Fatalf("decode %q: %v", line, err)
		}
		lines = append(lines, got)
	}
	h.logs.Reset()

	return lines
}

// decodeProblem decodes a response as the RFC 9457 document of §4.
func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) problem.Document {
	t.Helper()

	if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", got)
	}

	var doc problem.Document
	if err := json.NewDecoder(rec.Body).Decode(&doc); err != nil {
		t.Fatalf("decode problem document: %v", err)
	}

	return doc
}

// assertProblem pins the members every transport-level problem carries: the type
// URI derived from the code, the status repeated in the body, the request path,
// and the code itself.
func assertProblem(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode, wantInstance string) problem.Document {
	t.Helper()

	if rec.Code != wantStatus {
		t.Errorf("status = %d, want %d", rec.Code, wantStatus)
	}

	doc := decodeProblem(t, rec)
	if doc.Code != wantCode {
		t.Errorf("code = %q, want %q", doc.Code, wantCode)
	}
	if doc.Type != problem.TypeURI(wantCode) {
		t.Errorf("type = %q, want %q", doc.Type, problem.TypeURI(wantCode))
	}
	if doc.Status != wantStatus {
		t.Errorf("body status = %d, want %d", doc.Status, wantStatus)
	}
	if doc.Instance != wantInstance {
		t.Errorf("instance = %q, want %q", doc.Instance, wantInstance)
	}
	if doc.Title == "" || doc.Detail == "" {
		t.Errorf("title = %q, detail = %q, want both non-empty", doc.Title, doc.Detail)
	}
	if doc.Reason != "" || len(doc.Errors) != 0 {
		t.Errorf("reason = %q, errors = %v, want both absent", doc.Reason, doc.Errors)
	}

	return doc
}

// splitRecords separates the access record of a request from its error record.
// The order is not asserted: the error record is written while the request is
// being answered and the access record from the deferred call that closes it.
func splitRecords(t *testing.T, records []map[string]any) (access, failure map[string]any) {
	t.Helper()

	for _, record := range records {
		switch record["msg"] {
		case accessRecordMessage:
			if access != nil {
				t.Fatalf("two access records in one request: %v", records)
			}
			access = record
		case errorRecordMessage:
			if failure != nil {
				t.Fatalf("two error records in one request: %v", records)
			}
			failure = record
		default:
			t.Fatalf("unexpected record %v", record)
		}
	}

	if access == nil || failure == nil {
		t.Fatalf("got %d records, want the access record and one error record: %v", len(records), records)
	}

	return access, failure
}

// TestHealthRoutes pins the three bodies of docs/design.md §4, the status of
// each failure, and that only the two database checks reach the pool: /livez is
// what a liveness probe reads, so pinging there would turn one dependency outage
// into a restart loop.
func TestHealthRoutes(t *testing.T) {
	tests := []struct {
		name       string
		target     string
		pingErr    error
		draining   bool
		wantStatus int
		wantBody   string
		wantCode   string
		wantPings  int
	}{
		{
			name:       "livez answers ok without pinging",
			target:     "/livez",
			wantStatus: http.StatusOK,
			wantBody:   `{"data":{"status":"ok"}}`,
			wantPings:  0,
		},
		{
			name:       "healthz answers ok when the ping passes",
			target:     "/healthz",
			wantStatus: http.StatusOK,
			wantBody:   `{"data":{"status":"ok","db":"ok"}}`,
			wantPings:  1,
		},
		{
			name:       "readyz answers ready when the ping passes",
			target:     "/readyz",
			wantStatus: http.StatusOK,
			wantBody:   `{"data":{"status":"ready","db":"ok"}}`,
			wantPings:  1,
		},
		{
			name:       "healthz answers db_unavailable when the ping fails",
			target:     "/healthz",
			pingErr:    errPing,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "db_unavailable",
			wantPings:  1,
		},
		{
			name:       "readyz answers db_unavailable when the ping fails",
			target:     "/readyz",
			pingErr:    errPing,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "db_unavailable",
			wantPings:  1,
		},
		{
			name:       "readyz answers shutting_down while draining",
			target:     "/readyz",
			draining:   true,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "shutting_down",
			wantPings:  0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.ping.err = tt.pingErr
			if tt.draining {
				// Run sets this flag when the process is asked to stop; the test
				// sets it directly because Run needs a real listener.
				h.server.draining.Store(true)
				if !h.server.Draining() {
					t.Fatal("Draining() = false, want true")
				}
			}

			rec := h.serve(t, http.MethodGet, tt.target)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantCode == "" {
				if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
					t.Errorf("Content-Type = %q, want application/json; charset=utf-8", got)
				}
				if got := rec.Body.String(); got != tt.wantBody {
					t.Errorf("body = %s, want %s", got, tt.wantBody)
				}
			} else {
				assertProblem(t, rec, tt.wantStatus, tt.wantCode, tt.target)
			}

			if got := h.ping.count(); got != tt.wantPings {
				t.Errorf("ping calls = %d, want %d", got, tt.wantPings)
			}
		})
	}
}

// TestRequestID pins the correlation contract of §6: a value matching
// ^[0-9A-Za-z_-]{8,64}$ is honoured and echoed, anything else is replaced by a
// generated UUIDv7 in the canonical 36-character form, and the id the logs carry
// is always the id the response echoed. The id is not a token: the test asserts
// it names the request and nothing else.
func TestRequestID(t *testing.T) {
	const validIncoming = "client-request-01"

	tests := []struct {
		name     string
		incoming string
		wantEcho bool
	}{
		{name: "a valid incoming id is honoured", incoming: validIncoming, wantEcho: true},
		{name: "the minimum length is valid", incoming: "abcd1234", wantEcho: true},
		{name: "the maximum length is valid", incoming: strings.Repeat("a", 64), wantEcho: true},
		{name: "a too short id is replaced", incoming: strings.Repeat("a", 7)},
		{name: "a too long id is replaced", incoming: strings.Repeat("a", 65)},
		{name: "an id outside the alphabet is replaced", incoming: "not/an/id"},
		{name: "an id with whitespace is replaced", incoming: "client request 1"},
		{name: "an absent id is generated", incoming: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)

			req := httptest.NewRequest(http.MethodGet, "/livez", nil)
			if tt.incoming != "" {
				req.Header.Set("X-Request-ID", tt.incoming)
			}
			rec := httptest.NewRecorder()
			h.server.Engine().ServeHTTP(rec, req)

			got := rec.Header().Get("X-Request-ID")
			if got == "" {
				t.Fatal("X-Request-ID is absent from the response")
			}

			if tt.wantEcho {
				if got != tt.incoming {
					t.Fatalf("X-Request-ID = %q, want the incoming %q", got, tt.incoming)
				}
			} else {
				parsed, err := uuid.Parse(got)
				if err != nil {
					t.Fatalf("X-Request-ID = %q, not a UUID: %v", got, err)
				}
				if parsed.Version() != 7 {
					t.Errorf("X-Request-ID = %q, version %d, want 7", got, parsed.Version())
				}
				if len(got) != 36 {
					t.Errorf("X-Request-ID = %q, length %d, want the canonical 36", got, len(got))
				}
				if got == tt.incoming {
					t.Errorf("X-Request-ID = %q, the invalid incoming id was trusted", got)
				}
			}

			records := h.records(t)
			if len(records) != 1 {
				t.Fatalf("got %d records, want 1: %v", len(records), records)
			}
			if records[0]["request_id"] != got {
				t.Errorf("record request_id = %v, want the echoed %q", records[0]["request_id"], got)
			}
		})
	}
}

// TestNotFoundAndMethodNotAllowed pins that the two gaps Gin leaves by default
// answer the problem shape of §4, never its text/plain page, and that each
// writes its own single error record beside the access record.
func TestNotFoundAndMethodNotAllowed(t *testing.T) {
	tests := []struct {
		name   string
		method string
		target string
		status int
		code   string
	}{
		{name: "an unknown path is not_found", method: http.MethodGet, target: "/missing", status: http.StatusNotFound, code: "not_found"},
		{name: "a known path with the wrong method is method_not_allowed", method: http.MethodPost, target: "/livez", status: http.StatusMethodNotAllowed, code: "method_not_allowed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)

			rec := h.serve(t, tt.method, tt.target)

			assertProblem(t, rec, tt.status, tt.code, tt.target)

			access, failure := splitRecords(t, h.records(t))
			if access["status"] != float64(tt.status) {
				t.Errorf("access status = %v, want %d", access["status"], tt.status)
			}
			if access["route"] != "" {
				t.Errorf("access route = %v, want empty for an unmatched route", access["route"])
			}
			if access["code"] != tt.code {
				t.Errorf("access code = %v, want %q", access["code"], tt.code)
			}
			if failure["code"] != tt.code {
				t.Errorf("error record code = %v, want %q", failure["code"], tt.code)
			}
			if failure["level"] != "INFO" {
				t.Errorf("error record level = %v, want INFO for a 4xx transport problem", failure["level"])
			}
		})
	}
}

// TestAccessRecordFields pins the access record §6 restates once: one record per
// request, at completion, with request_id, method, path, route, status,
// duration_ms, bytes and code when the response carries one. The path is the
// request path and the route is the registered pattern, which is why the
// parameterised route below shows two different values.
func TestAccessRecordFields(t *testing.T) {
	h := newHarness(t)
	h.server.Engine().GET("/items/:id", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	rec := h.serve(t, http.MethodGet, "/items/abc1234")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}

	records := h.records(t)
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1: %v", len(records), records)
	}

	got := records[0]
	want := map[string]any{
		"msg":    accessRecordMessage,
		"level":  "INFO",
		"method": http.MethodGet,
		"path":   "/items/abc1234",
		"route":  "/items/:id",
		"status": float64(http.StatusNoContent),
		"bytes":  float64(0),
	}
	for key, wantValue := range want {
		if got[key] != wantValue {
			t.Errorf("%s = %v, want %v", key, got[key], wantValue)
		}
	}

	duration, ok := got["duration_ms"].(float64)
	if !ok {
		t.Fatalf("duration_ms = %v, want a number", got["duration_ms"])
	}
	if duration < 0 {
		t.Errorf("duration_ms = %v, want a non-negative duration", duration)
	}

	if got["request_id"] == nil || got["request_id"] == "" {
		t.Errorf("request_id = %v, want the generated id", got["request_id"])
	}

	// bytes is what the client received: the access record of a request with a
	// body counts the same bytes the recorder holds.
	rec = h.serve(t, http.MethodGet, "/livez")
	records = h.records(t)
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1: %v", len(records), records)
	}
	if gotBytes, wantBytes := records[0]["bytes"], float64(rec.Body.Len()); gotBytes != wantBytes {
		t.Errorf("bytes = %v, want the %v bytes of the response", gotBytes, wantBytes)
	}
}

// TestRecovery pins that a panic inside a request is contained into the
// internal_error problem of §4, with exactly one error record carrying the panic
// and its stack, and that the access record still closes with the 500 — which is
// why AccessLog sits outside Recovery in the chain.
func TestRecovery(t *testing.T) {
	t.Run("a panic becomes a problem document", func(t *testing.T) {
		h := newHarness(t)
		h.server.Engine().GET("/panics", func(*gin.Context) {
			panic("boom")
		})

		rec := h.serve(t, http.MethodGet, "/panics")

		assertProblem(t, rec, http.StatusInternalServerError, "internal_error", "/panics")

		access, failure := splitRecords(t, h.records(t))
		if access["status"] != float64(http.StatusInternalServerError) {
			t.Errorf("access status = %v, want the 500 Recovery wrote", access["status"])
		}
		if failure["level"] != "ERROR" {
			t.Errorf("error record = %v, want one record at error", failure)
		}
		if failure["code"] != "internal_error" {
			t.Errorf("error record code = %v, want internal_error", failure["code"])
		}
		if got, _ := failure["error"].(string); !strings.Contains(got, "boom") {
			t.Errorf("error record error = %v, want the panic", failure["error"])
		}
		if got, _ := failure["stack"].(string); got == "" {
			t.Error("error record has no stack")
		}
	})

	t.Run("a panic after the response started does not overwrite it", func(t *testing.T) {
		h := newHarness(t)
		h.server.Engine().GET("/partial", func(c *gin.Context) {
			c.String(http.StatusOK, "partial")
			panic("too late")
		})

		rec := h.serve(t, http.MethodGet, "/partial")

		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want the started 200", rec.Code)
		}
		if got := rec.Body.String(); got != "partial" {
			t.Errorf("body = %q, want the started %q, not a problem document over it", got, "partial")
		}
		if got := rec.Header().Get("Content-Type"); got == "application/problem+json" {
			t.Error("Content-Type = application/problem+json over a started response")
		}

		_, failure := splitRecords(t, h.records(t))
		if failure["level"] != "ERROR" {
			t.Errorf("error record = %v, want one record at error", failure)
		}
	})
}
