// This file is one of the colocated domain tests of docs/design.md §7. It pins
// the aggregate instead of a transport: the resolvability rule the database
// never duplicates in a WHERE clause, and the invariants NewLink refuses. Valid
// links come from a builder that calls the real constructors, so the test never
// proves a state production cannot create.
package domain

import (
	"errors"
	"testing"
	"time"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

// createdAt is the fixed creation instant every link in this file is built
// from, so "now" is arithmetic instead of a wall clock.
var createdAt = time.Date(2026, time.December, 8, 18, 24, 0, 0, time.UTC)

// linkBuilder is the Test Data Builder of docs/design.md §7: named defaults,
// one override per test, and build through the real constructors.
type linkBuilder struct {
	id          string
	code        string
	destination string
	createdAt   time.Time
	expiresIn   *time.Duration // nil means no expiry
	active      bool
}

// aLink is the Object Mother entry point: a resolvable link with every field
// named once.
func aLink() *linkBuilder {
	return &linkBuilder{
		code:        "aB3xK9z",
		destination: "https://example.com/a/very/long/path?a=1",
		createdAt:   createdAt,
		active:      true,
	}
}

// expiringAfter sets an expiry relative to the creation instant.
func (b *linkBuilder) expiringAfter(d time.Duration) *linkBuilder {
	b.expiresIn = &d

	return b
}

// expired sets an expiry that is after creation and before the test's now, so
// the aggregate was valid when it was created and is expired when it is read.
func (b *linkBuilder) expired() *linkBuilder {
	return b.expiringAfter(time.Hour)
}

// inactive sets the stored activity flag the aggregate enforces.
func (b *linkBuilder) inactive() *linkBuilder {
	b.active = false

	return b
}

// build runs the real constructors; a link the domain refuses fails the test
// that asked for it.
func (b *linkBuilder) build(t *testing.T) Link {
	t.Helper()

	code, err := valueobject.NewShortCode(b.code)
	if err != nil {
		t.Fatalf("building the link: NewShortCode(%q): %v", b.code, err)
	}
	destination, err := valueobject.NewDestinationURL(b.destination, "")
	if err != nil {
		t.Fatalf("building the link: NewDestinationURL(%q): %v", b.destination, err)
	}

	var expiresAt *time.Time
	if b.expiresIn != nil {
		at := b.createdAt.Add(*b.expiresIn)
		expiresAt = &at
	}

	link, err := NewLink(code, destination, b.createdAt, expiresAt)
	if err != nil {
		t.Fatalf("building the link: NewLink: %v", err)
	}

	return link.WithStoredState(b.id, b.active)
}

// TestLinkIsResolvable pins the lifecycle rule of docs/design.md §6: a link is
// resolvable when it is active and its expiry is absent or later than the now
// the caller passes. The aggregate never reads a clock of its own.
func TestLinkIsResolvable(t *testing.T) {
	now := createdAt.Add(2 * time.Hour)

	tests := []struct {
		name string
		link func(t *testing.T) Link
		now  time.Time
		want bool
	}{
		{
			name: "an active link without an expiry resolves",
			link: aLink().build,
			now:  now,
			want: true,
		},
		{
			name: "an active link whose expiry is later than now resolves",
			link: aLink().expiringAfter(3 * time.Hour).build,
			now:  now,
			want: true,
		},
		{
			name: "an expiry exactly now does not resolve",
			link: aLink().expiringAfter(2 * time.Hour).build,
			now:  now,
			want: false,
		},
		{
			name: "an active link whose expiry passed does not resolve",
			link: aLink().expired().build,
			now:  now,
			want: false,
		},
		{
			name: "an inactive link without an expiry does not resolve",
			link: aLink().inactive().build,
			now:  now,
			want: false,
		},
		{
			name: "an inactive link whose expiry is later than now does not resolve",
			link: aLink().inactive().expiringAfter(3 * time.Hour).build,
			now:  now,
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.link(t).IsResolvable(tt.now); got != tt.want {
				t.Fatalf("IsResolvable(%s) = %t, want %t", tt.now.Format(time.RFC3339), got, tt.want)
			}
		})
	}
}

