// Package acceptance proves the business stories of the links context.
//
// It composes the application in process through internal/app: a real Gin
// engine with its real routes, the real use cases and handlers, and an
// in-memory LinkRepository defined here in place of the pgx adapter. It needs
// no database, no server process and no environment variable, so it runs
// inside make test and never skips.
package acceptance

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/alvaromartinez0713/tynlo/internal/app"
	"github.com/alvaromartinez0713/tynlo/internal/platform/config"
)

// baseURL is the TYNLO_BASE_URL every case composes its short links from.
// It is the development value of docs/design.md §4, built here and never read
// from the process environment: the pillar opens no environment at all.
const baseURL = "http://localhost:8080"

// problemMediaType is the media type every error of §4 answers with.
const problemMediaType = "application/problem+json"

// testConfig builds the validated configuration in the test.
//
// It carries no database URL on purpose: the in-memory repository replaces the
// pgx adapter, so composing the tree opens no pool and no story needs a
// database (docs/design.md §7). The server the tree builds is never started,
// because the stories serve the engine through httptest instead.
func testConfig(t *testing.T) config.Config {
	t.Helper()

	base, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse the base URL %q: %v", baseURL, err)
	}

	return config.Config{
		HTTPAddr:     "127.0.0.1:0",
		BaseURL:      base,
		LogLevel:     slog.LevelError,
		PoolMaxConns: 10,
		DrainPeriod:  time.Millisecond,
	}
}

// harness is one composed tree and the double it was built around.
//
// The stories read the double's counters directly: a request's success is
// observed on the wire, and "no row was written" or "no code was consumed" is
// observed on the store, because the production path exposes no way to ask
// (docs/design.md §7).
type harness struct {
	engine *gin.Engine
	links  *memoryRepository
}

// newHarness composes the application through app.New with the in-memory
// repository, which is the same root production builds with one collaborator
// replaced (ADR-18, docs/design.md §7).
func newHarness(t *testing.T) *harness {
	t.Helper()

	gin.SetMode(gin.TestMode)

	links := newMemoryRepository()
	application, err := app.New(context.Background(), testConfig(t), app.Options{Links: links})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() {
		if err := application.Shutdown(context.Background()); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	})

	return &harness{engine: application.Engine(), links: links}
}

// post sends one create request body through the engine.
func (h *harness) post(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()

	request := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")

	return h.serve(t, request)
}

// get sends one GET for path through the engine.
func (h *harness) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()

	return h.serve(t, httptest.NewRequest(http.MethodGet, path, nil))
}

// serve runs req through the composed engine and returns the recorder.
func (h *harness) serve(t *testing.T, request *http.Request) *httptest.ResponseRecorder {
	t.Helper()

	recorder := httptest.NewRecorder()
	h.engine.ServeHTTP(recorder, request)

	return recorder
}

// shorten creates one link for destination and returns the resource the 201
// carries.
//
// The body is encoded instead of formatted, so a destination carrying a quote
// or a backslash still arrives as one JSON string.
func (h *harness) shorten(t *testing.T, destination string) createdLink {
	t.Helper()

	body, err := json.Marshal(map[string]string{"url": destination})
	if err != nil {
		t.Fatalf("encode the create body for %q: %v", destination, err)
	}

	response := h.post(t, string(body))
	if response.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/links status = %d, want %d: body %s",
			response.Code, http.StatusCreated, response.Body.String())
	}

	return decodeCreated(t, response)
}

// createdLink is the data member of the 201 envelope of docs/design.md §4.
//
// It is declared here instead of being decoded into the production DTO so the
// wire contract is asserted by the test and not by the struct it shares with
// the handler.
type createdLink struct {
	Code           string     `json:"code"`
	ShortURL       string     `json:"short_url"`
	DestinationURL string     `json:"destination_url"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      *time.Time `json:"expires_at"`
}

// decodeCreated asserts the success envelope of a 201 and returns its data
// member: one helper per shape, so a story asserts behaviour and not JSON
// plumbing (docs/design.md §7).
func decodeCreated(t *testing.T, response *httptest.ResponseRecorder) createdLink {
	t.Helper()

	if got := response.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want the JSON success body", got)
	}

	var envelope struct {
		Data createdLink `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode the create response %q: %v", response.Body.String(), err)
	}

	return envelope.Data
}

// problemDocument is the RFC 9457 document of docs/design.md §4, declared here
// for the same reason as createdLink: the members a client reads are the test's
// own, not the production struct's.
type problemDocument struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail"`
	Instance string `json:"instance"`
	Code     string `json:"code"`
	Reason   string `json:"reason"`
}

// withoutInstance returns the document without its instance member.
//
// instance is the request's own path, so two 404s for two different codes
// differ there by construction; everything else the contract fixes, and that is
// what the uniform 404 of §4 is asserted on.
func (d problemDocument) withoutInstance() problemDocument {
	d.Instance = ""

	return d
}

// problemOf asserts response is a problem document with wantStatus as its status
// and returns it decoded: the other half of the one helper per shape.
func problemOf(t *testing.T, response *httptest.ResponseRecorder, wantStatus int) problemDocument {
	t.Helper()

	if response.Code != wantStatus {
		t.Fatalf("status = %d, want %d: body %s", response.Code, wantStatus, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != problemMediaType {
		t.Errorf("Content-Type = %q, want %q", got, problemMediaType)
	}

	var doc problemDocument
	if err := json.Unmarshal(response.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode the problem document %q: %v", response.Body.String(), err)
	}
	if doc.Status != wantStatus {
		t.Errorf("problem status = %d, want %d repeated in the body", doc.Status, wantStatus)
	}

	return doc
}
