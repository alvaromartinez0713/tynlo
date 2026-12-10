// Package valueobject holds the value objects of the links context: the
// seven-character base62 ShortCode and the DestinationURL with its validation.
//
// It imports only the standard library. Each value object reports every
// violation it finds as a code, never a sentence, because the text a client
// reads belongs to the error catalog of the transport that renders it.
package valueobject

import "errors"

// shortCodeLength is the number of characters in a short code: seven, the
// format of docs/design.md §6. It lives here and nowhere else in the domain, so
// no other rule can disagree with the constructor about the length.
const shortCodeLength = 7

// ErrInvalidShortCode reports a value that is not exactly shortCodeLength
// characters from [0-9A-Za-z]. It is the only reason a code is refused: the
// format has no second rule.
var ErrInvalidShortCode = errors.New("short code must be seven characters from [0-9A-Za-z]")

// ShortCode is a validated short code: exactly seven characters from
// [0-9A-Za-z], case-sensitive.
//
// It is the only constructor of that format in the domain, so every code that
// reaches the repository or a route was validated by the type that owns the
// rule (docs/design.md §3). The zero value is an empty code and never a valid
// one, because NewShortCode refuses anything that is not seven characters.
type ShortCode struct {
	value string
}

// NewShortCode validates raw and returns the code it names.
//
// The whole value must be seven bytes from [0-9A-Za-z]: nothing is trimmed,
// decoded or folded, because codes are case-sensitive and /aB3xK9z and
// /ab3xK9z are different links (docs/design.md §6). The alphabet is ASCII, so a
// byte that is not one of those 62 is refused even when it is a letter of some
// other script.
func NewShortCode(raw string) (ShortCode, error) {
	if len(raw) != shortCodeLength {
		return ShortCode{}, ErrInvalidShortCode
	}
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case c >= '0' && c <= '9', c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
		default:
			return ShortCode{}, ErrInvalidShortCode
		}
	}

	return ShortCode{value: raw}, nil
}

// String returns the code as it was validated.
func (c ShortCode) String() string {
	return c.value
}
