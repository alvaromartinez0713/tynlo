package app

import (
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
)

// nonRouteWords are the words a short code must never be even though no route
// claims them: the metrics endpoint a collector is configured to scrape and the
// browser's favicon probe arrive at the root like any other path, and a code
// that shadows one serves a link where an operator expects tooling
// (docs/design.md §6).
var nonRouteWords = []string{"metrics", "favicon"}

// Reserved returns the words a generated short code must never be.
//
// The list is derived, never maintained: it reads the engine's own registry,
// keeps the literal path segments, skips any segment that starts with ":" (the
// code parameter itself) and adds the words that are not routes. The result is
// sorted and holds each word once, so the same tree always produces the same
// list. It is passed to the generator as an option of idgen.New, which is why
// no package holds a hand-kept copy to drift (docs/design.md §6).
//
// It is called after Register, on the same engine: Gin's registry is what makes
// the derivation correct, and an engine with no route would reserve only the
// two words that are not routes.
func Reserved(engine *gin.Engine) []string {
	words := make(map[string]struct{}, len(nonRouteWords))

	for _, route := range engine.Routes() {
		for _, segment := range strings.Split(route.Path, "/") {
			if segment == "" || strings.HasPrefix(segment, ":") {
				continue
			}
			words[segment] = struct{}{}
		}
	}

	for _, word := range nonRouteWords {
		words[word] = struct{}{}
	}

	reserved := make([]string, 0, len(words))
	for word := range words {
		reserved = append(reserved, word)
	}
	sort.Strings(reserved)

	return reserved
}
