// Colocated with the handler on purpose: T14 requires this file. It pins the
// two behaviours of GET /:code at the transport edge — a redirect carrying the
// stored destination, and a returned error that leaves the response untouched
// because the adapter, not the handler, renders the problem document
// (docs/design.md §5).
package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/usecase"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

const (
	// redirectCode is the code the redirect case follows.
	redirectCode = "aB3xK9z"

	// redirectDestination is the stored destination the Location header must
	// carry unchanged.
	redirectDestination = "https://example.com/a/very/long/path?a=1"

	// unknownCode is a well-formed code no row holds.
	unknownCode = "zzzzz9z"
)

// redirectCreatedAt is the creation instant the resolved link was written at.
var redirectCreatedAt = time.Date(2026, time.December, 8, 18, 24, 0, 0, time.UTC)

// errResolveSaveNotExpected reports a Save call from resolve_link, which never
// saves.
var errResolveSaveNotExpected = errors.New("resolve link must not save")

// resolveRepository is the double of domain.LinkRepository for this file: the
// handler test replaces the one collaborator it does not own, and no double
// ships in a production package (docs/design.md §7).
type resolveRepository struct {
	link  domain.Link
	dbNow time.Time
	err   error
}

// Save fails the test that reaches it: resolve_link only reads.
func (r resolveRepository) Save(context.Context, domain.Link) (domain.Link, error) {
	return domain.Link{}, errResolveSaveNotExpected
}

// FindByCode returns what the case declared.
func (r resolveRepository) FindByCode(context.Context, valueobject.ShortCode) (domain.Link, time.Time, error) {
	return r.link, r.dbNow, r.err
}

// silentLogger installs a default logger that discards records, so the event
// record the use case writes does not reach the test's stdout; the record
// itself is pinned by the use case's own test.
func silentLogger(t *testing.T) {
	t.Helper()

	previous := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))

	t.Cleanup(func() { slog.SetDefault(previous) })
}

// mustResolvableLink builds the link the redirect case reads, through the real
// constructors.
func mustResolvableLink(t *testing.T) domain.Link {
	t.Helper()

	code, err := valueobject.NewShortCode(redirectCode)
	if err != nil {
		t.Fatalf("NewShortCode(%q): %v", redirectCode, err)
	}
	destination, err := valueobject.NewDestinationURL(redirectDestination, "")
	if err != nil {
		t.Fatalf("NewDestinationURL(%q): %v", redirectDestination, err)
	}
	link, err := domain.NewLink(code, destination, redirectCreatedAt, nil)
	if err != nil {
		t.Fatalf("NewLink: %v", err)
	}

	return link.WithStoredState(testRequestID, true)
}

// TestResolveLinkHandlerRedirects pins the 302 of docs/design.md §4: the status,
// the Location header and an empty body, on the route the composition root
// registers.
func TestResolveLinkHandlerRedirects(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silentLogger(t)

	uc := &usecase.ResolveLink{Repo: resolveRepository{link: mustResolvableLink(t), dbNow: redirectCreatedAt}}
	handler := &ResolveLinkHandler{UC: uc}

	problems := &Problems{Log: slog.New(slog.DiscardHandler)}
	engine := gin.New()
	engine.GET("/:code", problems.Wrap(handler.Handle))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/"+redirectCode, nil)
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusFound)
	}
	if got := rec.Header().Get("Location"); got != redirectDestination {
		t.Errorf("Location = %q, want the stored destination %q", got, redirectDestination)
	}
	// §4 spells the 302 body as empty: the destination travels in Location
	// alone, so nothing renders the stored URL as an HTML document.
	if body := rec.Body.String(); body != "" {
		t.Errorf("body = %q, want it empty", body)
	}
	if got := rec.Header().Get("Content-Type"); got != "" {
		t.Errorf("Content-Type = %q, want none on a body-less redirect", got)
	}
}

// TestResolveLinkHandlerReturnsTheError pins the failure path of a handler: the
// use case's error comes back unchanged and the handler writes nothing, so the
// adapter renders the one 404 document of docs/design.md §4.
func TestResolveLinkHandlerReturnsTheError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silentLogger(t)

	notFound := fmt.Errorf("links data: find link %q: %w", unknownCode, domain.ErrLinkNotFound)
	uc := &usecase.ResolveLink{Repo: resolveRepository{err: notFound}}
	handler := &ResolveLinkHandler{UC: uc}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/"+unknownCode, nil)
	c.Params = gin.Params{{Key: "code", Value: unknownCode}}

	err := handler.Handle(c)

	if !errors.Is(err, domain.ErrLinkNotFound) {
		t.Fatalf("Handle error = %v, want %v", err, domain.ErrLinkNotFound)
	}
	if _, want := uc.Execute(context.Background(), unknownCode); err.Error() != want.Error() {
		t.Errorf("handler error = %q, want the use case's %q unchanged", err, want)
	}
	if c.Writer.Written() {
		t.Error("the handler wrote the response, want the adapter to render the problem")
	}
	if rec.Body.Len() != 0 {
		t.Errorf("body = %q, want it empty", rec.Body.String())
	}
}
