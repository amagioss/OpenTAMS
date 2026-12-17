package jwtauth

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.uber.org/zap"
)

// Option changes a setting of NewWithOptions.
type Option func(*options)

type options struct {
	ttl       time.Duration
	client    *http.Client
	log       *zap.Logger
	reg       prometheus.Registerer
	subsystem string
	now       func() time.Time
	tm        timings
}

type timings struct {
	fetchTimeout  time.Duration
	maxWait       time.Duration
	cooldown      time.Duration
	staleFactor   int
	retryInFlight time.Duration
	retryIdle     time.Duration
}

const (
	defaultCacheTTL = 15 * time.Minute
	bodyLimit       = 1 << 20
)

func defaultTimings() timings {
	return timings{
		fetchTimeout:  15 * time.Second,
		maxWait:       2 * time.Second,
		cooldown:      30 * time.Second,
		staleFactor:   4,
		retryInFlight: 5 * time.Second,
		retryIdle:     30 * time.Second,
	}
}

func defaultOptions() options {
	return options{
		ttl: defaultCacheTTL,
		log: zap.NewNop(),
		now: time.Now,
		tm:  defaultTimings(),
	}
}

// WithCacheTTL sets the key cache TTL. The default is 15 minutes. It must be
// at least 30 seconds, the cooldown between two fetches: with a shorter TTL the
// keys stop being usable while the cooldown still blocks the next fetch.
func WithCacheTTL(d time.Duration) Option {
	return func(o *options) { o.ttl = d }
}

// WithHTTPClient sets the client of the key fetches. The validator does not
// change c: it uses a copy whose transport limits each response body to 1 MiB.
// The default is a client with a clone of http.DefaultTransport and no client
// timeout.
func WithHTTPClient(c *http.Client) Option {
	return func(o *options) { o.client = c }
}

// WithLogger sets the logger of the key cache. The default is zap.NewNop().
// A nil logger keeps the default.
func WithLogger(l *zap.Logger) Option {
	return func(o *options) {
		if l != nil {
			o.log = l
		}
	}
}

// WithMetrics registers the key cache metrics on reg. With subsystem "auth",
// the names are auth_jwks_fetch_total, auth_jwks_fetch_duration_seconds, and
// auth_jwks_last_success_timestamp_seconds. The default is no metrics.
func WithMetrics(reg prometheus.Registerer, subsystem string) Option {
	return func(o *options) {
		o.reg = reg
		o.subsystem = subsystem
	}
}
