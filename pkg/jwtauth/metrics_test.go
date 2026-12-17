package jwtauth

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"

	"github.com/amagioss/opentams/pkg/jwtauth/jwtauthtest"
)

// findMetric returns the series of family name with exactly these labels, or nil.
func findMetric(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) *dto.Metric {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
	series:
		for _, m := range f.GetMetric() {
			if len(m.GetLabel()) != len(labels) {
				continue
			}
			for _, lp := range m.GetLabel() {
				if labels[lp.GetName()] != lp.GetValue() {
					continue series
				}
			}
			return m
		}
	}
	return nil
}

func metricValue(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) float64 {
	t.Helper()
	m := findMetric(t, reg, name, labels)
	require.NotNil(t, m, "no series %s%v", name, labels)
	switch {
	case m.GetCounter() != nil:
		return m.GetCounter().GetValue()
	case m.GetGauge() != nil:
		return m.GetGauge().GetValue()
	}
	t.Fatalf("series %s is not a counter or gauge", name)
	return 0
}

func histogramOf(t *testing.T, reg *prometheus.Registry, name, issuer string) *dto.Histogram {
	t.Helper()
	m := findMetric(t, reg, name, map[string]string{"issuer": issuer})
	if m == nil {
		return nil
	}
	return m.GetHistogram()
}

// TC-MIA-100: fetch metrics
func Test_TC_MIA_100_FetchMetrics(t *testing.T) {
	client := &http.Client{}
	idpA := jwtauthtest.NewIDP(t, jwtauthtest.SharedClient(client))
	idpB := jwtauthtest.NewIDP(t, jwtauthtest.SharedClient(client))
	reg := prometheus.NewRegistry()
	clk := newTestClock()
	log, logs := newLogs()
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", idpA), issuerOf(t, "b", idpB)},
		WithHTTPClient(client), WithLogger(log), WithClockForTest(clk.Now), shortTimings(), WithMetrics(reg, "auth"))
	require.NoError(t, err)

	for _, iss := range []string{"a", "b"} {
		assert.InDelta(t, 0, metricValue(t, reg, "auth_jwks_last_success_timestamp_seconds", map[string]string{"issuer": iss}), 0)
		for _, res := range []string{"success", "error", "panic"} {
			assert.InDelta(t, 0, metricValue(t, reg, "auth_jwks_fetch_total", map[string]string{"issuer": iss, "result": res}), 0)
		}
	}
	n, err := testutil.GatherAndCount(reg, "auth_jwks_fetch_total")
	require.NoError(t, err)
	assert.Equal(t, 6, n)

	_, err = v.Validate(context.Background(), tokenOf(idpA, "k1"))
	require.NoError(t, err)
	waitFetches(t, logs, 1)
	assert.InDelta(t, 1, metricValue(t, reg, "auth_jwks_fetch_total", map[string]string{"issuer": "a", "result": "success"}), 0)
	h := histogramOf(t, reg, "auth_jwks_fetch_duration_seconds", "a")
	require.NotNil(t, h)
	assert.EqualValues(t, 1, h.GetSampleCount())
	assert.InDelta(t, float64(clk.Now().Unix()),
		metricValue(t, reg, "auth_jwks_last_success_timestamp_seconds", map[string]string{"issuer": "a"}), 0)

	idpB.FailJWKS(http.StatusInternalServerError)
	_, err = v.Validate(context.Background(), tokenOf(idpB, "k1"))
	requireCode(t, err, ErrKeysUnavailable)
	assert.InDelta(t, 1, metricValue(t, reg, "auth_jwks_fetch_total", map[string]string{"issuer": "b", "result": "error"}), 0)
	h = histogramOf(t, reg, "auth_jwks_fetch_duration_seconds", "b")
	require.NotNil(t, h)
	assert.EqualValues(t, 1, h.GetSampleCount())
	assert.InDelta(t, 0, metricValue(t, reg, "auth_jwks_last_success_timestamp_seconds", map[string]string{"issuer": "b"}), 0)

	bounds := make([]float64, 0, len(h.GetBucket()))
	for _, b := range h.GetBucket() {
		bounds = append(bounds, b.GetUpperBound())
	}
	assert.Equal(t, []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 15}, bounds)

	families, err := reg.Gather()
	require.NoError(t, err)
	help := map[string]string{}
	for _, f := range families {
		help[f.GetName()] = f.GetHelp()
	}
	assert.Equal(t, "JWKS fetches (discovery and key set), by issuer and result.", help["auth_jwks_fetch_total"])
	assert.Equal(t, "Time of one JWKS fetch (discovery and key set), by issuer.", help["auth_jwks_fetch_duration_seconds"])
	assert.Equal(t, "Unix time of the last successful JWKS fetch, by issuer. 0 before the first success.",
		help["auth_jwks_last_success_timestamp_seconds"])
}

