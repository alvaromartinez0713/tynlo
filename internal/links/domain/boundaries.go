package domain

import (
	"context"
	"errors"
	"time"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

// The repository's sentinel errors, declared by the consumer beside the
// boundary they belong to. A use case tests them with errors.Is: the pgx
// adapter turns its driver's conflict into ErrCodeConflict and never returns an
// error type of its own, because a look-alike would be invisible to the retry
// that reads it (docs/design.md §7).
var (
	// ErrCodeConflict reports that Save could not insert the link because its
	// code already exists. The create use case retries with a fresh code, up to
	// five attempts, instead of treating it as a failure.
	ErrCodeConflict = errors.New("link code already exists")

	// ErrLinkNotFound reports that FindByCode found no row for the code.
	ErrLinkNotFound = errors.New("link not found")
)

// LinkRepository is the outbound persistence boundary of the links context.
//
// It is declared here, by the consumer, because the use cases own what they
// need from storage; internal/links/data implements it and domain imports none
// of its implementers (docs/design.md §2 rule 2). All methods take a context so
// request correlation and cancellation reach the adapter.
type LinkRepository interface {
	// Save persists link and returns it as the store holds it: with the id the
	// database assigned, the creation instant its column default wrote, the
	// expiry its INSERT computed from the TTL and the stored activity flag.
	//
	// It returns ErrCodeConflict when the code is taken, without inserting a
	// second row, and any other error unchanged.
	Save(ctx context.Context, link Link) (Link, error)

	// FindByCode returns the link stored under code together with the
	// database's own current time, read by the same query as now() AS db_now.
	//
	// The instant is the second return value and not a field of Link, because
	// it is not part of the aggregate: it is the clock the caller must hand to
	// Link.IsResolvable, and the application never reads its own (ADR-17). It
	// returns ErrLinkNotFound when no row has that code.
	FindByCode(ctx context.Context, code valueobject.ShortCode) (Link, time.Time, error)
}

// CodeGenerator is the outbound boundary that produces short codes.
//
// It is declared by the consumer for the same reason as LinkRepository, and
// internal/shared/idgen supplies the implementation through the composition
// root: the generator samples and the domain still owns what a valid code is,
// because New returns the value object rather than a bare string
// (docs/design.md §6).
type CodeGenerator interface {
	// New returns one candidate code.
	//
	// A candidate is not unique by construction: uniqueness is the unique index
	// on links.code, and a collision surfaces as ErrCodeConflict from Save and
	// is retried by the caller, never resolved inside the generator.
	New() (valueobject.ShortCode, error)
}
