package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/amagioss/opentams/gen/api"
	"github.com/amagioss/opentams/internal/apperror"
	"github.com/amagioss/opentams/internal/service/storage"
	"github.com/amagioss/opentams/pkg/logger"
)

func (h *Handler) PostFlowStorage(ctx context.Context, req api.PostFlowStorageRequestObject) (api.PostFlowStorageResponseObject, error) {
	log := logger.FromContext(ctx, h.log).With(zap.String("flow_id", req.FlowId))

	flowID, err := uuid.Parse(req.FlowId)
	if err != nil {
		log.Warn("invalid flow ID")
		return api.PostFlowStorage404ApplicationProblemPlusJSONResponse{}, nil
	}

	if req.Body == nil {
		return api.PostFlowStorage400ApplicationProblemPlusJSONResponse{}, nil
	}

	// `not: allOf` in the OpenAPI spec is not enforced by the decoder, so
	// enforce mutual exclusivity here: exactly one of limit or object_ids.
	hasLimit := req.Body.Limit != nil
	hasIDs := req.Body.ObjectIds != nil && len(*req.Body.ObjectIds) > 0
	if hasLimit == hasIDs {
		return api.PostFlowStorage400ApplicationProblemPlusJSONResponse{}, nil
	}

	allocReq := storage.AllocateRequest{
		Limit:     req.Body.Limit,
		Presigned: req.Body.Presigned == nil || *req.Body.Presigned,
	}
	if req.Body.StorageId != nil {
		allocReq.StorageID = *req.Body.StorageId
	}
	if hasIDs {
		allocReq.ObjectIDs = *req.Body.ObjectIds
	}

	res, err := h.storage.AllocateStorage(ctx, flowID, allocReq)
	if err != nil {
		if isNotFound(err) {
			return api.PostFlowStorage404ApplicationProblemPlusJSONResponse{}, nil
		}
		var ae *apperror.AppError
		if errors.As(err, &ae) && ae.Status == http.StatusBadRequest {
			log.Warn("AllocateStorage rejected", zap.Error(err))
			return nil, err
		}
		log.Error("AllocateStorage failed", zap.Error(err))
		return nil, err
	}

	media := make([]struct {
		ObjectId  string          `json:"object_id"`
		Presigned *bool           `json:"presigned,omitempty"`
		PutUrl    api.HttpRequest `json:"put_url"`
	}, len(res.Objects))
	for i, o := range res.Objects {
		media[i].ObjectId = o.ObjectID
		media[i].PutUrl = api.HttpRequest{Url: o.PutURL}
		if o.Presigned {
			signed := true
			media[i].Presigned = &signed
		}
		if o.ContentType != "" {
			ct := o.ContentType
			media[i].PutUrl.ContentType = &ct
		}
	}

	log.Info("storage allocated",
		zap.Int("count", len(res.Objects)),
		zap.String("storage_id", res.StorageID),
		zap.Bool("presigned", allocReq.Presigned))
	return api.PostFlowStorage201JSONResponse{MediaObjects: &media}, nil
}
