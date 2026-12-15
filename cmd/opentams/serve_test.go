package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/amagioss/opentams/internal/auth"
	"github.com/amagioss/opentams/internal/config"
)

// TC-CMD-AUTH-01: external-only auth (internal issuer unset) must build
// successfully — internal auth is optional per the config contract
// (both-or-neither; neither is valid).
func TestBuildAuth_ExternalOnly(t *testing.T) {
	cfg := &config.Config{
		AppEnv:                "production",
		AuthExternalIssuerURL: "https://issuer.example.com/",
		AuthExternalAudience:  "opentams",
		AuthJWKSTTL:           15 * time.Minute,
	}

	p, err := buildAuth(cfg)

	require.NoError(t, err)
	// Production env builds the JWT-backed provider, not the dev provider.
	assert.IsType(t, &auth.JWTProvider{}, p)
}

// TC-CMD-AUTH-03: development uses the permissive dev provider.
func TestBuildAuth_Development(t *testing.T) {
	cfg := &config.Config{AppEnv: "development"}

	p, err := buildAuth(cfg)

	require.NoError(t, err)
	assert.IsType(t, &auth.DevProvider{}, p)
}

// TC-MIA-032: the load log line names each issuer and never logs subjects or audiences.
func Test_TC_MIA_032_LoadLogLine(t *testing.T) {
	t.Run("two issuers", func(t *testing.T) {
		core, logs := observer.New(zap.DebugLevel)
		cfg := &config.Config{
			AuthIssuersFile: "/etc/x.yaml",
			AuthInternalIssuers: []config.InternalIssuer{
				{Name: "cluster-a", IssuerURL: "https://a.example.com", Audience: "aud-a-secret", AllowedSubjects: []string{"subject-a-secret"}},
				{Name: "m2m", IssuerURL: "https://b.example.com", Audience: "aud-b-secret", AllowedSubjects: []string{"subject-b-secret"}},
			},
		}

		logInternalIssuers(zap.New(core), cfg)

		entries := logs.All()
		require.Len(t, entries, 1)
		assert.Equal(t, zap.InfoLevel, entries[0].Level)
		assert.Equal(t, "internal issuers loaded", entries[0].Message)
		fields := entries[0].ContextMap()
		assert.Equal(t, "/etc/x.yaml", fields["path"])
		assert.EqualValues(t, 2, fields["count"])
		raw, err := json.Marshal(fields["issuers"])
		require.NoError(t, err)
		assert.JSONEq(t, `[{"name":"cluster-a","issuerURL":"https://a.example.com"},{"name":"m2m","issuerURL":"https://b.example.com"}]`, string(raw))
		all, err := json.Marshal(fields)
		require.NoError(t, err)
		assert.NotContains(t, string(all), "secret")
	})
	t.Run("none", func(t *testing.T) {
		core, logs := observer.New(zap.DebugLevel)

		logInternalIssuers(zap.New(core), &config.Config{})

		entries := logs.All()
		require.Len(t, entries, 1)
		assert.Equal(t, zap.InfoLevel, entries[0].Level)
		assert.Equal(t, "internal issuers: none configured", entries[0].Message)
		assert.Empty(t, entries[0].ContextMap())
	})
}
