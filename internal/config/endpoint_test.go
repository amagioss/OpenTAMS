package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/amagioss/opentams/internal/config"
)

const (
	endpointErrorText = "OBJECT_STORE_ENDPOINT: must be an absolute http or https URL"
	overrideErrorText = "OPENTAMS_OBJECT_STORE_ID: must be a lowercase UUID of version 1 to 5"
	validOverrideID   = "0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77"
)

func loadWithEnv(t *testing.T, env, value string) (*config.Config, error) {
	t.Helper()
	setRequiredEnv(t)
	t.Setenv(env, value)
	return config.Load()
}

// TC-SB-001: no override gives no ID in the configuration
func TestLoad_NoObjectStoreIDOverrideLeavesIDEmpty(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("OPENTAMS_OBJECT_STORE_ID", "")

	cfg, err := config.Load()

	require.NoError(t, err)
	assert.Equal(t, "", cfg.ObjectStoreID)
}

// TC-SB-005: a valid override
func TestLoad_AcceptsValidObjectStoreIDOverride(t *testing.T) {
	cfg, err := loadWithEnv(t, "OPENTAMS_OBJECT_STORE_ID", validOverrideID)

	require.NoError(t, err)
	assert.Equal(t, validOverrideID, cfg.ObjectStoreID)
}

// TC-SB-006: an override that is not valid
func TestLoad_RejectsObjectStoreIDThatIsNotATAMSUUID(t *testing.T) {
	for _, value := range []string{
		"default",
		"store-b",
		"minio-prod",
		"0B6E6C62-8F3A-4C1E-9D2B-6A1F0E3C5D77",
		"01890a5d-ac96-774b-bcce-b302099a8057",
		"{0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77}",
		"0b6e6c628f3a4c1e9d2b6a1f0e3c5d77",
	} {
		t.Run(value, func(t *testing.T) {
			_, err := loadWithEnv(t, "OPENTAMS_OBJECT_STORE_ID", value)

			require.Error(t, err)
			assert.Contains(t, err.Error(), overrideErrorText)
			assert.Contains(t, err.Error(), value)
		})
	}
}

// TC-SB-010 to TC-SB-016: an endpoint that is not valid
func TestLoad_RejectsEndpointThatIsNotABareHTTPOrigin(t *testing.T) {
	cases := []struct {
		id, name, value string
	}{
		{"TC-SB-010", "path", "http://minio:9000/s3"},
		{"TC-SB-011", "query", "http://minio:9000?a=b"},
		{"TC-SB-012", "fragment", "http://minio:9000#x"},
		{"TC-SB-013", "user information", "https://AKIA123:s3cr3t@minio:9000"},
		{"TC-SB-014", "no scheme", "minio:9000"},
		{"TC-SB-015", "scheme ftp", "ftp://minio:9000"},
		{"TC-SB-016", "no host", "http://"},
		{"TC-SB-016", "no host with http port", "http://:9000"},
		{"TC-SB-016", "no host with https port", "https://:443"},
		{"TC-SB-016", "empty IPv6 literal", "http://[]:9000"},
		{"TC-SB-017", "empty query marker", "http://minio:9000?"},
		{"BR-SB-71", "unparsable", "http://minio:90 00"},
	}
	for _, tc := range cases {
		t.Run(tc.id+" "+tc.name, func(t *testing.T) {
			_, err := loadWithEnv(t, "OBJECT_STORE_ENDPOINT", tc.value)

			require.Error(t, err)
			assert.Contains(t, err.Error(), endpointErrorText)
			assert.NotContains(t, err.Error(), tc.value)
			assert.NotContains(t, err.Error(), "s3cr3t")
		})
	}
}

// TC-SB-017: endpoint normalisation
func TestLoad_NormalisesEndpoint(t *testing.T) {
	cases := map[string]string{
		"http://minio:9000":              "http://minio:9000",
		"http://minio:9000/":             "http://minio:9000",
		"HTTPS://Storage.GoogleAPIs.com": "https://storage.googleapis.com",
		"https://minio:443":              "https://minio",
		"http://minio:80/":               "http://minio",
		"http://[::1]:9000":              "http://[::1]:9000",
		"https://minio:80":               "https://minio:80",
		"http://minio:443":               "http://minio:443",
	}
	for input, want := range cases {
		t.Run(input, func(t *testing.T) {
			cfg, err := loadWithEnv(t, "OBJECT_STORE_ENDPOINT", input)

			require.NoError(t, err)
			assert.Equal(t, want, cfg.ObjectStoreEndpoint)
		})
	}
}
