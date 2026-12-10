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
