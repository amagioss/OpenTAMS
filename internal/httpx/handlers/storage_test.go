package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/amagioss/opentams/internal/apperror"
	"github.com/amagioss/opentams/internal/httpx/handlers"
	"github.com/amagioss/opentams/internal/service/storage"
)

type fakeStorageService struct {
	allocateStorage func(context.Context, uuid.UUID, storage.AllocateRequest) (storage.AllocateResult, error)
}

func (f *fakeStorageService) AllocateStorage(ctx context.Context, flowID uuid.UUID, req storage.AllocateRequest) (storage.AllocateResult, error) {
	return f.allocateStorage(ctx, flowID, req)
}

// TC-GC-014: The handler renders the allocation errors as problem details.
func TestPostFlowStorage_allocationError_rendersProblemDetailsAndLogsWarn(t *testing.T) {
	svc := &fakeStorageService{
		allocateStorage: func(_ context.Context, _ uuid.UUID, _ storage.AllocateRequest) (storage.AllocateResult, error) {
			return storage.AllocateResult{}, apperror.New(apperror.ErrObjectWrongFlow, `object_id "x1" is allocated to a different flow`)
		},
	}
	core, logs := observer.New(zap.DebugLevel)
	h := handlers.New(zap.New(core), testConfig(), nil, nil, nil, svc, nil, nil, nil)
	router := newErrorMiddlewareRouter(h)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tams/v1/flows/"+uuid.New().String()+"/storage",
		strings.NewReader(`{"object_ids":["x1"]}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code, "body=%s", rec.Body.String())
	assert.Equal(t, "application/problem+json", rec.Header().Get("Content-Type"))
	var body struct {
		Type  string `json:"type"`
		Title string `json:"title"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), "body=%s", rec.Body.String())
	assert.Equal(t, "https://github.com/amagioss/opentams/problems/object-wrong-flow", body.Type)
	assert.Equal(t, "Object Allocated to Another Flow", body.Title)

	assert.Zero(t, logs.FilterLevelExact(zapcore.ErrorLevel).Len(), "unexpected ERROR log: %v", logs.All())
	assert.Equal(t, 1, logs.FilterLevelExact(zapcore.WarnLevel).Len(), "want one WARN log: %v", logs.All())
}

const testBackendID = "a6259891-1a49-5ba3-9e0e-4cd9557924ba"

func postStorage(t *testing.T, svc *fakeStorageService, body string) (*httptest.ResponseRecorder, *observer.ObservedLogs) {
	t.Helper()
	core, logs := observer.New(zap.DebugLevel)
	h := handlers.New(zap.New(core), testConfig(), nil, nil, nil, svc, nil, nil, nil)
	router := newErrorMiddlewareRouter(h)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tams/v1/flows/"+uuid.New().String()+"/storage", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	return rec, logs
}

func allocatingService(got *storage.AllocateRequest) *fakeStorageService {
	return &fakeStorageService{
		allocateStorage: func(_ context.Context, _ uuid.UUID, req storage.AllocateRequest) (storage.AllocateResult, error) {
			*got = req
			return storage.AllocateResult{
				StorageID: testBackendID,
				Objects: []storage.MediaObject{{
					ObjectID: "obj-1", PutURL: "https://bucket.example.com/obj-1", ContentType: "video/h264", Presigned: req.Presigned,
				}},
			}, nil
		},
	}
}

