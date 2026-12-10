package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/valueobject"
)

// storeNow is the instant the fake repository reports as the moment the row was
// written, so the use case's Output is asserted against the store's clock and
// never against the wall clock of the test.
var storeNow = time.Date(2026, time.December, 8, 18, 24, 0, 0, time.UTC)

// testDestination is a valid destination pointing away from the base host.
const testDestination = "https://example.com/a/very/long/path?a=1"

// testBaseHost is the host TYNLO_BASE_URL names in these tests.
const testBaseHost = "tynlo.link"

// errStoreDown is the failure the fake repository returns when it is not
// colliding: the use case must pass it on with its chain intact.
var errStoreDown = errors.New("connection refused")

// fakeRepo is the repository double: it counts the saves the use case attempts,
// forces the leading collisions the test asks for, and returns the link as a
// store would — with the creation instant and the expiry its own clock wrote.
type fakeRepo struct {
	conflicts int           // leading saves that collide
	failWith  error         // returned by every save when set
	saves     []domain.Link // the aggregates the use case attempted
}

// Save persists link as the store holds it, or reports the conflict the retry
// reads with errors.Is.
func (r *fakeRepo) Save(_ context.Context, link domain.Link) (domain.Link, error) {
	r.saves = append(r.saves, link)

	if r.conflicts > 0 {
		r.conflicts--

		return domain.Link{}, fmt.Errorf("fake store: save %q: %w", link.Code(), domain.ErrCodeConflict)
	}
	if r.failWith != nil {
		return domain.Link{}, fmt.Errorf("fake store: save %q: %w", link.Code(), r.failWith)
	}

	return r.store(link)
}

// store rehydrates the link through the real constructors with the instants the
// store reports, so an assertion on the Output proves where the use case read
// created_at and expires_at from.
func (r *fakeRepo) store(link domain.Link) (domain.Link, error) {
	var expiresAt *time.Time
	if expiry := link.ExpiresAt(); expiry != nil {
		at := storeNow.Add(expiry.Sub(link.CreatedAt()))
		expiresAt = &at
	}

	stored, err := domain.NewLink(link.Code(), link.Destination(), storeNow, expiresAt)
	if err != nil {
		return domain.Link{}, fmt.Errorf("fake store: store link: %w", err)
	}

	return stored.WithStoredState("0194f5c1-8f0e-7c3a-9b4d-1e2f3a4b5c6d", true), nil
}

// FindByCode is not part of the create path and never runs in this file.
func (r *fakeRepo) FindByCode(context.Context, valueobject.ShortCode) (domain.Link, time.Time, error) {
	return domain.Link{}, time.Time{}, errors.New("fake store: FindByCode is not used by create")
}

// fakeGenerator is the code generator double: it hands out a numbered candidate
// per draw and counts the draws, so an assertion on the count proves how many
// attempts the use case made.
type fakeGenerator struct {
	draws int
	err   error
}

// New returns the next candidate code.
func (g *fakeGenerator) New() (valueobject.ShortCode, error) {
	if g.err != nil {
		return valueobject.ShortCode{}, g.err
	}

	g.draws++
	code, err := valueobject.NewShortCode(fmt.Sprintf("aB3xK%02d", g.draws))
	if err != nil {
		return valueobject.ShortCode{}, fmt.Errorf("fake generator: %w", err)
	}

	return code, nil
}

// capturedRecord is one record the use case wrote, with the attributes of its
// message.
type capturedRecord struct {
	msg   string
	attrs map[string]any
}

// captureHandler keeps every record the use case writes, so the one business
// event can be asserted without writing to stdout.
type captureHandler struct {
	records *[]capturedRecord
}

// Enabled reports every level as handled, so a record at any level is captured.
func (h captureHandler) Enabled(context.Context, slog.Level) bool { return true }

// Handle keeps the message and the attributes of r.
func (h captureHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]any, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()

		return true
	})
	*h.records = append(*h.records, capturedRecord{msg: r.Message, attrs: attrs})

	return nil
}

