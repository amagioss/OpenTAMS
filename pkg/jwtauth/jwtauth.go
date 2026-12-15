package jwtauth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/auth0/go-jwt-middleware/v3/jwks"
	"github.com/auth0/go-jwt-middleware/v3/validator"
	"github.com/lestrrat-go/jwx/v3/jwk"
)

// IssuerConfig configures one issuer.
type IssuerConfig struct {
	Name      string   // caller-assigned; unique; echoed in ValidatedToken.MatchedIssuer
	IssuerURL *url.URL // must equal the token "iss" claim exactly
	Audience  []string // the token "aud" must contain one of these
	Algorithm string   // "" means "RS256"
}

// ValidatedToken is returned on successful validation.
type ValidatedToken struct {
	Subject       string // JWT sub claim
	MatchedIssuer string // echoed IssuerConfig.Name of the issuer that accepted the token
}

// ErrCode is a string error code returned in ValidationError.
type ErrCode string

const (
	// ErrExpired means a configured issuer rejected the token and its exp claim is in the past.
	ErrExpired ErrCode = "expired"
	// ErrNoMatch means the token has no iss claim, or no configured issuer has its iss.
	ErrNoMatch ErrCode = "no_match"
	// ErrMalformed means the token is not a compact JWS with JSON header and payload.
	ErrMalformed ErrCode = "malformed"
	// ErrInvalid means a configured issuer rejected the token for a reason other than expiry.
	ErrInvalid ErrCode = "invalid"
	// ErrUnknownKID means the issuer has usable keys and the token kid is not in them.
	ErrUnknownKID ErrCode = "unknown_kid"
	// ErrKeysUnavailable means the issuer of the token has no usable keys.
	ErrKeysUnavailable ErrCode = "keys_unavailable"
)

// ValidationError is returned when Validate fails.
type ValidationError struct {
	Code       ErrCode
	Issuer     string        // candidate name; "" for malformed and no_match
	RetryAfter time.Duration // only for keys_unavailable
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("jwtauth: validation failed: %s", e.Code)
}

// Validator is the interface implemented by MultiIssuerValidator.
// Callers depend on this interface, not the concrete type.
type Validator interface {
	Validate(ctx context.Context, rawToken string) (*ValidatedToken, error)
}

type tokenValidator interface {
	ValidateToken(ctx context.Context, tokenString string) (any, error)
}

var _ Validator = (*MultiIssuerValidator)(nil)

// MultiIssuerValidator routes each token to the issuers whose URL equals its
// iss claim, and verifies it with the keys of that issuer.
type MultiIssuerValidator struct {
	byURL   map[string][]*issuer
	ordered []*issuer
	maxWait time.Duration
}

type issuer struct {
	cfg       IssuerConfig
	alg       string
	validator tokenValidator
	cache     *keyCache
}

var permittedAlgorithms = map[string]bool{
	"RS256": true, "RS384": true, "RS512": true,
	"PS256": true, "PS384": true, "PS512": true,
	"ES256": true, "ES384": true, "ES512": true,
	"EdDSA": true,
}

// New is equal to NewWithOptions(issuers, WithCacheTTL(cacheTTL)).
func New(cacheTTL time.Duration, issuers ...IssuerConfig) (*MultiIssuerValidator, error) {
	return NewWithOptions(issuers, WithCacheTTL(cacheTTL))
}

// NewWithOptions builds a validator for the issuers. It does no network call.
// Zero issuers is not an error.
func NewWithOptions(issuers []IssuerConfig, opts ...Option) (*MultiIssuerValidator, error) {
	o := defaultOptions()
	for _, opt := range opts {
		opt(&o)
	}
	if o.ttl <= 0 {
		return nil, fmt.Errorf("jwtauth: cache TTL must be positive, got %s", o.ttl)
	}

	m := &MultiIssuerValidator{
		byURL:   make(map[string][]*issuer, len(issuers)),
		ordered: make([]*issuer, 0, len(issuers)),
		maxWait: o.tm.maxWait,
	}
	client := newFetchClient(o.client)
	names := make(map[string]bool, len(issuers))
	for _, cfg := range issuers {
		is, err := newIssuer(cfg, names)
		if err != nil {
			return nil, err
		}
		names[cfg.Name] = true
		m.ordered = append(m.ordered, is)
	}

	var cms map[string]*cacheMetrics
	if o.reg != nil {
		var err error
		cms, err = registerMetrics(o.reg, o.subsystem, names)
		if err != nil {
			return nil, err
		}
	}

	for _, is := range m.ordered {
		prov, err := jwks.NewProvider(jwks.WithIssuerURL(is.cfg.IssuerURL), jwks.WithCustomClient(client))
		if err != nil {
			return nil, fmt.Errorf("jwtauth: issuer %q: %w", is.cfg.Name, err)
		}
		is.cache = newKeyCache(keyCacheConfig{
			name:      is.cfg.Name,
			issuerURL: is.cfg.IssuerURL.String(),
			ttl:       o.ttl,
			tm:        o.tm,
			now:       o.now,
			fetch:     prov.KeyFunc,
			log:       o.log,
			metrics:   cms[is.cfg.Name],
		})
		key := is.cfg.IssuerURL.String()
		m.byURL[key] = append(m.byURL[key], is)
	}
	return m, nil
}

