package e2e

import (
	"context"
	"testing"
)

// expiredDestination is what the expired fixture points at. It is a valid
// destination, so the only thing wrong with the row is the instant.
const expiredDestination = "https://example.com/expired"

// insertExpiredLink stores one link whose expires_at is already in the past and
// registers the cleanup that removes it.
//
// It is the pillar's only exception to "every row comes from the API under
// test": the API creates links with a TTL of at least 60 seconds, so a test
// cannot wait for one to expire and the 404 of an expired link could not be
// proven end to end otherwise (docs/design.md §7, test data rule 3). The row is
// written with the owner connection, because the serving role may not delete one
// and this one has to be removable, and it is removed by the test that asked for
// it, beside the per-test truncate.
func insertExpiredLink(t *testing.T, code string) {
	t.Helper()

	const insert = `INSERT INTO links (code, destination_url, created_at, expires_at)
VALUES ($1, $2, now() - interval '2 hours', now() - interval '1 hour')`

	if _, err := ownerPool.Exec(context.Background(), insert, code, expiredDestination); err != nil {
		t.Fatalf("insert the expired link %q: %v", code, err)
	}

	t.Cleanup(func() {
		if _, err := ownerPool.Exec(context.Background(), "DELETE FROM links WHERE code = $1", code); err != nil {
			t.Errorf("remove the expired link %q: %v", code, err)
		}
	})

	// The row is only a fixture if it really is in the past: a database whose
	// clock disagreed with this process would silently turn the case into a
	// resolvable link, and the test would assert the wrong branch.
	var expired bool
	if err := ownerPool.
		QueryRow(context.Background(), "SELECT now() > expires_at FROM links WHERE code = $1", code).
		Scan(&expired); err != nil {
		t.Fatalf("confirm the link %q is expired: %v", code, err)
	}
	if !expired {
		t.Fatalf("the link %q is not expired: expires_at is not in the past", code)
	}
}
