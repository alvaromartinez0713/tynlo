// Package dto holds the wire types of the links context: the JSON shapes of
// docs/design.md §4 and the translation to and from the use cases' Input and
// Output.
//
// It is the reusable vocabulary of the transport, so it holds no behaviour
// beyond that translation and no rule of its own: the handler binds into it and
// calls the use case, and api imports this package, never the reverse.
package dto

import (
	"strings"
	"time"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain/usecase"
)

// CreateLinkRequest is the body of POST /api/v1/links.
//
// url is required, so a body that omits it fails binding and answers 400
// invalid_json instead of reaching the domain with an empty destination.
// expires_in_seconds is optional and absent or null means no expiry.
type CreateLinkRequest struct {
	URL              string `json:"url" binding:"required"`
	ExpiresInSeconds *int   `json:"expires_in_seconds,omitempty"`
}

// ToInput translates the request into the use case's input.
func (r CreateLinkRequest) ToInput() usecase.CreateLinkInput {
	return usecase.CreateLinkInput{
		DestinationURL:   r.URL,
		ExpiresInSeconds: r.ExpiresInSeconds,
	}
}

// CreateLinkResponse is the 201 body: every non-empty success body carries the
// resource under data (docs/design.md §4).
type CreateLinkResponse struct {
	Data CreateLinkData `json:"data"`
}

// CreateLinkData is the created link as a client reads it.
//
// expires_at has no omitempty: the contract carries the member with null for a
// link that never expires, so a client needs no second shape.
type CreateLinkData struct {
	Code           string     `json:"code"`
	ShortURL       string     `json:"short_url"`
	DestinationURL string     `json:"destination_url"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      *time.Time `json:"expires_at"`
}

// FromOutput renders the use case's output as the success envelope.
//
// baseURL is TYNLO_BASE_URL, the deployment value internal/app hands the
// handler: the short URL is transport presentation, so this package composes it
// and the domain never sees it (docs/design.md §5).
func FromOutput(out usecase.CreateLinkOutput, baseURL string) CreateLinkResponse {
	return CreateLinkResponse{
		Data: CreateLinkData{
			Code:           out.Code,
			ShortURL:       shortURL(baseURL, out.Code),
			DestinationURL: out.DestinationURL,
			CreatedAt:      out.CreatedAt,
			ExpiresAt:      out.ExpiresAt,
		},
	}
}

// shortURL composes <base>/<code> from the configured base, tolerating a base
// that already ends in a slash so the composed value never doubles it.
func shortURL(baseURL, code string) string {
	return strings.TrimSuffix(baseURL, "/") + "/" + code
}
