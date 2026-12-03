package storagebackend_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/amagioss/opentams/internal/config"
	"github.com/amagioss/opentams/internal/storagebackend"
)

const (
	minioEndpoint = "http://minio:9000"
	bucket        = "media-prod"
	overrideID    = "0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77"
)

type fakeURLs struct{}

func (fakeURLs) ObjectURL(objectID string) string { return "http://minio:9000/" + objectID }

func (fakeURLs) PresignGetURL(context.Context, string) (string, error) { return "", nil }

func (fakeURLs) PresignPutURL(context.Context, string, string) (string, error) { return "", nil }

func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DB_HOST", "db.example.com")
	t.Setenv("DB_NAME", "opentams")
	t.Setenv("DB_USER", "opentams")
	t.Setenv("DB_PASSWORD", "s3cr3t")
	t.Setenv("OBJECT_STORE_BUCKET", bucket)
	t.Setenv("OBJECT_STORE_REGION", "eu-west-1")
	t.Setenv("STORAGE_BACKEND_PROVIDER", "minio")
	t.Setenv("AUTH_EXTERNAL_ISSUER_URL", "https://external.issuer.example.com")
	t.Setenv("AUTH_EXTERNAL_AUDIENCE", "external-audience")
	t.Setenv("AUTH_INTERNAL_ISSUER_URL", "https://internal.issuer.example.com")
	t.Setenv("AUTH_INTERNAL_AUDIENCE", "internal-audience")
	t.Setenv("AUTH_INTERNAL_ALLOWED_SUBJECTS", "system:serviceaccount:opentams:loader")
	t.Setenv("OPENTAMS_OBJECT_STORE_ID", "")
}

func loadConfig(t *testing.T, endpoint, bucketName string) *config.Config {
	t.Helper()
	setRequiredEnv(t)
	t.Setenv("OBJECT_STORE_ENDPOINT", endpoint)
	t.Setenv("OBJECT_STORE_BUCKET", bucketName)
	cfg, err := config.Load()
	require.NoError(t, err)
	return cfg
}

func effectiveIDFromEnv(t *testing.T, endpoint, bucketName string) string {
	t.Helper()
	cfg := loadConfig(t, endpoint, bucketName)
	id, _ := storagebackend.EffectiveID(cfg.ObjectStoreID, cfg.ObjectStoreEndpoint, cfg.ObjectStoreBucket)
	return id
}

// TC-SB-002: derived ID values
func TestEffectiveID_DerivesUUIDv5FromEndpointAndBucket(t *testing.T) {
	id, source := storagebackend.EffectiveID("", minioEndpoint, bucket)
	assert.Equal(t, "a6259891-1a49-5ba3-9e0e-4cd9557924ba", id)
	assert.Equal(t, storagebackend.IDSourceDerived, source)

	noEndpoint, _ := storagebackend.EffectiveID("", "", bucket)
	assert.Equal(t, "524d8b42-4ffc-520a-b4b7-ba3a1910dbea", noEndpoint)

	again, _ := storagebackend.EffectiveID("", minioEndpoint, bucket)
	assert.Equal(t, id, again)
}

// TC-SB-003: equivalent and different inputs
func TestEffectiveID_EquivalentEndpointsGiveSameIDAndDifferentInputsDiffer(t *testing.T) {
	assert.Equal(t, "a6259891-1a49-5ba3-9e0e-4cd9557924ba", effectiveIDFromEnv(t, "HTTP://MINIO:9000/", bucket))
	assert.Equal(t, "a6259891-1a49-5ba3-9e0e-4cd9557924ba", effectiveIDFromEnv(t, "http://minio:9000", bucket))

	assert.Equal(t, "79927663-50ca-5497-8e96-510749db2138", effectiveIDFromEnv(t, "https://minio:443", bucket))
	assert.Equal(t, "79927663-50ca-5497-8e96-510749db2138", effectiveIDFromEnv(t, "https://minio", bucket))

	assert.Equal(t, "b0711402-46af-5066-b0a2-f0188b609931", effectiveIDFromEnv(t, minioEndpoint, "media-other"))
	assert.NotEqual(t,
		effectiveIDFromEnv(t, minioEndpoint, bucket),
		effectiveIDFromEnv(t, "http://other:9000", bucket),
	)
}

