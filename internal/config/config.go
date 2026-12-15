// Package config loads and validates OpenTAMS configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

const (
	minJWKSTTL = 30 * time.Second
	maxJWKSTTL = time.Hour
)

// Config holds all validated runtime configuration for OpenTAMS.
type Config struct {
	// Server
	ServerPort                   int
	ServerTLSCertFile            string
	ServerTLSKeyFile             string
	ServerGracefulShutdownPeriod time.Duration
	ServerRateLimitRPS           int
	ServerRateLimitBurst         int

	// DB
	DBHost     string
	DBPort     int
	DBName     string
	DBUser     string
	DBPassword string
	DBSSLMode  string
	DBPoolMin  int
	DBPoolMax  int

	// Object store
	ObjectStoreBucket          string
	ObjectStoreRegion          string
	ObjectStoreEndpoint        string
	ObjectStoreAccessKeyID     string
	ObjectStoreSecretAccessKey string
	ObjectStorePresignExpiry   time.Duration
	ObjectStoreID              string
	StorageBackendProvider     string
	StorageBackendProduct      string

	// Auth
	AuthExternalIssuerURL string
	AuthExternalAudience  string
	// AuthIssuersFile is the path of the issuers file (AUTH_ISSUERS_FILE).
	AuthIssuersFile string
	// AuthInternalIssuers holds the entries of the issuers file, in file order.
	AuthInternalIssuers []InternalIssuer
	AuthJWKSTTL         time.Duration

	// App
	AppEnv                    string
	LogLevel                  string
	IdempotencyKeyTTL         time.Duration
	IdempotencyStaleThreshold time.Duration
	IdempotencyReaperInterval time.Duration

	// GC
	GCPollInterval    time.Duration
	GCBatchSize       int
	GCAllocationGrace time.Duration
}

// Process identifies the command that loads the configuration. Each process
// reads and validates only its own variables (BR-MIA-11).
type Process int

// The processes that call Load. The zero value is not a valid process.
const (
	ProcessServe Process = iota + 1
	ProcessGC
	ProcessMigrate
)

