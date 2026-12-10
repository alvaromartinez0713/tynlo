package acceptance

import (
	"net/http"
	"testing"
)

// codeLength is the number of characters a short code has (docs/design.md §6).
const codeLength = 7

// TestShortenThenFollow is the story the product exists for: a client shortens a
// destination and the code it gets back redirects to it.
//
// Both halves are observed on the wire and neither through the store: the 201
// carries the resource, and the 302 it enables is what proves the row the create
// wrote is the row the resolve read (docs/design.md §7).
func TestShortenThenFollow(t *testing.T) {
	h := newHarness(t)

	const destination = "https://example.com/a/very/long/path?a=1"

	body := `{"url":"` + destination + `"}`
	response := h.post(t, body)
	if response.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/links status = %d, want %d: body %s",
			response.Code, http.StatusCreated, response.Body.String())
	}

	created := decodeCreated(t, response)
	if len(created.Code) != codeLength {
		t.Fatalf("code %q is %d characters, want %d", created.Code, len(created.Code), codeLength)
	}

	// short_url and Location follow TYNLO_BASE_URL and are composed once, so the
	// header and the body can never disagree (§4).
	wantShortURL := baseURL + "/" + created.Code
	if created.ShortURL != wantShortURL {
		t.Errorf("short_url = %q, want %q", created.ShortURL, wantShortURL)
	}
	if got := response.Header().Get("Location"); got != wantShortURL {
		t.Errorf("Location = %q, want %q", got, wantShortURL)
	}
	if created.DestinationURL != destination {
		t.Errorf("destination_url = %q, want %q", created.DestinationURL, destination)
	}
	if created.CreatedAt.IsZero() {
		t.Error("created_at is the zero time, want the instant the store wrote")
	}
	if created.ExpiresAt != nil {
		t.Errorf("expires_at = %v, want null for a link created without a duration", created.ExpiresAt)
	}

	followed := h.get(t, "/"+created.Code)
	if followed.Code != http.StatusFound {
		t.Fatalf("GET /%s status = %d, want %d: body %s",
			created.Code, followed.Code, http.StatusFound, followed.Body.String())
	}
	if got := followed.Header().Get("Location"); got != destination {
		t.Errorf("GET /%s Location = %q, want %q", created.Code, got, destination)
	}
	if body := followed.Body.String(); body != "" {
		t.Errorf("GET /%s body = %q, want the empty body of §4", created.Code, body)
	}
}

// TestNonResolvableCodesAnswerTheSameProblem is the uniform 404 of §4: an
// unknown code, a code no request ever received and a code whose link has
// expired answer one document, so a client cannot tell which codes exist.
//
// The expired link is the one state the API cannot produce before a test gives
// up waiting — the minimum duration is 60 seconds — and this pillar is where it
// is proven, because the in-memory store is the test's own (docs/design.md §7).
func TestNonResolvableCodesAnswerTheSameProblem(t *testing.T) {
	h := newHarness(t)

	// A code the store holds under a link that expired a minute ago.
	expiredCode := "exPire1"
	h.links.seed(aLink().withCode(expiredCode).expired().build(t))

	cases := []struct {
		name string
		path string
	}{
		{name: "a code no row holds", path: "/aB3xK9z"},
		{name: "a code no request ever received", path: "/zzZz999"},
		{name: "a code whose link expired", path: "/" + expiredCode},
	}

	const wantType = "https://tynlo.link/problems/not-found"

	var first problemDocument
	for i, tc := range cases {
		doc := problemOf(t, h.get(t, tc.path), http.StatusNotFound)

		if doc.Code != "not_found" {
			t.Errorf("%s: code = %q, want %q", tc.name, doc.Code, "not_found")
		}
		if doc.Type != wantType {
			t.Errorf("%s: type = %q, want %q", tc.name, doc.Type, wantType)
		}
		if doc.Instance != tc.path {
			t.Errorf("%s: instance = %q, want the request path %q", tc.name, doc.Instance, tc.path)
		}

		// instance is the requested path, so it is the one member two 404s for
		// two codes cannot share; every other member must be identical.
		comparable := doc.withoutInstance()
		if i == 0 {
			first = comparable

			continue
		}
		if comparable != first {
			t.Errorf("%s: problem document = %+v, want the same document as the unknown code %+v",
				tc.name, comparable, first)
		}
	}
}

// TestRejectedRequestLeavesTheRepositoryUntouched is the failure half of the
// create story: a request the domain refuses writes no row and draws no code.
//
// The counters are the assertion, not the map: the production path exposes no
// way to ask the store, and "no save was attempted" is exactly what a consumed
// code would have produced (docs/design.md §7).
func TestRejectedRequestLeavesTheRepositoryUntouched(t *testing.T) {
	h := newHarness(t)

	doc := problemOf(t, h.post(t, `{"url":"not-a-url"}`), http.StatusUnprocessableEntity)
	if doc.Code != "invalid_url" {
		t.Errorf("code = %q, want %q", doc.Code, "invalid_url")
	}
	if doc.Reason != "missing_scheme" {
		t.Errorf("reason = %q, want %q", doc.Reason, "missing_scheme")
	}

	if h.links.saves != 0 {
		t.Errorf("the store recorded %d saves, want 0: a rejected request draws no code", h.links.saves)
	}
	if h.links.finds != 0 {
		t.Errorf("the store recorded %d finds, want 0: a rejected request reads nothing", h.links.finds)
	}
}

// TestCollidingSavesExhaustIntoCodeGenerationExhausted is the retry of §4,
// proven with no database: the store's knob forces collisions, so four of them
// still produce a link and five answer code_generation_exhausted.
//
// The successful half is the control that the retry actually retries: a use case
// that gave up on the first collision would answer the same 500 for four.
func TestCollidingSavesExhaustIntoCodeGenerationExhausted(t *testing.T) {
	const destination = "https://example.com/x"

	t.Run("four collisions then a success", func(t *testing.T) {
		h := newHarness(t)
		h.links.FailNextSaves(4)

		created := h.shorten(t, destination)
		if created.DestinationURL != destination {
			t.Errorf("destination_url = %q, want %q", created.DestinationURL, destination)
		}
		if h.links.saves != 5 {
			t.Errorf("the store recorded %d saves, want 5: four collisions and the attempt that stored", h.links.saves)
		}
	})

	t.Run("five collisions exhaust the retry", func(t *testing.T) {
		h := newHarness(t)
		h.links.FailNextSaves(5)

		doc := problemOf(t, h.post(t, `{"url":"`+destination+`"}`), http.StatusInternalServerError)
		if doc.Code != "code_generation_exhausted" {
			t.Errorf("code = %q, want %q", doc.Code, "code_generation_exhausted")
		}
		if h.links.saves != 5 {
			t.Errorf("the store recorded %d saves, want 5: the five attempts of the ceiling", h.links.saves)
		}
	})
}

// TestNoReservedWordIsHandedOut is the assertion of §7 that the reserved list
// holds in practice: a create never answers a word the engine's own routes and
// the tooling need.
//
// The list is derived by internal/app from gin's registry, so this story asks
// the real generator for several codes and refuses each of the five words.
func TestNoReservedWordIsHandedOut(t *testing.T) {
	h := newHarness(t)

	reserved := []string{"livez", "readyz", "healthz", "metrics", "favicon"}

	for i := 0; i < 12; i++ {
		created := h.shorten(t, "https://example.com/page")

		for _, word := range reserved {
			if created.Code == word {
				t.Fatalf("create %d answered the reserved word %q", i+1, word)
			}
		}
	}
}