// TC-SB-004: metadata is not an input
func TestFromConfig_MetadataDoesNotChangeID(t *testing.T) {
	first := loadConfig(t, minioEndpoint, bucket)
	second := loadConfig(t, minioEndpoint, bucket)
	second.StorageBackendProvider = "aws"
	second.ObjectStoreRegion = "us-east-1"
	second.StorageBackendProduct = "other"

	regFirst, err := storagebackend.FromConfig(first, fakeURLs{})
	require.NoError(t, err)
	regSecond, err := storagebackend.FromConfig(second, fakeURLs{})
	require.NoError(t, err)

	assert.Equal(t, regFirst.Default().ID, regSecond.Default().ID)
	assert.NotEqual(t, regFirst.Default().Label, regSecond.Default().Label)
}

// TC-SB-020: override
func TestEffectiveID_OverrideWinsOverDerivation(t *testing.T) {
	id, source := storagebackend.EffectiveID(overrideID, minioEndpoint, bucket)

	assert.Equal(t, overrideID, id)
	assert.Equal(t, storagebackend.IDSourceOverride, source)
}

// TC-SB-021: FromConfig
func TestFromConfig_BuildsSingleDefaultBackend(t *testing.T) {
	cfg := loadConfig(t, minioEndpoint, bucket)
	cfg.ObjectStoreRegion = "eu-west-1"
	cfg.StorageBackendProvider = "minio"
	cfg.StorageBackendProduct = "s3"

	reg, err := storagebackend.FromConfig(cfg, fakeURLs{})

	require.NoError(t, err)
	require.Len(t, reg.All(), 1)
	def := reg.Default()
	assert.Same(t, def, reg.All()[0])
	assert.Equal(t, "minio.eu-west-1:s3:opentams", def.Label)
	assert.Equal(t, "http_object_store", def.StoreType)
	assert.Equal(t, map[string]string{
		"_opentams_store_name":   "media-prod",
		"_opentams_endpoint_url": "http://minio:9000",
	}, def.Tags)

	noEndpoint, err := storagebackend.FromConfig(loadConfig(t, "", bucket), fakeURLs{})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"_opentams_store_name": "media-prod"}, noEndpoint.Default().Tags)
}

// TC-SB-022: NewRegistry errors
func TestNewRegistry_RejectsInvalidBackends(t *testing.T) {
	valid := &storagebackend.Backend{ID: "a", URLs: fakeURLs{}}

	_, err := storagebackend.NewRegistry(nil)
	assert.Error(t, err, "nil default")

	_, err = storagebackend.NewRegistry(&storagebackend.Backend{URLs: fakeURLs{}})
	assert.Error(t, err, "empty ID")

	_, err = storagebackend.NewRegistry(&storagebackend.Backend{ID: "a"})
	assert.Error(t, err, "nil URLs")

	_, err = storagebackend.NewRegistry(valid, &storagebackend.Backend{ID: "b"})
	assert.Error(t, err, "other with nil URLs")

	_, err = storagebackend.NewRegistry(valid, &storagebackend.Backend{ID: "a", URLs: fakeURLs{}})
	assert.Error(t, err, "duplicate ID")

	_, err = storagebackend.NewRegistry(valid, nil)
	assert.Error(t, err, "nil other")
}

// TC-SB-023: registry lookups
func TestRegistry_LookupAllAndIsDefault(t *testing.T) {
	def := &storagebackend.Backend{ID: "m", URLs: fakeURLs{}}
	low := &storagebackend.Backend{ID: "b", URLs: fakeURLs{}}
	high := &storagebackend.Backend{ID: "z", URLs: fakeURLs{}}

	reg, err := storagebackend.NewRegistry(def, high, low)
	require.NoError(t, err)

	found, ok := reg.Lookup("m")
	assert.True(t, ok)
	assert.Same(t, def, found)
	_, ok = reg.Lookup("unknown")
	assert.False(t, ok)
	assert.Equal(t, []*storagebackend.Backend{low, def, high}, reg.All())
	assert.True(t, reg.IsDefault("m"))
	assert.False(t, reg.IsDefault("b"))
	assert.Same(t, def, reg.Default())
}
