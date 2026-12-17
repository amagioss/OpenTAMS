package auth

import (
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
)

// UnmatchedIssuer is the value of the metric label "issuer" for a request that
// no issuer accepted or matched. A configured name cannot equal it.
const UnmatchedIssuer = "_unmatched"

// Metrics holds the request counter of the authentication middleware.
type Metrics struct {
	requests *prometheus.CounterVec
}

// NewMetrics registers opentams_auth_requests_total on reg. cmd/opentams
// passes Registry.NamespacedRegisterer(), which adds the namespace.
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	m := &Metrics{requests: prometheus.NewCounterVec(prometheus.CounterOpts{
		Subsystem: "auth",
		Name:      "requests_total",
		Help:      "Requests that went through authentication, by issuer and outcome.",
	}, []string{"issuer", "outcome"})}
	if err := reg.Register(m.requests); err != nil {
		return nil, fmt.Errorf("register auth_requests_total: %w", err)
	}
	return m, nil
}

// Observe counts one request. A nil Metrics does nothing. An empty issuer
// becomes UnmatchedIssuer.
func (m *Metrics) Observe(issuer string, outcome Outcome) {
	if m == nil {
		return
	}
	if issuer == "" {
		issuer = UnmatchedIssuer
	}
	m.requests.WithLabelValues(issuer, string(outcome)).Inc()
}
