package app

import "github.com/gin-gonic/gin"

// Register registers every route of the binary on engine.
//
// It is the only place a route is registered. It receives gin.HandlerFunc
// values, so a registration carries no status code it could choose, and the
// three base routes are registered here too, which is why reserved.go can read
// them out of the engine's own registry.
func Register(engine *gin.Engine) {
	_ = engine

	panic("not implemented yet")
}
