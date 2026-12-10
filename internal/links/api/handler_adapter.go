package api

import "github.com/gin-gonic/gin"

// Handler is what every route of this context is written as.
//
// A handler writes its success response and returns an error for a failure; it
// never writes a problem document and never chooses a status for a failure.
type Handler func(c *gin.Context) error

// Wrap turns a Handler into what gin registers.
//
// If the handler returns an error, Wrap passes it to Problems.Render, which
// writes the document and the one error record of that request. When the
// response has already started it logs the cause and aborts instead: a problem
// document written over a started response would corrupt the body, which is a
// defect by construction and not a client error (docs/design.md §5).
func (p *Problems) Wrap(h Handler) gin.HandlerFunc {
	return func(c *gin.Context) {
		err := h(c)
		if err == nil {
			return
		}

		if c.Writer.Written() {
			p.recordStartedResponse(c, err)
			c.Abort()

			return
		}

		p.Render(c, err)
	}
}