func newIssuer(cfg IssuerConfig, seen map[string]bool) (*issuer, error) {
	if cfg.Name == "" {
		return nil, errors.New("jwtauth: issuer name is required")
	}
	if seen[cfg.Name] {
		return nil, fmt.Errorf("jwtauth: duplicate issuer name %q", cfg.Name)
	}
	if cfg.IssuerURL == nil {
		return nil, fmt.Errorf("jwtauth: issuer %q: issuer URL is required", cfg.Name)
	}
	alg := cfg.Algorithm
	if alg == "" {
		alg = "RS256"
	}
	if !permittedAlgorithms[alg] {
		return nil, fmt.Errorf("jwtauth: issuer %q: algorithm %q is not supported", cfg.Name, cfg.Algorithm)
	}
	v, err := validator.New(
		validator.WithKeyFunc(keySetFromContext),
		validator.WithAlgorithm(validator.SignatureAlgorithm(alg)),
		validator.WithIssuer(cfg.IssuerURL.String()),
		validator.WithAudiences(cfg.Audience),
	)
	if err != nil {
		return nil, fmt.Errorf("jwtauth: issuer %q: %w", cfg.Name, err)
	}
	return &issuer{cfg: cfg, alg: alg, validator: v}, nil
}

// Validate verifies rawToken with the issuers whose URL equals its iss claim.
// Each failure is a *ValidationError.
func (m *MultiIssuerValidator) Validate(ctx context.Context, rawToken string) (*ValidatedToken, error) {
	ti, err := parseUnverified(rawToken)
	if err != nil {
		return nil, &ValidationError{Code: ErrMalformed}
	}
	cands := m.byURL[ti.iss]
	if ti.iss == "" || len(cands) == 0 {
		return nil, &ValidationError{Code: ErrNoMatch}
	}
	deadline := time.Now().Add(m.maxWait)
	var worst *ValidationError
	for _, is := range cands {
		tok, verr := is.validate(ctx, rawToken, &ti, deadline)
		if verr == nil {
			return tok, nil
		}
		worst = higher(worst, verr)
	}
	return nil, worst
}

// Prefetch starts one key fetch for each issuer and returns at once.
func (m *MultiIssuerValidator) Prefetch(ctx context.Context) {
	for _, is := range m.ordered {
		_ = is.cache.trigger(ctx)
	}
}

func (is *issuer) validate(ctx context.Context, raw string, ti *tokenInfo, deadline time.Time) (*ValidatedToken, *ValidationError) {
	if ti.alg != is.alg {
		return nil, &ValidationError{Code: ErrInvalid, Issuer: is.cfg.Name}
	}
	set, verr := is.cache.keys(ctx, ti.kid, ti.hasKID, deadline)
	if verr != nil {
		verr.Issuer = is.cfg.Name
		return nil, verr
	}
	res, err := is.validator.ValidateToken(context.WithValue(ctx, keySetKey{}, set), raw)
	if err != nil {
		if ti.hasExp && time.Now().After(ti.exp) {
			return nil, &ValidationError{Code: ErrExpired, Issuer: is.cfg.Name}
		}
		return nil, &ValidationError{Code: ErrInvalid, Issuer: is.cfg.Name}
	}
	vc, ok := res.(*validator.ValidatedClaims)
	if !ok {
		return nil, &ValidationError{Code: ErrInvalid, Issuer: is.cfg.Name}
	}
	return &ValidatedToken{Subject: vc.RegisteredClaims.Subject, MatchedIssuer: is.cfg.Name}, nil
}

var classRank = map[ErrCode]int{
	ErrInvalid:         1,
	ErrExpired:         2,
	ErrUnknownKID:      3,
	ErrKeysUnavailable: 4,
}

// higher returns the error of the higher class; on a tie, cur wins.
func higher(cur, next *ValidationError) *ValidationError {
	if cur == nil || classRank[next.Code] > classRank[cur.Code] {
		return next
	}
	return cur
}

type keySetKey struct{}

var errNoKeySet = errors.New("jwtauth: no key set in context")

func keySetFromContext(ctx context.Context) (any, error) {
	s, _ := ctx.Value(keySetKey{}).(jwk.Set)
	if s == nil {
		return nil, errNoKeySet
	}
	return s, nil
}