// Load reads the environment variables of process p, applies defaults,
// validates, and returns a Config. All validation errors are collected and
// returned together via errors.Join. Fields of a group that p does not use
// keep their zero value.
func Load(p Process) (*Config, error) {
	if p != ProcessServe && p != ProcessGC && p != ProcessMigrate {
		return nil, fmt.Errorf("config: unknown process %d", int(p))
	}
	serve := p == ProcessServe
	gc := p == ProcessGC

	var errs []error

	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	c := &Config{}

	var err error

	c.DBHost = getString("DB_HOST", "")
	c.DBPort, err = getInt("DB_PORT", 5432)
	add(err)
	c.DBName = getString("DB_NAME", "")
	c.DBUser = getString("DB_USER", "")
	c.DBPassword = getString("DB_PASSWORD", "")
	c.DBPoolMin, err = getInt("DB_POOL_MIN", 2)
	add(err)
	c.DBPoolMax, err = getInt("DB_POOL_MAX", 10)
	add(err)

	c.AppEnv, err = getEnum("APP_ENV", "production", []string{"production", "development"})
	add(err)
	c.LogLevel, err = getEnum("LOG_LEVEL", "info", []string{"debug", "info", "warn", "error"})
	add(err)

	// DB_SSLMODE default depends on AppEnv: "require" in production (fail
	// closed on plaintext PG) and "prefer" in development (libpq's classic
	// default — TLS if the server offers it, plaintext otherwise — so a
	// local Postgres without TLS still works).
	sslDefault := "require"
	if c.AppEnv == "development" {
		sslDefault = "prefer"
	}
	c.DBSSLMode, err = getEnum("DB_SSLMODE", sslDefault,
		[]string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"})
	add(err)

	if c.DBHost == "" {
		fail("DB_HOST is required")
	}
	if c.DBName == "" {
		fail("DB_NAME is required")
	}
	if c.DBUser == "" {
		fail("DB_USER is required")
	}
	if c.DBPassword == "" {
		fail("DB_PASSWORD is required")
	}
	if c.DBPort < 1 || c.DBPort > 65535 {
		fail("DB_PORT: %d is not a valid port (1–65535)", c.DBPort)
	}
	// Pool sizing — bounded above so the pgxpool int32 cast in
	// cmd/opentams/setup.go is safe (G115 mitigation). 100k is far
	// above any reasonable production deployment and well below
	// MaxInt32.
	if c.DBPoolMin < 1 {
		fail("DB_POOL_MIN must be at least 1, got %d", c.DBPoolMin)
	}
	if c.DBPoolMin >= c.DBPoolMax {
		fail("DB_POOL_MIN (%d) must be less than DB_POOL_MAX (%d)", c.DBPoolMin, c.DBPoolMax)
	}
	if c.DBPoolMax > 100_000 {
		fail("DB_POOL_MAX must not exceed 100000, got %d", c.DBPoolMax)
	}

	if serve || gc {
		c.ServerPort, err = getInt("SERVER_PORT", 8080)
		add(err)
		c.ServerGracefulShutdownPeriod, err = getDuration("SERVER_GRACEFUL_SHUTDOWN_PERIOD", 30*time.Second)
		add(err)
		if c.ServerPort < 1 || c.ServerPort > 65535 {
			fail("SERVER_PORT: %d is not a valid port (1–65535)", c.ServerPort)
		}

		c.ObjectStoreBucket = getString("OBJECT_STORE_BUCKET", "")
		c.ObjectStoreRegion = getString("OBJECT_STORE_REGION", "")
		c.ObjectStoreEndpoint = getString("OBJECT_STORE_ENDPOINT", "")
		c.ObjectStoreAccessKeyID = getString("OBJECT_STORE_ACCESS_KEY_ID", "")
		c.ObjectStoreSecretAccessKey = getString("OBJECT_STORE_SECRET_ACCESS_KEY", "")
		c.ObjectStorePresignExpiry, err = getDuration("OBJECT_STORE_PRESIGN_EXPIRY", time.Hour)
		add(err)
		c.ObjectStoreID = getString("OPENTAMS_OBJECT_STORE_ID", "default")
		c.StorageBackendProvider = getString("STORAGE_BACKEND_PROVIDER", "")
		c.StorageBackendProduct = getString("STORAGE_BACKEND_PRODUCT", "s3")

		if c.ObjectStoreBucket == "" {
			fail("OBJECT_STORE_BUCKET is required")
		}
		if c.ObjectStoreRegion == "" {
			fail("OBJECT_STORE_REGION is required")
		}
		if c.StorageBackendProvider == "" {
			fail("STORAGE_BACKEND_PROVIDER is required")
		}
		// Upstream TAMS requires min_object_timeout of 300:0 or more (BR-GC-09).
		if c.ObjectStorePresignExpiry < 300*time.Second {
			fail("OBJECT_STORE_PRESIGN_EXPIRY: must be at least 300s, got %v", c.ObjectStorePresignExpiry)
		}
		// Object store key pair must be set together
		if (c.ObjectStoreAccessKeyID == "") != (c.ObjectStoreSecretAccessKey == "") {
			if c.ObjectStoreAccessKeyID == "" {
				fail("OBJECT_STORE_ACCESS_KEY_ID is required when OBJECT_STORE_SECRET_ACCESS_KEY is set")
			} else {
				fail("OBJECT_STORE_SECRET_ACCESS_KEY is required when OBJECT_STORE_ACCESS_KEY_ID is set")
			}
		}
	}

	if serve {
		c.ServerTLSCertFile = getString("SERVER_TLS_CERT_FILE", "")
		c.ServerTLSKeyFile = getString("SERVER_TLS_KEY_FILE", "")
		c.ServerRateLimitRPS, err = getInt("SERVER_RATE_LIMIT_RPS", 1000)
		add(err)
		c.ServerRateLimitBurst, err = getInt("SERVER_RATE_LIMIT_BURST", 100)
		add(err)
		// TLS cert+key must be set together
		if (c.ServerTLSCertFile == "") != (c.ServerTLSKeyFile == "") {
			if c.ServerTLSCertFile == "" {
				fail("SERVER_TLS_CERT_FILE is required when SERVER_TLS_KEY_FILE is set")
			} else {
				fail("SERVER_TLS_KEY_FILE is required when SERVER_TLS_CERT_FILE is set")
			}
		}

		c.IdempotencyKeyTTL, err = getDuration("IDEMPOTENCY_KEY_TTL", time.Hour)
		add(err)
		c.IdempotencyStaleThreshold, err = getDuration("IDEMPOTENCY_STALE_THRESHOLD", 60*time.Second)
		add(err)
		c.IdempotencyReaperInterval, err = getDuration("IDEMPOTENCY_REAPER_INTERVAL", time.Minute)
		add(err)
		// Idempotency timing must be positive; cross-coupling with server WriteTimeout
		// is enforced at runtime startup (we cannot import server here without a cycle).
		if c.IdempotencyKeyTTL <= 0 {
			fail("IDEMPOTENCY_KEY_TTL must be positive, got %v", c.IdempotencyKeyTTL)
		}
		if c.IdempotencyStaleThreshold <= 0 {
			fail("IDEMPOTENCY_STALE_THRESHOLD must be positive, got %v", c.IdempotencyStaleThreshold)
		}
		if c.IdempotencyReaperInterval <= 0 {
			fail("IDEMPOTENCY_REAPER_INTERVAL must be positive, got %v", c.IdempotencyReaperInterval)
		}
		if c.IdempotencyStaleThreshold >= c.IdempotencyKeyTTL {
			fail("IDEMPOTENCY_STALE_THRESHOLD (%v) must be less than IDEMPOTENCY_KEY_TTL (%v)",
				c.IdempotencyStaleThreshold, c.IdempotencyKeyTTL)
		}

		c.AuthExternalIssuerURL = getString("AUTH_EXTERNAL_ISSUER_URL", "")
		c.AuthExternalAudience = getString("AUTH_EXTERNAL_AUDIENCE", "")
		c.AuthJWKSTTL, err = getDuration("AUTH_JWKS_TTL", 15*time.Minute)
		add(err)
		if err == nil && (c.AuthJWKSTTL < minJWKSTTL || c.AuthJWKSTTL > maxJWKSTTL) {
			fail("AUTH_JWKS_TTL: must be between 30s and 1h, got %s", c.AuthJWKSTTL)
		}
		// External auth: required in production. The external issuer authenticates
		// human/API clients and is the primary authentication surface. AppEnv default
		// is "production", so guard on non-development.
		if c.AppEnv != "development" {
			if c.AuthExternalIssuerURL == "" {
				fail("AUTH_EXTERNAL_ISSUER_URL is required in production")
			}
			if c.AuthExternalAudience == "" {
				fail("AUTH_EXTERNAL_AUDIENCE is required in production")
			}
		}
		c.AuthIssuersFile = getString("AUTH_ISSUERS_FILE", "")
		if c.AuthIssuersFile != "" {
			issuers, err := loadIssuersFile(c.AuthIssuersFile, c.AuthExternalIssuerURL, c.AuthExternalAudience)
			add(err)
			c.AuthInternalIssuers = issuers
		}
	}

	if gc {
		c.GCPollInterval, err = getDuration("GC_POLL_INTERVAL", 15*time.Minute)
		add(err)
		c.GCBatchSize, err = getInt("GC_BATCH_SIZE", 1000)
		add(err)
		c.GCAllocationGrace, err = getDuration("GC_ALLOCATION_GRACE", 5*time.Minute)
		add(err)
		if c.GCPollInterval <= 0 {
			fail("GC_POLL_INTERVAL: must be positive, got %v", c.GCPollInterval)
		}
		if c.GCBatchSize < 1 || c.GCBatchSize > 1000 {
			fail("GC_BATCH_SIZE: must be between 1 and 1000, got %d", c.GCBatchSize)
		}
		if c.GCAllocationGrace < 0 {
			fail("GC_ALLOCATION_GRACE: must not be negative, got %v", c.GCAllocationGrace)
		}
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return c, nil
}

// Redacted returns a shallow copy of c with secret values replaced by "[redacted]",
// safe for structured logging at startup (REQ-USE-04).
func (c *Config) Redacted() *Config {
	r := *c
	r.DBPassword = "[redacted]"
	r.ObjectStoreAccessKeyID = "[redacted]"
	r.ObjectStoreSecretAccessKey = "[redacted]"
	return &r
}

func getString(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getInt(key string, def int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid integer %q", key, v)
	}
	return n, nil
}

func getDuration(key string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid duration %q", key, v)
	}
	return d, nil
}

func getEnum(key, def string, valid []string) (string, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	for _, vv := range valid {
		if v == vv {
			return v, nil
		}
	}
	return def, fmt.Errorf("%s: invalid value %q, must be one of %v", key, v, valid)
}
