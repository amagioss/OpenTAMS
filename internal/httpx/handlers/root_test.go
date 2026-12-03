package handlers_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/amagioss/opentams/gen/api"
	"github.com/amagioss/opentams/internal/config"
	"github.com/amagioss/opentams/internal/httpx/handlers"
	"github.com/amagioss/opentams/internal/storagebackend"
)

func testConfig() *config.Config {
	return &config.Config{
		ObjectStoreRegion:        "us-east-1",
		ObjectStoreEndpoint:      "https://s3.amazonaws.com",
		ObjectStorePresignExpiry: time.Hour,
		StorageBackendProvider:   "aws",
		StorageBackendProduct:    "s3",
	}
}

func newHandler(cfg *config.Config) *handlers.Handler {
	return handlers.New(nil, cfg, nil, nil, nil, nil, nil, nil, nil)
}

func TestGetRoot_returnsEndpointList(t *testing.T) {
	h := newHandler(testConfig())
	resp, err := h.GetRoot(context.Background(), api.GetRootRequestObject{})
	require.NoError(t, err)
	body, ok := resp.(api.GetRoot200JSONResponse)
	require.True(t, ok)
	assert.ElementsMatch(t,
		[]string{"service", "flows", "sources", "flow-delete-requests"},
		[]string(body),
	)
}

func TestHeadRoot_returns200(t *testing.T) {
	h := newHandler(testConfig())
	resp, err := h.HeadRoot(context.Background(), api.HeadRootRequestObject{})
	require.NoError(t, err)
	_, ok := resp.(api.HeadRoot200Response)
	assert.True(t, ok)
}

func TestGetService_returnsRequiredFields(t *testing.T) {
	h := newHandler(testConfig())
	resp, err := h.GetService(context.Background(), api.GetServiceRequestObject{})
	require.NoError(t, err)
	body, ok := resp.(api.GetService200JSONResponse)
	require.True(t, ok)
	svc := api.Service(body)
	assert.Equal(t, "8.0", svc.ApiVersion)
	assert.Equal(t, "urn:x-tams:service:tams", svc.Type)
	assert.Equal(t, "3600:0", svc.MinObjectTimeout)
}

func TestHeadService_returns200(t *testing.T) {
	h := newHandler(testConfig())
	resp, err := h.HeadService(context.Background(), api.HeadServiceRequestObject{})
	require.NoError(t, err)
	_, ok := resp.(api.HeadService200Response)
	assert.True(t, ok)
}

func storageBackendsJSON(t *testing.T, h *handlers.Handler) string {
	t.Helper()
	resp, err := h.GetStorageBackends(context.Background(), api.GetStorageBackendsRequestObject{})
	require.NoError(t, err)
	body, ok := resp.(api.GetStorageBackends200JSONResponse)
	require.True(t, ok, "expected 200, got %T", resp)
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	return string(raw)
}

// TC-SB-040: /service/storage-backends body
func TestGetStorageBackends_ListsDefaultBackendWithIDLabelMetadataAndTags(t *testing.T) {
	h := handlers.New(nil, testConfig(), nil, nil, nil, nil, nil, nil, testRegistry(newFakeURLs()))

	assert.JSONEq(t, `[{
		"id": "a6259891-1a49-5ba3-9e0e-4cd9557924ba",
		"default_storage": true,
		"label": "minio.eu-west-1:s3:opentams",
		"provider": "minio",
		"region": "eu-west-1",
		"store_product": "s3",
		"store_type": "http_object_store",
		"tags": {
			"_opentams_store_name": "media-prod",
			"_opentams_endpoint_url": "http://minio:9000"
		}
	}]`, storageBackendsJSON(t, h))
}

