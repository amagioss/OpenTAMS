// Package auth provides application-level authentication policy for OpenTAMS.
// It translates pkg/jwtauth mechanics into domain errors and the Principal type.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.uber.org/zap"

	"github.com/amagioss/opentams/internal/apperror"
	"github.com/amagioss/opentams/pkg/jwtauth"
)

// Principal represents an authenticated caller.
type Principal struct {
	Subject    string // JWT sub claim
	IssuerName string // configured name of the issuer that accepted the token
}

// Provider authenticates a raw bearer token and returns the caller's Principal.
type Provider interface {
	Authenticate(ctx context.Context, rawToken string) (*Principal, error)
}

// externalIssuerName is the fixed name of the external issuer. It has no
// subject allowlist; every other issuer needs one.
const externalIssuerName = "external"

// Outcome is the result of one authentication attempt. It is the value of the
// metric label "outcome" and, except OutcomeOK, of the log field auth_failure.
type Outcome string

// Values of Outcome.
const (
	OutcomeOK              Outcome = "ok"
	OutcomeMissingToken    Outcome = "missing_token"
	OutcomeMalformed       Outcome = "malformed"
	OutcomeUnknownIssuer   Outcome = "unknown_issuer"
	OutcomeInvalid         Outcome = "invalid"
	OutcomeExpired         Outcome = "expired"
	OutcomeUnknownKID      Outcome = "unknown_kid"
	OutcomeKeysUnavailable Outcome = "keys_unavailable"
	OutcomeNotAllowed      Outcome = "not_allowed"
)

// Failure is the error of JWTProvider.Authenticate. It carries the outcome and
// the data that the middleware needs for the response, the log, and the metric.
type Failure struct {
	Outcome    Outcome
	Issuer     string        // configured name; "" when no issuer matched
	Subject    string        // only for OutcomeNotAllowed
	RetryAfter time.Duration // only for OutcomeKeysUnavailable
	AppErr     *apperror.AppError
}

func (f *Failure) Error() string {
	if f.AppErr == nil {
		return "auth: " + string(f.Outcome)
	}
	return f.AppErr.Error()
}

// Unwrap lets errors.As find the AppError. A nil AppErr unwraps to nil, not to
// a typed nil in a non-nil error.
func (f *Failure) Unwrap() error {
	if f.AppErr == nil {
		return nil
	}
	return f.AppErr
}

// InternalIssuer is one internal (service-to-service) issuer.
type InternalIssuer struct {
	Name            string
	IssuerURL       *url.URL
	Audience        string
	AllowedSubjects []string
}

// Config is the input of NewJWTProvider.
type Config struct {
	ExternalIssuerURL *url.URL
	ExternalAudience  string
	Internal          []InternalIssuer
	CacheTTL          time.Duration
	Logger            *zap.Logger           // nil: zap.NewNop()
	Registerer        prometheus.Registerer // nil: no metrics
	HTTPClient        *http.Client          // nil: the jwtauth default
}

// JWTProvider implements Provider via a jwtauth.Validator. Tokens from an
// issuer other than the external one are also checked against the subject
// allowlist of that issuer.
type JWTProvider struct {
	v         jwtauth.Validator
	allowed   map[string]map[string]struct{}
	issuerURL map[string]string
}

var _ Provider = (*JWTProvider)(nil)

