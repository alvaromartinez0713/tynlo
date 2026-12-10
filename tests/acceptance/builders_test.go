package acceptance

import (
	"testing"
	"time"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

// The builder's defaults: a code a client could read, a destination that passes
// every rule of the value object, no expiry and an active link.
const (
	defaultCode        = "aB3xK9z"
	defaultDestination = "https://example.com/page"
	defaultID          = "id-seeded"
)

// aLink is the Object Mother entry point of this pillar: a named start that
// carries one default per field, so a test names only what it asserts
// (docs/design.md §7).
//
// It is a builder and not a method per variant, because variants are
// combinatorial: aValidLink, anExpiredLink and anInactiveLink already differ in
// one line each, and the fourth field would double them.
func aLink() *linkBuilder {
	return &linkBuilder{
		id:          defaultID,
		code:        defaultCode,
		destination: defaultDestination,
		active:      true,
	}
}

// linkBuilder assembles one valid domain.Link.
//
// Every field has a default above and every override below; the test mentions
// only the one it is about, which is what keeps the test saying what it proves.
type linkBuilder struct {
	// id is the identity the store assigned. NewLink has none, so the builder
	// hands it to WithStoredState.
	id string

	// code is the seven-character value NewShortCode validates.
	code string

	// destination is the URL NewDestinationURL validates.
	destination string

	// expiresIn is the number of seconds from now at which the link expires,
	// or nil for a link that never expires. A negative value is a link that has
	// already expired.
	expiresIn *int

	// active is the stored is_active flag.
	active bool
}

// withCode overrides the short code the link was stored under.
func (b *linkBuilder) withCode(code string) *linkBuilder {
	b.code = code

	return b
}

// expired is the state the API cannot produce within a test's patience: the
// create contract's minimum duration is 60 seconds, so only a store the test
// owns can hold a link that expired a minute ago (docs/design.md §7).
func (b *linkBuilder) expired() *linkBuilder {
	seconds := -60
	b.expiresIn = &seconds

	return b
}

// inactive is the state no endpoint reaches in the MVP: deactivating is
// post-MVP, so nothing outside a test can set the flag (docs/design.md §7).
func (b *linkBuilder) inactive() *linkBuilder {
	b.active = false

	return b
}

// build validates the builder's fields through the real constructors and
// returns the link.
//
// The constructors are not a formality: Link's fields are unexported, so a
// builder cannot bypass a rule here, and NewDestinationURL owns the URL rules
// the API answers with. A field the builder cannot validate is a test defect,
// which is why every failure is fatal.
func (b *linkBuilder) build(t *testing.T) domain.Link {
	t.Helper()

	code, err := valueobject.NewShortCode(b.code)
	if err != nil {
		t.Fatalf("the builder's code %q: %v", b.code, err)
	}

	// An empty base host disables the self-reference rule: the builder seeds a
	// store, and the link it seeds need not be creatable through the API.
	destination, err := valueobject.NewDestinationURL(b.destination, "")
	if err != nil {
		t.Fatalf("the builder's destination %q: %v", b.destination, err)
	}

	// The link was created an hour ago, so an expiry one minute ago is still
	// after its creation — the order NewLink refuses to invert, because a link
	// that expired before it existed is a state no store can reach.
	now := time.Now()
	createdAt := now.Add(-time.Hour)

	var expiresAt *time.Time
	if b.expiresIn != nil {
		at := now.Add(time.Duration(*b.expiresIn) * time.Second)
		expiresAt = &at
	}

	link, err := domain.NewLink(code, destination, createdAt, expiresAt)
	if err != nil {
		t.Fatalf("NewLink: %v", err)
	}

	return link.WithStoredState(b.id, b.active)
}
