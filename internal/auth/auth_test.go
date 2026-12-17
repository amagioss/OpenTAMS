package auth_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/amagioss/opentams/internal/apperror"
	"github.com/amagioss/opentams/internal/auth"
	"github.com/amagioss/opentams/pkg/jwtauth/jwtauthtest"
	"github.com/amagioss/opentams/pkg/metrics"
)

var (
	_ auth.Provider = (*auth.JWTProvider)(nil)
	_ auth.Provider = (*auth.DevProvider)(nil)
)

// fixture is F10: IdP E (external), IdP A (cluster-a, svc-a), IdP B (cluster-b, svc-b).
type fixture struct {
	ext, a, b *jwtauthtest.IdP
	client    *http.Client
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	client := &http.Client{}
	f := &fixture{client: client}
	f.ext = jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	f.a = jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	f.b = jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	return f
}

func mustURL(t testing.TB, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	require.NoError(t, err)
	return u
}

func (f *fixture) config(t testing.TB) auth.Config {
	return auth.Config{
		ExternalIssuerURL: mustURL(t, f.ext.IssuerURL()),
		ExternalAudience:  "opentams-ext",
		Internal: []auth.InternalIssuer{
			{Name: "cluster-a", IssuerURL: mustURL(t, f.a.IssuerURL()), Audience: "opentams", AllowedSubjects: []string{"svc-a"}},
			{Name: "cluster-b", IssuerURL: mustURL(t, f.b.IssuerURL()), Audience: "opentams", AllowedSubjects: []string{"svc-b"}},
		},
		CacheTTL:   15 * time.Minute,
		HTTPClient: f.client,
	}
}

func (f *fixture) provider(t testing.TB) *auth.JWTProvider {
	t.Helper()
	p, err := auth.NewJWTProvider(f.config(t))
	require.NoError(t, err)
	return p
}

func token(idp *jwtauthtest.IdP, aud, sub string) string {
	return idp.Sign("k1", claims(idp, aud, sub), nil)
}

func claims(idp *jwtauthtest.IdP, aud, sub string) map[string]any {
	c := map[string]any{
		"iss": idp.IssuerURL(),
		"aud": aud,
		"exp": time.Now().Add(5 * time.Minute).Unix(),
		"iat": time.Now().Unix(),
	}
	if sub != "\x00absent" {
		c["sub"] = sub
	}
	return c
}

func requireFailure(t *testing.T, err error) *auth.Failure {
	t.Helper()
	var f *auth.Failure
	require.ErrorAs(t, err, &f)
	return f
}

// TC-MIA-110: the external issuer accepts each subject.
func Test_TC_MIA_110_ExternalIssuerAcceptsEachSubject(t *testing.T) {
	f := newFixture(t)
	p := f.provider(t)

	got, err := p.Authenticate(context.Background(), token(f.ext, "opentams-ext", "anything"))

	require.NoError(t, err)
	assert.Equal(t, &auth.Principal{Subject: "anything", IssuerName: "external"}, got)
}

// TC-MIA-111: an internal issuer accepts an allowed subject.
func Test_TC_MIA_111_InternalIssuerAcceptsAllowedSubject(t *testing.T) {
	f := newFixture(t)
	p := f.provider(t)

	got, err := p.Authenticate(context.Background(), token(f.a, "opentams", "svc-a"))

	require.NoError(t, err)
	assert.Equal(t, &auth.Principal{Subject: "svc-a", IssuerName: "cluster-a"}, got)
}

// TC-MIA-112: an internal issuer refuses another subject.
func Test_TC_MIA_112_InternalIssuerRefusesOtherSubject(t *testing.T) {
	f := newFixture(t)
	p := f.provider(t)

	got, err := p.Authenticate(context.Background(), token(f.a, "opentams", "svc-x"))

	require.Nil(t, got)
	fail := requireFailure(t, err)
	assert.Equal(t, auth.OutcomeNotAllowed, fail.Outcome)
	assert.Equal(t, "cluster-a", fail.Issuer)
	assert.Equal(t, "svc-x", fail.Subject)
	assert.Equal(t, apperror.ErrForbidden, fail.AppErr.Code)
	assert.Equal(t, http.StatusForbidden, fail.AppErr.Status)
	assert.Equal(t, `subject "svc-x" is not permitted for issuer "`+f.a.IssuerURL()+`"`, fail.AppErr.Detail)
}

// TC-MIA-113: each allowlist applies only to its issuer.
func Test_TC_MIA_113_AllowlistAppliesOnlyToItsIssuer(t *testing.T) {
	f := newFixture(t)
	p := f.provider(t)

	_, err := p.Authenticate(context.Background(), token(f.b, "opentams", "svc-a"))

	fail := requireFailure(t, err)
	assert.Equal(t, auth.OutcomeNotAllowed, fail.Outcome)
	assert.Equal(t, "cluster-b", fail.Issuer)
}