// WithAttrs returns the same capturing handler: nothing here logs through a
// derived logger.
func (h captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

// WithGroup returns the same capturing handler, for the same reason.
func (h captureHandler) WithGroup(string) slog.Handler { return h }

// captureLog installs a capturing default logger for the duration of the test.
// The use case holds no logger field, so the process logger is the only way its
// event can be observed (docs/design.md §6).
func captureLog(t *testing.T) *[]capturedRecord {
	t.Helper()

	records := &[]capturedRecord{}
	previous := slog.Default()
	slog.SetDefault(slog.New(captureHandler{records: records}))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return records
}

// newUseCase returns the use case over the two doubles, with the base host
// internal/app would take from TYNLO_BASE_URL.
func newUseCase(repo *fakeRepo, codes *fakeGenerator) *CreateLink {
	return &CreateLink{Repo: repo, Codes: codes, BaseHost: testBaseHost}
}

// defaultInput is the request every test overrides only what it asserts.
func defaultInput() CreateLinkInput {
	return CreateLinkInput{DestinationURL: testDestination}
}

// ttlSeconds returns the duration the use case asked the store to apply to the
// link it attempted, which is the only form the TTL reaches persistence in.
func ttlSeconds(t *testing.T, link domain.Link) time.Duration {
	t.Helper()

	expiry := link.ExpiresAt()
	if expiry == nil {
		t.Fatal("the use case built a link with no expiry")
	}

	return expiry.Sub(link.CreatedAt())
}

// TestCreateLinkSucceeds pins the success path: one candidate drawn, one save,
// the Output taken from what the store returned, and exactly one business event
// carrying the code and never the destination.
func TestCreateLinkSucceeds(t *testing.T) {
	repo := &fakeRepo{}
	codes := &fakeGenerator{}
	records := captureLog(t)

	out, err := newUseCase(repo, codes).Execute(context.Background(), defaultInput())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if codes.draws != 1 {
		t.Errorf("candidate draws = %d, want 1", codes.draws)
	}
	if len(repo.saves) != 1 {
		t.Fatalf("saves = %d, want 1", len(repo.saves))
	}
	if out.Code != "aB3xK01" {
		t.Errorf("code = %q, want aB3xK01", out.Code)
	}
	if out.DestinationURL != testDestination {
		t.Errorf("destination = %q, want %q", out.DestinationURL, testDestination)
	}
	if !out.CreatedAt.Equal(storeNow) {
		t.Errorf("created_at = %v, want the store's %v", out.CreatedAt, storeNow)
	}
	if out.ExpiresAt != nil {
		t.Errorf("expires_at = %v, want nil for a request without a TTL", out.ExpiresAt)
	}

	if len(*records) != 1 {
		t.Fatalf("records = %d, want exactly 1 business event", len(*records))
	}
	record := (*records)[0]
	if record.msg != "created link" {
		t.Errorf("event message = %q, want %q", record.msg, "created link")
	}
	if got := record.attrs["code"]; got != "aB3xK01" {
		t.Errorf("event code = %v, want aB3xK01", got)
	}
	if got := record.attrs[recordAttr]; got != recordEvent {
		t.Errorf("event record = %v, want %q: the kind travels with the call", got, recordEvent)
	}
	for key, value := range record.attrs {
		if text, ok := value.(string); ok && text == testDestination {
			t.Errorf("event carries the destination under %q", key)
		}
	}
}

// TestCreateLinkTTLPassesThrough pins that the use case hands the duration to
// the aggregate and takes the absolute expiry from the store: it never computes
// a timestamp of its own (docs/design.md §5).
func TestCreateLinkTTLPassesThrough(t *testing.T) {
	repo := &fakeRepo{}
	codes := &fakeGenerator{}
	ttl := 86400
	input := defaultInput()
	input.ExpiresInSeconds = &ttl

	out, err := newUseCase(repo, codes).Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if len(repo.saves) != 1 {
		t.Fatalf("saves = %d, want 1", len(repo.saves))
	}
	if got := ttlSeconds(t, repo.saves[0]); got != time.Duration(ttl)*time.Second {
		t.Errorf("TTL handed to the store = %v, want %v", got, time.Duration(ttl)*time.Second)
	}
	if out.ExpiresAt == nil {
		t.Fatal("expires_at = nil, want the store's value")
	}
	if want := storeNow.Add(time.Duration(ttl) * time.Second); !out.ExpiresAt.Equal(want) {
		t.Errorf("expires_at = %v, want the store's %v", out.ExpiresAt, want)
	}
}

// TestCreateLinkTTLBounds pins the bounds of the duration: 60 and 315,360,000
// seconds are the inclusive limits, a second outside either end is refused
// before any code is drawn or any row is written.
func TestCreateLinkTTLBounds(t *testing.T) {
	const (
		minTTL = 60
		maxTTL = 315_360_000
	)

	tests := []struct {
		name    string
		ttl     int
		wantErr error
	}{
		{"below the minimum", minTTL - 1, ErrTTLTooShort},
		{"the minimum", minTTL, nil},
		{"the maximum", maxTTL, nil},
		{"above the maximum", maxTTL + 1, ErrTTLTooLong},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{}
			codes := &fakeGenerator{}
			ttl := tt.ttl
			input := defaultInput()
			input.ExpiresInSeconds = &ttl

			out, err := newUseCase(repo, codes).Execute(context.Background(), input)

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Execute error = %v, want %v", err, tt.wantErr)
				}
				if codes.draws != 0 {
					t.Errorf("candidate draws = %d, want 0 for a refused TTL", codes.draws)
				}
				if len(repo.saves) != 0 {
					t.Errorf("saves = %d, want 0 for a refused TTL", len(repo.saves))
				}
				if out.Code != "" || out.ExpiresAt != nil {
					t.Errorf("output = %+v, want the zero value", out)
				}

				return
			}

			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(repo.saves) != 1 {
				t.Fatalf("saves = %d, want 1", len(repo.saves))
			}
			if got := ttlSeconds(t, repo.saves[0]); got != time.Duration(tt.ttl)*time.Second {
				t.Errorf("TTL handed to the store = %v, want %v", got, time.Duration(tt.ttl)*time.Second)
			}
		})
	}
}

