package app

import "github.com/gin-gonic/gin"

// Reserved returns the words a generated short code must never be.
//
// The list is derived, never maintained: it reads the engine's own registry,
// keeps the literal path segments, skips any segment that starts with ":" and
// adds the words that are not routes. It is passed to the code generator as an
// option, so the generator holds no route word of its own.
func Reserved(engine *gin.Engine) []string {
	_ = engine

	panic("not implemented yet")
}
