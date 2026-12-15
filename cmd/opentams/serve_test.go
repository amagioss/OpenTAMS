package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/amagioss/opentams/internal/auth"
	"github.com/amagioss/opentams/internal/config"
	"github.com/amagioss/opentams/pkg/jwtauth/jwtauthtest"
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

	p, err := buildAuth(cfg, zap.NewNop(), prometheus.NewRegistry())

	require.NoError(t, err)
	// Production env builds the JWT-backed provider, not the dev provider.
	assert.IsType(t, &auth.JWTProvider{}, p)
}

// TC-MIA-030: development uses the dev provider.
func Test_TC_MIA_030_DevelopmentUsesDevProvider(t *testing.T) {
	cfg := &config.Config{
		AppEnv: "development",
		AuthInternalIssuers: []config.InternalIssuer{
			{Name: "a", IssuerURL: "https://a.example.com", Audience: "x", AllowedSubjects: []string{"s"}},
			{Name: "b", IssuerURL: "https://b.example.com", Audience: "x", AllowedSubjects: []string{"s"}},
		},
	}

	p, err := buildAuth(cfg, zap.NewNop(), prometheus.NewRegistry())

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

// TC-CMD-AUTH-04: an external issuer and two internal issuers build the JWT provider.
func TestBuildAuth_ExternalAndTwoInternal(t *testing.T) {
	cfg := &config.Config{
		AppEnv:                "production",
		AuthExternalIssuerURL: "https://external.example.com",
		AuthExternalAudience:  "ext",
		AuthJWKSTTL:           15 * time.Minute,
		AuthInternalIssuers: []config.InternalIssuer{
			{Name: "cluster-a", IssuerURL: "https://a.example.com", Audience: "opentams", AllowedSubjects: []string{"svc-a"}},
			{Name: "cluster-b", IssuerURL: "https://b.example.com", Audience: "opentams", AllowedSubjects: []string{"svc-b", "svc-c"}},
		},
	}

	p, err := buildAuth(cfg, zap.NewNop(), prometheus.NewRegistry())

	require.NoError(t, err)
	assert.IsType(t, &auth.JWTProvider{}, p)
}

// TC-MIA-031: an internal issuer named external stops the start without network I/O.
func Test_TC_MIA_031_InternalIssuerNamedExternalStopsStart(t *testing.T) {
	extIDP := jwtauthtest.NewIdP(t)
	intIDP := jwtauthtest.NewIdP(t)
	cfg := &config.Config{
		AppEnv:                "production",
		AuthExternalIssuerURL: extIDP.IssuerURL(),
		AuthExternalAudience:  "ext",
		AuthJWKSTTL:           15 * time.Minute,
		AuthInternalIssuers: []config.InternalIssuer{
			{Name: "external", IssuerURL: intIDP.IssuerURL(), Audience: "opentams", AllowedSubjects: []string{"svc-a"}},
		},
	}

	_, err := buildAuth(cfg, zap.NewNop(), prometheus.NewRegistry())

	require.Error(t, err)
	assert.Equal(t, `build JWT validator: jwtauth: duplicate issuer name "external"`, err.Error())
	for _, idp := range []*jwtauthtest.IdP{extIDP, intIDP} {
		assert.Zero(t, idp.DiscoveryHits())
		assert.Zero(t, idp.JWKSHits())
	}
}
