package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/alvaromartinez0713/tynlo/internal/links/domain/usecase"
)

// resolveCodeParam is the route's path parameter: GET /:code.
const resolveCodeParam = "code"

// ResolveLinkHandler exposes the resolve_link use case on GET /:code.
//
// It translates only, and it is the vertical with no DTO: the input is the path
// parameter and the output is a header, so a wire type would hold nothing
// (docs/design.md §5). A success is a 302 and nil; a failure is the use case's
// error returned unchanged, and the adapter renders the one 404 document.
type ResolveLinkHandler struct {
	// UC is the use case the route runs.
	UC *usecase.ResolveLink
}

// Handle redirects to the destination the code resolves to.
//
// The redirect is built from the stored value and nothing else: the destination
// arrived validated from the aggregate, so this layer composes no URL and takes
// no second opinion about it. The status and the Location header are set by
// hand because net/http.Redirect writes an HTML body and a text/html
// Content-Type, and §4 spells the 302 body as empty. On any failure nothing is
// written, because the status and the document belong to the adapter (§5).
func (h *ResolveLinkHandler) Handle(c *gin.Context) error {
	destination, err := h.UC.Execute(c.Request.Context(), c.Param(resolveCodeParam))
	if err != nil {
		return err
	}

	c.Header("Location", destination)
	c.Status(http.StatusFound)

	return nil
}
