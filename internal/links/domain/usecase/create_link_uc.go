// Package usecase holds one file per use case, each declaring its own Input and
// Output types.
//
// It imports two module paths and nothing else: links/domain and
// links/domain/valueobject, which is where every type it handles is declared.
// Its one business event per domain action (S7) is written through log/slog,
// and the process default handler — the one the composition root installs from
// platform/logging — supplies request_id from the context the record was written
// on, so the package needs no infrastructure import to be correlated (§2 rule
// 1). No transport, no repository implementation and no configuration. Its use
// cases call the boundaries the domain declares, and no use case calls another.
package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

// The bounds of the optional duration, in seconds: one minute to ten years,
// inclusive (docs/design.md §4). They live here and nowhere else, so rewording
// one is a code change with tests and never a check in the schema (§3).
const (
	minExpiresInSeconds = 60
	maxExpiresInSeconds = 315_360_000
)

// maxSaveAttempts is the number of colliding candidates a create survives: five
// attempts in all, the ceiling of docs/design.md §6.
const maxSaveAttempts = 5

// The business event and its attribute. The code identifies the action; the
// destination is user data and never enters a record at info (§6). The record
// kind the line carries is recordEvent, declared next to the resolve event:
// both belong to the one vocabulary the file shares.
const (
	createdLinkEvent = "created link"
	attrCode         = "code"
)

// The use case's sentinel errors, mapped by the catalog in internal/links/api
// with errors.Is and never compared by text (docs/design.md §4, §5).
var (
	// ErrTTLTooShort reports an expires_in_seconds below the minimum of one
	// minute. It answers 422 invalid_expiry with the reason ttl_too_short.
	ErrTTLTooShort = errors.New("expiry is shorter than the 60 second minimum")

	// ErrTTLTooLong reports an expires_in_seconds above the maximum of ten
	// years. It answers 422 invalid_expiry with the reason ttl_too_long.
	ErrTTLTooLong = errors.New("expiry is longer than 315,360,000 seconds")

	// ErrCodeGenerationExhausted reports five candidate codes that all
	// collided with an existing row. It answers 500 code_generation_exhausted.
	ErrCodeGenerationExhausted = errors.New("five candidate codes collided in a row")
)

// CreateLink creates one short link from a validated destination and an optional
// duration.
//
// It holds the two boundaries it calls and the base host its destination is
// validated against, and no logger: it logs its one business event through the
// process logger on the context it already receives (docs/design.md §6).
//
// This package logs through slog, and the process default handler — the one the
// composition root installs from platform/logging — supplies request_id from the
// context the record was written on. That is why the application layer needs no
// infrastructure import to be correlated (§2 rule 1, §6).
type CreateLink struct {
	// Repo is the persistence boundary the new link is saved through.
	Repo domain.LinkRepository

	// Codes produces the candidate codes the retry walks through.
	Codes domain.CodeGenerator

	// BaseHost is the host of TYNLO_BASE_URL, the host a destination may not
	// point back at. internal/app fills it from the validated configuration.
	BaseHost string
}

// CreateLinkInput is one create request, already translated out of the wire
// type: the destination as the client wrote it and the optional duration.
type CreateLinkInput struct {
	// DestinationURL is the URL the short link redirects to, not yet validated.
	DestinationURL string

	// ExpiresInSeconds is the lifetime the client asked for, or nil for a link
	// that never expires. It is a duration, never a timestamp (ADR-17).
	ExpiresInSeconds *int
}

// CreateLinkOutput is the created link as the store returned it.
//
// CreatedAt and ExpiresAt come from the stored link, which the adapter read back
// from its own now(), so the application's clock decides neither (§3).
type CreateLinkOutput struct {
	// Code is the short code the link was stored under.
	Code string

	// DestinationURL is the destination as it was validated and stored.
	DestinationURL string

	// CreatedAt is the creation instant the store wrote.
	CreatedAt time.Time

	// ExpiresAt is the expiry the store computed from the duration, or nil for
	// a link that never expires.
	ExpiresAt *time.Time
}

// Execute creates the link and returns it as the store holds it.
//
// The duration is validated first, then the destination, and neither failure
// draws a code or writes a row. A colliding code is retried with a fresh
// candidate up to maxSaveAttempts times and ends in ErrCodeGenerationExhausted;
// any other failure is returned with its chain intact and is never retried.
func (uc *CreateLink) Execute(ctx context.Context, input CreateLinkInput) (CreateLinkOutput, error) {
	if err := validateExpiresIn(input.ExpiresInSeconds); err != nil {
		return CreateLinkOutput{}, fmt.Errorf("create link: %w", err)
	}

	destination, err := valueobject.NewDestinationURL(input.DestinationURL, uc.BaseHost)
	if err != nil {
		return CreateLinkOutput{}, fmt.Errorf("create link: %w", err)
	}

	for attempt := 0; attempt < maxSaveAttempts; attempt++ {
		stored, saveErr := uc.save(ctx, destination, input.ExpiresInSeconds)
		if saveErr == nil {
			// The record kind is written here instead of being handed to the
			// handler as platform/logging does, because that package is
			// infrastructure and this one is the domain's edge (§2 rule 1). The
			// correlation still arrives from the context: the default handler
			// attaches request_id.
			slog.InfoContext(ctx, createdLinkEvent,
				attrCode, stored.Code().String(),
				recordAttr, recordEvent,
			)

			return outputOf(stored), nil
		}
		if !errors.Is(saveErr, domain.ErrCodeConflict) {
			return CreateLinkOutput{}, fmt.Errorf("create link: %w", saveErr)
		}
	}

	return CreateLinkOutput{}, fmt.Errorf("create link: %w", ErrCodeGenerationExhausted)
}

// save draws one candidate code, builds the aggregate and tries to persist it.
//
// The creation instant is read here and only the difference between it and the
// expiry reaches the store: the row's created_at and expires_at are both
// computed by the database, so the instant measured here never becomes the
// stored one (ADR-17). The error is returned unwrapped, because the caller
// decides whether it is a collision worth another attempt.
func (uc *CreateLink) save(ctx context.Context, destination valueobject.DestinationURL, expiresIn *int) (domain.Link, error) {
	code, err := uc.Codes.New()
	if err != nil {
		return domain.Link{}, fmt.Errorf("generate code: %w", err)
	}

	createdAt := time.Now()
	var expiresAt *time.Time
	if expiresIn != nil {
		at := createdAt.Add(time.Duration(*expiresIn) * time.Second)
		expiresAt = &at
	}

	link, err := domain.NewLink(code, destination, createdAt, expiresAt)
	if err != nil {
		return domain.Link{}, fmt.Errorf("build link: %w", err)
	}

	return uc.Repo.Save(ctx, link)
}

// validateExpiresIn answers the bounds rule of docs/design.md §4. An absent
// duration is a link that never expires; a value that is not an integer never
// reaches here, because the wire type fails binding first.
func validateExpiresIn(expiresIn *int) error {
	if expiresIn == nil {
		return nil
	}
	if *expiresIn < minExpiresInSeconds {
		return ErrTTLTooShort
	}
	if *expiresIn > maxExpiresInSeconds {
		return ErrTTLTooLong
	}

	return nil
}

// outputOf renders the link the store returned as the use case's Output, so
// every instant a client reads is the store's and not this process's.
func outputOf(stored domain.Link) CreateLinkOutput {
	return CreateLinkOutput{
		Code:           stored.Code().String(),
		DestinationURL: stored.Destination().String(),
		CreatedAt:      stored.CreatedAt(),
		ExpiresAt:      stored.ExpiresAt(),
	}
}
