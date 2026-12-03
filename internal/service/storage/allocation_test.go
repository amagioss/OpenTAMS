package storage_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/amagioss/opentams/internal/apperror"
	"github.com/amagioss/opentams/internal/metastore"
	"github.com/amagioss/opentams/internal/service/storage"
	"github.com/amagioss/opentams/internal/storagebackend"
)

func h264Flow() *metastore.Flow {
	codec := "video/h264"
	return okFlow(&codec)
}

// TC-GC-002: The service sends the IDs and settings to the store.
func TestAllocateStorage_limitMode_sendsGeneratedIDsAndSettingsToStoreAfterURLs(t *testing.T) {
	var calls []string
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return h264Flow(), nil
		},
		allocateObjectsFn: func(_ context.Context, _ metastore.AllocateParams) error {
			calls = append(calls, "AllocateObjects")
			return nil
		},
	}
	obj := &fakeURLs{presignPutFn: func(_ context.Context, id, _ string) (string, error) {
		calls = append(calls, "PresignPutURL")
		return "https://u/" + id, nil
	}}
	svc := newSvc(t, store, obj)

	result, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{Limit: intPtr(2), Presigned: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	wantCalls := []string{"PresignPutURL", "PresignPutURL", "AllocateObjects"}
	if !slices.Equal(calls, wantCalls) {
		t.Fatalf("call order = %v, want %v", calls, wantCalls)
	}
	if len(store.allocateCalls) != 1 {
		t.Fatalf("AllocateObjects called %d times, want 1", len(store.allocateCalls))
	}
	p := store.allocateCalls[0]
	if p.Requested {
		t.Error("Requested = true, want false in mode limit")
	}
	if p.TTL != testAllocTTL {
		t.Errorf("TTL = %v, want %v", p.TTL, testAllocTTL)
	}
	if p.StorageID != testStorageID {
		t.Errorf("StorageID = %q, want %q", p.StorageID, testStorageID)
	}
	responseIDs := make([]string, len(result.Objects))
	for i, mo := range result.Objects {
		responseIDs[i] = mo.ObjectID
		if mo.PutURL != "https://u/"+mo.ObjectID {
			t.Errorf("item %d: PutURL = %q, want URL for %q", i, mo.PutURL, mo.ObjectID)
		}
	}
	if !slices.Equal(p.IDs, responseIDs) {
		t.Errorf("store IDs = %v, response IDs = %v", p.IDs, responseIDs)
	}
}

// TC-GC-003: Mode object_ids with new IDs keeps the request sequence.
func TestAllocateStorage_objectIDsMode_keepsRequestSequence(t *testing.T) {
	flowID := uuid.New()
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return h264Flow(), nil
		},
	}
	svc := newSvc(t, store, &fakeURLs{presignPutFn: okUploadURL})

	result, err := svc.AllocateStorage(context.Background(), flowID, storage.AllocateRequest{ObjectIDs: []string{"z", "a"}, Presigned: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result.Objects) != 2 || result.Objects[0].ObjectID != "z" || result.Objects[1].ObjectID != "a" {
		t.Fatalf("response objects = %+v, want z then a", result)
	}
	if len(store.allocateCalls) != 1 {
		t.Fatalf("AllocateObjects called %d times, want 1", len(store.allocateCalls))
	}
	p := store.allocateCalls[0]
	if !slices.Equal(p.IDs, []string{"z", "a"}) {
		t.Errorf("store IDs = %v, want [z a]", p.IDs)
	}
	if !p.Requested {
		t.Error("Requested = false, want true in mode object_ids")
	}
	if p.FlowID != flowID {
		t.Errorf("FlowID = %v, want %v", p.FlowID, flowID)
	}
}

