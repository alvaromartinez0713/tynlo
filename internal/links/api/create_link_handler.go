package api

import (
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	"github.com/alvaromartinez0713/tynlo/internal/links/api/dto"
	"github.com/alvaromartinez0713/tynlo/internal/links/domain/usecase"
	"github.com/alvaromartinez0713/tynlo/internal/shared/problem"
)

// locationHeader is the header a 201 carries: the absolute short URL, the
// resource a client follows (docs/design.md §4).
const locationHeader = "Location"

// CreateLinkHandler serves POST /api/v1/links.
//
// It binds, translates, calls the use case, translates the answer back and
// writes the 201; a failure is returned as an error and the adapter renders the
// document, so the handler never chooses a status for one (§5).
type CreateLinkHandler struct {
	// UC is the use case that creates the link.
	UC *usecase.CreateLink

	// BaseURL is TYNLO_BASE_URL as internal/app parsed it. The handler composes
	// <base>/<code> from it for both short_url and Location, because a URL built
	// from configuration is transport presentation and not policy (§5).
	BaseURL *url.URL
}

// The binding policy of the process: a body with a field the contract does not
// name does not match the contract, and §4 answers it 400 invalid_json. Gin's
// decoder accepts unknown fields unless this global is set, and it is the only
// switch the decoder offers, so it is set once here, beside the context's
// binding handler, instead of being turned on per request.
func init() {
	binding.EnableDecoderDisallowUnknownFields = true
}

// Handle serves one create request: it binds the body, calls the use case and
// writes the 201 with the Location header and the success envelope.
func (h *CreateLinkHandler) Handle(c *gin.Context) error {
	var request dto.CreateLinkRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		return problem.ErrInvalidJSON
	}

	out, err := h.UC.Execute(c.Request.Context(), request.ToInput())
	if err != nil {
		return err
	}

	response := dto.FromOutput(out, h.BaseURL.String())
	// Both follow TYNLO_BASE_URL and are composed once, so the header and the
	// body can never disagree (§4).
	c.Header(locationHeader, response.Data.ShortURL)
	c.JSON(http.StatusCreated, response)

	return nil
}
