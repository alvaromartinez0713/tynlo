// Package domain holds the Link aggregate, its sentinel errors and the outbound
// boundaries its use cases declare.
//
// It imports only the standard library and its own valueobject subpackage: no
// Gin, no pgx, no configuration, no logging, and nothing under
// domain/valueobject or domain imports domain/usecase. The import guard of
// make check enforces those edges. Rules a client can be shown live in the
// value objects and the use cases, never in a SQL statement.
package domain

import (
	"errors"
	"time"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

// The aggregate's sentinel errors. Every layer above maps them with errors.Is
// and never compares their text (docs/design.md §5).
var (
	// ErrExpiryBeforeCreation reports an expiry that is not strictly after the
	// creation instant. The API cannot produce it, because the TTL has a floor
	// and the database computes both columns from one now(), but the aggregate
	// still refuses it rather than storing a link that was never resolvable.
	ErrExpiryBeforeCreation = errors.New("link expiry must be after its creation")

	// ErrZeroCreatedAt reports a link with no creation instant. A zero time is
	// a caller that forgot to read the database's now(), never a date, so it is
	// refused instead of persisted as year 1.
	ErrZeroCreatedAt = errors.New("link creation time must not be zero")
)

// Link is the aggregate of the links context: one short code, its validated
// destination and the lifecycle that decides whether it may be resolved.
//
// The fields are private so application code can only reach a link through
// NewLink and the methods below; a state the constructor refuses cannot be
// built by another package (docs/design.md §2 rule 7). The creation instant and
// the expiry are facts the database writes, never the application's clock
// (§3), so the aggregate holds them and never produces them.
type Link struct {
	id          string
	code        valueobject.ShortCode
	destination valueobject.DestinationURL
	createdAt   time.Time
	expiresAt   *time.Time
	isActive    bool
}

// NewLink validates the aggregate's invariants and returns a new, active link.
//
// A new link has no id yet: the repository assigns it, and the same repository
// returns it with WithStoredState after an insert or a read. createdAt must not
// be zero, and expiresAt, when present, must be strictly after createdAt; an
// expiry equal to creation is already expired at the instant it exists.
// isActive starts true because nothing in the MVP deactivates a link
// (docs/design.md §3).
func NewLink(code valueobject.ShortCode, destination valueobject.DestinationURL, createdAt time.Time, expiresAt *time.Time) (Link, error) {
	if createdAt.IsZero() {
		return Link{}, ErrZeroCreatedAt
	}
	if expiresAt != nil && !expiresAt.After(createdAt) {
		return Link{}, ErrExpiryBeforeCreation
	}

	link := Link{
		code:        code,
		destination: destination,
		createdAt:   createdAt,
		isActive:    true,
	}
	if expiresAt != nil {
		expiry := *expiresAt
		link.expiresAt = &expiry
	}

	return link, nil
}

// IsResolvable reports whether the link may be followed at the instant now.
//
// The rule is the lifecycle of docs/design.md §6: the link is active and its
// expiry is absent or later than now. It lives in the aggregate and is never
// duplicated in a WHERE clause, and now always comes from the database's own
// now() returned by the lookup, so the application's clock never decides
// (ADR-17).
func (l Link) IsResolvable(now time.Time) bool {
	if !l.isActive {
		return false
	}
	if l.expiresAt == nil {
		return true
	}

	return l.expiresAt.After(now)
}

// WithStoredState returns the link as the repository read it: carrying the id
// the database assigned and the activity flag the row stores.
//
// The adapter calls it on a link it built with NewLink from the row's columns,
// so every invariant was already validated, and the returned value is the one
// Save and FindByCode hand back. Link is a value, so the receiver is unchanged.
func (l Link) WithStoredState(id string, isActive bool) Link {
	l.id = id
	l.isActive = isActive

	return l
}

// ID returns the identity the database assigned, empty until the link is
// persisted.
func (l Link) ID() string {
	return l.id
}

// Code returns the validated short code.
func (l Link) Code() valueobject.ShortCode {
	return l.code
}

// Destination returns the validated destination the code redirects to.
func (l Link) Destination() valueobject.DestinationURL {
	return l.destination
}

// CreatedAt returns the creation instant the database wrote.
func (l Link) CreatedAt() time.Time {
	return l.createdAt
}

// ExpiresAt returns the expiry the database wrote, or nil when the link never
// expires. The returned pointer is a copy: a caller cannot mutate the
// aggregate through it.
func (l Link) ExpiresAt() *time.Time {
	if l.expiresAt == nil {
		return nil
	}

	expiry := *l.expiresAt

	return &expiry
}

// IsActive reports the stored activity flag.
func (l Link) IsActive() bool {
	return l.isActive
}
