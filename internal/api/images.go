package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/imagecache"
)

// The API's names for the image cache's types.
type (
	// ImageUsage is how much the images microsandbox keeps take.
	ImageUsage imagecache.Usage
	// ImagesCleaned is what removing the old images did.
	ImagesCleaned imagecache.Result
)

func (s *Server) registerImages(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getImageUsage", Method: http.MethodGet, Path: "/api/system/images", Tags: []string{"system"},
		Summary: "Say how much space the base images take",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body ImageUsage }, error) {
		if s.System.Images == nil {
			return nil, huma.Error503ServiceUnavailable("the images are not available")
		}
		u, err := s.System.Images.Usage(ctx)
		return &struct{ Body ImageUsage }{ImageUsage(u)}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "cleanImages", Method: http.MethodPost, Path: "/api/system/images/clean", Tags: []string{"system"},
		Summary: "Remove the old base images",
		Description: "Removes the images Studio brought that no computer, checkpoint or template needs (docs/sandboxes.md#freeing-space). " +
			"Safe beside running computers, and answers once it is done.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body ImagesCleaned }, error) {
		if s.System.Images == nil {
			return nil, huma.Error503ServiceUnavailable("the images are not available")
		}
		// A closed page doesn't leave it half done.
		res, err := s.System.Images.Clean(context.WithoutCancel(ctx))
		if errors.Is(err, imagecache.ErrBusy) {
			return nil, huma.Error409Conflict(err.Error())
		}
		return &struct{ Body ImagesCleaned }{ImagesCleaned(res)}, apiError(err)
	})
}
