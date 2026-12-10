// This file is one of the colocated domain tests of docs/design.md §7. It
// proves the invariant HTTP cannot express: no caller outside this package can
// build a ShortCode that is not seven characters from [0-9A-Za-z]. The test is
// a table of input → accepted or refused, with no builder, because the test is
// the table.
package valueobject

import (
	"errors"
	"testing"
)

// TestNewShortCode pins the format rule of docs/design.md §6: seven characters
// from [0-9A-Za-z], case-sensitive, and nothing else.
func TestNewShortCode(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		valid bool
	}{
		{name: "a seven-character mixed-case code is accepted", raw: "aB3xK9z", valid: true},
		{name: "seven digits are accepted", raw: "0123456", valid: true},
		{name: "seven upper-case letters are accepted", raw: "ABCDEFG", valid: true},
		{name: "seven lower-case letters are accepted", raw: "abcdefg", valid: true},
		{name: "six characters is one short", raw: "aB3xK9", valid: false},
		{name: "eight characters is one long", raw: "aB3xK9zz", valid: false},
		{name: "empty is refused", raw: "", valid: false},
		{name: "a hyphen is outside the alphabet", raw: "aB3xK-z", valid: false},
		{name: "an underscore is outside the alphabet", raw: "aB3xK_z", valid: false},
		{name: "a space is outside the alphabet", raw: "aB3xK z", valid: false},
		{name: "a dot is outside the alphabet", raw: "aB3xK.z", valid: false},
		{name: "seven bytes that are six runes are refused", raw: "abcdeé", valid: false},
		{name: "outer whitespace is not trimmed", raw: " aB3xK9", valid: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, err := NewShortCode(tt.raw)

			if !tt.valid {
				if err == nil {
					t.Fatalf("NewShortCode(%q) returned %q and no error, want a refusal", tt.raw, code.String())
				}
				if !errors.Is(err, ErrInvalidShortCode) {
					t.Fatalf("NewShortCode(%q) error = %v, want ErrInvalidShortCode", tt.raw, err)
				}
				if got := code.String(); got != "" {
					t.Fatalf("a refused value is the zero ShortCode, got %q", got)
				}

				return
			}

			if err != nil {
				t.Fatalf("NewShortCode(%q) returned error %v, want it accepted", tt.raw, err)
			}
			if got := code.String(); got != tt.raw {
				t.Fatalf("String() = %q, want %q", got, tt.raw)
			}
		})
	}
}

// TestShortCodeIsCaseSensitive pins docs/design.md §6: /aB3xK9z and /ab3xK9z are
// different links, so the constructor never folds case and never normalises.
func TestShortCodeIsCaseSensitive(t *testing.T) {
	upper, err := NewShortCode("aB3xK9z")
	if err != nil {
		t.Fatalf("NewShortCode(\"aB3xK9z\") returned error %v", err)
	}
	lower, err := NewShortCode("ab3xK9z")
	if err != nil {
		t.Fatalf("NewShortCode(\"ab3xK9z\") returned error %v", err)
	}

	if upper == lower {
		t.Fatalf("NewShortCode(\"aB3xK9z\") == NewShortCode(\"ab3xK9z\") = %q, want two different codes", upper)
	}
	if got := upper.String(); got != "aB3xK9z" {
		t.Fatalf("String() = %q, want the case it was built with", got)
	}
}
