package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
	"github.com/alvaromartinez0713/tynlo/internal/platform/config"
)

// fakeRepository is the in-memory LinkRepository this test composes the tree
// with, so no case needs a database.
//
// It answers what the pgx adapter answers: the conflict sentinel on a taken
// code and the not-found sentinel on an unknown one, never an error type of its
// own, because a look-alike would be invisible to the errors.Is the use cases
// use (docs/design.md §7).
type fakeRepository struct {
	mu    sync.Mutex
	links map[string]domain.Link
	saves int
}

var _ domain.LinkRepository = (*fakeRepository)(nil)

func newFakeRepository() *fakeRepository {
	return &fakeRepository{links: make(map[string]domain.Link)}
}

func (f *fakeRepository) Save(_ context.Context, link domain.Link) (domain.Link, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	code := link.Code().String()
	if _, taken := f.links[code]; taken {
		return domain.Link{}, domain.ErrCodeConflict
	}

	stored := link.WithStoredState(fmt.Sprintf("id-%d", f.saves+1), true)
	f.links[code] = stored
	f.saves++

	return stored, nil
}

func (f *fakeRepository) FindByCode(_ context.Context, code valueobject.ShortCode) (domain.Link, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	link, found := f.links[code.String()]
	if !found {
		return domain.Link{}, time.Time{}, domain.ErrLinkNotFound
	}

	// The database's own now arrives with the row in production; here it is the
	// test's clock, which is what the aggregate compares the expiry against.
	return link, time.Now(), nil
}

// holds reports whether the repository stored a link under code.
func (f *fakeRepository) holds(code string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	_, found := f.links[code]

	return found
}

// baseURL is the TYNLO_BASE_URL every case composes its short links from.
const baseURL = "https://tynlo.test"

// testConfig is a validated configuration built in the test.
//
// It carries no database URL on purpose: the repository is supplied, and
// composing the tree must then open no pool, which is what keeps this test —
// and the acceptance pillar — free of a database.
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

// newTestApp composes the tree through New with the fake repository, which is
// the root tests/acceptance composes in process.
func newTestApp(t *testing.T) (*App, *fakeRepository) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	repo := newFakeRepository()
	application, err := New(context.Background(), testConfig(t), Options{Links: repo})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := application.Shutdown(context.Background()); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	})

	return application, repo
}

// serve sends req through the composed engine and returns the recorder.
func serve(application *App, req *http.Request) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	application.Engine().ServeHTTP(recorder, req)

	return recorder
}

// TestNewAnswersLiveness covers the base route a deployment probes first: the
// engine New returns answers GET /livez with 200 and touches no database.
func TestNewAnswersLiveness(t *testing.T) {
	application, _ := newTestApp(t)

	response := serve(application, httptest.NewRequest(http.MethodGet, "/livez", nil))

	if response.Code != http.StatusOK {
		t.Fatalf("GET /livez status = %d, want %d: body %s",
			response.Code, http.StatusOK, response.Body.String())
	}
}

// TestNewShortensAndFollows covers the two routes of the context end to end:
// the create reaches the repository and answers 201 with a Location, and the
// code it stored then redirects.
func TestNewShortensAndFollows(t *testing.T) {
	application, repo := newTestApp(t)

	request := httptest.NewRequest(http.MethodPost, "/api/v1/links",
		strings.NewReader(`{"url":"https://example.com/x"}`))
	request.Header.Set("Content-Type", "application/json")

	created := serve(application, request)
	if created.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/links status = %d, want %d: body %s",
			created.Code, http.StatusCreated, created.Body.String())
	}

	var body struct {
		Data struct {
			Code     string `json:"code"`
			ShortURL string `json:"short_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode the create response %q: %v", created.Body.String(), err)
	}

	code := body.Data.Code
	if code == "" {
		t.Fatalf("the create response carries no code: %s", created.Body.String())
	}
	if want := baseURL + "/" + code; body.Data.ShortURL != want {
		t.Errorf("short_url = %q, want %q", body.Data.ShortURL, want)
	}
	if got := created.Header().Get("Location"); got != body.Data.ShortURL {
		t.Errorf("Location = %q, want the short_url %q", got, body.Data.ShortURL)
	}
	if !repo.holds(code) {
		t.Fatalf("the repository holds no link for the code %q the response carries", code)
	}

	redirect := serve(application, httptest.NewRequest(http.MethodGet, "/"+code, nil))
	if redirect.Code != http.StatusFound {
		t.Fatalf("GET /%s status = %d, want %d: body %s",
			code, redirect.Code, http.StatusFound, redirect.Body.String())
	}
	if got := redirect.Header().Get("Location"); got != "https://example.com/x" {
		t.Errorf("GET /%s Location = %q, want %q", code, got, "https://example.com/x")
	}
}

// TestReservedDerivesFromTheEngine covers reserved.go against the real
// registry: every literal path segment is reserved, the code parameter is not,
// the words that are not routes are, and the list is sorted and free of
// duplicates.
func TestReservedDerivesFromTheEngine(t *testing.T) {
	application, _ := newTestApp(t)

	reserved := Reserved(application.Engine())

	want := []string{"livez", "readyz", "healthz", "metrics", "favicon"}
	for _, word := range want {
		if !contains(reserved, word) {
			t.Errorf("reserved = %v, want it to contain %q", reserved, word)
		}
	}

	// A valid seven-character code proves the list is the registered words and
	// not everything, and the parameter itself is skipped because it starts
	// with ":".
	for _, word := range []string{"aB3xK9z", "code"} {
		if contains(reserved, word) {
			t.Errorf("reserved = %v, want it not to contain %q", reserved, word)
		}
	}

	if !sort.StringsAreSorted(reserved) {
		t.Errorf("reserved = %v, want it sorted", reserved)
	}
	for i := 1; i < len(reserved); i++ {
		if reserved[i] == reserved[i-1] {
			t.Errorf("reserved = %v, want it free of duplicates", reserved)

			break
		}
	}
}

// contains reports whether words holds word.
func contains(words []string, word string) bool {
	for _, candidate := range words {
		if candidate == word {
			return true
		}
	}

	return false
}
