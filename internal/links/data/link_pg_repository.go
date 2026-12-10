// Package data implements the boundaries the links domain declares, over
// PostgreSQL.
//
// It holds the SQL and no business rule: the resolvability of a link, the
// format of a code and the bounds of a TTL are decided above it, and a
// comparison against the database clock keeps its state in SQL only because the
// clock is the database's. The domain never imports this package; the
// composition root is the only place that knows both.
package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

// The two statements of the adapter: all the SQL the links context runs, and no
// rule of its own beyond the ones the clock forces into it (docs/design.md §3,
// §6).
const (
	// saveLinkSQL inserts a link and returns it as the row holds it. The expiry
	// is computed here, from the duration the caller asked for and from now(),
	// so the creation instant and the expiry come from one clock and one
	// statement (ADR-17). ON CONFLICT DO NOTHING turns a taken code into zero
	// returned rows instead of a driver error, which is the conflict Save maps
	// to domain.ErrCodeConflict (§6).
	saveLinkSQL = `INSERT INTO links (code, destination_url, expires_at) VALUES ($1, $2, CASE WHEN $3::bigint IS NULL THEN NULL ELSE now() + make_interval(secs => $3) END) ON CONFLICT (code) DO NOTHING RETURNING id, code, destination_url, created_at, expires_at, is_active`

	// findLinkByCodeSQL reads the row by its unique index, together with the
	// database's own current time, from the same query. There is no is_active
	// and no expiry filter: the aggregate decides with IsResolvable, and a
	// second copy of the lifecycle here is what would let the two drift (§6).
	findLinkByCodeSQL = `SELECT id, code, destination_url, created_at, expires_at, is_active, now() AS db_now FROM links WHERE code = $1`
)

// LinkRepository is domain.LinkRepository over PostgreSQL.
//
// It holds the SQL and no business rule: the code was already validated by
// ShortCode, the destination by DestinationURL, and whether a link may be
// resolved is the aggregate's answer, computed from the db_now that
// FindByCode returns beside the row.
type LinkRepository struct {
	Pool *pgxpool.Pool
}

// New returns the adapter over pool, the connection pool the composition root
// opened and owns.
//
// A repository without a pool could only fail on its first query, so it is
// refused here rather than serving a boot that looks healthy.
func New(pool *pgxpool.Pool) (*LinkRepository, error) {
	if pool == nil {
		return nil, errors.New("links data: the link repository needs a pool")
	}

	return &LinkRepository{Pool: pool}, nil
}

// Save inserts link and returns it as the store holds it: with the id the
// column default assigned, the creation instant and the expiry the INSERT
// wrote, and the stored activity flag.
//
// A taken code is domain.ErrCodeConflict, wrapped so the caller keeps the code
// that collided; the use case tests it with errors.Is and retries with a fresh
// candidate (docs/design.md §6).
func (r *LinkRepository) Save(ctx context.Context, link domain.Link) (domain.Link, error) {
	stored, err := scanStoredRow(r.Pool.QueryRow(ctx, saveLinkSQL,
		link.Code().String(), link.Destination().String(), ttlSeconds(link),
	))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Link{}, fmt.Errorf("links data: save link %q: %w", link.Code(), domain.ErrCodeConflict)
		}

		return domain.Link{}, fmt.Errorf("links data: save link %q: %w", link.Code(), err)
	}

	return stored.link()
}

// FindByCode returns the link stored under code and the database's current
// time, read by the same query.
//
// An absent row is domain.ErrLinkNotFound. An inactive or an expired link is
// not an error here: the row comes back and IsResolvable(dbNow) answers, so the
// lifecycle has one definition (docs/design.md §6).
func (r *LinkRepository) FindByCode(ctx context.Context, code valueobject.ShortCode) (domain.Link, time.Time, error) {
	var (
		row   storedRow
		dbNow time.Time
	)
	err := r.Pool.QueryRow(ctx, findLinkByCodeSQL, code.String()).Scan(
		&row.id, &row.code, &row.destination, &row.createdAt, &row.expiresAt, &row.isActive, &dbNow,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Link{}, time.Time{}, fmt.Errorf("links data: find link %q: %w", code, domain.ErrLinkNotFound)
		}

		return domain.Link{}, time.Time{}, fmt.Errorf("links data: find link %q: %w", code, err)
	}

	link, err := row.link()
	if err != nil {
		return domain.Link{}, time.Time{}, fmt.Errorf("links data: find link %q: %w", code, err)
	}

	return link, dbNow, nil
}

// ttlSeconds is the duration the INSERT turns into the expiry, or nil for a
// link that never expires.
//
// Only the difference between the expiry the caller asked for and the creation
// instant it measured from reaches the database: the absolute instant is never
// passed, because the row's created_at and expires_at are both computed from
// the database's now() in the same statement (docs/design.md §3, ADR-17).
func ttlSeconds(link domain.Link) *int64 {
	expiresAt := link.ExpiresAt()
	if expiresAt == nil {
		return nil
	}

	secs := int64(expiresAt.Sub(link.CreatedAt()) / time.Second)

	return &secs
}

// storedRow is one links row as the adapter reads it: the columns unchanged,
// with the expiry possibly NULL.
type storedRow struct {
	id          string
	code        string
	destination string
	createdAt   time.Time
	expiresAt   *time.Time
	isActive    bool
}

// scanStoredRow reads the six returned columns into a storedRow.
func scanStoredRow(row pgx.Row) (storedRow, error) {
	var stored storedRow
	err := row.Scan(&stored.id, &stored.code, &stored.destination, &stored.createdAt, &stored.expiresAt, &stored.isActive)

	return stored, err
}

// link rehydrates the aggregate from the row through its real constructors, so
// a link never leaves the adapter in a state NewLink would refuse, and never
// leaves it without the id and the activity flag the row stores.
//
// The base host is empty because the self-reference rule is an input rule: the
// adapter has no TYNLO_BASE_URL and does not take a second opinion about a
// value the API already accepted at its boundary.
func (row storedRow) link() (domain.Link, error) {
	code, err := valueobject.NewShortCode(row.code)
	if err != nil {
		return domain.Link{}, fmt.Errorf("links data: stored code: %w", err)
	}
	destination, err := valueobject.NewDestinationURL(row.destination, "")
	if err != nil {
		return domain.Link{}, fmt.Errorf("links data: stored destination: %w", err)
	}
	link, err := domain.NewLink(code, destination, row.createdAt, row.expiresAt)
	if err != nil {
		return domain.Link{}, fmt.Errorf("links data: stored link: %w", err)
	}

	return link.WithStoredState(row.id, row.isActive), nil
}
