package middleware_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/amagioss/opentams/internal/apperror"
	"github.com/amagioss/opentams/internal/auth"
	"github.com/amagioss/opentams/internal/httpx/middleware"
	"github.com/amagioss/opentams/pkg/httplog"
	"github.com/amagioss/opentams/pkg/jwtauth/jwtauthtest"
	"github.com/amagioss/opentams/pkg/metrics"
)

type rig struct {
	engine *gin.Engine
	logs   *observer.ObservedLogs
	reg    *metrics.Registry
	calls  int
}

func newRig(t *testing.T, provider auth.Provider, logger *zap.Logger, logs *observer.ObservedLogs) *rig {
	t.Helper()
	reg, err := metrics.New(metrics.WithNamespace("opentams"))
	require.NoError(t, err)
	m, err := auth.NewMetrics(reg.NamespacedRegisterer())
	require.NoError(t, err)
	r := &rig{logs: logs, reg: reg}
	e := gin.New()
	e.Use(httplog.Middleware(logger))
	e.Use(middleware.ErrorHandler())
	e.Use(middleware.Auth(provider, m))
	e.GET("/", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.engine = e
	return r
}

func newStubRig(t *testing.T, fn func(ctx context.Context, token string) (*auth.Principal, error)) *rig {
	t.Helper()
	core, logs := observer.New(zapcore.DebugLevel)
	r := &rig{}
	stub := &mockProvider{authenticateFn: func(ctx context.Context, tok string) (*auth.Principal, error) {
		r.calls++
		return fn(ctx, tok)
	}}
	built := newRig(t, stub, zap.New(core), logs)
	r.engine, r.logs, r.reg = built.engine, built.logs, built.reg
	return r
}

func (r *rig) do(header string, set bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	if set {
		req.Header.Set("Authorization", header)
	}
	w := httptest.NewRecorder()
	r.engine.ServeHTTP(w, req)
	return w
}

// counts returns the series of opentams_auth_requests_total as "issuer|outcome" -> value.
func (r *rig) counts(t *testing.T) map[string]float64 {
	t.Helper()
	families, err := r.reg.Gatherer().Gather()
	require.NoError(t, err)
	out := map[string]float64{}
	for _, f := range families {
		if f.GetName() != "opentams_auth_requests_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			out[labels["issuer"]+"|"+labels["outcome"]] = m.GetCounter().GetValue()
		}
	}
	return out
}

func (r *rig) accessLog(t *testing.T) map[string]any {
	t.Helper()
	var found []map[string]any
	entries := r.logs.All()
	for i := range entries {
		e := &entries[i]
		if e.Message == "request" {
			found = append(found, e.ContextMap())
		}
	}
	require.Len(t, found, 1)
	return found[0]
}

func authFields(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if strings.HasPrefix(k, "auth_") {
			out[k] = v
		}
	}
	return out
}

type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
}

func decodeProblem(t *testing.T, w *httptest.ResponseRecorder) problem {
	t.Helper()
	var p problem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &p))
	return p
}

const problemBase = "https://github.com/amagioss/opentams/problems/"

