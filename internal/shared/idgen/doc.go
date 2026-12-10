// Package idgen generates the seven-character base62 short codes.
//
// It samples with crypto/rand under rejection sampling, so no character is
// biased, and it refuses any candidate in the reserved list it receives as an
// option; it holds no route word of its own, because that list is derived from
// the routes the binary registered. It is standard-library only and knows no
// domain type.
package idgen
