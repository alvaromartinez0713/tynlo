package e2e

import (
	"encoding/json"
	"testing"
)

// defaultDestination is the URL every create request carries unless a test says
// otherwise: a valid absolute https URL with a host that is not the base host of
// the running process, so the default never trips the self-reference rule.
const defaultDestination = "https://example.com/a/very/long/path?a=1"

// createPayload is the body of one POST /api/v1/links together with the media
// type it is sent with.
type createPayload struct {
	body        []byte
	contentType string
}

// createRequestBuilder builds that body. Every field has a named default, so a
// test states only the field it is about and the payload still says what it
// proves (docs/design.md §7).
type createRequestBuilder struct {
	destination string
	expiresIn   *int
}

// aCreateRequest is the Object Mother entry point: a request every test starts
// from.
func aCreateRequest() *createRequestBuilder {
	return &createRequestBuilder{destination: defaultDestination}
}

// withDestination replaces the destination the request asks to shorten.
func (b *createRequestBuilder) withDestination(destination string) *createRequestBuilder {
	b.destination = destination

	return b
}

// withTTL asks for a lifetime of seconds, which is what makes expires_at a
// timestamp instead of null.
func (b *createRequestBuilder) withTTL(seconds int) *createRequestBuilder {
	b.expiresIn = &seconds

	return b
}

// build renders the request as the JSON body and the content type to send it
// with.
//
// expiring is omitted when no TTL was asked for, because the contract makes the
// field optional and an absent value means no expiry; a TTL of zero would be a
// different request and a refused one.
func (b *createRequestBuilder) build(t *testing.T) createPayload {
	t.Helper()

	body := struct {
		URL              string `json:"url"`
		ExpiresInSeconds *int   `json:"expires_in_seconds,omitempty"`
	}{
		URL:              b.destination,
		ExpiresInSeconds: b.expiresIn,
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("encode the create request: %v", err)
	}

	return createPayload{body: encoded, contentType: jsonContentType}
}
