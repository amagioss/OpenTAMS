package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/amagioss/opentams/internal/apperror"
	"github.com/amagioss/opentams/internal/metastore"
	"github.com/amagioss/opentams/internal/service"
	"github.com/amagioss/opentams/internal/service/storage"
	"github.com/amagioss/opentams/internal/storagebackend"
)

type mockFlowReader struct {
	getFlowFn         func(context.Context, uuid.UUID) (*metastore.Flow, error)
	allocateObjectsFn func(context.Context, metastore.AllocateParams) error
	allocateCalls     []metastore.AllocateParams
}

func (m *mockFlowReader) GetFlow(ctx context.Context, id uuid.UUID) (*metastore.Flow, error) {
	return m.getFlowFn(ctx, id)
}

func (m *mockFlowReader) AllocateObjects(ctx context.Context, p metastore.AllocateParams) error {
	m.allocateCalls = append(m.allocateCalls, p)
	if m.allocateObjectsFn == nil {
		return nil
	}
	return m.allocateObjectsFn(ctx, p)
}

const (
	testStorageID = "a6259891-1a49-5ba3-9e0e-4cd9557924ba"
	otherStorage  = "0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77"
	testAllocTTL  = time.Hour
)

type fakeURLs struct {
	objectURLFn  func(string) string
	presignPutFn func(context.Context, string, string) (string, error)

	objectURLCalls  int
	presignPutCalls []string
	presignGetCalls int
}

func (f *fakeURLs) ObjectURL(objectID string) string {
	f.objectURLCalls++
	if f.objectURLFn == nil {
		return "https://s3.example.com/" + objectID
	}
	return f.objectURLFn(objectID)
}

func (f *fakeURLs) PresignGetURL(context.Context, string) (string, error) {
	f.presignGetCalls++
	return "", nil
}

func (f *fakeURLs) PresignPutURL(ctx context.Context, objectID, contentType string) (string, error) {
	f.presignPutCalls = append(f.presignPutCalls, contentType)
	return f.presignPutFn(ctx, objectID, contentType)
}

func newSvc(t *testing.T, store storage.FlowReader, urls storagebackend.URLs) storage.StorageService {
	t.Helper()
	backends, err := storagebackend.NewRegistry(&storagebackend.Backend{ID: testStorageID, URLs: urls})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	return newSvcWithRegistry(t, store, backends)
}

func newSvcWithRegistry(t *testing.T, store storage.FlowReader, backends *storagebackend.Registry) storage.StorageService {
	t.Helper()
	m, err := service.NewAppServiceMetrics(prometheus.NewRegistry())
	if err != nil {
		t.Fatalf("NewAppServiceMetrics: %v", err)
	}
	return storage.New(store, backends, m, testAllocTTL)
}

func okFlow(codec *string) *metastore.Flow {
	return &metastore.Flow{ID: uuid.New(), Codec: codec}
}

func okUploadURL(_ context.Context, objectID, _ string) (string, error) {
	return "https://s3.example.com/" + objectID, nil
}

// TC-SVC-STG-01: GetFlow error (raw, non-apperror) — propagated, observe records "internal".
func TestAllocateStorage_GetFlowError(t *testing.T) {
	storeErr := errors.New("db timeout")
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return nil, storeErr
		},
	}
	svc := newSvc(t, store, &fakeURLs{})
	_, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{Limit: intPtr(1), Presigned: true})
	if !errors.Is(err, storeErr) {
		t.Errorf("expected storeErr, got %v", err)
	}
}

// TC-SVC-STG-02: read_only flow — ErrReadOnly.
func TestAllocateStorage_ReadOnly(t *testing.T) {
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return &metastore.Flow{ReadOnly: true}, nil
		},
	}
	svc := newSvc(t, store, &fakeURLs{})
	_, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{Limit: intPtr(1), Presigned: true})
	var ae *apperror.AppError
	if !errors.As(err, &ae) || ae.Code != apperror.ErrReadOnly {
		t.Errorf("expected ErrReadOnly, got %v", err)
	}
}

// TC-SVC-STG-03: limit mode, nil codec — content-type defaults to "application/octet-stream".
func TestAllocateStorage_LimitMode_NilCodec(t *testing.T) {
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return okFlow(nil), nil
		},
	}
	obj := &fakeURLs{presignPutFn: okUploadURL}
	svc := newSvc(t, store, obj)
	result, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{Limit: intPtr(2), Presigned: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Objects) != 2 {
		t.Fatalf("expected 2 objects, got %d", len(result.Objects))
	}
	for _, mo := range result.Objects {
		if mo.ContentType != "application/octet-stream" {
			t.Errorf("expected application/octet-stream, got %q", mo.ContentType)
		}
		if mo.ObjectID == "" {
			t.Error("ObjectID must not be empty")
		}
		if mo.PutURL == "" {
			t.Error("PutURL must not be empty")
		}
	}
}

// TC-SVC-STG-04: limit mode, codec set — content-type matches codec.
func TestAllocateStorage_LimitMode_WithCodec(t *testing.T) {
	codec := "video/mp4"
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return okFlow(&codec), nil
		},
	}
	obj := &fakeURLs{presignPutFn: okUploadURL}
	svc := newSvc(t, store, obj)
	result, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{Limit: intPtr(1), Presigned: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Objects) != 1 || result.Objects[0].ContentType != codec {
		t.Errorf("expected ContentType %q, got %v", codec, result)
	}
}