// TC-MIA-114: the subject comparison is exact.
func Test_TC_MIA_114_SubjectComparisonIsExact(t *testing.T) {
	tests := []struct {
		name      string
		allowed   []string
		sub       string
		wantIssue string
	}{
		{"case differs", []string{"svc-a"}, "SVC-A", ""},
		{"trailing space", []string{"svc-a"}, "svc-a ", ""},
		{"wildcard is not a pattern", []string{"system:serviceaccount:*"}, "system:serviceaccount:x", ""},
		{"empty sub", []string{"svc-a"}, "", ""},
		{"no sub claim", []string{"svc-a"}, "\x00absent", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			cfg := f.config(t)
			cfg.Internal[0].AllowedSubjects = tc.allowed
			p, err := auth.NewJWTProvider(cfg)
			require.NoError(t, err)

			_, err = p.Authenticate(context.Background(), token(f.a, "opentams", tc.sub))

			assert.Equal(t, auth.OutcomeNotAllowed, requireFailure(t, err).Outcome)
		})
	}
}

// TC-MIA-115: an internal issuer with no subjects refuses each token.
func Test_TC_MIA_115_NoSubjectsRefusesEachToken(t *testing.T) {
	f := newFixture(t)
	cfg := f.config(t)
	cfg.Internal[0].AllowedSubjects = nil
	p, err := auth.NewJWTProvider(cfg)
	require.NoError(t, err)

	_, err = p.Authenticate(context.Background(), token(f.a, "opentams", "svc-a"))

	assert.Equal(t, auth.OutcomeNotAllowed, requireFailure(t, err).Outcome)
}

// TC-MIA-116: an internal issuer named external is refused.
func Test_TC_MIA_116_InternalIssuerNamedExternalIsRefused(t *testing.T) {
	f := newFixture(t)
	cfg := f.config(t)
	cfg.Internal[0].Name = "external"

	p, err := auth.NewJWTProvider(cfg)

	require.Nil(t, p)
	require.Error(t, err)
	assert.Equal(t, `jwtauth: duplicate issuer name "external"`, err.Error())
}

// TC-MIA-117: each validator class maps to one outcome.
func Test_TC_MIA_117_ValidatorClassMapsToOutcome(t *testing.T) {
	const notValid = "token is not valid"
	tests := []struct {
		name       string
		build      func(t *testing.T, f *fixture) string
		warm       bool
		failA      bool
		outcome    auth.Outcome
		code       apperror.ErrorCode
		status     int
		detail     string
		issuer     string
		retryAfter time.Duration
	}{
		{
			name:    "malformed",
			build:   func(*testing.T, *fixture) string { return "abc" },
			outcome: auth.OutcomeMalformed, code: apperror.ErrUnauthorized, status: 401, detail: notValid,
		},
		{
			name: "unknown issuer",
			build: func(t *testing.T, _ *fixture) string {
				other := jwtauthtest.NewIdP(t)
				return token(other, "opentams", "svc-a")
			},
			outcome: auth.OutcomeUnknownIssuer, code: apperror.ErrUnauthorized, status: 401, detail: notValid,
		},
		{
			name:    "wrong audience",
			build:   func(_ *testing.T, f *fixture) string { return token(f.a, "other", "svc-a") },
			outcome: auth.OutcomeInvalid, code: apperror.ErrUnauthorized, status: 401, detail: notValid, issuer: "cluster-a",
		},
		{
			name: "unknown kid",
			warm: true,
			build: func(t *testing.T, f *fixture) string {
				kid := f.a.AddKey("")
				f.a.RemoveKey(kid)
				return f.a.Sign(kid, claims(f.a, "opentams", "svc-a"), nil)
			},
			outcome: auth.OutcomeUnknownKID, code: apperror.ErrUnauthorized, status: 401, detail: notValid, issuer: "cluster-a",
		},
		{
			name: "expired",
			build: func(_ *testing.T, f *fixture) string {
				c := claims(f.a, "opentams", "svc-a")
				c["exp"] = time.Now().Add(-time.Hour).Unix()
				return f.a.Sign("k1", c, nil)
			},
			outcome: auth.OutcomeExpired, code: apperror.ErrTokenExpired, status: 401, detail: "token has expired", issuer: "cluster-a",
		},
		{
			name:    "keys unavailable",
			build:   func(_ *testing.T, f *fixture) string { return token(f.a, "opentams", "svc-a") },
			failA:   true,
			outcome: auth.OutcomeKeysUnavailable, code: apperror.ErrDependencyUnavailable, status: 503,
			detail: "signing keys for the token issuer are not available", issuer: "cluster-a", retryAfter: 30 * time.Second,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			p := f.provider(t)
			if tc.warm {
				_, err := p.Authenticate(context.Background(), token(f.a, "opentams", "svc-a"))
				require.NoError(t, err)
			}
			if tc.failA {
				f.a.FailJWKS(http.StatusInternalServerError)
			}
			raw := tc.build(t, f)

			_, err := p.Authenticate(context.Background(), raw)

			fail := requireFailure(t, err)
			assert.Equal(t, tc.outcome, fail.Outcome)
			assert.Equal(t, tc.code, fail.AppErr.Code)
			assert.Equal(t, tc.status, fail.AppErr.Status)
			assert.Equal(t, tc.detail, fail.AppErr.Detail)
			assert.Equal(t, tc.issuer, fail.Issuer)
			assert.Equal(t, tc.retryAfter, fail.RetryAfter)
		})
	}
}