// failureRows is interface-spec section 4, without missing_token.
func failureRows() []struct {
	name    string
	failure *auth.Failure
	status  int
	code    string
	title   string
	detail  string
} {
	mk := func(o auth.Outcome, issuer string, code apperror.ErrorCode, detail string) *auth.Failure {
		return &auth.Failure{Outcome: o, Issuer: issuer, AppErr: apperror.New(code, detail)}
	}
	const notValid = "token is not valid"
	notAllowed := mk(auth.OutcomeNotAllowed, "cluster-a", apperror.ErrForbidden,
		`subject "svc-x" is not permitted for issuer "https://a.example.com"`)
	notAllowed.Subject = "svc-x"
	keys5 := mk(auth.OutcomeKeysUnavailable, "cluster-a", apperror.ErrDependencyUnavailable,
		"signing keys for the token issuer are not available")
	keys5.RetryAfter = 5 * time.Second
	keys30 := mk(auth.OutcomeKeysUnavailable, "cluster-b", apperror.ErrDependencyUnavailable,
		"signing keys for the token issuer are not available")
	keys30.RetryAfter = 30 * time.Second
	return []struct {
		name    string
		failure *auth.Failure
		status  int
		code    string
		title   string
		detail  string
	}{
		{"malformed", mk(auth.OutcomeMalformed, "", apperror.ErrUnauthorized, notValid), 401, "unauthorized", "Unauthorized", notValid},
		{"unknown_issuer", mk(auth.OutcomeUnknownIssuer, "", apperror.ErrUnauthorized, notValid), 401, "unauthorized", "Unauthorized", notValid},
		{"invalid", mk(auth.OutcomeInvalid, "cluster-a", apperror.ErrUnauthorized, notValid), 401, "unauthorized", "Unauthorized", notValid},
		{"unknown_kid", mk(auth.OutcomeUnknownKID, "cluster-a", apperror.ErrUnauthorized, notValid), 401, "unauthorized", "Unauthorized", notValid},
		{"expired", mk(auth.OutcomeExpired, "cluster-a", apperror.ErrTokenExpired, "token has expired"), 401, "token-expired", "Token Expired", "token has expired"},
		{"not_allowed", notAllowed, 403, "forbidden", "Forbidden", notAllowed.AppErr.Detail},
		{"keys_unavailable 5s", keys5, 503, "dependency-unavailable", "Dependency Unavailable", keys5.AppErr.Detail},
		{"keys_unavailable 30s", keys30, 503, "dependency-unavailable", "Dependency Unavailable", keys30.AppErr.Detail},
	}
}

// TC-MIA-130: without a bearer token, 401 and no provider call.
func Test_TC_MIA_130_NoBearerToken(t *testing.T) {
	rows := []struct {
		name   string
		header string
		set    bool
	}{
		{"no header", "", false},
		{"basic", "Basic abc", true},
		{"empty bearer", "Bearer ", true},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			r := newStubRig(t, func(context.Context, string) (*auth.Principal, error) {
				return &auth.Principal{Subject: "s", IssuerName: "i"}, nil
			})

			w := r.do(tc.header, tc.set)

			assert.Equal(t, http.StatusUnauthorized, w.Code)
			p := decodeProblem(t, w)
			assert.Equal(t, problemBase+"unauthorized", p.Type)
			assert.Equal(t, "missing or malformed Authorization header", p.Detail)
			assert.Zero(t, r.calls)
			assert.Equal(t, map[string]float64{"_unmatched|missing_token": 1}, r.counts(t))
			assert.Equal(t, map[string]any{"auth_failure": "missing_token"}, authFields(r.accessLog(t)))
		})
	}
}

// TC-MIA-131: the provider error reaches the client.
func Test_TC_MIA_131_ProviderErrorReachesClient(t *testing.T) {
	for _, tc := range failureRows() {
		t.Run(tc.name, func(t *testing.T) {
			r := newStubRig(t, func(context.Context, string) (*auth.Principal, error) { return nil, tc.failure })

			w := r.do("Bearer t", true)

			assert.Equal(t, tc.status, w.Code)
			assert.Equal(t, "application/problem+json", w.Header().Get("Content-Type"))
			p := decodeProblem(t, w)
			assert.Equal(t, problemBase+tc.code, p.Type)
			assert.Equal(t, tc.title, p.Title)
			assert.Equal(t, tc.status, p.Status)
			assert.Equal(t, tc.detail, p.Detail)
		})
	}
}

// TC-MIA-132: Retry-After only for missing keys.
func Test_TC_MIA_132_RetryAfterOnlyForMissingKeys(t *testing.T) {
	want := map[string]string{"keys_unavailable 5s": "5", "keys_unavailable 30s": "30"}
	for _, tc := range failureRows() {
		t.Run(tc.name, func(t *testing.T) {
			r := newStubRig(t, func(context.Context, string) (*auth.Principal, error) { return nil, tc.failure })

			w := r.do("Bearer t", true)

			values := w.Header().Values("Retry-After")
			if exp, ok := want[tc.name]; ok {
				assert.Equal(t, []string{exp}, values)
			} else {
				assert.Empty(t, values)
			}
		})
	}
}

