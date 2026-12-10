package app

import "github.com/gin-gonic/gin"

// RouteHandlers are the values Register pairs with the patterns.
//
// They are gin.HandlerFunc values and nothing else: a handler is written as an
// api.Handler in its own context or supplied by platform/server, and app.go
// wraps the ones that need wrapping, so a registration carries no status code
// it could choose (docs/design.md §2 rule 9).
type RouteHandlers struct {
	// Livez, Readyz and Healthz are platform/server's base handlers, registered
	// like any other route so reserved.go derives their words from the same
	// registry.
	Livez   gin.HandlerFunc
	Readyz  gin.HandlerFunc
	Healthz gin.HandlerFunc

	// CreateLink serves POST /api/v1/links.
	CreateLink gin.HandlerFunc

	// ResolveLink serves GET /:code.
	ResolveLink gin.HandlerFunc
}

// Register registers every route of the binary on engine.
//
// It is the only place a route is registered, and it uses Gin's own API, which
// is what makes the reserved words of docs/design.md §6 derivable: reserved.go
// reads back what this function registered. A route registered anywhere else is
// the only way left to break that, and it would be visible in this package.
func Register(engine *gin.Engine, handlers RouteHandlers) {
	engine.POST("/api/v1/links", handlers.CreateLink)
	engine.GET("/:code", handlers.ResolveLink)

	// The three base routes, from platform/server. livez, readyz and healthz
	// are literal path segments, so each is also a seven-character code and the
	// generator must never hand one out.
	engine.GET("/livez", handlers.Livez)
	engine.GET("/readyz", handlers.Readyz)
	engine.GET("/healthz", handlers.Healthz)
}
