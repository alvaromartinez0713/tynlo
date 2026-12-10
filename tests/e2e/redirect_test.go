package e2e

import (
	"net/http"
	"regexp"
	"testing"
)

// requestIDHeader is the only correlation channel on both response shapes
// (docs/design.md §4). It is spelled here instead of imported, so the assertion
// reads the wire contract.
const requestIDHeader = "X-Request-ID"

// uuidV7Pattern is the canonical 36-character form of a UUIDv7 (RFC 9562), which
// is what a response carries when the request sent no usable id.
var uuidV7Pattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// notFoundTestCode is a seven-character code no test creates, so the unknown-code
// case looks exactly like a code the generator could have made.
const notFoundTestCode = "zzzzzzz"

// expiredTestCode is the code the expired fixture stores. Seven characters from
// [0-9A-Za-z], so it is a code the route accepts and the row is the only reason
// it does not resolve.
const expiredTestCode = "expired"

// createLink creates one link through the API under test and returns its code.
//
// The redirect cases read rows this helper created, so the 302 and the 404 that
// follow assert on rows the api wrote and no other writer touched
// (docs/design.md §7, test data rule 2).
func createLink(t *testing.T, destination string) string {
	t.Helper()

	resp := post(t, shortURIPath, aCreateRequest().withDestination(destination).build(t))
	if resp.status != 201 {
		t.Fatalf("create a link to %q: status = %d, want 201 (body: %s)", destination, resp.status, resp.body)
	}

	var envelope createEnvelope
	resp.json(t, &envelope)

	if envelope.Data.Code == "" {
		t.Fatalf("the create response carries no code: %s", resp.body)
	}

	return envelope.Data.Code
}

// TestResolveLinkRedirects proves the 302 of GET /:code and the two forms of
// X-Request-ID of §4: an id the client sent is echoed unchanged, and a request
// that sent none is answered with a fresh UUIDv7.
func TestResolveLinkRedirects(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	const (
		destination = "https://example.com/redirect-target"
		sentID      = "e2e-request-0001"
	)

	code := createLink(t, destination)

	req := newRequest(t, http.MethodGet, "/"+code)
	req.Header.Set(requestIDHeader, sentID)

	resp := doRequest(t, req)
	if resp.status != http.StatusFound {
		t.Fatalf("status = %d, want 302 (body: %s)", resp.status, resp.body)
	}
	if got := resp.header.Get("Location"); got != destination {
		t.Errorf("Location = %q, want the stored destination %q", got, destination)
	}
	if len(resp.body) != 0 {
		t.Errorf("body = %s, want the empty body a 302 carries", resp.body)
	}
	if got := resp.header.Get(requestIDHeader); got != sentID {
		t.Errorf("%s = %q, want the well-formed id the request sent, %q", requestIDHeader, got, sentID)
	}

	// A request that sends no id is answered with one, and it is the UUIDv7 of
	// §6 rather than a reflected value.
	fresh := get(t, "/"+code)
	if fresh.status != http.StatusFound {
		t.Fatalf("status = %d, want 302 (body: %s)", fresh.status, fresh.body)
	}
	if got := fresh.header.Get(requestIDHeader); !uuidV7Pattern.MatchString(got) {
		t.Errorf("%s = %q, want a generated UUIDv7 in canonical form", requestIDHeader, got)
	}
}

// TestResolveLinkUnknownCode proves an unknown code answers the one 404 of §4,
// in problem+json, and that the query changed nothing.
func TestResolveLinkUnknownCode(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	resp := get(t, "/"+notFoundTestCode)
	doc := resp.problem(t, http.StatusNotFound)

	if doc.Code != "not_found" {
		t.Errorf("code = %q, want %q", doc.Code, "not_found")
	}
	if doc.Type != "https://tynlo.link/problems/not-found" {
		t.Errorf("type = %q, want the URI derived from the code", doc.Type)
	}
	if want := "/" + notFoundTestCode; doc.Instance != want {
		t.Errorf("instance = %q, want the request path %q", doc.Instance, want)
	}

	if count := countLinks(t); count != 0 {
		t.Errorf("links holds %d rows, want none: resolving writes nothing", count)
	}
}

// TestResolveLinkExpiredLink proves the expired branch: the row exists and is
// active, its expires_at is in the past, and it answers the same 404 an unknown
// code does. The row comes from the pillar's fixture helper, because the API
// cannot create one that has already expired (docs/design.md §7).
func TestResolveLinkExpiredLink(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	insertExpiredLink(t, expiredTestCode)

	resp := get(t, "/"+expiredTestCode)
	doc := resp.problem(t, http.StatusNotFound)

	if doc.Code != "not_found" {
		t.Errorf("code = %q, want %q: an expired link and an unknown one are indistinguishable", doc.Code, "not_found")
	}

	// A lookup is a read: the expired row is still there, byte for byte.
	if count := countLinks(t); count != 1 {
		t.Errorf("links holds %d rows, want the one the fixture inserted", count)
	}
}

// TestUnknownRouteAnswersNotFound proves the NoRoute branch of §4: a path no
// route claims answers the not_found problem, never Gin's text/plain page.
//
// It also stands in for the 500 default branch of the problem catalog. That
// branch renders any failure the sentinel catalog does not know, and no HTTP
// request can produce one: every input the API accepts is mapped, and the
// failures that are not — a closed pool, a generator defect — cannot be crafted
// from the outside. The case is pinned where it can be, by the colocated test of
// internal/links/api, and here by the one transport gap a client can reach.
func TestUnknownRouteAnswersNotFound(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	const path = "/no/such/path"

	resp := get(t, path)
	doc := resp.problem(t, http.StatusNotFound)

	if doc.Code != "not_found" {
		t.Errorf("code = %q, want %q", doc.Code, "not_found")
	}
	if doc.Instance != path {
		t.Errorf("instance = %q, want the request path %q", doc.Instance, path)
	}
}

// TestKnownPathWrongMethod proves the MethodNotAllowed branch of §4: the path
// exists and the method does not, which Gin answers with a 404 and a text/plain
// body unless the branch is registered.
func TestKnownPathWrongMethod(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	resp := doRequest(t, newRequest(t, http.MethodDelete, shortURIPath))
	doc := resp.problem(t, http.StatusMethodNotAllowed)

	if doc.Code != "method_not_allowed" {
		t.Errorf("code = %q, want %q", doc.Code, "method_not_allowed")
	}
}