// TC-GC-005: An ID with an object row gives object-exists (service part),
// with the same mapping for the other two allocation errors.
func TestAllocateStorage_objectIDsMode_mapsStoreObjectErrorsTo400Problems(t *testing.T) {
	otherFlow := uuid.New()
	cases := []struct {
		name     string
		sentinel error
		wantCode apperror.ErrorCode
	}{
		{"object exists", metastore.ErrObjectExists, apperror.ErrObjectExists},
		{"object allocated to another flow", metastore.ErrObjectWrongFlow, apperror.ErrObjectWrongFlow},
		{"object being deleted", metastore.ErrObjectDeleting, apperror.ErrObjectDeleting},
		{"object allocated to another storage backend", metastore.ErrObjectWrongStorage, apperror.ErrObjectWrongStorage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			flowID := uuid.New()
			store := &mockFlowReader{
				getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
					return h264Flow(), nil
				},
				allocateObjectsFn: func(_ context.Context, _ metastore.AllocateParams) error {
					return &metastore.ObjectError{ID: "x1", Err: tc.sentinel}
				},
			}
			svc := newSvc(t, store, &fakeURLs{presignPutFn: okUploadURL})

			result, err := svc.AllocateStorage(context.Background(), flowID, storage.AllocateRequest{ObjectIDs: []string{"x1"}, Presigned: true})

			if len(result.Objects) != 0 {
				t.Errorf("result = %+v, want empty", result)
			}
			var ae *apperror.AppError
			if !errors.As(err, &ae) {
				t.Fatalf("error = %v, want *apperror.AppError", err)
			}
			if ae.Code != tc.wantCode {
				t.Errorf("code = %q, want %q", ae.Code, tc.wantCode)
			}
			if ae.Status != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", ae.Status)
			}
			if !strings.Contains(ae.Detail, `"x1"`) {
				t.Errorf("detail = %q, want it to name object_id \"x1\"", ae.Detail)
			}
			for _, id := range []uuid.UUID{flowID, otherFlow} {
				if strings.Contains(ae.Detail, id.String()) {
					t.Errorf("detail = %q names a flow ID", ae.Detail)
				}
			}
		})
	}
}

// TC-GC-011: A URL generation error stops the request before the database.
func TestAllocateStorage_limitMode_urlErrorOnSecondID_doesNotCallStore(t *testing.T) {
	urlErr := errors.New("presign failed")
	store := &mockFlowReader{
		getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return h264Flow(), nil
		},
	}
	n := 0
	obj := &fakeURLs{presignPutFn: func(_ context.Context, id, _ string) (string, error) {
		n++
		if n == 2 {
			return "", urlErr
		}
		return "https://u/" + id, nil
	}}
	svc := newSvc(t, store, obj)

	_, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{Limit: intPtr(2), Presigned: true})

	if !errors.Is(err, urlErr) {
		t.Errorf("error = %v, want urlErr", err)
	}
	if len(store.allocateCalls) != 0 {
		t.Errorf("AllocateObjects called %d times, want 0", len(store.allocateCalls))
	}
}

// TC-GC-015: Missing flow and read-only flow keep their status.
func TestAllocateStorage_missingOrReadOnlyFlow_keepsStatusAndDoesNotCallStore(t *testing.T) {
	cases := []struct {
		name       string
		getFlow    func(context.Context, uuid.UUID) (*metastore.Flow, error)
		wantCode   apperror.ErrorCode
		wantStatus int
	}{
		{
			name: "missing flow",
			getFlow: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
				return nil, apperror.New(apperror.ErrNotFound, "flow not found")
			},
			wantCode:   apperror.ErrNotFound,
			wantStatus: http.StatusNotFound,
		},
		{
			name: "read-only flow",
			getFlow: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
				return &metastore.Flow{ReadOnly: true}, nil
			},
			wantCode:   apperror.ErrReadOnly,
			wantStatus: http.StatusForbidden,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &mockFlowReader{getFlowFn: tc.getFlow}
			svc := newSvc(t, store, &fakeURLs{presignPutFn: okUploadURL})

			_, err := svc.AllocateStorage(context.Background(), uuid.New(), storage.AllocateRequest{Limit: intPtr(1), Presigned: true})

			var ae *apperror.AppError
			if !errors.As(err, &ae) || ae.Code != tc.wantCode || ae.Status != tc.wantStatus {
				t.Fatalf("error = %v, want %s (%d)", err, tc.wantCode, tc.wantStatus)
			}
			if len(store.allocateCalls) != 0 {
				t.Errorf("AllocateObjects called %d times, want 0", len(store.allocateCalls))
			}
		})
	}
}

func twoBackendRegistry(t *testing.T, defaultURLs, otherURLs storagebackend.URLs) *storagebackend.Registry {
	t.Helper()
	reg, err := storagebackend.NewRegistry(
		&storagebackend.Backend{ID: testStorageID, URLs: defaultURLs},
		&storagebackend.Backend{ID: otherStorage, URLs: otherURLs},
	)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	return reg
}

func requireAppError(t *testing.T, err error, code apperror.ErrorCode, status int) *apperror.AppError {
	t.Helper()
	var ae *apperror.AppError
	if !errors.As(err, &ae) {
		t.Fatalf("error = %v, want *apperror.AppError", err)
	}
	if ae.Code != code || ae.Status != status {
		t.Fatalf("error code/status = %s/%d, want %s/%d", ae.Code, ae.Status, code, status)
	}
	return ae
}

func flowStore() *mockFlowReader {
	return &mockFlowReader{getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
		return h264Flow(), nil
	}}
}