// TC-MIA-133: a provider error that is not a Failure.
func Test_TC_MIA_133_ErrorThatIsNotAFailure(t *testing.T) {
	errs := map[string]error{
		"plain error": errors.New("x"),
		"app error":   apperror.New(apperror.ErrForbidden, "x"),
		"failure without AppErr": &auth.Failure{
			Outcome: auth.OutcomeKeysUnavailable, Issuer: "a", RetryAfter: 5 * time.Second,
		},
	}
	for name, e := range errs {
		t.Run(name, func(t *testing.T) {
			r := newStubRig(t, func(context.Context, string) (*auth.Principal, error) { return nil, e })

			w := r.do("Bearer t", true)

			assert.Equal(t, http.StatusUnauthorized, w.Code)
			p := decodeProblem(t, w)
			assert.Equal(t, problemBase+"unauthorized", p.Type)
			assert.Equal(t, "token is not valid", p.Detail)
			assert.Equal(t, map[string]float64{"_unmatched|invalid": 1}, r.counts(t))
			assert.Equal(t, map[string]any{"auth_failure": "invalid"}, authFields(r.accessLog(t)))
			assert.Empty(t, w.Header().Get("Retry-After"))
		})
	}
}

// f10 is fixture F10 with a real provider: IdP E, IdP A (cluster-a, svc-a), IdP B (cluster-b, svc-b).
type f10 struct {
	ext, a, b *jwtauthtest.IdP
	provider  *auth.JWTProvider
}

func newF10(t *testing.T, logger *zap.Logger) *f10 {
	t.Helper()
	client := &http.Client{}
	f := &f10{
		ext: jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client)),
		a:   jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client)),
		b:   jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client)),
	}
	mustURL := func(s string) *url.URL {
		u, err := url.Parse(s)
		require.NoError(t, err)
		return u
	}
	p, err := auth.NewJWTProvider(auth.Config{
		ExternalIssuerURL: mustURL(f.ext.IssuerURL()),
		ExternalAudience:  "opentams-ext",
		Internal: []auth.InternalIssuer{
			{Name: "cluster-a", IssuerURL: mustURL(f.a.IssuerURL()), Audience: "opentams", AllowedSubjects: []string{"svc-a"}},
			{Name: "cluster-b", IssuerURL: mustURL(f.b.IssuerURL()), Audience: "opentams", AllowedSubjects: []string{"svc-b"}},
		},
		CacheTTL:   15 * time.Minute,
		Logger:     logger,
		HTTPClient: client,
	})
	require.NoError(t, err)
	f.provider = p
	return f
}

func claimsFor(idp *jwtauthtest.IdP, aud, sub string) map[string]any {
	return map[string]any{
		"iss": idp.IssuerURL(),
		"aud": aud,
		"sub": sub,
		"exp": time.Now().Add(5 * time.Minute).Unix(),
		"iat": time.Now().Unix(),
	}
}

// TC-MIA-134: the 403 body from a real provider.
func Test_TC_MIA_134_ForbiddenBodyFromRealProvider(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	logger := zap.New(core)
	f := newF10(t, logger)
	r := newRig(t, f.provider, logger, logs)
	const sub = "system:serviceaccount:media:writer"

	w := r.do("Bearer "+f.a.Sign("k1", claimsFor(f.a, "opentams", sub), nil), true)

	assert.Equal(t, http.StatusForbidden, w.Code)
	p := decodeProblem(t, w)
	assert.Equal(t, problemBase+"forbidden", p.Type)
	assert.Equal(t, "Forbidden", p.Title)
	assert.Equal(t, `subject "`+sub+`" is not permitted for issuer "`+f.a.IssuerURL()+`"`, p.Detail)
}

// TC-MIA-135: request log fields.
func Test_TC_MIA_135_RequestLogFields(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		r := newStubRig(t, func(context.Context, string) (*auth.Principal, error) {
			return &auth.Principal{Subject: "svc-a", IssuerName: "cluster-a"}, nil
		})

		w := r.do("Bearer t", true)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, map[string]any{"auth_subject": "svc-a", "auth_issuer": "cluster-a"}, authFields(r.accessLog(t)))
	})
	for _, tc := range failureRows() {
		t.Run(tc.name, func(t *testing.T) {
			r := newStubRig(t, func(context.Context, string) (*auth.Principal, error) { return nil, tc.failure })

			r.do("Bearer t", true)

			want := map[string]any{"auth_failure": string(tc.failure.Outcome)}
			if tc.failure.Outcome == auth.OutcomeNotAllowed {
				want["auth_subject"] = "svc-x"
				want["auth_issuer"] = "cluster-a"
			}
			assert.Equal(t, want, authFields(r.accessLog(t)))
		})
	}
}