// TestNewLink pins the invariants the aggregate refuses: a zero creation time,
// and an expiry that is not after creation.
func TestNewLink(t *testing.T) {
	code, err := valueobject.NewShortCode("aB3xK9z")
	if err != nil {
		t.Fatalf("NewShortCode: %v", err)
	}
	destination, err := valueobject.NewDestinationURL("https://example.com/page", "")
	if err != nil {
		t.Fatalf("NewDestinationURL: %v", err)
	}

	before := createdAt.Add(-time.Minute)
	equal := createdAt
	after := createdAt.Add(time.Hour)

	tests := []struct {
		name      string
		createdAt time.Time
		expiresAt *time.Time
		wantErr   error
	}{
		{
			name:      "a link without an expiry is accepted",
			createdAt: createdAt,
			expiresAt: nil,
		},
		{
			name:      "an expiry after creation is accepted",
			createdAt: createdAt,
			expiresAt: &after,
		},
		{
			name:      "an expiry before creation is refused",
			createdAt: createdAt,
			expiresAt: &before,
			wantErr:   ErrExpiryBeforeCreation,
		},
		{
			name:      "an expiry equal to creation is refused",
			createdAt: createdAt,
			expiresAt: &equal,
			wantErr:   ErrExpiryBeforeCreation,
		},
		{
			name:      "a zero creation time is refused",
			createdAt: time.Time{},
			expiresAt: nil,
			wantErr:   ErrZeroCreatedAt,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			link, err := NewLink(code, destination, tt.createdAt, tt.expiresAt)

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("NewLink error = %v, want %v", err, tt.wantErr)
				}
				if got := link.CreatedAt(); !got.IsZero() {
					t.Fatalf("a refused link is the zero Link, got creation time %s", got.Format(time.RFC3339))
				}

				return
			}

			if err != nil {
				t.Fatalf("NewLink returned error %v, want it accepted", err)
			}
			if got := link.ID(); got != "" {
				t.Fatalf("a new link has no id yet, got %q", got)
			}
			if got := link.Code(); got != code {
				t.Fatalf("Code() = %q, want %q", got, code)
			}
			if got := link.Destination(); got != destination {
				t.Fatalf("Destination() = %q, want %q", got, destination)
			}
			if got := link.CreatedAt(); !got.Equal(tt.createdAt) {
				t.Fatalf("CreatedAt() = %s, want %s", got.Format(time.RFC3339), tt.createdAt.Format(time.RFC3339))
			}
			if !link.IsActive() {
				t.Fatalf("IsActive() = false, want a new link to be active")
			}
			switch {
			case tt.expiresAt == nil && link.ExpiresAt() != nil:
				t.Fatalf("ExpiresAt() = %s, want nil", link.ExpiresAt().Format(time.RFC3339))
			case tt.expiresAt != nil && (link.ExpiresAt() == nil || !link.ExpiresAt().Equal(*tt.expiresAt)):
				t.Fatalf("ExpiresAt() = %v, want %s", link.ExpiresAt(), tt.expiresAt.Format(time.RFC3339))
			}
		})
	}
}

// TestLinkWithStoredState pins the path the repository adapter takes to rebuild
// a row it read: the id the database assigned and the stored activity flag, on
// a link that already passed NewLink.
func TestLinkWithStoredState(t *testing.T) {
	link := aLink().build(t)

	stored := link.WithStoredState("0194f5c1-8f0e-7c3a-9b4d-1e2f3a4b5c6d", false)

	if got := stored.ID(); got != "0194f5c1-8f0e-7c3a-9b4d-1e2f3a4b5c6d" {
		t.Fatalf("ID() = %q, want the stored id", got)
	}
	if stored.IsActive() {
		t.Fatalf("IsActive() = true, want the stored false")
	}
	if got := link.ID(); got != "" {
		t.Fatalf("the receiver was modified: ID() = %q after WithStoredState", got)
	}
	if !link.IsActive() {
		t.Fatalf("the receiver was modified: IsActive() = false after WithStoredState")
	}
	if got := stored.Code(); got != link.Code() {
		t.Fatalf("WithStoredState changed the code: %q, want %q", got, link.Code())
	}
}
