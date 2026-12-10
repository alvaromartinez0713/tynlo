// This file is the colocated test of the pgx adapter, and it tests only what
// needs no database: the conflict mapping and the two statements are not
// reachable without one, and a fake of pgxpool would test the fake. The SQL is
// proven by the e2e pillar (docs/design.md §7), so what is pinned here is the
// boundary and the one refusal the constructor can make on its own.
package data

import (
	"strings"
	"testing"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
)

// LinkRepository satisfies the boundary its consumer declared, checked by the
// compiler instead of by a double: it fails to build the moment the two
// signatures drift apart, which no assertion can do for an interface method.
var _ domain.LinkRepository = (*LinkRepository)(nil)

func TestNewRefusesAMissingPool(t *testing.T) {
	repo, err := New(nil)
	if err == nil {
		t.Fatalf("New(nil) = %v, nil; want a refusal", repo)
	}
	if repo != nil {
		t.Fatalf("New(nil) = %v beside its error; want no repository", repo)
	}
	if !strings.Contains(err.Error(), "pool") {
		t.Fatalf("New(nil) error = %q, want it to name the missing pool", err)
	}
}