// TC-SVC-STG-05: limit mode, PresignPutURL error — propagated immediately.
func TestAllocateStorage_LimitMode_URLError(t *testing.T) {
	urlErr := errors.New("presign failed")
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return okFlow(nil), nil
		},
	}
	obj := &fakeURLs{
		presignPutFn: func(_ context.Context, _, _ string) (string, error) {
			return "", urlErr
		},
	}
	svc := newSvc(t, store, obj)
	_, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{Limit: intPtr(1), Presigned: true})
	if !errors.Is(err, urlErr) {
		t.Errorf("expected urlErr, got %v", err)
	}
}

// TC-SVC-STG-06: object_ids mode, AllocateObjects returns a raw error — propagated.
func TestAllocateStorage_ObjectIDsMode_AllocateError(t *testing.T) {
	storeErr := errors.New("db error")
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return okFlow(nil), nil
		},
		allocateObjectsFn: func(_ context.Context, _ metastore.AllocateParams) error {
			return storeErr
		},
	}
	svc := newSvc(t, store, &fakeURLs{presignPutFn: okUploadURL})
	_, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{
		ObjectIDs: []string{"obj-1"},
		Presigned: true,
	})
	if !errors.Is(err, storeErr) {
		t.Errorf("expected storeErr, got %v", err)
	}
}

// TC-SVC-STG-08: object_ids mode, success — correct ObjectIDs, PutURLs, and ContentTypes returned.
func TestAllocateStorage_ObjectIDsMode_Success(t *testing.T) {
	codec := "video/h264"
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return okFlow(&codec), nil
		},
	}
	obj := &fakeURLs{presignPutFn: okUploadURL}
	svc := newSvc(t, store, obj)
	ids := []string{"obj-1", "obj-2"}
	result, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{ObjectIDs: ids, Presigned: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Objects) != 2 {
		t.Fatalf("expected 2 objects, got %d", len(result.Objects))
	}
	for i, mo := range result.Objects {
		if mo.ObjectID != ids[i] {
			t.Errorf("item %d: expected ObjectID %q, got %q", i, ids[i], mo.ObjectID)
		}
		if mo.ContentType != codec {
			t.Errorf("item %d: expected ContentType %q, got %q", i, codec, mo.ContentType)
		}
	}
}

// TC-SVC-STG-09: object_ids mode, PresignPutURL error — propagated immediately.
func TestAllocateStorage_ObjectIDsMode_URLError(t *testing.T) {
	urlErr := errors.New("presign failed")
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return okFlow(nil), nil
		},
	}
	obj := &fakeURLs{
		presignPutFn: func(_ context.Context, _, _ string) (string, error) {
			return "", urlErr
		},
	}
	svc := newSvc(t, store, obj)
	_, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{
		ObjectIDs: []string{"obj-1"},
		Presigned: true,
	})
	if !errors.Is(err, urlErr) {
		t.Errorf("expected urlErr, got %v", err)
	}
}

func intPtr(n int) *int { return &n }

// TC-SVC-STG-10: allocation size is bounded before any work is done.
//
// The bound matters for two distinct reasons. A negative limit reaches
// make() and panics. A very large one reaches make() as a capacity the
// caller chose, and the runtime does not survive being asked for it --
// that allocation is fatal, not a recoverable panic, so the recovery
// middleware never sees it. Neither may reach the allocation.
func TestAllocateStorage_SizeBounds(t *testing.T) {
	cases := []struct {
		name string
		req  storage.AllocateRequest
	}{
		{"negative limit panics make", storage.AllocateRequest{Limit: intPtr(-1), Presigned: true}},
		{"zero limit allocates nothing", storage.AllocateRequest{Limit: intPtr(0), Presigned: true}},
		{"limit over the cap", storage.AllocateRequest{Limit: intPtr(storage.MaxAllocate + 1), Presigned: true}},
		{"limit large enough to exhaust memory", storage.AllocateRequest{Limit: intPtr(2_000_000_000), Presigned: true}},
		{"object_ids over the cap", storage.AllocateRequest{ObjectIDs: make([]string, storage.MaxAllocate+1), Presigned: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &mockFlowReader{
				getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
					return okFlow(nil), nil
				},
			}
			// Fails the test if the guard let the request through: no
			// presigned URL should ever be minted for a rejected size.
			obj := &fakeURLs{presignPutFn: func(_ context.Context, _, _ string) (string, error) {
				t.Error("PresignPutURL called for an out-of-range request")
				return "", nil
			}}
			svc := newSvc(t, store, obj)

			_, err := svc.AllocateStorage(context.Background(), uuid.New(), tc.req)
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			var ae *apperror.AppError
			if !errors.As(err, &ae) || ae.Code != apperror.ErrSchemaValidation {
				t.Fatalf("expected %s, got %v", apperror.ErrSchemaValidation, err)
			}
		})
	}
}

// The cap applies to both modes: each object costs one allocation row, and
// a presigned request also costs one signature.
func TestAllocateStorage_AtTheCap(t *testing.T) {
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return okFlow(nil), nil
		},
	}
	obj := &fakeURLs{presignPutFn: okUploadURL}
	svc := newSvc(t, store, obj)

	result, err := svc.AllocateStorage(context.Background(), uuid.New(),
		storage.AllocateRequest{Limit: intPtr(storage.MaxAllocate), Presigned: true})
	if err != nil {
		t.Fatalf("the cap itself must be accepted, got: %v", err)
	}
	if len(result.Objects) != storage.MaxAllocate {
		t.Fatalf("expected %d objects, got %d", storage.MaxAllocate, len(result.Objects))
	}
}