// TestCreateLinkRejectsSelfReference pins that the destination is validated
// against the base host the use case carries, the one rule that proves the
// field is wired to the value object (docs/design.md §6).
func TestCreateLinkRejectsSelfReference(t *testing.T) {
	repo := &fakeRepo{}
	codes := &fakeGenerator{}
	input := defaultInput()
	input.DestinationURL = "https://" + testBaseHost + "/a/b"

	_, err := newUseCase(repo, codes).Execute(context.Background(), input)

	if !errors.Is(err, valueobject.ErrSelfReference) {
		t.Fatalf("Execute error = %v, want %v", err, valueobject.ErrSelfReference)
	}
	if len(repo.saves) != 0 {
		t.Errorf("saves = %d, want 0 for a refused destination", len(repo.saves))
	}
}

// TestCreateLinkRetriesACollision pins the retry: a taken code is a fresh
// candidate, not a failure, and the successful attempt is the one reported.
func TestCreateLinkRetriesACollision(t *testing.T) {
	repo := &fakeRepo{conflicts: 1}
	codes := &fakeGenerator{}
	captureLog(t)

	out, err := newUseCase(repo, codes).Execute(context.Background(), defaultInput())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if codes.draws != 2 {
		t.Errorf("candidate draws = %d, want 2", codes.draws)
	}
	if len(repo.saves) != 2 {
		t.Errorf("saves = %d, want 2", len(repo.saves))
	}
	if out.Code != "aB3xK02" {
		t.Errorf("code = %q, want the second candidate aB3xK02", out.Code)
	}
}

// TestCreateLinkExhaustsFiveAttempts pins the ceiling: five colliding
// candidates in a row end the request instead of looping, and the error is the
// sentinel the catalog maps (docs/design.md §4).
func TestCreateLinkExhaustsFiveAttempts(t *testing.T) {
	repo := &fakeRepo{conflicts: 5}
	codes := &fakeGenerator{}
	captureLog(t)

	out, err := newUseCase(repo, codes).Execute(context.Background(), defaultInput())

	if !errors.Is(err, ErrCodeGenerationExhausted) {
		t.Fatalf("Execute error = %v, want %v", err, ErrCodeGenerationExhausted)
	}
	if codes.draws != 5 {
		t.Errorf("candidate draws = %d, want 5", codes.draws)
	}
	if len(repo.saves) != 5 {
		t.Errorf("saves = %d, want 5", len(repo.saves))
	}
	if out.Code != "" {
		t.Errorf("code = %q, want the zero value", out.Code)
	}
}

// TestCreateLinkPropagatesTheStoreFailure pins that any error that is not a
// conflict is returned with its chain intact, unwrapped by a retry that would
// have hidden it.
func TestCreateLinkPropagatesTheStoreFailure(t *testing.T) {
	repo := &fakeRepo{failWith: errStoreDown}
	codes := &fakeGenerator{}
	captureLog(t)

	_, err := newUseCase(repo, codes).Execute(context.Background(), defaultInput())

	if !errors.Is(err, errStoreDown) {
		t.Fatalf("Execute error = %v, want it to wrap %v", err, errStoreDown)
	}
	if errors.Is(err, ErrCodeGenerationExhausted) {
		t.Errorf("Execute error = %v, want no exhaustion sentinel", err)
	}
	if len(repo.saves) != 1 || codes.draws != 1 {
		t.Errorf("saves = %d, draws = %d, want 1 and 1: a non-conflict is never retried", len(repo.saves), codes.draws)
	}
}
