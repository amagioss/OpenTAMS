package jwtauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/auth0/go-jwt-middleware/v3/jwks"
	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	"github.com/lestrrat-go/jwx/v3/jwt"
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

var _ Validator = (*MultiIssuerValidator)(nil)

// MultiIssuerValidator routes each token to the issuers whose URL equals its
// iss claim, and verifies it with the keys of that issuer.
type MultiIssuerValidator struct {
	byURL   map[string][]*issuer
	ordered []*issuer
	maxWait time.Duration
}

type issuer struct {
	cfg    IssuerConfig
	alg    jwa.SignatureAlgorithm
	url    string
	verify func(raw []byte, set jwk.Set) error
	cache  *keyCache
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
	if o.ttl <= 0 || o.ttl < o.tm.cooldown {
		return nil, fmt.Errorf("jwtauth: cache TTL must be at least %s, got %s", o.tm.cooldown, o.ttl)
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
	if cfg.IssuerURL == nil || cfg.IssuerURL.String() == "" {
		return nil, fmt.Errorf("jwtauth: issuer %q: issuer URL is required", cfg.Name)
	}
	if len(cfg.Audience) == 0 {
		return nil, fmt.Errorf("jwtauth: issuer %q: audience is required", cfg.Name)
	}
	if slices.Contains(cfg.Audience, "") {
		return nil, fmt.Errorf("jwtauth: issuer %q: audience must not be empty", cfg.Name)
	}
	alg := cfg.Algorithm
	if alg == "" {
		alg = "RS256"
	}
	if !permittedAlgorithms[alg] {
		return nil, fmt.Errorf("jwtauth: issuer %q: algorithm %q is not supported", cfg.Name, cfg.Algorithm)
	}
	a, _ := jwa.LookupSignatureAlgorithm(alg)
	is := &issuer{cfg: cfg, alg: a, url: cfg.IssuerURL.String()}
	is.verify = is.verifySignature
	return is, nil
}

var errKeyAlgorithm = errors.New("jwtauth: the key algorithm is not the issuer algorithm")

// verifySignature checks the signature with the key of the set that jwx
// selects by the token kid. jwx verifies with the alg of the key when the key
// has one, so a key with a different alg is refused.
func (is *issuer) verifySignature(raw []byte, set jwk.Set) error {
	var used jwk.Key
	if _, err := jws.Verify(raw, jws.WithCompact(), jws.WithKeyUsed(&used),
		jws.WithKeySet(set, jws.WithUseDefault(true), jws.WithInferAlgorithmFromKey(true))); err != nil {
		return err
	}
	if alg, ok := used.Algorithm(); ok && alg.String() != is.alg.String() {
		return errKeyAlgorithm
	}
	return nil
}

// Validate verifies rawToken with the issuers whose URL equals its iss claim.
// Each failure is a *ValidationError.
//
// It decodes the claims once, selects the issuers by the parsed iss, then each
// issuer verifies the signature with its keys and validates the parsed claims.
func (m *MultiIssuerValidator) Validate(ctx context.Context, rawToken string) (*ValidatedToken, error) {
	raw := []byte(rawToken)
	msg, err := jws.Parse(raw, jws.WithCompact())
	if err != nil {
		return nil, &ValidationError{Code: ErrMalformed}
	}
	claims := jwt.New()
	if err := json.Unmarshal(msg.Payload(), claims); err != nil {
		return nil, &ValidationError{Code: ErrMalformed}
	}
	iss, _ := claims.Issuer()
	cands := m.byURL[iss]
	if iss == "" || len(cands) == 0 {
		return nil, &ValidationError{Code: ErrNoMatch}
	}
	hdr := msg.Signatures()[0].ProtectedHeaders()
	deadline := time.Now().Add(m.maxWait)
	var worst *ValidationError
	for _, is := range cands {
		tok, verr := is.validate(ctx, raw, hdr, claims, deadline)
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

func (is *issuer) validate(ctx context.Context, raw []byte, hdr jws.Headers, claims jwt.Token, deadline time.Time) (*ValidatedToken, *ValidationError) {
	if alg, ok := hdr.Algorithm(); !ok || alg != is.alg {
		return nil, &ValidationError{Code: ErrInvalid, Issuer: is.cfg.Name}
	}
	kid, hasKID := hdr.KeyID()
	set, verr := is.cache.keys(ctx, kid, hasKID, deadline)
	if verr != nil {
		verr.Issuer = is.cfg.Name
		return nil, verr
	}
	if is.verify(raw, set) != nil || jwt.Validate(claims, jwt.WithIssuer(is.url)) != nil || !is.audienceMatches(claims) {
		if exp, ok := claims.Expiration(); ok && time.Now().After(exp) {
			return nil, &ValidationError{Code: ErrExpired, Issuer: is.cfg.Name}
		}
		return nil, &ValidationError{Code: ErrInvalid, Issuer: is.cfg.Name}
	}
	sub, _ := claims.Subject()
	return &ValidatedToken{Subject: sub, MatchedIssuer: is.cfg.Name}, nil
}

// audienceMatches reports whether the token aud contains one of the issuer
// audiences.
func (is *issuer) audienceMatches(claims jwt.Token) bool {
	auds, _ := claims.Audience()
	for _, a := range auds {
		if slices.Contains(is.cfg.Audience, a) {
			return true
		}
	}
	return false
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