// TC-SB-050: no storage_id uses the default backend
func TestAllocateStorage_absentStorageID_usesDefaultBackend(t *testing.T) {
	store := flowStore()
	urls := &fakeURLs{presignPutFn: okUploadURL}
	svc := newSvc(t, store, urls)

	result, err := svc.AllocateStorage(context.Background(), uuid.New(),
		storage.AllocateRequest{Limit: intPtr(2), StorageID: "", Presigned: true})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := store.allocateCalls[0].StorageID; got != testStorageID {
		t.Errorf("AllocateParams.StorageID = %q, want %q", got, testStorageID)
	}
	if result.StorageID != testStorageID {
		t.Errorf("result.StorageID = %q, want %q", result.StorageID, testStorageID)
	}
}

// TC-SB-051: a known storage_id
func TestAllocateStorage_knownStorageID_usesThatBackend(t *testing.T) {
	t.Run("the default ID", func(t *testing.T) {
		store := flowStore()
		urls := &fakeURLs{presignPutFn: okUploadURL}
		svc := newSvc(t, store, urls)

		result, err := svc.AllocateStorage(context.Background(), uuid.New(),
			storage.AllocateRequest{Limit: intPtr(2), StorageID: testStorageID, Presigned: true})

		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := store.allocateCalls[0].StorageID; got != testStorageID {
			t.Errorf("AllocateParams.StorageID = %q, want %q", got, testStorageID)
		}
		if result.StorageID != testStorageID {
			t.Errorf("result.StorageID = %q, want %q", result.StorageID, testStorageID)
		}
	})

	t.Run("a second backend", func(t *testing.T) {
		store := flowStore()
		defaultURLs := &fakeURLs{presignPutFn: okUploadURL}
		otherURLs := &fakeURLs{presignPutFn: func(_ context.Context, id, _ string) (string, error) {
			return "https://other.example.com/" + id, nil
		}}
		svc := newSvcWithRegistry(t, store, twoBackendRegistry(t, defaultURLs, otherURLs))

		result, err := svc.AllocateStorage(context.Background(), uuid.New(),
			storage.AllocateRequest{Limit: intPtr(2), StorageID: otherStorage, Presigned: true})

		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := store.allocateCalls[0].StorageID; got != otherStorage {
			t.Errorf("AllocateParams.StorageID = %q, want %q", got, otherStorage)
		}
		if result.StorageID != otherStorage {
			t.Errorf("result.StorageID = %q, want %q", result.StorageID, otherStorage)
		}
		if len(defaultURLs.presignPutCalls) != 0 || len(otherURLs.presignPutCalls) != 2 {
			t.Errorf("presign calls default/other = %d/%d, want 0/2", len(defaultURLs.presignPutCalls), len(otherURLs.presignPutCalls))
		}
		for _, mo := range result.Objects {
			if want := "https://other.example.com/" + mo.ObjectID; mo.PutURL != want {
				t.Errorf("PutURL = %q, want %q", mo.PutURL, want)
			}
		}
	})
}

// TC-SB-052: an unknown storage_id
func TestAllocateStorage_unknownStorageID_returns400AndCallsNothing(t *testing.T) {
	store := flowStore()
	urls := &fakeURLs{presignPutFn: okUploadURL}
	svc := newSvc(t, store, urls)

	_, err := svc.AllocateStorage(context.Background(), uuid.New(),
		storage.AllocateRequest{Limit: intPtr(1), StorageID: otherStorage, Presigned: true})

	ae := requireAppError(t, err, apperror.ErrUnknownStorageID, http.StatusBadRequest)
	want := `storage_id "` + otherStorage + `" is not a Storage Backend of this service. GET /service/storage-backends lists them.`
	if ae.Detail != want {
		t.Errorf("detail = %q, want %q", ae.Detail, want)
	}
	if len(store.allocateCalls) != 0 {
		t.Errorf("AllocateObjects called %d times, want 0", len(store.allocateCalls))
	}
	if urls.objectURLCalls+len(urls.presignPutCalls)+urls.presignGetCalls != 0 {
		t.Errorf("URL methods called: objectURL=%d presignPut=%d presignGet=%d, want none",
			urls.objectURLCalls, len(urls.presignPutCalls), urls.presignGetCalls)
	}
}

// TC-SB-053: presigned allocation
func TestAllocateStorage_presigned_signsEachURLWithFlowContentType(t *testing.T) {
	urls := &fakeURLs{presignPutFn: okUploadURL}
	svc := newSvc(t, flowStore(), urls)

	result, err := svc.AllocateStorage(context.Background(), uuid.New(),
		storage.AllocateRequest{Limit: intPtr(3), Presigned: true})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(urls.presignPutCalls, []string{"video/h264", "video/h264", "video/h264"}) {
		t.Errorf("PresignPutURL content types = %v, want 3 x video/h264", urls.presignPutCalls)
	}
	if urls.objectURLCalls != 0 {
		t.Errorf("ObjectURL called %d times, want 0", urls.objectURLCalls)
	}
	for _, mo := range result.Objects {
		if !mo.Presigned {
			t.Errorf("object %q: Presigned = false, want true", mo.ObjectID)
		}
	}
}