// NewJWTProvider builds the validator and the allowlists from the same issuer list.
func NewJWTProvider(cfg Config) (*JWTProvider, error) {
	issuers := make([]jwtauth.IssuerConfig, 0, 1+len(cfg.Internal))
	issuers = append(issuers, jwtauth.IssuerConfig{
		Name: externalIssuerName, IssuerURL: cfg.ExternalIssuerURL, Audience: []string{cfg.ExternalAudience},
	})
	allowed := make(map[string]map[string]struct{}, len(cfg.Internal))
	issuerURL := make(map[string]string, len(cfg.Internal))
	for _, e := range cfg.Internal {
		issuers = append(issuers, jwtauth.IssuerConfig{
			Name: e.Name, IssuerURL: e.IssuerURL, Audience: []string{e.Audience},
		})
		subjects := make(map[string]struct{}, len(e.AllowedSubjects))
		for _, s := range e.AllowedSubjects {
			subjects[s] = struct{}{}
		}
		allowed[e.Name] = subjects
		if e.IssuerURL != nil {
			issuerURL[e.Name] = e.IssuerURL.String()
		}
	}

	opts := []jwtauth.Option{jwtauth.WithCacheTTL(cfg.CacheTTL), jwtauth.WithLogger(cfg.Logger)}
	if cfg.Registerer != nil {
		opts = append(opts, jwtauth.WithMetrics(cfg.Registerer, "auth"))
	}
	if cfg.HTTPClient != nil {
		opts = append(opts, jwtauth.WithHTTPClient(cfg.HTTPClient))
	}
	v, err := jwtauth.NewWithOptions(issuers, opts...)
	if err != nil {
		return nil, err
	}
	return &JWTProvider{v: v, allowed: allowed, issuerURL: issuerURL}, nil
}

// Prefetch starts one key fetch for each issuer and returns at once.
func (p *JWTProvider) Prefetch(ctx context.Context) {
	if pf, ok := p.v.(interface{ Prefetch(context.Context) }); ok {
		pf.Prefetch(ctx)
	}
}

// Authenticate validates the token and applies the subject allowlist. Each
// error it returns is a *Failure.
func (p *JWTProvider) Authenticate(ctx context.Context, rawToken string) (*Principal, error) {
	tok, err := p.v.Validate(ctx, rawToken)
	if err != nil {
		return nil, failureFromError(err)
	}
	if tok.MatchedIssuer != externalIssuerName {
		if _, ok := p.allowed[tok.MatchedIssuer][tok.Subject]; !ok {
			return nil, &Failure{
				Outcome: OutcomeNotAllowed,
				Issuer:  tok.MatchedIssuer,
				Subject: tok.Subject,
				AppErr: apperror.New(apperror.ErrForbidden, fmt.Sprintf(
					"subject %q is not permitted for issuer %q", tok.Subject, p.issuerURL[tok.MatchedIssuer])),
			}
		}
	}
	return &Principal{Subject: tok.Subject, IssuerName: tok.MatchedIssuer}, nil
}

const (
	detailTokenNotValid   = "token is not valid"
	detailTokenExpired    = "token has expired"
	detailKeysUnavailable = "signing keys for the token issuer are not available"
)

func failureFromError(err error) *Failure {
	var ve *jwtauth.ValidationError
	if !errors.As(err, &ve) {
		return &Failure{Outcome: OutcomeInvalid, AppErr: apperror.New(apperror.ErrUnauthorized, detailTokenNotValid)}
	}
	f := &Failure{Issuer: ve.Issuer}
	switch ve.Code {
	case jwtauth.ErrMalformed:
		f.Outcome = OutcomeMalformed
	case jwtauth.ErrNoMatch:
		f.Outcome = OutcomeUnknownIssuer
	case jwtauth.ErrUnknownKID:
		f.Outcome = OutcomeUnknownKID
	case jwtauth.ErrExpired:
		f.Outcome = OutcomeExpired
		f.AppErr = apperror.New(apperror.ErrTokenExpired, detailTokenExpired)
	case jwtauth.ErrKeysUnavailable:
		f.Outcome = OutcomeKeysUnavailable
		f.RetryAfter = ve.RetryAfter
		f.AppErr = apperror.New(apperror.ErrDependencyUnavailable, detailKeysUnavailable)
	default:
		f.Outcome = OutcomeInvalid
	}
	if f.AppErr == nil {
		f.AppErr = apperror.New(apperror.ErrUnauthorized, detailTokenNotValid)
	}
	return f
}

// DevProvider implements Provider for local development; it always succeeds.
type DevProvider struct{}

var _ Provider = (*DevProvider)(nil)

// Authenticate always returns a fixed dev principal without inspecting the token.
func (p *DevProvider) Authenticate(_ context.Context, _ string) (*Principal, error) {
	return &Principal{Subject: "dev", IssuerName: "dev"}, nil
}
