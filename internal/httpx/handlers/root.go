package handlers

import (
	"context"

	"github.com/amagioss/opentams/gen/api"
	"github.com/amagioss/opentams/internal/timerange"
)

const (
	tamsAPIVersion  = "8.0"
	tamsServiceType = "urn:x-tams:service:tams"
)

func (h *Handler) GetRoot(ctx context.Context, req api.GetRootRequestObject) (api.GetRootResponseObject, error) {
	return api.GetRoot200JSONResponse([]string{"service", "flows", "sources", "flow-delete-requests"}), nil
}

func (h *Handler) HeadRoot(ctx context.Context, req api.HeadRootRequestObject) (api.HeadRootResponseObject, error) {
	return api.HeadRoot200Response{}, nil
}

func (h *Handler) GetService(ctx context.Context, req api.GetServiceRequestObject) (api.GetServiceResponseObject, error) {
	timeout := timerange.TimestampFromDuration(h.cfg.ObjectStorePresignExpiry).String()
	return api.GetService200JSONResponse(api.Service{
		ApiVersion:             tamsAPIVersion,
		Type:                   tamsServiceType,
		MinObjectTimeout:       timeout,
		MinPresignedUrlTimeout: &timeout,
	}), nil
}

func (h *Handler) HeadService(ctx context.Context, req api.HeadServiceRequestObject) (api.HeadServiceResponseObject, error) {
	return api.HeadService200Response{}, nil
}

// GetStorageBackends returns the list that New built (BR-SB-10, BR-SB-12).
func (h *Handler) GetStorageBackends(ctx context.Context, req api.GetStorageBackendsRequestObject) (api.GetStorageBackendsResponseObject, error) {
	return api.GetStorageBackends200JSONResponse(h.storageBackendList), nil
}

func (h *Handler) HeadStorageBackends(ctx context.Context, req api.HeadStorageBackendsRequestObject) (api.HeadStorageBackendsResponseObject, error) {
	return api.HeadStorageBackends200Response{}, nil
}