// TC-MIA-136: no token and no unverified claim in the logs.
func Test_TC_MIA_136_NoTokenOrUnverifiedClaimInLogs(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	logger := zap.New(core)
	f := newF10(t, logger)
	r := newRig(t, f.provider, logger, logs)

	other := jwtauthtest.NewIdP(t)
	expired := claimsFor(f.a, "opentams", "leak-sub-3")
	expired["exp"] = time.Now().Add(-time.Hour).Unix()
	staleKID := f.a.AddKey("")
	f.a.RemoveKey(staleKID)
	f.b.FailJWKS(http.StatusInternalServerError)

	// Warm A so that the removed kid is a kid miss and not a first fetch.
	warm := r.do("Bearer "+f.a.Sign("k1", claimsFor(f.a, "opentams", "svc-a"), nil), true)
	require.Equal(t, http.StatusOK, warm.Code)

	unknownIssuer := claimsFor(other, "opentams", "leak-sub-1")
	unknownIssuer["iss"] = "https://leak-iss.example.com"
	tokens := map[string]string{
		"malformed":        "leak-raw-token",
		"unknown issuer":   other.Sign("k1", unknownIssuer, nil),
		"wrong audience":   f.a.Sign("k1", claimsFor(f.a, "other", "leak-sub-2"), nil),
		"expired":          f.a.Sign("k1", expired, nil),
		"unknown kid":      f.a.Sign(staleKID, claimsFor(f.a, "opentams", "leak-sub-4"), nil),
		"keys unavailable": f.b.Sign("k1", claimsFor(f.b, "opentams", "leak-sub-5"), nil),
	}
	for name, tok := range tokens {
		w := r.do("Bearer "+tok, true)
		require.NotEqual(t, http.StatusOK, w.Code, name)
	}

	for _, e := range logs.All() {
		dump := e.Message
		for k, v := range e.ContextMap() {
			dump += " " + k + "=" + toString(v)
		}
		for name, tok := range tokens {
			assert.NotContains(t, dump, tok, name)
		}
		assert.NotContains(t, dump, "leak-sub-")
		assert.NotContains(t, dump, "leak-iss")
	}
}

func toString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// TC-MIA-137: metric labels for each outcome.
func Test_TC_MIA_137_MetricLabelsForEachOutcome(t *testing.T) {
	rows := []struct {
		name    string
		fn      func(context.Context, string) (*auth.Principal, error)
		missing bool
		want    string
	}{
		{name: "missing_token", missing: true, want: "_unmatched|missing_token"},
		{name: "ok", fn: func(context.Context, string) (*auth.Principal, error) {
			return &auth.Principal{Subject: "svc-a", IssuerName: "cluster-a"}, nil
		}, want: "cluster-a|ok"},
	}
	for _, tc := range failureRows() {
		issuer := tc.failure.Issuer
		if issuer == "" {
			issuer = auth.UnmatchedIssuer
		}
		rows = append(rows, struct {
			name    string
			fn      func(context.Context, string) (*auth.Principal, error)
			missing bool
			want    string
		}{name: tc.name, fn: func(context.Context, string) (*auth.Principal, error) { return nil, tc.failure },
			want: issuer + "|" + string(tc.failure.Outcome)})
	}
	allowed := map[string]bool{}
	for _, o := range []auth.Outcome{
		auth.OutcomeOK, auth.OutcomeMissingToken, auth.OutcomeMalformed, auth.OutcomeUnknownIssuer, auth.OutcomeInvalid,
		auth.OutcomeExpired, auth.OutcomeUnknownKID, auth.OutcomeKeysUnavailable, auth.OutcomeNotAllowed,
	} {
		allowed[string(o)] = true
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			r := newStubRig(t, tc.fn)

			if tc.missing {
				r.do("", false)
			} else {
				r.do("Bearer t", true)
			}

			assert.Equal(t, map[string]float64{tc.want: 1}, r.counts(t))
			outcome := tc.want[strings.Index(tc.want, "|")+1:]
			assert.True(t, allowed[outcome], outcome)
		})
	}
}
