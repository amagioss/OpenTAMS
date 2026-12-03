package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/amagioss/opentams/internal/apperror"
	"github.com/amagioss/opentams/internal/metastore"
	"github.com/amagioss/opentams/internal/service"
	"github.com/amagioss/opentams/internal/storagebackend"
)

// FlowReader is the narrow subset of metastore behaviour the storage
// service depends on. It is satisfied by *metastore.PostgresStore and
// any test fake. Defined locally so the service does not pull in the
// full metastore.Store interface.
type FlowReader interface {
	GetFlow(ctx context.Context, id uuid.UUID) (*metastore.Flow, error)
	AllocateObjects(ctx context.Context, p metastore.AllocateParams) error
}

// MaxAllocate is the largest number of media objects one allocation
// request may ask for, in either mode. The OpenAPI schema carries the
// same bound, so a request over it is normally rejected by the
// validator before reaching this package; the check in AllocateStorage
// is a second line for callers that bypass the HTTP layer.
//
// Both modes cost an allocation row per object, and a signature per
// object when the request is presigned, so the two share one bound.
const MaxAllocate = 100

// AllocateRequest is the storage-allocation request body. Limit is
// the number of new object IDs the server should mint
// (server-generated mode); ObjectIDs is the explicit list the client
// wants URLs for (caller-generated mode). Exactly one of the two is
// set per the OpenAPI spec.
type AllocateRequest struct {
	Limit     *int
	ObjectIDs []string
	// StorageID selects the backend; "" selects the default backend (BR-SB-20).
	StorageID string
	// Presigned false gives unsigned put_urls (BR-SB-21).
	Presigned bool
}

// MediaObject is the storage-allocation response item: an object ID,
// the PUT URL the client should upload to, and the recommended
// Content-Type of the upload. Presigned tells whether PutURL carries a
// signature.
type MediaObject struct {
	ObjectID    string
	PutURL      string
	ContentType string
	Presigned   bool
}

// AllocateResult is the outcome of AllocateStorage. StorageID is the
// ID of the selected backend (BR-SB-25).
type AllocateResult struct {
	StorageID string
	Objects   []MediaObject
}

// StorageService is the public surface of the storage service. It
// owns the AllocateStorage operation that backs
// `POST /flows/{id}/storage`.
type StorageService interface {
	AllocateStorage(ctx context.Context, flowID uuid.UUID, req AllocateRequest) (AllocateResult, error)
}

type storageService struct {
	store    FlowReader
	backends *storagebackend.Registry
	dur      *prometheus.HistogramVec
	errs     *prometheus.CounterVec
	allocTTL time.Duration
}

// New constructs a StorageService backed by the supplied metastore
// reader and backend registry, instrumented with the shared
// AppServiceMetrics. The returned implementation is safe for
// concurrent use.
func New(store FlowReader, backends *storagebackend.Registry, m *service.AppServiceMetrics, allocTTL time.Duration) StorageService {
	return &storageService{store: store, backends: backends, dur: m.Duration, errs: m.Errors, allocTTL: allocTTL}
}

func (s *storageService) observe(op string, d time.Duration, err error) {
	s.dur.WithLabelValues("storage", op).Observe(d.Seconds())
	if err != nil {
		code := "internal"
		var ae *apperror.AppError
		if errors.As(err, &ae) {
			code = string(ae.Code)
		}
		s.errs.WithLabelValues("storage", op, code).Inc()
	}
}

