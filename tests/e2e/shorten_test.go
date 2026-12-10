package e2e

import (
	"regexp"
	"testing"
	"time"
)

// shortURIPath is the route every create test posts to.
const shortURIPath = "/api/v1/links"

// shortCodePattern is the format of §6: seven characters from [0-9A-Za-z]. A
// test cannot know the value, so it asserts the shape and the row it produced.
var shortCodePattern = regexp.MustCompile(`^[0-9A-Za-z]{7}$`)

// createEnvelope is the success body of docs/design.md §4 as a client reads it.
type createEnvelope struct {
	Data createData `json:"data"`
}

// createData is the resource of that envelope, member by member.
type createData struct {
	Code           string     `json:"code"`
	ShortURL       string     `json:"short_url"`
	DestinationURL string     `json:"destination_url"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      *time.Time `json:"expires_at"`
}

// TestCreateLinkCreated proves the 201 of POST /api/v1/links: the Location
// header, the success envelope, and the row the api under test really wrote.
func TestCreateLinkCreated(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	const destination = "https://example.com/a/very/long/path?a=1"

	resp := post(t, shortURIPath, aCreateRequest().withDestination(destination).build(t))
	resp.requireContentType(t, jsonContentType)

	if resp.status != 201 {
		t.Fatalf("status = %d, want 201 (body: %s)", resp.status, resp.body)
	}

	var envelope createEnvelope
	resp.json(t, &envelope)

	code := envelope.Data.Code
	if !shortCodePattern.MatchString(code) {
		t.Fatalf("code = %q, want seven characters from [0-9A-Za-z]", code)
	}

	// Both the header and the body follow TYNLO_BASE_URL and are the same value,
	// so a client that follows the Location reaches the route under test.
	wantShortURL := serviceBaseURL + "/" + code
	if got := resp.header.Get("Location"); got != wantShortURL {
		t.Errorf("Location = %q, want %q", got, wantShortURL)
	}
	if envelope.Data.ShortURL != wantShortURL {
		t.Errorf("short_url = %q, want %q", envelope.Data.ShortURL, wantShortURL)
	}
	if envelope.Data.DestinationURL != destination {
		t.Errorf("destination_url = %q, want the stored %q", envelope.Data.DestinationURL, destination)
	}
	if envelope.Data.CreatedAt.IsZero() {
		t.Error("created_at is the zero instant, want the creation instant the database wrote")
	}
	if envelope.Data.ExpiresAt != nil {
		t.Errorf("expires_at = %v, want null for a request without a TTL", *envelope.Data.ExpiresAt)
	}

	// The row the 201 answered with is the row a later redirect reads, and no
	// other writer touched it (docs/design.md §7, test data rule 2).
	stored := readLink(t, code)
	if stored.destination != destination {
		t.Errorf("the stored destination_url = %q, want %q", stored.destination, destination)
	}
	if stored.expiresAt != nil {
		t.Errorf("the stored expires_at = %v, want NULL", *stored.expiresAt)
	}
	if count := countLinks(t); count != 1 {
		t.Errorf("links holds %d rows, want the one this test created", count)
	}
}

// TestCreateLinkRejectsInvalidURL proves the 422 invalid_url of §4: the stable
// code, the reason, the errors[] element pointing at the JSON field, and that
// the refused request wrote no row.
func TestCreateLinkRejectsInvalidURL(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	resp := post(t, shortURIPath, aCreateRequest().withDestination("example.com/page").build(t))
	doc := resp.problem(t, 422)

	if doc.Code != "invalid_url" {
		t.Errorf("code = %q, want %q", doc.Code, "invalid_url")
	}
	if doc.Type != "https://tynlo.link/problems/invalid-url" {
		t.Errorf("type = %q, want the URI derived from the code", doc.Type)
	}
	if doc.Reason != "missing_scheme" {
		t.Errorf("reason = %q, want %q", doc.Reason, "missing_scheme")
	}
	if doc.Instance != shortURIPath {
		t.Errorf("instance = %q, want the request path %q", doc.Instance, shortURIPath)
	}
	if len(doc.Errors) != 1 {
		t.Fatalf("errors[] holds %d entries, want the one violated rule (%s)", len(doc.Errors), resp.body)
	}
	if got := doc.Errors[0]; got.Pointer != "/url" || got.Code != "missing_scheme" {
		t.Errorf("errors[0] = {pointer %q, code %q}, want {/url, missing_scheme}", got.Pointer, got.Code)
	}

	if count := countLinks(t); count != 0 {
		t.Errorf("links holds %d rows, want none: a refused request writes nothing", count)
	}
}

// TestCreateLinkRejectsMalformedBody proves the 400 invalid_json of §4: a body
// that is not the object the contract describes never reaches the use case, and
// no errors[] array accompanies it.
func TestCreateLinkRejectsMalformedBody(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	resp := post(t, shortURIPath, createPayload{
		body:        []byte(`{"url":`),
		contentType: jsonContentType,
	})
	doc := resp.problem(t, 400)

	if doc.Code != "invalid_json" {
		t.Errorf("code = %q, want %q", doc.Code, "invalid_json")
	}
	if len(doc.Errors) != 0 {
		t.Errorf("errors[] holds %d entries, want none for a binding failure", len(doc.Errors))
	}

	if count := countLinks(t); count != 0 {
		t.Errorf("links holds %d rows, want none: a refused request writes nothing", count)
	}
}

// TestCreateLinkRejectsOutOfRangeTTL proves the 422 invalid_expiry of §4: the
// duration is bounded at both ends, the reason names which end, and the refused
// request wrote no row.
func TestCreateLinkRejectsOutOfRangeTTL(t *testing.T) {
	requireDatabase(t)

	cases := []struct {
		name   string
		ttl    int
		reason string
	}{
		{name: "below the one minute minimum", ttl: 59, reason: "ttl_too_short"},
		{name: "above the ten year maximum", ttl: 315_360_001, reason: "ttl_too_long"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)

			resp := post(t, shortURIPath, aCreateRequest().withTTL(tc.ttl).build(t))
			doc := resp.problem(t, 422)

			if doc.Code != "invalid_expiry" {
				t.Errorf("code = %q, want %q", doc.Code, "invalid_expiry")
			}
			if doc.Reason != tc.reason {
				t.Errorf("reason = %q, want %q", doc.Reason, tc.reason)
			}
			if len(doc.Errors) != 1 {
				t.Fatalf("errors[] holds %d entries, want the one violated rule (%s)", len(doc.Errors), resp.body)
			}
			if got := doc.Errors[0]; got.Pointer != "/expires_in_seconds" || got.Code != tc.reason {
				t.Errorf("errors[0] = {pointer %q, code %q}, want {/expires_in_seconds, %s}",
					got.Pointer, got.Code, tc.reason)
			}

			if count := countLinks(t); count != 0 {
				t.Errorf("links holds %d rows, want none: a refused request writes nothing", count)
			}
		})
	}
}
