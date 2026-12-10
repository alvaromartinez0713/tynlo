// Colocated with the handler on purpose: T13 requires this file. It pins the
// transport edge of POST /api/v1/links — the binding that refuses a body the
// contract does not describe, the 201 with its Location header and the success
// envelope of docs/design.md §4, and an error returned untouched because the
// adapter, not the handler, renders the problem document (§5).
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
	"time"

	"github.com/gin-gonic/gin"

	"github.com/alvaromartinez0713/tynlo/internal/links/api/dto"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/usecase"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
	"github.com/alvaromartinez0713/tynlo/internal/platform/logging"
	"github.com/alvaromartinez0713/tynlo/internal/shared/problem"
)

const (
	// createCode is the candidate the generator hands out, and therefore the
	// code the 201 carries.
	createCode = "aB3xK9z"

	// createDestination is the destination a valid body carries.
	createDestination = "https://example.com/a/very/long/path?a=1"

	// createBaseURL is TYNLO_BASE_URL as internal/app would parse it, the value
	// both short_url and Location are composed from.
	createBaseURL = "http://localhost:8080"

	// createBaseHost is the host of that base, the one a destination may not
	// point back at.
	createBaseHost = "localhost:8080"
)

// createStoredAt is the instant the fake store reports as the moment the row was
// written, so the response's created_at is asserted against the store's clock.
var createStoredAt = time.Date(2026, time.December, 8, 18, 24, 0, 0, time.UTC)

// errCreateFindNotExpected reports a FindByCode call from create_link, which
// only saves.
var errCreateFindNotExpected = errors.New("create link must not read a code")

// createRepository is the double of domain.LinkRepository for this file: it
// counts the saves, can fail every one of them, and otherwise returns the link
// as a store would, with the instants its own clock wrote.
type createRepository struct {
	err   error
	saves int
}

// Save persists the link as the store holds it, or reports the configured
// failure.
func (r *createRepository) Save(_ context.Context, link domain.Link) (domain.Link, error) {
	r.saves++

	if r.err != nil {
		return domain.Link{}, r.err
	}

	var expiresAt *time.Time
	if expiry := link.ExpiresAt(); expiry != nil {
		at := createStoredAt.Add(expiry.Sub(link.CreatedAt()))
		expiresAt = &at
	}

	stored, err := domain.NewLink(link.Code(), link.Destination(), createStoredAt, expiresAt)
	if err != nil {
		return domain.Link{}, fmt.Errorf("fake store: store link: %w", err)
	}

	return stored.WithStoredState(testRequestID, true), nil
}

// FindByCode fails the test that reaches it: create_link only writes.
func (r *createRepository) FindByCode(context.Context, valueobject.ShortCode) (domain.Link, time.Time, error) {
	return domain.Link{}, time.Time{}, errCreateFindNotExpected
}

// createGenerator is the code generator double: it hands out one fixed
// candidate, so the assertion on the response names it.
type createGenerator struct{}

// New returns the candidate the 201 is expected to carry.
func (createGenerator) New() (valueobject.ShortCode, error) {
	code, err := valueobject.NewShortCode(createCode)
	if err != nil {
		return valueobject.ShortCode{}, fmt.Errorf("fake generator: %w", err)
	}

	return code, nil
}

// newCreateLinkHandler returns the handler over the two doubles and the base URL
// internal/app builds from TYNLO_BASE_URL.
func newCreateLinkHandler(t *testing.T, repo domain.LinkRepository) *CreateLinkHandler {
	t.Helper()

	base, err := url.Parse(createBaseURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", createBaseURL, err)
	}

	return &CreateLinkHandler{
		UC:      &usecase.CreateLink{Repo: repo, Codes: createGenerator{}, BaseHost: createBaseHost},
		BaseURL: base,
	}
}

// serveCreate runs one POST through the handler with body, and returns the
// recorded response with the error the handler returned.
func serveCreate(t *testing.T, handler *CreateLinkHandler, body string) (*httptest.ResponseRecorder, error) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	req := httptest.NewRequest(http.MethodPost, testPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(logging.WithRequestID(req.Context(), testRequestID))
	c.Request = req

	return rec, handler.Handle(c)
}

