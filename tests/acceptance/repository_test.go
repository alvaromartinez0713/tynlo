package acceptance

import (
	"context"
	"fmt"
	"time"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

// memoryRepository is the in-memory LinkRepository this pillar composes the
// tree with in place of the pgx adapter.
//
// It is the one double of the suite and it lives here, in the test package,
// because nothing under internal/ exists to serve a test (docs/design.md §7).
// It answers what data/link_pg_repository.go answers — the domain sentinels
// ErrCodeConflict and ErrLinkNotFound, never an error type of its own — because
// the use cases branch with errors.Is and a look-alike would be invisible to
// them.
//
// It holds no mutex: no test in this package calls t.Parallel(), and every
// request is served synchronously by the test's own goroutine, so there is no
// second one to lock against.
type memoryRepository struct {
	// links is the store, keyed by the code as the row is: the unique index on
	// links.code is the map's key and nothing else enforces uniqueness.
	links map[string]domain.Link

	// failNextSaves is how many upcoming saves the collision knob forces to
	// fail. It is what proves the retry and the exhaustion of
	// docs/design.md §4 with no database.
	failNextSaves int

	// saves counts every Save call, the forced collisions included, so a test
	// can read how many attempts a request cost.
	saves int

	// finds counts every FindByCode call.
	finds int
}

var _ domain.LinkRepository = (*memoryRepository)(nil)

// newMemoryRepository returns an empty store.
func newMemoryRepository() *memoryRepository {
	return &memoryRepository{links: make(map[string]domain.Link)}
}

// Save stores link under its code and returns it as the store holds it: with
// the id this double assigned and the active flag a stored row carries.
//
// A forced collision stands in for a code the unique index already holds, so it
// answers domain.ErrCodeConflict, the same sentinel a taken code answers, and
// writes no row (docs/design.md §7).
func (r *memoryRepository) Save(_ context.Context, link domain.Link) (domain.Link, error) {
	r.saves++

	code := link.Code().String()
	if r.failNextSaves > 0 {
		r.failNextSaves--

		return domain.Link{}, domain.ErrCodeConflict
	}
	if _, taken := r.links[code]; taken {
		return domain.Link{}, domain.ErrCodeConflict
	}

	stored := link.WithStoredState(fmt.Sprintf("id-%d", len(r.links)+1), true)
	r.links[code] = stored

	return stored, nil
}

// FindByCode returns the link stored under code together with the store's own
// current time.
//
// The second return value is the database's now() in production (ADR-17); here
// it is time.Now(), which is what the aggregate compares the expiry against.
func (r *memoryRepository) FindByCode(_ context.Context, code valueobject.ShortCode) (domain.Link, time.Time, error) {
	r.finds++

	link, found := r.links[code.String()]
	if !found {
		return domain.Link{}, time.Time{}, domain.ErrLinkNotFound
	}

	return link, time.Now(), nil
}

// FailNextSaves forces the next n saves to answer domain.ErrCodeConflict
// before one succeeds again.
//
// It is the knob that makes the retry reachable without a database: the create
// use case walks through five candidate codes and gives up on the fifth
// collision, and a map that only collides on a repeated code could not produce
// that with a generator that samples freshly every time (docs/design.md §7).
func (r *memoryRepository) FailNextSaves(n int) {
	r.failNextSaves = n
}

// seed stores link as the store holds it, without counting a save.
//
// The production path can only write a link a create request produced, but this
// double is the pillar's own store, so a test may hold any valid state it can
// build — the expired link of docs/design.md §7 among them.
func (r *memoryRepository) seed(link domain.Link) {
	r.links[link.Code().String()] = link
}
