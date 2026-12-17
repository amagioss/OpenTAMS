package jwtauth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/amagioss/opentams/pkg/jwtauth/jwtauthtest"
)

const testTTL = 10 * time.Minute

// testClock is fixture F2.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock {
	return &testClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// shortTimings is fixture F3.
func shortTimings() Option {
	return WithTimingsForTest(time.Second, 200*time.Millisecond, 30*time.Second)
}

func timingsWithWait(maxWait time.Duration) Option {
	return WithTimingsForTest(time.Second, maxWait, 30*time.Second)
}

// newLogs is fixture F7.
func newLogs() (*zap.Logger, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.DebugLevel)
	return zap.New(core), logs
}

func mustURL(t testing.TB, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

func issuerOf(t testing.TB, name string, idp *jwtauthtest.IDP, audience ...string) IssuerConfig {
	t.Helper()
	if len(audience) == 0 {
		audience = []string{"opentams"}
	}
	return IssuerConfig{Name: name, IssuerURL: mustURL(t, idp.IssuerURL()), Audience: audience}
}

// claimsOf gives the claims of fixture F4. Each entry of extra overrides one
// claim; a nil value removes it.
func claimsOf(idp *jwtauthtest.IDP, extra map[string]any) map[string]any {
	now := time.Now()
	c := map[string]any{
		"iss": idp.IssuerURL(),
		"aud": "opentams",
		"sub": "svc-a",
		"exp": now.Add(5 * time.Minute).Unix(),
		"iat": now.Unix(),
	}
	for k, v := range extra {
		if v == nil {
			delete(c, k)
			continue
		}
		c[k] = v
	}
	return c
}

// tokenOf is fixture F4 signed by kid.
func tokenOf(idp *jwtauthtest.IDP, kid string) string {
	return idp.Sign(kid, claimsOf(idp, nil), nil)
}

// cacheEnv is one F1 IdP with an issuer "a", F2, F3, and F7.
type cacheEnv struct {
	idp  *jwtauthtest.IDP
	clk  *testClock
	logs *observer.ObservedLogs
	v    *MultiIssuerValidator
}

func newCacheEnv(t *testing.T, opts ...Option) *cacheEnv {
	t.Helper()
	idp := jwtauthtest.NewIDP(t)
	return newCacheEnvFor(t, idp, idp.Client(), opts...)
}

func newCacheEnvFor(t *testing.T, idp *jwtauthtest.IDP, client *http.Client, opts ...Option) *cacheEnv {
	t.Helper()
	clk := newTestClock()
	log, logs := newLogs()
	all := append([]Option{
		WithCacheTTL(testTTL),
		WithHTTPClient(client),
		WithLogger(log),
		WithClockForTest(clk.Now),
		shortTimings(),
	}, opts...)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", idp)}, all...)
	require.NoError(t, err)
	return &cacheEnv{idp: idp, clk: clk, logs: logs, v: v}
}

func (e *cacheEnv) validate(token string) (*ValidatedToken, error) {
	return e.v.Validate(context.Background(), token)
}

// warm makes one successful fetch and waits until it completed.
func (e *cacheEnv) warm(t *testing.T) {
	t.Helper()
	before := fetchCount(e.logs)
	_, err := e.validate(tokenOf(e.idp, "k1"))
	require.NoError(t, err)
	waitFetches(t, e.logs, before+1)
}

// fetchCount counts the completed fetches: each completed fetch writes
// exactly one of these lines.
func fetchCount(logs *observer.ObservedLogs) int {
	n := 0
	all := logs.All()
	for i := range all {
		switch all[i].Message {
		case "jwks fetch failed", "jwks fetch panicked", "jwks keys empty", "jwks keys updated":
			n++
		}
	}
	return n
}

func waitFetches(t *testing.T, logs *observer.ObservedLogs, n int) {
	t.Helper()
	require.Eventually(t, func() bool { return fetchCount(logs) >= n }, 3*time.Second, 5*time.Millisecond,
		"want %d completed fetches", n)
}

func linesOf(logs *observer.ObservedLogs, msg string) []observer.LoggedEntry {
	return logs.FilterMessage(msg).All()
}

// requireCode returns the fields of the *ValidationError, as a value, so
// that a caller can ignore it.
func requireCode(t *testing.T, err error, code ErrCode) ValidationError {
	t.Helper()
	require.Error(t, err)
	var ve *ValidationError
	require.True(t, errors.As(err, &ve), "error %v is not a *ValidationError", err)
	require.Equal(t, code, ve.Code)
	return *ve
}

func fieldOf(e observer.LoggedEntry, key string) (any, bool) {
	v, ok := e.ContextMap()[key]
	return v, ok
}