// silentCreateLog installs a default logger that discards records, so the event
// record the use case writes does not reach the test's stdout; the record itself
// is pinned by the use case's own test. Each vertical keeps its own helper in its
// own file, so a change to one vertical's file never breaks the other's.
func silentCreateLog(t *testing.T) {
	t.Helper()

	previous := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))

	t.Cleanup(func() { slog.SetDefault(previous) })
}

// TestCreateLinkHandlerWritesThe201 pins the success contract: the status, the
// absolute Location, the media type and the data envelope of §4, with the short
// URL and the header composed from the same base.
func TestCreateLinkHandlerWritesThe201(t *testing.T) {
	silentCreateLog(t)

	repo := &createRepository{}
	rec, err := serveCreate(t, newCreateLinkHandler(t, repo),
		`{"url": "`+createDestination+`"}`)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}

	if rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusCreated)
	}
	wantShortURL := createBaseURL + "/" + createCode
	if got := rec.Header().Get(locationHeader); got != wantShortURL {
		t.Errorf("Location = %q, want %q", got, wantShortURL)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want application/json; charset=utf-8", got)
	}

	var got dto.CreateLinkResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if got.Data.Code != createCode {
		t.Errorf("code = %q, want %q", got.Data.Code, createCode)
	}
	if got.Data.ShortURL != wantShortURL {
		t.Errorf("short_url = %q, want %q", got.Data.ShortURL, wantShortURL)
	}
	if got.Data.DestinationURL != createDestination {
		t.Errorf("destination_url = %q, want %q", got.Data.DestinationURL, createDestination)
	}
	if !got.Data.CreatedAt.Equal(createStoredAt) {
		t.Errorf("created_at = %v, want the store's %v", got.Data.CreatedAt, createStoredAt)
	}
	if got.Data.ExpiresAt != nil {
		t.Errorf("expires_at = %v, want null for a request without a TTL", got.Data.ExpiresAt)
	}
	if repo.saves != 1 {
		t.Errorf("saves = %d, want 1", repo.saves)
	}
}

// TestCreateLinkHandlerRefusesABodyItCannotBind pins the binding failures: a
// body that is not JSON, and one carrying a field the contract does not name,
// are both problem.ErrInvalidJSON, and neither reaches the use case.
func TestCreateLinkHandlerRefusesABodyItCannotBind(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"malformed body", `{"url":`},
		{"unknown field", `{"url": "` + createDestination + `", "ttl": 60}`},
		{"no url", `{}`},
		{"expires_in_seconds is not an integer", `{"url": "` + createDestination + `", "expires_in_seconds": "60"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			silentCreateLog(t)

			repo := &createRepository{}
			rec, err := serveCreate(t, newCreateLinkHandler(t, repo), tt.body)

			if !errors.Is(err, problem.ErrInvalidJSON) {
				t.Fatalf("Handle error = %v, want %v", err, problem.ErrInvalidJSON)
			}
			if repo.saves != 0 {
				t.Errorf("saves = %d, want 0: a refused body never reaches the use case", repo.saves)
			}
			if rec.Body.Len() != 0 {
				t.Errorf("body = %q, want the handler to write nothing", rec.Body.String())
			}
		})
	}
}

// TestCreateLinkHandlerReturnsTheUseCaseError pins that a domain failure leaves
// the response untouched and reaches the adapter with its sentinel intact, since
// the handler never renders and never chooses a status for one.
func TestCreateLinkHandlerReturnsTheUseCaseError(t *testing.T) {
	silentCreateLog(t)

	repo := &createRepository{err: domain.ErrCodeConflict}
	rec, err := serveCreate(t, newCreateLinkHandler(t, repo),
		`{"url": "`+createDestination+`"}`)

	if !errors.Is(err, usecase.ErrCodeGenerationExhausted) {
		t.Fatalf("Handle error = %v, want %v", err, usecase.ErrCodeGenerationExhausted)
	}
	if repo.saves != 5 {
		t.Errorf("saves = %d, want the 5 attempts of the retry ceiling", repo.saves)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("body = %q, want the handler to write nothing", rec.Body.String())
	}
	if loc := rec.Header().Get(locationHeader); loc != "" {
		t.Errorf("Location = %q, want no header on a failure", loc)
	}
}
