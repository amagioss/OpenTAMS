package handlers

import (
	"context"
	"encoding/json"
	"time"

	"go.uber.org/zap"

	"github.com/amagioss/opentams/gen/api"
	"github.com/amagioss/opentams/internal/config"
	"github.com/amagioss/opentams/internal/httpx/conversion"
	"github.com/amagioss/opentams/internal/httpx/health"
	"github.com/amagioss/opentams/internal/idempotency"
	"github.com/amagioss/opentams/internal/metastore"
	"github.com/amagioss/opentams/internal/service/flow"
	"github.com/amagioss/opentams/internal/service/segment"
	"github.com/amagioss/opentams/internal/service/storage"
	"github.com/amagioss/opentams/internal/storagebackend"
)

type idempotencyStore interface {
	Acquire(ctx context.Context, key, bodyHash string, ttl time.Duration) (idempotency.AcquireResult, error)
	Complete(ctx context.Context, key string, statusCode int, body json.RawMessage) error
	Release(ctx context.Context, key string) error
}

// Handler implements api.StrictServerInterface.
type Handler struct {
	log         *zap.Logger
	cfg         *config.Config
	sources     metastore.SourceStore
	flows       flow.FlowService
	segments    segment.Service
	storage     storage.StorageService
	idempotency idempotencyStore
	health      health.Checker
	backends    *storagebackend.Registry

	views              map[string]backendView
	storageBackendList api.StorageBackendsList
}

// backendView holds the shared field values of controlled get_urls
// entries for one backend.
type backendView struct {
	label        *string
	storageID    *api.Uuid
	provider     *string
	region       *string
	storeProduct *string
	storeType    *api.FlowSegmentGetUrlsStoreType
	tags         *api.Tags
}

// New returns a Handler. Each dependency may be nil; a method uses a
// dependency only on the path that needs it. New makes the
// /service/storage-backends body and the shared values of controlled
// get_urls entries one time (BR-SB-12).
func New(
	log *zap.Logger,
	cfg *config.Config,
	sources metastore.SourceStore,
	flows flow.FlowService,
	segments segment.Service,
	stor storage.StorageService,
	idem idempotencyStore,
	hc health.Checker,
	backends *storagebackend.Registry,
) *Handler {
	if log == nil {
		log = zap.NewNop()
	}
	views, list := backendViews(backends)
	return &Handler{
		log:         log,
		cfg:         cfg,
		sources:     sources,
		flows:       flows,
		segments:    segments,
		storage:     stor,
		idempotency: idem,
		health:      hc,
		backends:    backends,

		views:              views,
		storageBackendList: list,
	}
}

// backendViews builds the views of each backend and the
// /service/storage-backends body (BR-SB-10). A nil registry gives no
// view and an empty list.
func backendViews(backends *storagebackend.Registry) (views map[string]backendView, list api.StorageBackendsList) {
	views = map[string]backendView{}
	list = api.StorageBackendsList{}
	if backends == nil {
		return views, list
	}
	all := backends.All()
	list = make(api.StorageBackendsList, len(all))
	for i, b := range all {
		id, label, provider, region, product := b.ID, b.Label, b.Provider, b.Region, b.StoreProduct
		storeType := api.FlowSegmentGetUrlsStoreType(b.StoreType)
		tags := conversion.TagsFromStrings(b.Tags)
		views[b.ID] = backendView{
			label:        &label,
			storageID:    &id,
			provider:     &provider,
			region:       &region,
			storeProduct: &product,
			storeType:    &storeType,
			tags:         &tags,
		}
		item := &list[i]
		item.Id = id
		item.Label = &label
		item.Provider = provider
		item.Region = &region
		item.StoreProduct = product
		item.StoreType = api.StorageBackendsListStoreType(b.StoreType)
		item.Tags = &tags
		if backends.IsDefault(b.ID) {
			item.DefaultStorage = ptr(true)
		}
	}
	return views, list
}

var _ api.StrictServerInterface = (*Handler)(nil)
