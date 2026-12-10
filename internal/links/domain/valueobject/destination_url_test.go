// This file is one of the colocated domain tests of docs/design.md §7. It
// pins the whole URL rule list of §6 as a table of input + base host → the
// sentinels the constructor must report, and proves that every violation of a
// refused input is reported together instead of the first one the parser hits.
package valueobject

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// destinationViolations is every violation NewDestinationURL can report, in the
// order the rules are listed in docs/design.md §6. A refused input is asserted
// against this whole list, so a sentinel that is reported when it should not be
// fails the test just as a missing one does.
var destinationViolations = []error{
	ErrWhitespace,
	ErrControlCharacter,
	ErrMissingScheme,
	ErrUnsupportedScheme,
	ErrMissingHost,
	ErrCredentialsInURL,
	ErrSelfReference,
	ErrTooLong,
}

// TestNewDestinationURL pins the URL rules of docs/design.md §6: outer
// whitespace is trimmed, internal whitespace and control characters are
// refused, the scheme must be http or https, a host is required, credentials
// are refused, a host equal to the base host is refused, and the value may not
// exceed 2048 bytes. Each case names every sentinel it expects, so partial
// reporting fails here.
func TestNewDestinationURL(t *testing.T) {
	// The 2048-byte bound is asserted in bytes, never in characters. The prefix
	// is 20 bytes, so the pad fills the limit exactly.
	const urlPrefix = "https://example.com/"
	atLimit := urlPrefix + strings.Repeat("a", 2048-len(urlPrefix))
	overLimit := atLimit + "a"

	// 2048 four-byte runes are 8192 bytes: a value that looks short by
	// characters and is far over the limit by bytes.
	multiByte := urlPrefix + strings.Repeat("\U0001F600", 2048)

	if got := len(atLimit); got != 2048 {
		t.Fatalf("the boundary fixture is %d bytes, want 2048", got)
	}
	if got := len(overLimit); got != 2049 {
		t.Fatalf("the over-limit fixture is %d bytes, want 2049", got)
	}
	if got := len(multiByte); got <= 2048 {
		t.Fatalf("the multi-byte fixture is %d bytes, want more than 2048", got)
	}

	tests := []struct {
		name       string
		raw        string
		baseHost   string
		stored     string  // the exact value kept, empty for a refused input
		violations []error // every sentinel the error must carry, and no other
	}{
		{
			name:     "an absolute https URL is accepted as given",
			raw:      "https://example.com/a/very/long/path?a=1",
			baseHost: "tynlo.link",
			stored:   "https://example.com/a/very/long/path?a=1",
		},
		{
			name:     "an absolute http URL with a port is accepted",
			raw:      "http://example.com:8080/page",
			baseHost: "tynlo.link",
			stored:   "http://example.com:8080/page",
		},
		{
			name:     "outer whitespace is trimmed and accepted",
			raw:      "  https://example.com/page\n\t",
			baseHost: "tynlo.link",
			stored:   "https://example.com/page",
		},
		{
			name:     "scheme and host case are kept as given",
			raw:      "HTTPS://Example.COM/Path",
			baseHost: "tynlo.link",
			stored:   "HTTPS://Example.COM/Path",
		},
		{
			name:     "exactly 2048 bytes is accepted",
			raw:      atLimit,
			baseHost: "tynlo.link",
			stored:   atLimit,
		},
		{
			name:     "a subdomain of the base host is accepted",
			raw:      "https://sub.tynlo.link/page",
			baseHost: "tynlo.link",
			stored:   "https://sub.tynlo.link/page",
		},
		{
			name:     "a colon in the path is not a scheme",
			raw:      "https://example.com/a:b",
			baseHost: "tynlo.link",
			stored:   "https://example.com/a:b",
		},
		{
			name:     "an empty base host disables the self-reference rule",
			raw:      "https://example.com/page",
			baseHost: "",
			stored:   "https://example.com/page",
		},
		{
			name:       "internal whitespace is refused",
			raw:        "https://exa mple.com/page",
			baseHost:   "tynlo.link",
			violations: []error{ErrWhitespace},
		},
		{
			name:       "a tab is whitespace and a control character at once",
			raw:        "https://example.com/a\tb",
			baseHost:   "tynlo.link",
			violations: []error{ErrWhitespace, ErrControlCharacter},
		},
		{
			name:       "a control character is refused",
			raw:        "https://example.com/a\x00b",
			baseHost:   "tynlo.link",
			violations: []error{ErrControlCharacter},
		},
		{
			name:       "empty input has no scheme",
			raw:        "",
			baseHost:   "tynlo.link",
			violations: []error{ErrMissingScheme},
		},
		{
			name:       "a URL without a scheme is refused",
			raw:        "example.com/page",
			baseHost:   "tynlo.link",
			violations: []error{ErrMissingScheme},
		},
		{
			name:       "a scheme other than http or https is refused",
			raw:        "ftp://example.com/file",
			baseHost:   "tynlo.link",
			violations: []error{ErrUnsupportedScheme},
		},
		{
			name:       "a host and port before the first colon are read as a scheme",
			raw:        "example.com:8080/page",
			baseHost:   "tynlo.link",
			violations: []error{ErrUnsupportedScheme},
		},
		{
			name:       "empty authority has no host",
			raw:        "https://",
			baseHost:   "tynlo.link",
			violations: []error{ErrMissingHost},
		},
		{
			name:       "a missing authority marker has no host",
			raw:        "https:/example.com/page",
			baseHost:   "tynlo.link",
			violations: []error{ErrMissingHost},
		},
		{
			name:       "credentials in the URL are refused",
			raw:        "https://user:pass@example.com/private",
			baseHost:   "tynlo.link",
			violations: []error{ErrCredentialsInURL},
		},
		{
			name:       "credentials and an empty host are both refused",
			raw:        "https://user:pass@/private",
			baseHost:   "tynlo.link",
			violations: []error{ErrCredentialsInURL, ErrMissingHost},
		},
		{
			name:       "a host equal to the base host is a self reference",
			raw:        "https://tynlo.link/aB3xK9z",
			baseHost:   "tynlo.link",
			violations: []error{ErrSelfReference},
		},
		{
			name:       "the self-reference rule ignores case and the base port",
			raw:        "http://LOCALHOST:9090/page",
			baseHost:   "localhost:8080",
			violations: []error{ErrSelfReference},
		},
		{
			name:       "2049 bytes is refused",
			raw:        overLimit,
			baseHost:   "tynlo.link",
			violations: []error{ErrTooLong},
		},
		{
			name:       "2048 four-byte runes are refused as bytes",
			raw:        multiByte,
			baseHost:   "tynlo.link",
			violations: []error{ErrTooLong},
		},
		{
			name:       "every violation of one input is reported together",
			raw:        "https://user:pass@tynlo.link/a b",
			baseHost:   "tynlo.link",
			violations: []error{ErrWhitespace, ErrCredentialsInURL, ErrSelfReference},
		},
		{
			name:       "a scheme-less over-long value with whitespace reports all three",
			raw:        "exa mple.com/" + strings.Repeat("a", 2048),
			baseHost:   "tynlo.link",
			violations: []error{ErrWhitespace, ErrMissingScheme, ErrTooLong},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dest, err := NewDestinationURL(tt.raw, tt.baseHost)

			if len(tt.violations) == 0 {
				if err != nil {
					t.Fatalf("NewDestinationURL(%q, %q) returned error %v, want it accepted", tt.raw, tt.baseHost, err)
				}
				if got := dest.String(); got != tt.stored {
					t.Fatalf("String() = %q, want %q", got, tt.stored)
				}

				return
			}

			if err == nil {
				t.Fatalf("NewDestinationURL(%q, %q) returned %q and no error, want %v", tt.raw, tt.baseHost, dest.String(), tt.violations)
			}
			if got := dest.String(); got != "" {
				t.Fatalf("a refused value is the zero DestinationURL, got %q", got)
			}
			for _, sentinel := range destinationViolations {
				want := slices.Contains(tt.violations, sentinel)
				if got := errors.Is(err, sentinel); got != want {
					t.Errorf("errors.Is(err, %v) = %t, want %t (error: %v)", sentinel, got, want, err)
				}
			}
		})
	}
}