// TC-SB-054: unsigned allocation
func TestAllocateStorage_unsigned_usesObjectURLAndNoSignature(t *testing.T) {
	urls := &fakeURLs{objectURLFn: func(id string) string { return "https://bucket.example.com/" + id }}
	svc := newSvc(t, flowStore(), urls)

	result, err := svc.AllocateStorage(context.Background(), uuid.New(),
		storage.AllocateRequest{Limit: intPtr(3), Presigned: false})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if urls.objectURLCalls != 3 {
		t.Errorf("ObjectURL called %d times, want 3", urls.objectURLCalls)
	}
	if len(urls.presignPutCalls) != 0 {
		t.Errorf("PresignPutURL called %d times, want 0", len(urls.presignPutCalls))
	}
	if len(result.Objects) != 3 {
		t.Fatalf("got %d objects, want 3", len(result.Objects))
	}
	for _, mo := range result.Objects {
		if mo.Presigned {
			t.Errorf("object %q: Presigned = true, want false", mo.ObjectID)
		}
		if mo.ContentType != "video/h264" {
			t.Errorf("object %q: ContentType = %q, want video/h264", mo.ObjectID, mo.ContentType)
		}
		if want := "https://bucket.example.com/" + mo.ObjectID; mo.PutURL != want {
			t.Errorf("PutURL = %q, want %q", mo.PutURL, want)
		}
	}
}

// TC-SB-056: order of the checks
func TestAllocateStorage_unknownStorageID_isCheckedAfterReadOnlyAndSize(t *testing.T) {
	t.Run("read-only flow gives read-only", func(t *testing.T) {
		store := &mockFlowReader{getFlowFn: func(_ context.Context, _ uuid.UUID) (*metastore.Flow, error) {
			return &metastore.Flow{ReadOnly: true}, nil
		}}
		svc := newSvc(t, store, &fakeURLs{presignPutFn: okUploadURL})

		_, err := svc.AllocateStorage(context.Background(), uuid.New(),
			storage.AllocateRequest{Limit: intPtr(1), StorageID: otherStorage, Presigned: true})

		_ = requireAppError(t, err, apperror.ErrReadOnly, http.StatusForbidden)
	})
	t.Run("size over the bound gives the size error", func(t *testing.T) {
		svc := newSvc(t, flowStore(), &fakeURLs{presignPutFn: okUploadURL})

		_, err := svc.AllocateStorage(context.Background(), uuid.New(),
			storage.AllocateRequest{Limit: intPtr(storage.MaxAllocate + 1), StorageID: otherStorage, Presigned: true})

		_ = requireAppError(t, err, apperror.ErrSchemaValidation, http.StatusBadRequest)
	})
}

// TC-SB-058: object-wrong-storage mapping
func TestAllocateStorage_wrongStorageFromStore_mapsTo400WithObjectIDDetail(t *testing.T) {
	store := flowStore()
	store.allocateObjectsFn = func(_ context.Context, _ metastore.AllocateParams) error {
		return &metastore.ObjectError{ID: "obj-1", Err: metastore.ErrObjectWrongStorage}
	}
	svc := newSvc(t, store, &fakeURLs{presignPutFn: okUploadURL})

	_, err := svc.AllocateStorage(context.Background(), uuid.New(),
		storage.AllocateRequest{ObjectIDs: []string{"obj-1"}, Presigned: true})

	ae := requireAppError(t, err, apperror.ErrObjectWrongStorage, http.StatusBadRequest)
	want := `object_id "obj-1" is allocated to a different storage backend; use a new object_id`
	if ae.Detail != want {
		t.Errorf("detail = %q, want %q", ae.Detail, want)
	}
}

// TC-SB-059: an absent storage_id in object_ids mode
func TestAllocateStorage_objectIDsMode_absentStorageID_sendsDefaultBackendID(t *testing.T) {
	store := flowStore()
	svc := newSvc(t, store, &fakeURLs{presignPutFn: okUploadURL})

	_, err := svc.AllocateStorage(context.Background(), uuid.New(),
		storage.AllocateRequest{ObjectIDs: []string{"obj-1"}, StorageID: "", Presigned: true})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	p := store.allocateCalls[0]
	if p.StorageID != testStorageID || !p.Requested {
		t.Errorf("AllocateParams StorageID=%q Requested=%v, want %q and true", p.StorageID, p.Requested, testStorageID)
	}
}