// TC-MIA-119: Failure unwraps to the AppError.
func Test_TC_MIA_119_FailureUnwrapsToAppError(t *testing.T) {
	f := newFixture(t)
	p := f.provider(t)

	_, err := p.Authenticate(context.Background(), "abc")

	fail := requireFailure(t, err)
	var appErr *apperror.AppError
	require.True(t, errors.As(err, &appErr))
	assert.Same(t, fail.AppErr, appErr)
	assert.Equal(t, fail.AppErr.Error(), fail.Error())
}

// TC-MIA-119: a Failure without an AppErr has a message and unwraps to nothing.
func Test_TC_MIA_119_FailureWithoutAppErr(t *testing.T) {
	fail := &auth.Failure{Outcome: auth.OutcomeInvalid}

	assert.Equal(t, "auth: invalid", fail.Error())
	assert.True(t, errors.Unwrap(fail) == nil)
	var appErr *apperror.AppError
	assert.False(t, errors.As(fail, &appErr))
}

// TC-MIA-120: the dev provider.
func Test_TC_MIA_120_DevProvider(t *testing.T) {
	got, err := (&auth.DevProvider{}).Authenticate(context.Background(), "x")

	require.NoError(t, err)
	assert.Equal(t, &auth.Principal{Subject: "dev", IssuerName: "dev"}, got)
	_, hasType := reflect.TypeOf(auth.Principal{}).FieldByName("IssuerType")
	assert.False(t, hasType)
}

// TC-MIA-121: the request counter.
func Test_TC_MIA_121_RequestCounter(t *testing.T) {
	reg, err := metrics.New(metrics.WithNamespace("opentams"))
	require.NoError(t, err)
	m, err := auth.NewMetrics(reg.NamespacedRegisterer())
	require.NoError(t, err)

	m.Observe("", auth.OutcomeMissingToken)
	m.Observe("cluster-a", auth.OutcomeOK)
	assert.NotPanics(t, func() { (*auth.Metrics)(nil).Observe("x", auth.OutcomeOK) })

	want := `# HELP opentams_auth_requests_total Requests that went through authentication, by issuer and outcome.
# TYPE opentams_auth_requests_total counter
opentams_auth_requests_total{issuer="_unmatched",outcome="missing_token"} 1
opentams_auth_requests_total{issuer="cluster-a",outcome="ok"} 1
`
	require.NoError(t, testutil.GatherAndCompare(reg.Gatherer(), strings.NewReader(want), "opentams_auth_requests_total"))
	assert.Equal(t, "_unmatched", auth.UnmatchedIssuer)
}

// TC-MIA-122: the provider passes Prefetch to the validator.
func Test_TC_MIA_122_PrefetchReachesValidator(t *testing.T) {
	f := newFixture(t)
	idps := []*jwtauthtest.IdP{f.ext, f.a, f.b}
	for _, idp := range idps {
		release := idp.Gate()
		t.Cleanup(release)
	}
	p := f.provider(t)

	start := time.Now()
	p.Prefetch(context.Background())

	assert.Less(t, time.Since(start), 100*time.Millisecond)
	assert.Eventually(t, func() bool {
		for _, idp := range idps {
			if idp.JWKSWaiting() != 1 {
				return false
			}
		}
		return true
	}, 5*time.Second, 10*time.Millisecond)
}

// TC-MIA-123: one constructor for validator and allowlists.
func Test_TC_MIA_123_OneConstructor(t *testing.T) {
	typ := reflect.TypeOf(auth.JWTProvider{})
	for i := range typ.NumField() {
		assert.False(t, typ.Field(i).IsExported(), "field %s is exported", typ.Field(i).Name)
	}
	_, err := auth.NewJWTProvider(auth.Config{})
	assert.Error(t, err)
}