func firstMediaObject(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusCreated, rec.Code, "body=%s", rec.Body.String())
	var body struct {
		MediaObjects []map[string]any `json:"media_objects"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.MediaObjects, 1)
	return body.MediaObjects[0]
}

// TC-SB-055: POST /flows/{flowId}/storage mapping
func TestPostFlowStorage_presignedAbsent_requestsSignedURLsAndReportsPresignedTrue(t *testing.T) {
	var got storage.AllocateRequest

	rec, _ := postStorage(t, allocatingService(&got), `{"limit": 1}`)

	item := firstMediaObject(t, rec)
	assert.True(t, got.Presigned)
	assert.Empty(t, got.StorageID)
	assert.Equal(t, true, item["presigned"])
}

// TC-SB-055: POST /flows/{flowId}/storage mapping
func TestPostFlowStorage_presignedFalse_omitsPresignedKey(t *testing.T) {
	var got storage.AllocateRequest

	rec, _ := postStorage(t, allocatingService(&got), `{"limit": 1, "presigned": false}`)

	item := firstMediaObject(t, rec)
	assert.False(t, got.Presigned)
	assert.NotContains(t, item, "presigned")
	assert.Contains(t, item, "put_url")
}

// TC-SB-055: POST /flows/{flowId}/storage mapping
func TestPostFlowStorage_storageID_isPassedToService(t *testing.T) {
	var got storage.AllocateRequest

	rec, _ := postStorage(t, allocatingService(&got), `{"limit": 1, "storage_id": "0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77"}`)

	firstMediaObject(t, rec)
	assert.Equal(t, "0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77", got.StorageID)
}

// TC-SB-055: POST /flows/{flowId}/storage mapping
func TestPostFlowStorage_unknownStorageID_returns400UnknownStorageIDProblem(t *testing.T) {
	svc := &fakeStorageService{
		allocateStorage: func(_ context.Context, _ uuid.UUID, _ storage.AllocateRequest) (storage.AllocateResult, error) {
			return storage.AllocateResult{}, apperror.New(apperror.ErrUnknownStorageID, "storage_id is not a Storage Backend of this service.")
		},
	}

	rec, _ := postStorage(t, svc, `{"limit": 1, "storage_id": "0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77"}`)

	require.Equal(t, http.StatusBadRequest, rec.Code, "body=%s", rec.Body.String())
	var body struct {
		Type string `json:"type"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "https://github.com/amagioss/opentams/problems/unknown-storage-id", body.Type)
}

// TC-SB-057: allocation log line
func TestPostFlowStorage_success_logsCountStorageIDAndPresigned(t *testing.T) {
	for _, tc := range []struct {
		body      string
		presigned bool
	}{
		{`{"limit": 1}`, true},
		{`{"limit": 1, "presigned": false}`, false},
	} {
		var got storage.AllocateRequest

		_, logs := postStorage(t, allocatingService(&got), tc.body)

		lines := logs.FilterMessage("storage allocated").All()
		require.Len(t, lines, 1, tc.body)
		fields := lines[0].ContextMap()
		assert.EqualValues(t, 1, fields["count"], tc.body)
		assert.Equal(t, testBackendID, fields["storage_id"], tc.body)
		assert.Equal(t, tc.presigned, fields["presigned"], tc.body)
	}
}

// TC-SB-076: object-wrong-storage response
func TestPostFlowStorage_wrongStorage_returns400ProblemAndLogsWarn(t *testing.T) {
	svc := &fakeStorageService{
		allocateStorage: func(_ context.Context, _ uuid.UUID, _ storage.AllocateRequest) (storage.AllocateResult, error) {
			return storage.AllocateResult{}, apperror.New(apperror.ErrObjectWrongStorage,
				`object_id "obj-1" is allocated to a different storage backend; use a new object_id`)
		},
	}

	rec, logs := postStorage(t, svc, `{"object_ids": ["obj-1"]}`)

	require.Equal(t, http.StatusBadRequest, rec.Code, "body=%s", rec.Body.String())
	assert.Equal(t, "application/problem+json", rec.Header().Get("Content-Type"))
	var body struct {
		Type  string `json:"type"`
		Title string `json:"title"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "https://github.com/amagioss/opentams/problems/object-wrong-storage", body.Type)
	assert.Equal(t, "Object Allocated to Another Storage Backend", body.Title)
	assert.Equal(t, 1, logs.FilterMessage("AllocateStorage rejected").FilterLevelExact(zapcore.WarnLevel).Len())
	assert.Zero(t, logs.FilterLevelExact(zapcore.ErrorLevel).Len())
}