// TC-SB-041: no endpoint tag for AWS
func TestGetStorageBackends_NoEndpointGivesOnlyStoreNameTag(t *testing.T) {
	reg, err := storagebackend.FromConfig(backendConfig(""), newFakeURLs())
	require.NoError(t, err)
	h := handlers.New(nil, testConfig(), nil, nil, nil, nil, nil, nil, reg)

	var items []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(storageBackendsJSON(t, h)), &items))
	require.Len(t, items, 1)
	assert.JSONEq(t, `"524d8b42-4ffc-520a-b4b7-ba3a1910dbea"`, string(items[0]["id"]))
	assert.JSONEq(t, `{"_opentams_store_name": "media-prod"}`, string(items[0]["tags"]))
}

// TC-SB-042: default_storage only on the default
func TestGetStorageBackends_DefaultStorageOnlyOnDefaultAndSortedByID(t *testing.T) {
	def := &storagebackend.Backend{
		ID: "b0711402-46af-5066-b0a2-f0188b609931", Label: "def", Provider: "minio",
		StoreProduct: "s3", StoreType: storagebackend.StoreTypeHTTPObjectStore, URLs: newFakeURLs(),
	}
	other := &storagebackend.Backend{
		ID: "79927663-50ca-5497-8e96-510749db2138", Label: "other", Provider: "minio",
		StoreProduct: "s3", StoreType: storagebackend.StoreTypeHTTPObjectStore, URLs: newFakeURLs(),
	}
	reg, err := storagebackend.NewRegistry(def, other)
	require.NoError(t, err)
	h := handlers.New(nil, testConfig(), nil, nil, nil, nil, nil, nil, reg)

	var items []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(storageBackendsJSON(t, h)), &items))
	require.Len(t, items, 2)
	assert.JSONEq(t, `"79927663-50ca-5497-8e96-510749db2138"`, string(items[0]["id"]))
	assert.NotContains(t, items[0], "default_storage")
	assert.JSONEq(t, `"b0711402-46af-5066-b0a2-f0188b609931"`, string(items[1]["id"]))
	assert.JSONEq(t, `true`, string(items[1]["default_storage"]))
}

// Business logic model 7.1 (Rule A): a nil registry gives an empty list.
func TestGetStorageBackends_NilRegistryGivesEmptyList(t *testing.T) {
	assert.JSONEq(t, `[]`, storageBackendsJSON(t, newHandler(testConfig())))
}

func TestHeadStorageBackends_returns200(t *testing.T) {
	h := newHandler(testConfig())
	resp, err := h.HeadStorageBackends(context.Background(), api.HeadStorageBackendsRequestObject{})
	require.NoError(t, err)
	_, ok := resp.(api.HeadStorageBackends200Response)
	assert.True(t, ok)
}

// BR-TR-14: min_object_timeout is a TAMS timestamp built by
// timerange.TimestampFromDuration, so a negative duration keeps a
// non-negative nanoseconds field.
func TestGetService_minObjectTimeoutIsTimestamp(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{90 * time.Second, "90:0"},
		{1500 * time.Millisecond, "1:500000000"},
		{-1500 * time.Millisecond, "-1:500000000"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			cfg := testConfig()
			cfg.ObjectStorePresignExpiry = tc.d
			resp, err := newHandler(cfg).GetService(context.Background(), api.GetServiceRequestObject{})
			require.NoError(t, err)
			body, ok := resp.(api.GetService200JSONResponse)
			require.True(t, ok)
			assert.Equal(t, tc.want, body.MinObjectTimeout)
		})
	}
}

// TC-GC-012: GET /service gives min_presigned_url_timeout.
func TestGetService_minPresignedURLTimeoutEqualsMinObjectTimeout(t *testing.T) {
	cfg := testConfig()
	cfg.ObjectStorePresignExpiry = time.Hour
	resp, err := newHandler(cfg).GetService(context.Background(), api.GetServiceRequestObject{})
	require.NoError(t, err)
	body, ok := resp.(api.GetService200JSONResponse)
	require.True(t, ok)
	assert.Equal(t, "3600:0", body.MinObjectTimeout)
	require.NotNil(t, body.MinPresignedUrlTimeout, "min_presigned_url_timeout is not set")
	assert.Equal(t, "3600:0", *body.MinPresignedUrlTimeout)
}
