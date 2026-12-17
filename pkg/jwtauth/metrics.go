package jwtauth

import (
	"errors"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

const (
	resultSuccess = "success"
	resultError   = "error"
	resultPanic   = "panic"
)

// cacheMetrics holds the series of one issuer. A nil *cacheMetrics records nothing.
type cacheMetrics struct {
	success, failure, panicked prometheus.Counter
	duration                   prometheus.Observer
	lastSuccess                prometheus.Gauge
}

func registerMetrics(reg prometheus.Registerer, subsystem string, names map[string]bool) (map[string]*cacheMetrics, error) {
	fetchTotal := prometheus.NewCounterVec(prometheus.CounterOpts{
		Subsystem: subsystem,
		Name:      "jwks_fetch_total",
		Help:      "JWKS fetches (discovery and key set), by issuer and result.",
	}, []string{"issuer", "result"})
	fetchDuration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Subsystem: subsystem,
		Name:      "jwks_fetch_duration_seconds",
		Help:      "Time of one JWKS fetch (discovery and key set), by issuer.",
		Buckets:   []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 15},
	}, []string{"issuer"})
	lastSuccess := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Subsystem: subsystem,
		Name:      "jwks_last_success_timestamp_seconds",
		Help:      "Unix time of the last successful JWKS fetch, by issuer. 0 before the first success.",
	}, []string{"issuer"})

	collectors := []prometheus.Collector{fetchTotal, fetchDuration, lastSuccess}
	for i, c := range collectors {
		if err := reg.Register(c); err != nil {
			for _, done := range collectors[:i] {
				reg.Unregister(done)
			}
			return nil, fmt.Errorf("jwtauth: register metrics: %w", err)
		}
	}

	out := make(map[string]*cacheMetrics, len(names))
	for name := range names {
		out[name] = &cacheMetrics{
			success:     fetchTotal.WithLabelValues(name, resultSuccess),
			failure:     fetchTotal.WithLabelValues(name, resultError),
			panicked:    fetchTotal.WithLabelValues(name, resultPanic),
			duration:    fetchDuration.WithLabelValues(name),
			lastSuccess: lastSuccess.WithLabelValues(name),
		}
	}
	return out, nil
}

func (m *cacheMetrics) record(err error, dur time.Duration, now time.Time) {
	if m == nil {
		return
	}
	switch {
	case err == nil:
		m.success.Inc()
		m.lastSuccess.Set(float64(now.Unix()))
	case errors.Is(err, errFetchPanicked):
		m.panicked.Inc()
	default:
		m.failure.Inc()
	}
	m.duration.Observe(dur.Seconds())
}
