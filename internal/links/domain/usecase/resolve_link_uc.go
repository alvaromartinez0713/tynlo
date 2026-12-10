package usecase

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

// The message and the one attribute of the event record a resolved code writes:
// the code, never the destination, because a destination is user data
// (docs/design.md §6).
const (
	// resolvedEvent is the business event of a successful resolution. The
	// access record is platform/server's and the error record is api's; this
	// one is the only record this use case writes.
	resolvedEvent = "resolved code"

	// eventCodeAttr is the attribute that carries the code on that record.
	eventCodeAttr = "code"

	// recordAttr is the discriminator every record carries, and recordEvent is
	// the one kind this use case writes (docs/design.md §6). Both travel as
	// ordinary attributes: the vocabulary is platform/logging's, and this
	// package may not import it (§2 rule 1), so the values are the contract.
	recordAttr = "record"

	// recordEvent marks a business event a use case writes for a domain action
	// that succeeded.
	recordEvent = "event"
)

// ResolveLink is the resolve_link use case: it turns a short code into the
// destination the client is redirected to, or into the not-found sentinel every
// non-resolvable case answers with.
//
// It holds no transport and no SQL: the path parameter arrives as a string, the
// repository reads the row, and the lifecycle is the aggregate's answer. It
// never reads the application's clock, because the database's now arrives with
// the row (docs/design.md §6, ADR-17).
//
// This package logs through slog, and the process default handler — the one the
// composition root installs from platform/logging — supplies request_id from the
// context the record was written on. That is why the application layer needs no
// infrastructure import to be correlated (§2 rule 1, §6).
type ResolveLink struct {
	// Repo is the persistence boundary the use case declares; the composition
	// root supplies the adapter and tests supply a fake.
	Repo domain.LinkRepository
}

// Execute returns the destination code points at, or domain.ErrLinkNotFound.
//
// The two refusals are one: a code that is not a valid short code, a code no row
// holds, an inactive link and an expired link all answer domain.ErrLinkNotFound,
// because a client must not be able to tell them apart (§6). A malformed code
// never reaches the repository, and the resolvability decision uses dbNow — the
// database's own current time read by the lookup — and never time.Now().
//
// A successful resolution writes exactly one event record carrying the code;
// a failure writes none, because the one error record of a failed request
// belongs to api (§4).
func (uc *ResolveLink) Execute(ctx context.Context, code string) (string, error) {
	shortCode, err := valueobject.NewShortCode(code)
	if err != nil {
		// A malformed code is not a client mistake worth distinguishing from a
		// missing one, so it answers the same 404 and the repository is not
		// asked about a code no row could hold.
		return "", fmt.Errorf("resolve link: %w", domain.ErrLinkNotFound)
	}

	link, dbNow, err := uc.Repo.FindByCode(ctx, shortCode)
	if err != nil {
		return "", fmt.Errorf("resolve link: %w", err)
	}

	if !link.IsResolvable(dbNow) {
		// Inactive, expired and unknown are indistinguishable on purpose: a
		// distinct status would confirm that a code once existed (§4).
		return "", fmt.Errorf("resolve link: %w", domain.ErrLinkNotFound)
	}

	// The record kind is written here instead of being handed to the handler as
	// platform/logging does, because that package is infrastructure and this one
	// is the domain's edge (§2 rule 1). The correlation still arrives from the
	// context: the default handler attaches request_id.
	slog.InfoContext(ctx, resolvedEvent,
		eventCodeAttr, shortCode.String(),
		recordAttr, recordEvent,
	)

	return link.Destination().String(), nil
}
