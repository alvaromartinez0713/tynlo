// Package idgen generates the base62 short codes — seven characters by
// default, from the 62-symbol alphabet in idgen.go.
//
// It samples with crypto/rand under rejection sampling, so no character is
// biased, and it refuses any candidate in the reserved list it receives as an
// option; it holds no route word of its own, because that list is derived from
// the routes the binary registered. A list that blocks every candidate stops
// the generator with ErrReservedExhausted instead of spinning.
//
// It is standard-library only and knows no domain type: New returns a string,
// and the layer that owns the short-code model converts it.
package idgen

import (
	"crypto/rand"
	"errors"
)

// alphabet is the exact symbol set of a short code, in this order:
// 0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz — the ten
// digits, the 26 upper-case letters, then the 26 lower-case letters, 62 symbols
// in all (docs/design.md §6). Its order carries no meaning: every symbol is
// equally likely, and both cases are present, so codes are case-sensitive.
const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// alphabetSize is the number of symbols in alphabet. Every number below is
// derived from it, so none of them can drift from the constant.
const alphabetSize = len(alphabet)

// The generator's fixed numbers.
const (
	// defaultLength is the code length when Options.Length names none: the
	// seven characters of docs/design.md §6.
	defaultLength = 7

	// maxReservedDraws bounds the retry loop. A reserved draw is a candidate
	// the caller's list forbids, so an exhausted list stops the generator with
	// ErrReservedExhausted instead of spinning forever.
	maxReservedDraws = 100

	// sampleChunk is how many random bytes one read supplies. A code needs
	// about seven accepted bytes, so one chunk covers a sample in the common
	// case, and a chunk that ends mid-code is simply read again.
	sampleChunk = 64
)

// unbiasedLimit is the number of byte values that map evenly onto the
// alphabet: every byte below it is accepted, and every byte at or above it is
// drawn again. Bytes are uniform over 256 values and 256 is not a multiple of
// 62, so reducing all 256 modulo the alphabet size would favour the first
// 256%alphabetSize symbols and starve the rest; the surplus byte values are
// rejected for that reason. Deriving the limit from alphabetSize is what keeps
// the arithmetic honest if the alphabet ever changes.
const unbiasedLimit = 256 - 256%alphabetSize

// ErrReservedExhausted reports that the generator drew only reserved words for
// maxReservedDraws consecutive attempts.
var ErrReservedExhausted = errors.New("idgen: every candidate drawn was reserved")

// Options configures a Generator. It carries the caller's reserved list and
// the code length; this package validates neither.
type Options struct {
	// Reserved lists the words a candidate must not be. Matching is exact and
	// case-sensitive, since codes are case-sensitive. The list is the caller's:
	// internal/app derives it from the routes the engine registered, and this
	// package hardcodes no route word.
	Reserved []string

	// Length is the number of characters in each code. Zero or negative asks
	// for the default of seven.
	Length int
}

// Set is a word set built once from a reserved list, so refusing a candidate
// costs one map lookup instead of a scan of the list.
type Set map[string]struct{}

// has reports whether word is a member of s.
func (s Set) has(word string) bool {
	_, found := s[word]
	return found
}

// Generator produces the short codes of docs/design.md §6.
//
// It is safe for concurrent use: it holds no per-call state.
type Generator struct {
	length   int
	reserved Set
}

// New returns a Generator for opts.
//
// It validates nothing: Reserved is the caller's list, and the caller owns its
// content. Length is copied into the generator and a non-positive value means
// the default of 7.
func New(opts Options) *Generator {
	reserved := make(Set, len(opts.Reserved))
	for _, word := range opts.Reserved {
		reserved[word] = struct{}{}
	}

	length := opts.Length
	if length <= 0 {
		length = defaultLength
	}

	return &Generator{length: length, reserved: reserved}
}

// New returns one code of the configured length drawn uniformly from the
// alphabet, or ErrReservedExhausted after maxReservedDraws consecutive
// reserved candidates.
//
// It returns an error only when crypto/rand fails or the reserved list blocks
// every draw; the caller turns either into its own outcome.
func (g *Generator) New() (string, error) {
	for draw := 0; draw < maxReservedDraws; draw++ {
		code, err := g.sample()
		if err != nil {
			return "", err
		}
		if !g.reserved.has(code) {
			return code, nil
		}
	}

	return "", ErrReservedExhausted
}

// sample draws one candidate, ignoring the reserved list.
//
// Every character comes from a byte of crypto/rand below unbiasedLimit, and a
// byte at or above it is discarded and redrawn, so all 62 symbols are equally
// likely and no modulo bias reaches the code.
func (g *Generator) sample() (string, error) {
	code := make([]byte, 0, g.length)

	var buf [sampleChunk]byte
	for len(code) < g.length {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		for _, b := range buf {
			n := int(b)
			if n >= unbiasedLimit {
				continue
			}
			code = append(code, alphabet[n%alphabetSize])
			if len(code) == g.length {
				break
			}
		}
	}

	return string(code), nil
}
