package app

import (
	"context"
	"errors"

	"github.com/gin-gonic/gin"
)

// errNotImplemented reports that this skeleton builds no tree yet.
var errNotImplemented = errors.New("not implemented yet")

// New constructs the application tree and returns the engine with every route
// of routes.go already registered, together with the function that shuts the
// tree down.
//
// The validated configuration and the collaborator options arrive typed once
// internal/platform/config and the adapters exist; the skeleton keeps the shape
// the dependency rule pins, so cmd/api and tests/acceptance call one
// constructor with zero options replaced.
func New(ctx context.Context, cfg any, opts ...any) (*gin.Engine, func(context.Context) error, error) {
	_ = ctx
	_ = cfg
	_ = opts

	return nil, nil, errNotImplemented
}