func (s *storageService) AllocateStorage(ctx context.Context, flowID uuid.UUID, req AllocateRequest) (AllocateResult, error) {
	start := time.Now()
	fail := func(err error) (AllocateResult, error) {
		s.observe("allocate", time.Since(start), err)
		return AllocateResult{}, err
	}

	flow, err := s.store.GetFlow(ctx, flowID)
	if err != nil {
		return fail(err)
	}

	if flow.ReadOnly {
		return fail(apperror.New(apperror.ErrReadOnly, "flow is read-only"))
	}

	if err := validateAllocateSize(req); err != nil {
		return fail(err)
	}

	backend := s.backends.Default()
	if req.StorageID != "" {
		var ok bool
		backend, ok = s.backends.Lookup(req.StorageID)
		if !ok {
			return fail(apperror.New(apperror.ErrUnknownStorageID, fmt.Sprintf(
				"storage_id %q is not a Storage Backend of this service. GET /service/storage-backends lists them.", req.StorageID)))
		}
	}

	contentType := "application/octet-stream"
	if flow.Codec != nil {
		contentType = *flow.Codec
	}

	ids := req.ObjectIDs
	if req.Limit != nil {
		ids = make([]string, *req.Limit)
		for i := range ids {
			ids[i] = uuid.New().String()
		}
	}

	objects := make([]MediaObject, 0, len(ids))
	for _, objectID := range ids {
		var putURL string
		if req.Presigned {
			putURL, err = backend.URLs.PresignPutURL(ctx, objectID, contentType)
			if err != nil {
				return fail(err)
			}
		} else {
			putURL = backend.URLs.ObjectURL(objectID)
		}
		objects = append(objects, MediaObject{ObjectID: objectID, PutURL: putURL, ContentType: contentType, Presigned: req.Presigned})
	}

	err = s.store.AllocateObjects(ctx, metastore.AllocateParams{
		FlowID:    flowID,
		StorageID: backend.ID,
		TTL:       s.allocTTL,
		IDs:       ids,
		Requested: req.Limit == nil,
	})
	if err != nil {
		return fail(mapAllocateError(err))
	}
	s.observe("allocate", time.Since(start), nil)
	return AllocateResult{StorageID: backend.ID, Objects: objects}, nil
}

// mapAllocateError turns a *metastore.ObjectError into the 400 problem of
// BR-GC-70, BR-GC-72, BR-GC-73 or BR-SB-72. The detail names the object ID only:
// naming the other flow would leak it to a caller of this flow.
func mapAllocateError(err error) error {
	var oe *metastore.ObjectError
	if !errors.As(err, &oe) {
		return err
	}
	switch {
	case errors.Is(oe.Err, metastore.ErrObjectExists):
		return apperror.New(apperror.ErrObjectExists, fmt.Sprintf("object_id %q already exists", oe.ID))
	case errors.Is(oe.Err, metastore.ErrObjectWrongFlow):
		return apperror.New(apperror.ErrObjectWrongFlow, fmt.Sprintf("object_id %q is allocated to a different flow", oe.ID))
	case errors.Is(oe.Err, metastore.ErrObjectWrongStorage):
		return apperror.New(apperror.ErrObjectWrongStorage, fmt.Sprintf("object_id %q is allocated to a different storage backend; use a new object_id", oe.ID))
	case errors.Is(oe.Err, metastore.ErrObjectDeleting):
		return apperror.New(apperror.ErrObjectDeleting, fmt.Sprintf("object_id %q is being deleted; use a new object_id", oe.ID))
	default:
		return err
	}
}

// validateAllocateSize bounds an allocation request before any work is
// done for it. Without the lower bound a negative limit panics
// make(); without the upper bound a large one asks the runtime for an
// allocation sized by the caller, which the process does not survive.
func validateAllocateSize(req AllocateRequest) error {
	if req.Limit != nil {
		switch n := *req.Limit; {
		case n < 1:
			return apperror.New(apperror.ErrSchemaValidation,
				fmt.Sprintf("limit must be at least 1, got %d", n))
		case n > MaxAllocate:
			return apperror.New(apperror.ErrSchemaValidation,
				fmt.Sprintf("limit must not exceed %d, got %d", MaxAllocate, n))
		}
	}
	if len(req.ObjectIDs) > MaxAllocate {
		return apperror.New(apperror.ErrSchemaValidation,
			fmt.Sprintf("object_ids must not exceed %d entries, got %d", MaxAllocate, len(req.ObjectIDs)))
	}
	return nil
}
