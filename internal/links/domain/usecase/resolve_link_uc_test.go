// Colocated with the use case on purpose: T14 requires this file. The rule it
// pins is the uniform 404 of docs/design.md §6 — an unknown, an expired, an
// inactive and a malformed code are indistinguishable — and the one event
// record a successful resolution writes. The repository is the use case's only
// collaborator, so a fake replaces it; the record is read from the process
// logger installed the way the composition root installs it, because the
// discriminator and the correlation that line carries are part of the rule.
package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

const (
	// resolveCode is the code every case asks for, and the one the event record
	// must carry.
	resolveCode = "aB3xK9z"

	// resolveDestination is the stored destination, which must never reach a
	// record (docs/design.md §6).
	resolveDestination = "https://example.com/a/very/long/path?a=1"

	// resolveRequestID is a canonical UUIDv7, the shape platform/server stores.
	resolveRequestID = "0194f5c1-8f0e-7c3a-9b4d-1e2f3a4b5c6d"

	// requestIDAttr is the attribute the handler attaches from the context, and
	// requestIDKey the private type of this file's own context key. The real key
	// and the real handler belong to platform/logging, which this package may not
	// import (§2 rule 1), so the test repeats the two names the rule depends on.
	requestIDAttr = "request_id"
)

// resolveCreatedAt is the fixed creation instant every link in this file is
// built from, so the database's now is arithmetic instead of a wall clock.
var resolveCreatedAt = time.Date(2026, time.December, 8, 18, 24, 0, 0, time.UTC)

// errSaveNotExpected reports a Save call from resolve_link, which never saves.
var errSaveNotExpected = errors.New("resolve link must not save")

// fakeLinkRepository is the double of domain.LinkRepository for this file: it
// returns the link, the database's now and the error the case declares, and it
// counts every call so "a malformed code never reaches the repository" is an
// assertion instead of a reading of the use case.
type fakeLinkRepository struct {
	link    domain.Link
	dbNow   time.Time
	findErr error

	calls    int
	lastCode string
}

// Save fails the test that reaches it: resolve_link only reads.
func (r *fakeLinkRepository) Save(context.Context, domain.Link) (domain.Link, error) {
	r.calls++

	return domain.Link{}, errSaveNotExpected
}

// FindByCode returns what the case declared, counting the call.
func (r *fakeLinkRepository) FindByCode(_ context.Context, code valueobject.ShortCode) (domain.Link, time.Time, error) {
	r.calls++
	r.lastCode = code.String()

	return r.link, r.dbNow, r.findErr
}

// linkBuilder is the Test Data Builder of docs/design.md §7: named defaults, one
// override per case, and build through the real constructors.
type linkBuilder struct {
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
		code:        resolveCode,
		destination: resolveDestination,
		createdAt:   resolveCreatedAt,
		active:      true,
	}
}

// expired sets an expiry after creation but before the now the case passes, so
// the aggregate was valid when the row was written and is expired when it is
// read.
func (b *linkBuilder) expired() *linkBuilder {
	expiresIn := time.Hour
	b.expiresIn = &expiresIn

	return b
}

// inactive sets the stored activity flag the aggregate enforces.
func (b *linkBuilder) inactive() *linkBuilder {
	b.active = false

	return b
}

// build runs the real constructors; a link the domain refuses fails the test
// that asked for it.
func (b *linkBuilder) build(t *testing.T) domain.Link {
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

	link, err := domain.NewLink(code, destination, b.createdAt, expiresAt)
	if err != nil {
		t.Fatalf("building the link: NewLink: %v", err)
	}

	return link.WithStoredState(resolveRequestID, b.active)
}

// TestResolveLinkExecute is the uniform-404 table of docs/design.md §6: a
// resolvable link answers its destination, and an expired, an inactive, an
// unknown and a malformed code answer the same sentinel, so no client can tell
// them apart. A malformed code is refused before the repository is asked.
func TestResolveLinkExecute(t *testing.T) {
	resolvable := aLink().build(t)
	expired := aLink().expired().build(t)
	inactive := aLink().inactive().build(t)

	databaseErr := errors.New("pool closed")

	tests := []struct {
		name            string
		code            string
		link            domain.Link
		dbNow           time.Time
		findErr         error
		wantDestination string
		wantErr         error
		wantRepoCalls   int
	}{
		{
			name:            "resolvable",
			code:            resolveCode,
			link:            resolvable,
			dbNow:           resolveCreatedAt,
			wantDestination: resolveDestination,
			wantRepoCalls:   1,
		},
		{
			name:          "expired",
			code:          resolveCode,
			link:          expired,
			dbNow:         resolveCreatedAt.Add(2 * time.Hour),
			wantErr:       domain.ErrLinkNotFound,
			wantRepoCalls: 1,
		},
		{
			name:          "inactive",
			code:          resolveCode,
			link:          inactive,
			dbNow:         resolveCreatedAt,
			wantErr:       domain.ErrLinkNotFound,
			wantRepoCalls: 1,
		},
		{
			name:          "not found",
			code:          resolveCode,
			dbNow:         resolveCreatedAt,
			findErr:       fmt.Errorf("links data: find link %q: %w", resolveCode, domain.ErrLinkNotFound),
			wantErr:       domain.ErrLinkNotFound,
			wantRepoCalls: 1,
		},
		{
			name:          "malformed code",
			code:          "ab",
			dbNow:         resolveCreatedAt,
			wantErr:       domain.ErrLinkNotFound,
			wantRepoCalls: 0,
		},
		{
			name:          "repository error",
			code:          resolveCode,
			dbNow:         resolveCreatedAt,
			findErr:       fmt.Errorf("links data: find link %q: %w", resolveCode, databaseErr),
			wantErr:       databaseErr,
			wantRepoCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeLinkRepository{link: tt.link, dbNow: tt.dbNow, findErr: tt.findErr}
			uc := &ResolveLink{Repo: repo}

			release := captureLogger(t)

			destination, err := uc.Execute(withRequestID(context.Background()), tt.code)
			output := release()

			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("Execute(%q) = %v, want no error", tt.code, err)
				}
				if destination != tt.wantDestination {
					t.Errorf("destination = %q, want %q", destination, tt.wantDestination)
				}
			} else {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Execute(%q) error = %v, want %v", tt.code, err, tt.wantErr)
				}
				if destination != "" {
					t.Errorf("destination = %q, want the empty string on failure", destination)
				}
				// The use case logs its business events and never an error:
				// the one error record belongs to api (docs/design.md §6).
				if output != "" {
					t.Errorf("records = %q, want none on failure", output)
				}
			}

			if repo.calls != tt.wantRepoCalls {
				t.Errorf("repository calls = %d, want %d", repo.calls, tt.wantRepoCalls)
			}
			if tt.wantRepoCalls == 0 && repo.lastCode != "" {
				t.Errorf("repository saw code %q, want no call at all", repo.lastCode)
			}
		})
	}
}

