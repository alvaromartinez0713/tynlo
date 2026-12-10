package idgen

import (
	"errors"
	"math"
	"strings"
	"testing"
)

// This file is the only proof of the sampling docs/design.md §6 requires: the
// alphabet's exact content, a distribution wide enough to expose a grossly
// biased draw, and the refusal of every word the caller reserves. The e2e pillar
// sees a code over HTTP and cannot observe any of the three, so the properties
// are pinned here.

// TestGeneratorEmitsSevenAlphabetCharacters proves the common case: the
// default Options produce a seven-character code drawn from the base62
// alphabet and nothing else. A wrong alphabet constant fails here on the first
// generation that reaches the mistyped symbol.
func TestGeneratorEmitsSevenAlphabetCharacters(t *testing.T) {
	g := New(Options{})

	for i := 0; i < 10_000; i++ {
		code, err := g.New()
		if err != nil {
			t.Fatalf("generation %d returned an error: %v", i, err)
		}
		if len(code) != 7 {
			t.Fatalf("generation %d produced %q of length %d, want 7", i, code, len(code))
		}
		for j := 0; j < len(code); j++ {
			if strings.IndexByte(alphabet, code[j]) < 0 {
				t.Fatalf("generation %d produced %q: %q is not in the alphabet %q", i, code, code[j], alphabet)
			}
		}
	}
}

// TestGeneratorSamplesEverySymbolUniformly proves the sampling is not grossly
// biased. Over 70 000 draws each of the 62 symbols must appear, and the ratio
// between the most and the least frequent one must stay below 2.0. That band is
// wide enough that ordinary variance never trips it — the expected ratio is
// about 1.3 and the observed one about 1.15 — and tight enough to catch a
// sampling error that favours or starves whole symbols: an alphabet symbol that
// is never drawn fails outright, and one drawn at double the tail's rate sits
// at the band. A mild bias is below its resolution — bytes taken modulo 62
// without rejection differ by only 1.25 — so the even mapping in idgen.go stays
// the primary guarantee and this property guards it against a gross regression.
func TestGeneratorSamplesEverySymbolUniformly(t *testing.T) {
	const (
		generations = 10_000
		band        = 2.0
	)

	g := New(Options{})
	counts := make(map[byte]int, len(alphabet))
	draws := 0
	for i := 0; i < generations; i++ {
		code, err := g.New()
		if err != nil {
			t.Fatalf("generation %d returned an error: %v", i, err)
		}
		for j := 0; j < len(code); j++ {
			counts[code[j]]++
			draws++
		}
	}
	if want := generations * 7; draws != want {
		t.Fatalf("counted %d draws, want %d", draws, want)
	}

	least, most := math.MaxInt, 0
	for i := 0; i < len(alphabet); i++ {
		symbol := alphabet[i]
		n, drawn := counts[symbol]
		if !drawn {
			t.Fatalf("%q was never drawn in %d draws", symbol, draws)
		}
		t.Logf("%q: %d draws", symbol, n)
		least = min(least, n)
		most = max(most, n)
	}

	ratio := float64(most) / float64(least)
	t.Logf("%d draws: min %d, max %d, ratio %.2f", draws, least, most, ratio)
	if ratio >= band {
		t.Fatalf("%d draws: min %d, max %d, ratio %.2f, want below %.1f — the sampling is biased", draws, least, most, ratio, band)
	}
}

// TestGeneratorRefusesReservedCodes proves the refusal on a space small enough
// to enumerate: half of the one-character space is reserved, so a generator
// that ignored the list would emit a reserved code in roughly every second
// draw. A thousand draws must contain none.
func TestGeneratorRefusesReservedCodes(t *testing.T) {
	reserved := make([]string, 0, len(alphabet)/2)
	blocked := make(map[string]bool, len(alphabet)/2)
	for i := 0; i < len(alphabet)/2; i++ {
		word := string(alphabet[i])
		reserved = append(reserved, word)
		blocked[word] = true
	}

	g := New(Options{Length: 1, Reserved: reserved})
	for i := 0; i < 1_000; i++ {
		code, err := g.New()
		if err != nil {
			t.Fatalf("generation %d returned an error: %v", i, err)
		}
		if blocked[code] {
			t.Fatalf("generation %d returned the reserved code %q", i, code)
		}
	}
}

// TestGeneratorReportsReservedExhaustion proves the loop terminates: with every
// possible one-character code reserved, no draw can succeed, so New returns the
// sentinel instead of spinning.
func TestGeneratorReportsReservedExhaustion(t *testing.T) {
	every := make([]string, 0, len(alphabet))
	for i := 0; i < len(alphabet); i++ {
		every = append(every, string(alphabet[i]))
	}

	code, err := New(Options{Length: 1, Reserved: every}).New()
	if !errors.Is(err, ErrReservedExhausted) {
		t.Fatalf("New with a fully reserved space returned (%q, %v), want ErrReservedExhausted", code, err)
	}
	if code != "" {
		t.Fatalf("New with a fully reserved space returned the code %q beside its error", code)
	}
}

// TestAlphabetIsTheFullBase62Set pins the alphabet constant itself: 62 distinct
// symbols made of the ten digits, the 26 upper- and the 26 lower-case letters.
// Both cases present is also what makes codes case-sensitive (docs/design.md
// §6): lowercasing is not injective on this space, so /aB3xK9z and /ab3xK9z are
// two different codes and the generator must never conflate them.
func TestAlphabetIsTheFullBase62Set(t *testing.T) {
	const (
		digits = "0123456789"
		upper  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		lower  = "abcdefghijklmnopqrstuvwxyz"
	)

	if len(alphabet) != 62 {
		t.Fatalf("the alphabet holds %d symbols, want 62", len(alphabet))
	}

	seen := make(map[byte]bool, len(alphabet))
	for i := 0; i < len(alphabet); i++ {
		if seen[alphabet[i]] {
			t.Fatalf("the alphabet repeats %q", alphabet[i])
		}
		seen[alphabet[i]] = true
	}

	for _, group := range []string{digits, upper, lower} {
		for i := 0; i < len(group); i++ {
			if strings.IndexByte(alphabet, group[i]) < 0 {
				t.Fatalf("the alphabet %q is missing %q", alphabet, group[i])
			}
		}
	}
}
