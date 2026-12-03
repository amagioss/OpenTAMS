package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/amagioss/opentams/internal/config"
	"github.com/amagioss/opentams/internal/objectstore"
)

const (
	sdkEndpointHost = "sdk-endpoint.invalid"
	sdkEndpointURL  = "http://" + sdkEndpointHost + ":9000"
	sdkEndpointWarn = "object store endpoint set by AWS SDK settings: storage_id and tags assume AWS S3. Set OBJECT_STORE_ENDPOINT if the store is not AWS S3"
	sdkEndpointHint = "AWS_ENDPOINT_URL, AWS_ENDPOINT_URL_S3, endpoint_url in the AWS config file"
)

// isolateAWSEnv removes each SDK endpoint and profile setting. The SDK
// tests whether a variable is present, so the variables are unset, not
// set to "".
func isolateAWSEnv(t *testing.T) {
	t.Helper()
	empty := filepath.Join(t.TempDir(), "empty")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	t.Setenv("AWS_CONFIG_FILE", empty)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", empty)
	for _, name := range []string{
		"AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_S3", "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS",
		"AWS_USE_FIPS_ENDPOINT", "AWS_USE_DUALSTACK_ENDPOINT",
		"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_CA_BUNDLE",
	} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
}

// loadStorageConfig loads the configuration of TC-SB-083 and TC-SB-084.
func loadStorageConfig(t *testing.T, endpoint string) *config.Config {
	t.Helper()
	setValidConfigEnv(t)
	t.Setenv("OBJECT_STORE_BUCKET", "media-prod")
	t.Setenv("OBJECT_STORE_REGION", "eu-west-1")
	t.Setenv("STORAGE_BACKEND_PROVIDER", "minio")
	t.Setenv("OBJECT_STORE_ENDPOINT", endpoint)
	t.Setenv("OBJECT_STORE_ACCESS_KEY_ID", "AKIDEXAMPLE")
	t.Setenv("OBJECT_STORE_SECRET_ACCESS_KEY", "secret")
	t.Setenv("OPENTAMS_OBJECT_STORE_ID", "")
	cfg, err := config.Load()
	require.NoError(t, err)
	return cfg
}

func openBackendsObserved(t *testing.T, cfg *config.Config) (*objectstore.S3Store, *observer.ObservedLogs) {
	t.Helper()
	obj, err := objectstore.NewS3Store(cfg)
	require.NoError(t, err)
	core, logs := observer.New(zap.DebugLevel)
	_, err = openBackends(cfg, obj, zap.New(core))
	require.NoError(t, err)
	return obj, logs
}

func assertNoFieldContains(t *testing.T, logs *observer.ObservedLogs, needle string) {
	t.Helper()
	entries := logs.All()
	for i := range entries {
		assert.NotContains(t, entries[i].Message, needle)
		for key, value := range entries[i].ContextMap() {
			assert.NotContains(t, fmt.Sprint(value), needle, "field %q of %q", key, entries[i].Message)
		}
	}
}

func assertStartupLine(t *testing.T, logs *observer.ObservedLogs, wantID string) {
	t.Helper()
	lines := logs.FilterMessage("storage backend").All()
	require.Len(t, lines, 1)
	assert.Equal(t, zapcore.InfoLevel, lines[0].Level)
	assert.Equal(t, map[string]any{
		"storage_id": wantID,
		"id_source":  "derived",
		"label":      "minio.eu-west-1:s3:opentams",
		"default":    true,
	}, lines[0].ContextMap())
}

// TC-SB-083: an SDK endpoint setting gives one WARN
func TestOpenBackends_SDKEndpointSettingGivesOneWarnWithoutTheEndpoint(t *testing.T) {
	for _, variable := range []string{"AWS_ENDPOINT_URL_S3", "AWS_ENDPOINT_URL"} {
		t.Run(variable, func(t *testing.T) {
			isolateAWSEnv(t)
			t.Setenv(variable, sdkEndpointURL)
			cfg := loadStorageConfig(t, "")

			obj, logs := openBackendsObserved(t, cfg)

			assert.True(t, obj.EndpointFromSDK())
			warns := logs.FilterLevelExact(zapcore.WarnLevel).All()
			require.Len(t, warns, 1)
			assert.Equal(t, sdkEndpointWarn, warns[0].Message)
			assert.Equal(t, map[string]any{"check": sdkEndpointHint}, warns[0].ContextMap())
			assertNoFieldContains(t, logs, sdkEndpointHost)
			assertStartupLine(t, logs, "524d8b42-4ffc-520a-b4b7-ba3a1910dbea")
		})
	}
}

// TC-SB-084: no WARN when OBJECT_STORE_ENDPOINT is set
func TestOpenBackends_NoWarnWhenObjectStoreEndpointIsSet(t *testing.T) {
	isolateAWSEnv(t)
	t.Setenv("AWS_ENDPOINT_URL_S3", sdkEndpointURL)
	cfg := loadStorageConfig(t, "http://minio:9000")

	obj, logs := openBackendsObserved(t, cfg)

	assert.False(t, obj.EndpointFromSDK())
	assert.Zero(t, logs.FilterLevelExact(zapcore.WarnLevel).Len())
	assertNoFieldContains(t, logs, sdkEndpointHost)
	assertStartupLine(t, logs, "a6259891-1a49-5ba3-9e0e-4cd9557924ba")
}