// TC-MIA-101: the level of jwks keys updated
func Test_TC_MIA_101_KeysUpdatedLevel(t *testing.T) {
	e := newCacheEnv(t)
	e.warm(t)
	miss := e.idp.Sign("k1", claimsOf(e.idp, nil), map[string]any{"kid": "zz"})

	e.clk.Advance(31 * time.Second)
	_, err := e.validate(miss)
	requireCode(t, err, ErrUnknownKID)

	k2 := e.idp.AddKey("")
	e.clk.Advance(31 * time.Second)
	_, err = e.validate(tokenOf(e.idp, k2))
	require.NoError(t, err)

	lines := linesOf(e.logs, "jwks keys updated")
	require.Len(t, lines, 3)
	want := []struct {
		level zapcore.Level
		kids  []string
	}{
		{zapcore.InfoLevel, []string{"k1"}},
		{zapcore.DebugLevel, []string{"k1"}},
		{zapcore.InfoLevel, []string{"k1", "k2"}},
	}
	for i, w := range want {
		assert.Equal(t, w.level, lines[i].Level, "line %d", i)
		m := lines[i].ContextMap()
		assert.Equal(t, "a", m["issuer"])
		assert.Equal(t, e.idp.IssuerURL(), m["issuer_url"])
		assert.Equal(t, toAnySlice(w.kids), m["kids"], "line %d", i)
	}
}

func toAnySlice(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// TC-MIA-102: the fetch error in the log is cut at 1,024 bytes
func Test_TC_MIA_102_ErrorTruncated(t *testing.T) {
	t.Run("long error", func(t *testing.T) {
		e := newCacheEnv(t)
		e.idp.FailDiscovery(http.StatusInternalServerError, []byte(strings.Repeat("x", 5000)))
		_, err := e.validate(tokenOf(e.idp, "k1"))
		requireCode(t, err, ErrKeysUnavailable)
		lines := linesOf(e.logs, "jwks fetch failed")
		require.Len(t, lines, 1)
		m := lines[0].ContextMap()
		assert.Equal(t, "a", m["issuer"])
		assert.Equal(t, e.idp.IssuerURL(), m["issuer_url"])
		assert.Contains(t, m, "duration_ms")
		msg := errorField(t, lines[0])
		require.True(t, strings.HasSuffix(msg, "...(truncated)"), msg)
		assert.Len(t, strings.TrimSuffix(msg, "...(truncated)"), 1024)
	})
	t.Run("short error", func(t *testing.T) {
		e := newCacheEnv(t)
		e.idp.FailDiscovery(http.StatusNotFound, nil)
		_, err := e.validate(tokenOf(e.idp, "k1"))
		requireCode(t, err, ErrKeysUnavailable)
		lines := linesOf(e.logs, "jwks fetch failed")
		require.Len(t, lines, 1)
		assert.NotContains(t, errorField(t, lines[0]), "...(truncated)")
	})
}

// TC-MIA-103: the metric names without a subsystem
func Test_TC_MIA_103_MetricNamesWithoutSubsystem(t *testing.T) {
	reg := prometheus.NewRegistry()
	e := newCacheEnv(t, WithMetrics(reg, ""))
	e.idp.FailJWKS(http.StatusInternalServerError)
	_, err := e.validate(tokenOf(e.idp, "k1"))
	requireCode(t, err, ErrKeysUnavailable)
	families, err := reg.Gather()
	require.NoError(t, err)
	names := map[string]bool{}
	for _, f := range families {
		names[f.GetName()] = true
	}
	assert.Equal(t, map[string]bool{
		"jwks_fetch_total":                    true,
		"jwks_fetch_duration_seconds":         true,
		"jwks_last_success_timestamp_seconds": true,
	}, names)
}
