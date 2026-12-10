package api

import "github.com/gin-gonic/gin"

// Handler is what every route of this context is written as.
//
// A handler writes its success response and returns an error for a failure; it
// never writes a problem document and never chooses a status for a failure.
type Handler func(c *gin.Context) error

// Problems owns the catalog that maps a sentinel error to a status, a code and
// a title, and renders every failed request of this context exactly once.
type Problems struct{}

// Wrap turns a Handler into what gin registers.
//
// If the handler returns an error, Wrap writes the problem document and the one
// error record of that request; when the response has already started it logs
// the cause and aborts instead of writing over it.
func (p *Problems) Wrap(h Handler) gin.HandlerFunc {
	_ = p
	_ = h

	panic("not implemented yet")
}
