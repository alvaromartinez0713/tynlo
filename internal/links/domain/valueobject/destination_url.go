package valueobject

import (
	"errors"
	"strings"
	"unicode"
)

// maxDestinationBytes is the byte limit of a destination URL: 2048 bytes, not
// characters (docs/design.md §6). The limit is asserted in bytes, so a value of
// 2048 multi-byte characters is far over it.
const maxDestinationBytes = 2048

// The two accepted schemes, compared case-insensitively: a URI scheme is
// case-insensitive (RFC 3986 §3.1), and the value keeps the case it was given.
const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// schemeSeparator separates a scheme from its authority and is the only shape
// this value object accepts after the scheme: an absolute http or https URL.
const schemeSeparator = "://"

// The violation sentinels. Every layer above maps them with errors.Is and never
// compares their text, and the text a client reads belongs to the catalog in
// internal/links/api (§4), never to these values (docs/design.md §6).
var (
	// ErrWhitespace reports whitespace inside the value. Outer whitespace is
	// trimmed and accepted; only whitespace that survives the trim is a
	// violation.
	ErrWhitespace = errors.New("destination URL contains whitespace")

	// ErrControlCharacter reports a control character inside the value, a
	// reason of its own and not a kind of whitespace.
	ErrControlCharacter = errors.New("destination URL contains a control character")

	// ErrMissingScheme reports a value with no scheme at all.
	ErrMissingScheme = errors.New("destination URL has no scheme")

	// ErrUnsupportedScheme reports a scheme that is neither http nor https.
	ErrUnsupportedScheme = errors.New("destination URL scheme is not http or https")

	// ErrMissingHost reports an http or https value with an empty host.
	ErrMissingHost = errors.New("destination URL has no host")

	// ErrCredentialsInURL reports userinfo in the authority: user:pass@host.
	ErrCredentialsInURL = errors.New("destination URL contains credentials")

	// ErrSelfReference reports a host equal to the application's own base host,
	// which would make the short link point back at the service.
	ErrSelfReference = errors.New("destination URL points at the base host")

	// ErrTooLong reports a value longer than maxDestinationBytes.
	ErrTooLong = errors.New("destination URL is longer than 2048 bytes")
)

// DestinationURL is a validated destination: an absolute http or https URL of
// at most 2048 bytes, without credentials and without pointing back at the
// application.
//
// It carries the only definition of the URL rules in the domain, so rewording
// one is a change here with tests, never a migration and never a constraint in
// the schema (docs/design.md §3). The value is stored exactly as it was given,
// after trimming outer whitespace, and is never normalised: rewriting a path
// breaks signed URLs and pre-signed storage links (§6).
type DestinationURL struct {
	value string
}

// NewDestinationURL validates raw against every rule of docs/design.md §6 and
// returns the destination it names.
//
// It reports every violation it finds, not the first one: the returned error
// joins one sentinel per violated rule, so errors.Is finds each of them and the
// transport can answer one entry per rule. baseHost is the host of
// TYNLO_BASE_URL; an empty baseHost disables the self-reference rule.
//
// The rules are evaluated on the trimmed value and in the order the design
// lists them. The host-scoped rules — a non-empty host, no credentials, no self
// reference — apply to an http or https URL only, because only there does this
// value object define what a host is; a value with another scheme has already
// been refused for its scheme and naming a host for it would be a second
// opinion about a grammar that was not accepted.
func NewDestinationURL(raw, baseHost string) (DestinationURL, error) {
	value := strings.TrimSpace(raw)

	var violations []error

	internalWhitespace, controlCharacter := false, false
	for _, r := range value {
		if unicode.IsSpace(r) {
			internalWhitespace = true
		}
		if unicode.IsControl(r) {
			controlCharacter = true
		}
	}
	if internalWhitespace {
		violations = append(violations, ErrWhitespace)
	}
	if controlCharacter {
		violations = append(violations, ErrControlCharacter)
	}

	scheme, authority, hasAuthority := splitScheme(value)
	switch {
	case scheme == "":
		violations = append(violations, ErrMissingScheme)
	case scheme != schemeHTTP && scheme != schemeHTTPS:
		violations = append(violations, ErrUnsupportedScheme)
	default:
		host, hasUserinfo := splitAuthority(authority)
		if hasUserinfo {
			violations = append(violations, ErrCredentialsInURL)
		}
		switch {
		case !hasAuthority || host == "":
			violations = append(violations, ErrMissingHost)
		case strings.EqualFold(host, baseHostName(baseHost)):
			violations = append(violations, ErrSelfReference)
		}
	}

	if len(value) > maxDestinationBytes {
		violations = append(violations, ErrTooLong)
	}

	if len(violations) > 0 {
		return DestinationURL{}, errors.Join(violations...)
	}

	return DestinationURL{value: value}, nil
}

// String returns the destination as it was validated: the trimmed value, in the
// form it was given.
func (d DestinationURL) String() string {
	return d.value
}

// splitScheme separates the scheme of value from its authority.
//
// The scheme is the prefix before the first ":", checked against the RFC 3986
// §3.1 grammar, so "https:/example.com" names the scheme https and no
// authority: its host is missing rather than its scheme. hasAuthority reports
// whether the scheme marker is followed by schemeSeparator, which is the only
// shape this value object accepts. The scheme is lower-cased for the comparison
// with the accepted list, never in the stored value.
func splitScheme(value string) (scheme, authority string, hasAuthority bool) {
	colon := strings.Index(value, ":")
	if colon <= 0 {
		return "", "", false
	}

	scheme = value[:colon]
	if !validScheme(scheme) {
		return "", "", false
	}

	rest := value[colon:]
	if !strings.HasPrefix(rest, schemeSeparator) {
		return strings.ToLower(scheme), "", false
	}

	authority = rest[len(schemeSeparator):]
	if end := strings.IndexAny(authority, "/?#"); end >= 0 {
		authority = authority[:end]
	}

	return strings.ToLower(scheme), authority, true
}

// validScheme reports whether scheme matches the RFC 3986 §3.1 grammar: a
// letter followed by letters, digits, "+", "-" or ".".
func validScheme(scheme string) bool {
	if scheme == "" {
		return false
	}
	for i := 0; i < len(scheme); i++ {
		c := scheme[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case i > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.'):
		default:
			return false
		}
	}

	return true
}

// splitAuthority separates the userinfo and the port from an authority:
// "user:pass@example.com:8080" names the host "example.com". An IPv6 literal
// keeps its address without the brackets.
func splitAuthority(authority string) (host string, hasUserinfo bool) {
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
		hasUserinfo = true
	}
	if strings.HasPrefix(authority, "[") {
		if end := strings.Index(authority, "]"); end >= 0 {
			return authority[1:end], hasUserinfo
		}

		return authority, hasUserinfo
	}
	if port := strings.LastIndex(authority, ":"); port >= 0 {
		return authority[:port], hasUserinfo
	}

	return authority, hasUserinfo
}

// baseHostName reduces the configured base host to the host a destination is
// compared against: whitespace, an optional port and the brackets of an IPv6
// literal are dropped, and the comparison itself ignores case.
func baseHostName(baseHost string) string {
	host, _ := splitAuthority(strings.TrimSpace(baseHost))

	return host
}