// TestResolveLinkLogsOneEventRecord pins the shape of the success record: one
// event, the message the design names, the code as its only payload, and no
// destination, because a destination is user data (docs/design.md §6).
func TestResolveLinkLogsOneEventRecord(t *testing.T) {
	repo := &fakeLinkRepository{link: aLink().build(t), dbNow: resolveCreatedAt}
	uc := &ResolveLink{Repo: repo}

	release := captureLogger(t)

	if _, err := uc.Execute(withRequestID(context.Background()), resolveCode); err != nil {
		t.Fatalf("Execute(%q): %v", resolveCode, err)
	}
	output := release()

	lines := decodeLogLines(t, output)
	if len(lines) != 1 {
		t.Fatalf("records = %d, want exactly 1 event record: %s", len(lines), output)
	}

	// The values are literals and not this package's constants: the JSON is the
	// contract a collector reads, so a changed constant must fail this test.
	want := map[string]any{
		"level":      "INFO",
		"msg":        "resolved code",
		"record":     "event",
		"code":       resolveCode,
		"request_id": resolveRequestID,
	}
	for key, value := range want {
		if got := lines[0][key]; got != value {
			t.Errorf("%s = %v, want %v", key, got, value)
		}
	}
	if strings.Contains(output, resolveDestination) {
		t.Errorf("record = %q, want no destination: it is user data", output)
	}
}

// requestIDKey is the private type of this file's context key, so the id travels
// the way it does in production: in the context, never as a parameter.
type requestIDKey struct{}

// withRequestID returns the context a request already carries: the correlation
// travels in the context, never as a parameter.
func withRequestID(ctx context.Context) context.Context {
	return context.WithValue(ctx, requestIDKey{}, resolveRequestID)
}

// correlationHandler is platform/logging's handler in miniature: the JSON
// handler the composition root installs, wrapped so it attaches the request id
// the record's context carries. The real wrapper cannot be imported here, and
// without a stand-in the test could not tell an InfoContext from an Info that
// dropped the request's context.
type correlationHandler struct{ next slog.Handler }

// Enabled reports whether the wrapped handler handles records at level.
func (h correlationHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

// Handle attaches request_id when the record's context carries it.
func (h correlationHandler) Handle(ctx context.Context, r slog.Record) error {
	if id, ok := ctx.Value(requestIDKey{}).(string); ok && id != "" {
		r.AddAttrs(slog.String(requestIDAttr, id))
	}

	return h.next.Handle(ctx, r)
}

// WithAttrs returns a Handler over the wrapped handler with attrs, so a logger
// built with .With still injects.
func (h correlationHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return correlationHandler{next: h.next.WithAttrs(attrs)}
}

// WithGroup returns a Handler over the wrapped handler with the named group
// open.
func (h correlationHandler) WithGroup(name string) slog.Handler {
	return correlationHandler{next: h.next.WithGroup(name)}
}

// captureLogger installs the JSON handler over a pipe as the default and returns
// a function that restores both and yields every byte the records wrote.
//
// It is what the composition root installs — slog.NewJSONHandler(os.Stdout) at
// info, wrapped in the correlation platform/logging adds — so the JSON line the
// test decodes is the line production would print.
func captureLogger(t *testing.T) (release func() string) {
	t.Helper()

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("create the stdout pipe: %v", err)
	}

	previousLogger, previousStdout := slog.Default(), os.Stdout
	os.Stdout = write
	slog.SetDefault(slog.New(correlationHandler{
		next: slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}),
	}))

	released := false
	release = func() string {
		if released {
			return ""
		}
		released = true

		slog.SetDefault(previousLogger)
		os.Stdout = previousStdout

		if err := write.Close(); err != nil {
			t.Fatalf("close the stdout pipe: %v", err)
		}
		captured, err := io.ReadAll(read)
		if err != nil {
			t.Fatalf("read the captured records: %v", err)
		}
		if err := read.Close(); err != nil {
			t.Fatalf("close the read end of the pipe: %v", err)
		}

		return string(captured)
	}
	t.Cleanup(func() { release() })

	return release
}

// decodeLogLines decodes every JSON line the captured output holds.
func decodeLogLines(t *testing.T, output string) []map[string]any {
	t.Helper()

	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(output), "\n") {
		if raw == "" {
			continue
		}

		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("decode the record %q: %v", raw, err)
		}
		lines = append(lines, line)
	}

	return lines
}
