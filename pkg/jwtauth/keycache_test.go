package jwtauth

import (
	"bytes"
	"context"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/amagioss/opentams/pkg/jwtauth/jwtauthtest"
)

func waitJWKSWaiting(t *testing.T, idp *jwtauthtest.IdP, n int64) {
	t.Helper()
	require.Eventually(t, func() bool { return idp.JWKSWaiting() == n }, 3*time.Second, 5*time.Millisecond,
		"want %d JWKS requests waiting", n)
}

func errorField(t *testing.T, e observer.LoggedEntry) string {
	t.Helper()
	v, ok := fieldOf(e, "error")
	require.True(t, ok, "line %q has no error field", e.Message)
	s, ok := v.(string)
	require.True(t, ok)
	return s
}

// TC-MIA-070: a cold cache fetches once and the request succeeds
func Test_TC_MIA_070_ColdCacheFetchesOnce(t *testing.T) {
	e := newCacheEnv(t)
	_, err := e.validate(tokenOf(e.idp, "k1"))
	require.NoError(t, err)
	assert.EqualValues(t, 1, e.idp.DiscoveryHits())
	assert.EqualValues(t, 1, e.idp.JWKSHits())
}

// TC-MIA-071: a fresh cache does not fetch
func Test_TC_MIA_071_FreshCacheNoFetch(t *testing.T) {
	e := newCacheEnv(t)
	token := tokenOf(e.idp, "k1")
	for range 100 {
		_, err := e.validate(token)
		require.NoError(t, err)
	}
	e.clk.Advance(testTTL*4/5 - time.Second)
	for range 100 {
		_, err := e.validate(token)
		require.NoError(t, err)
	}
	assert.EqualValues(t, 1, e.idp.JWKSHits())
}

// TC-MIA-072: due keys answer at once and refresh in the background
func Test_TC_MIA_072_DueKeysRefreshInBackground(t *testing.T) {
	e := newCacheEnv(t)
	e.warm(t)
	token := tokenOf(e.idp, "k1")
	e.clk.Advance(testTTL*4/5 + time.Second)
	release := e.idp.Gate()
	defer release()

	start := time.Now()
	_, err := e.validate(token)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 100*time.Millisecond)
	waitJWKSWaiting(t, e.idp, 1)
	release()
	require.Eventually(t, func() bool { return e.idp.JWKSHits() == 2 }, 2*time.Second, 5*time.Millisecond)
}

// TC-MIA-073: keys stop at 4 x TTL, and the ERROR line comes only after the wait
func Test_TC_MIA_073_KeysExpireAtStaleLimit(t *testing.T) {
	t.Run("IdP fails", func(t *testing.T) {
		e := newCacheEnv(t)
		e.warm(t)
		warmAt := e.clk.Now()
		token := tokenOf(e.idp, "k1")
		e.idp.FailJWKS(http.StatusInternalServerError)
		e.clk.Advance(4 * testTTL)

		_, err := e.validate(token)
		ve := requireCode(t, err, ErrKeysUnavailable)
		assert.Equal(t, 30*time.Second, ve.RetryAfter)
		assert.EqualValues(t, 2, e.idp.JWKSHits())
		_, err = e.validate(token)
		ve = requireCode(t, err, ErrKeysUnavailable)
		assert.Equal(t, 30*time.Second, ve.RetryAfter)
		assert.EqualValues(t, 2, e.idp.JWKSHits())

		lines := linesOf(e.logs, "jwks keys expired")
		require.Len(t, lines, 1)
		assert.Equal(t, zapcore.ErrorLevel, lines[0].Level)
		m := lines[0].ContextMap()
		assert.Equal(t, "a", m["issuer"])
		assert.Equal(t, e.idp.IssuerURL(), m["issuer_url"])
		assert.Equal(t, warmAt.UTC().Format(time.RFC3339), m["last_success"])
		assert.NotEmpty(t, m["last_error"])

		e.idp.FailJWKS(0)
		e.clk.Advance(31 * time.Second)
		_, err = e.validate(token)
		require.NoError(t, err)

		e.idp.FailJWKS(http.StatusInternalServerError)
		e.clk.Advance(4 * testTTL)
		_, err = e.validate(token)
		requireCode(t, err, ErrKeysUnavailable)
		assert.Len(t, linesOf(e.logs, "jwks keys expired"), 2)
	})
	t.Run("idle issuer, IdP healthy", func(t *testing.T) {
		e := newCacheEnv(t)
		e.warm(t)
		token := tokenOf(e.idp, "k1")
		e.clk.Advance(8 * testTTL)
		_, err := e.validate(token)
		require.NoError(t, err)
		assert.EqualValues(t, 2, e.idp.JWKSHits())
		assert.Empty(t, linesOf(e.logs, "jwks keys expired"))
	})
	t.Run("IdP slow", func(t *testing.T) {
		e := newCacheEnv(t)
		e.warm(t)
		token := tokenOf(e.idp, "k1")
		release := e.idp.Gate()
		defer release()
		e.clk.Advance(4 * testTTL)
		start := time.Now()
		_, err := e.validate(token)
		elapsed := time.Since(start)
		ve := requireCode(t, err, ErrKeysUnavailable)
		assert.Equal(t, 5*time.Second, ve.RetryAfter)
		assert.GreaterOrEqual(t, elapsed, 200*time.Millisecond)
		lines := linesOf(e.logs, "jwks keys expired")
		require.Len(t, lines, 1)
		assert.Equal(t, "", lines[0].ContextMap()["last_error"])
	})
}

// TC-MIA-074: each fetch does discovery
func Test_TC_MIA_074_EachFetchDoesDiscovery(t *testing.T) {
	e := newCacheEnv(t)
	e.warm(t)
	e.clk.Advance(31 * time.Second)
	k2 := e.idp.AddKey("")
	_, err := e.validate(tokenOf(e.idp, k2))
	require.NoError(t, err)
	assert.EqualValues(t, 2, e.idp.DiscoveryHits())
	assert.EqualValues(t, 2, e.idp.JWKSHits())
}

// TC-MIA-075: a discovery issuer mismatch is a fetch error
func Test_TC_MIA_075_DiscoveryIssuerMismatch(t *testing.T) {
	e := newCacheEnv(t)
	e.idp.SetDiscoveryIssuer("https://other.example.com")
	_, err := e.validate(tokenOf(e.idp, "k1"))
	requireCode(t, err, ErrKeysUnavailable)
	lines := linesOf(e.logs, "jwks fetch failed")
	require.Len(t, lines, 1)
	assert.Equal(t, zapcore.WarnLevel, lines[0].Level)
	assert.Contains(t, errorField(t, lines[0]), "issuer mismatch")
	assert.Zero(t, e.idp.JWKSHits())
}

// TC-MIA-076: an https issuer with an http JWKS URL is a fetch error
func Test_TC_MIA_076_HTTPJWKSURIRefused(t *testing.T) {
	e := newCacheEnv(t)
	e.idp.SetJWKSURI("http://" + strings.TrimPrefix(e.idp.IssuerURL(), "https://") + "/jwks")
	_, err := e.validate(tokenOf(e.idp, "k1"))
	requireCode(t, err, ErrKeysUnavailable)
	assert.Zero(t, e.idp.JWKSHits())
}

// TC-MIA-077: the fetch continues after the request stops waiting
func Test_TC_MIA_077_FetchOutlivesRequest(t *testing.T) {
	rows := []struct {
		name    string
		ctx     func() (context.Context, context.CancelFunc)
		minTime time.Duration
		maxTime time.Duration
	}{
		{"wait deadline", func() (context.Context, context.CancelFunc) {
			return context.WithCancel(context.Background())
		}, 200 * time.Millisecond, time.Second},
		{"request cancelled", func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 50*time.Millisecond)
		}, 0, 200 * time.Millisecond},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			e := newCacheEnv(t)
			release := e.idp.Gate()
			defer release()
			token := tokenOf(e.idp, "k1")
			ctx, cancel := r.ctx()
			defer cancel()
			start := time.Now()
			_, err := e.v.Validate(ctx, token)
			elapsed := time.Since(start)
			ve := requireCode(t, err, ErrKeysUnavailable)
			assert.Equal(t, 5*time.Second, ve.RetryAfter)
			assert.GreaterOrEqual(t, elapsed, r.minTime)
			assert.Less(t, elapsed, r.maxTime)

			release()
			require.Eventually(t, func() bool {
				_, err := e.validate(token)
				return err == nil
			}, 2*time.Second, 10*time.Millisecond)
			assert.EqualValues(t, 1, e.idp.JWKSHits())
		})
	}
}

// TC-MIA-078: the fetch timeout
func Test_TC_MIA_078_FetchTimeout(t *testing.T) {
	e := newCacheEnv(t, WithTimingsForTest(300*time.Millisecond, 2*time.Second, 30*time.Second))
	release := e.idp.Gate()
	t.Cleanup(release)
	start := time.Now()
	_, err := e.validate(tokenOf(e.idp, "k1"))
	elapsed := time.Since(start)
	ve := requireCode(t, err, ErrKeysUnavailable)
	assert.Equal(t, 30*time.Second, ve.RetryAfter)
	assert.GreaterOrEqual(t, elapsed, 300*time.Millisecond)
	assert.Less(t, elapsed, 1500*time.Millisecond)
	lines := linesOf(e.logs, "jwks fetch failed")
	require.Len(t, lines, 1)
	assert.Contains(t, errorField(t, lines[0]), "context deadline exceeded")
}

func oversizedJWKS(t *testing.T, idp *jwtauthtest.IdP) []byte {
	t.Helper()
	resp, err := idp.Client().Get(idp.IssuerURL() + "/jwks")
	require.NoError(t, err)
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, err = buf.ReadFrom(resp.Body)
	require.NoError(t, err)
	return append(buf.Bytes(), bytes.Repeat([]byte(" "), 2<<20)...)
}

// TC-MIA-080: a JWKS body of more than 1 MiB fails
func Test_TC_MIA_080_JWKSBodyLimit(t *testing.T) {
	e := newCacheEnv(t)
	body := oversizedJWKS(t, e.idp)
	e.idp.SetJWKSBody(body)
	_, err := e.validate(tokenOf(e.idp, "k1"))
	requireCode(t, err, ErrKeysUnavailable)
	lines := linesOf(e.logs, "jwks fetch failed")
	require.Len(t, lines, 1)
	assert.Contains(t, errorField(t, lines[0]), "jwks: response body exceeds 1 MiB")
}

// TC-MIA-082: WithHTTPClient keeps the limit and does not change the client
func Test_TC_MIA_082_GivenClientKeepsLimit(t *testing.T) {
	idp := jwtauthtest.NewIdP(t)
	client := idp.Client()
	transport := client.Transport
	e := newCacheEnvFor(t, idp, client)
	assert.Same(t, transport, client.Transport)
	e.idp.SetJWKSBody(oversizedJWKS(t, idp))
	_, err := e.validate(tokenOf(e.idp, "k1"))
	requireCode(t, err, ErrKeysUnavailable)
	lines := linesOf(e.logs, "jwks fetch failed")
	require.Len(t, lines, 1)
	assert.Contains(t, errorField(t, lines[0]), "jwks: response body exceeds 1 MiB")
}

// TC-MIA-083: concurrent requests on a cold cache share one fetch
func Test_TC_MIA_083_ColdCacheSharesOneFetch(t *testing.T) {
	e := newCacheEnv(t, timingsWithWait(5*time.Second))
	release := e.idp.Gate()
	defer release()
	token := tokenOf(e.idp, "k1")
	const workers = 50
	errs := make(chan error, workers)
	for range workers {
		go func() {
			_, err := e.validate(token)
			errs <- err
		}()
	}
	waitJWKSWaiting(t, e.idp, 1)
	release()
	for range workers {
		assert.NoError(t, <-errs)
	}
	assert.EqualValues(t, 1, e.idp.JWKSHits())
}

// TC-MIA-084: a kid miss does not block requests with a known kid
func Test_TC_MIA_084_KidMissDoesNotBlockKnownKid(t *testing.T) {
	e := newCacheEnv(t, timingsWithWait(5*time.Second))
	e.warm(t)
	e.clk.Advance(31 * time.Second)
	k2 := e.idp.AddKey("")
	tok1, tok2 := tokenOf(e.idp, "k1"), tokenOf(e.idp, k2)
	release := e.idp.Gate()
	defer release()

	const workers = 50
	errs2 := make(chan error, workers)
	for range workers {
		go func() {
			_, err := e.validate(tok2)
			errs2 <- err
		}()
	}
	waitJWKSWaiting(t, e.idp, 1)

	type result struct {
		err     error
		elapsed time.Duration
	}
	res1 := make(chan result, workers)
	start := time.Now()
	for range workers {
		go func() {
			_, err := e.validate(tok1)
			res1 <- result{err, time.Since(start)}
		}()
	}
	for range workers {
		r := <-res1
		assert.NoError(t, r.err)
		assert.Less(t, r.elapsed, time.Second)
	}
	assert.EqualValues(t, 1, e.idp.JWKSWaiting(), "the gate is still held")
	release()
	for range workers {
		assert.NoError(t, <-errs2)
	}
	assert.EqualValues(t, 2, e.idp.JWKSHits())
}

// TC-MIA-085: a failed fetch keeps the old keys and does not extend them
func Test_TC_MIA_085_FailureKeepsOldKeys(t *testing.T) {
	e := newCacheEnv(t)
	e.warm(t)
	token := tokenOf(e.idp, "k1")
	e.idp.FailJWKS(http.StatusInternalServerError)

	e.clk.Advance(testTTL + time.Second)
	_, err := e.validate(token)
	require.NoError(t, err)
	assert.EqualValues(t, 2, e.idp.JWKSHits())
	assert.Len(t, linesOf(e.logs, "jwks fetch failed"), 1)

	e.clk.Advance(2*testTTL - time.Second)
	before := fetchCount(e.logs)
	start := time.Now()
	_, err = e.validate(token)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 100*time.Millisecond)
	waitFetches(t, e.logs, before+1)
	assert.EqualValues(t, 3, e.idp.JWKSHits())

	e.clk.Advance(testTTL)
	_, err = e.validate(token)
	requireCode(t, err, ErrKeysUnavailable)
}

// TC-MIA-086: an empty key set removes the keys
func Test_TC_MIA_086_EmptySetRemovesKeys(t *testing.T) {
	t.Run("empty set", func(t *testing.T) {
		reg := prometheus.NewRegistry()
		e := newCacheEnv(t, WithMetrics(reg, "auth"))
		e.warm(t)
		token := tokenOf(e.idp, "k1")
		success := func() float64 {
			return metricValue(t, reg, "auth_jwks_fetch_total", map[string]string{"issuer": "a", "result": "success"})
		}
		before := success()
		e.idp.SetJWKSBody([]byte(`{"keys":[]}`))
		e.clk.Advance(testTTL*4/5 + time.Second)
		n := fetchCount(e.logs)
		_, err := e.validate(token)
		require.NoError(t, err)
		waitFetches(t, e.logs, n+1)
		assert.EqualValues(t, 2, e.idp.JWKSHits())

		_, err = e.validate(token)
		ve := requireCode(t, err, ErrKeysUnavailable)
		assert.Equal(t, 30*time.Second, ve.RetryAfter)
		empty := linesOf(e.logs, "jwks keys empty")
		require.Len(t, empty, 1)
		assert.Equal(t, zapcore.WarnLevel, empty[0].Level)
		assert.Empty(t, linesOf(e.logs, "jwks keys expired"))
		assert.InDelta(t, before+1, success(), 0)

		e.idp.SetJWKSBody(nil)
		e.clk.Advance(31 * time.Second)
		_, err = e.validate(token)
		require.NoError(t, err)
		assert.EqualValues(t, 3, e.idp.JWKSHits())
	})
	t.Run("only unsupported key types", func(t *testing.T) {
		e := newCacheEnv(t)
		e.warm(t)
		token := tokenOf(e.idp, "k1")
		e.idp.SetJWKSBody([]byte(`{"keys":[{"kty":"XYZ","kid":"u"}]}`))
		e.clk.Advance(testTTL + time.Second)
		_, err := e.validate(token)
		require.NoError(t, err)
		assert.Len(t, linesOf(e.logs, "jwks fetch failed"), 1)
	})
}

// TC-MIA-088: the cooldown after a success
func Test_TC_MIA_088_CooldownAfterSuccess(t *testing.T) {
	e := newCacheEnv(t)
	e.warm(t)
	token := e.idp.Sign("k1", claimsOf(e.idp, nil), map[string]any{"kid": "zz"})
	for _, at := range []time.Duration{10 * time.Second, 10 * time.Second} {
		e.clk.Advance(at)
		_, err := e.validate(token)
		requireCode(t, err, ErrUnknownKID)
		assert.EqualValues(t, 1, e.idp.JWKSHits())
	}
	e.clk.Advance(11 * time.Second)
	_, err := e.validate(token)
	requireCode(t, err, ErrUnknownKID)
	assert.EqualValues(t, 2, e.idp.JWKSHits())
}

// TC-MIA-089: the cooldown after a failure, and Retry-After 30
func Test_TC_MIA_089_CooldownAfterFailure(t *testing.T) {
	e := newCacheEnv(t)
	e.idp.FailJWKS(http.StatusInternalServerError)
	token := tokenOf(e.idp, "k1")
	_, err := e.validate(token)
	ve := requireCode(t, err, ErrKeysUnavailable)
	assert.Equal(t, 30*time.Second, ve.RetryAfter)
	assert.EqualValues(t, 1, e.idp.JWKSHits())
	for range 100 {
		_, err := e.validate(token)
		ve := requireCode(t, err, ErrKeysUnavailable)
		require.Equal(t, 30*time.Second, ve.RetryAfter)
	}
	assert.EqualValues(t, 1, e.idp.JWKSHits())
	e.clk.Advance(31 * time.Second)
	_, err = e.validate(token)
	requireCode(t, err, ErrKeysUnavailable)
	assert.EqualValues(t, 2, e.idp.JWKSHits())
}

// TC-MIA-090: Retry-After 5 while a fetch runs
func Test_TC_MIA_090_RetryAfterWhileFetchRuns(t *testing.T) {
	e := newCacheEnv(t, timingsWithWait(100*time.Millisecond))
	release := e.idp.Gate()
	defer release()
	_, err := e.validate(tokenOf(e.idp, "k1"))
	ve := requireCode(t, err, ErrKeysUnavailable)
	assert.Equal(t, 5*time.Second, ve.RetryAfter)
}

// TC-MIA-092: a removed key fails only after the swap
func Test_TC_MIA_092_RemovedKeyFailsAfterSwap(t *testing.T) {
	e := newCacheEnv(t)
	e.warm(t)
	tok1 := tokenOf(e.idp, "k1")
	e.idp.RemoveKey("k1")
	k2 := e.idp.AddKey("")
	tok2 := tokenOf(e.idp, k2)
	e.clk.Advance(31 * time.Second)

	_, err := e.validate(tok1)
	require.NoError(t, err)
	_, err = e.validate(tok2)
	require.NoError(t, err)
	_, err = e.validate(tok1)
	requireCode(t, err, ErrUnknownKID)
}

// TC-MIA-093: swaps during validations have no data race.
// The run ends when 6 fetches have completed (10 s deadline), not after a
// fixed time, so it does not depend on scheduler speed.
func Test_TC_MIA_093_SwapsDuringValidations(t *testing.T) {
	e := newCacheEnv(t, WithTimingsForTest(time.Second, 200*time.Millisecond, 0))
	e.warm(t)
	token := tokenOf(e.idp, "k1")
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var failures atomic.Int64
	const wantFetches = 6
	baseFetches := fetchCount(e.logs)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := e.validate(token); err != nil {
					failures.Add(1)
					t.Errorf("Validate: %v", err)
					return
				}
				runtime.Gosched()
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(stop)
		deadline := time.Now().Add(10 * time.Second)
		for fetchCount(e.logs)-baseFetches < wantFetches && time.Now().Before(deadline) {
			e.idp.AddKey("ES256")
			hits, fetches := e.idp.JWKSHits(), fetchCount(e.logs)
			e.clk.Advance(testTTL + time.Second)
			// Wait for the hit and for the publish: an advance while the
			// fetch still runs is absorbed by that fetch and starts none.
			waitEnd := time.Now().Add(time.Second)
			for (e.idp.JWKSHits() == hits || fetchCount(e.logs) == fetches) && time.Now().Before(waitEnd) {
				time.Sleep(time.Millisecond)
			}
		}
	}()
	<-done
	wg.Wait()
	completed := fetchCount(e.logs) - baseFetches
	t.Logf("JWKS hits: %d, fetches completed: %d", e.idp.JWKSHits(), completed)
	assert.Zero(t, failures.Load())
	assert.GreaterOrEqual(t, completed, wantFetches, "fetches completed before the 10 s deadline")
	assert.Greater(t, e.idp.JWKSHits(), int64(5))
}

type panicTransport struct{ base http.RoundTripper }

func (p panicTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/jwks" {
		panic("boom")
	}
	return p.base.RoundTrip(r)
}

// TC-MIA-094: a panic in the fetch is contained
func Test_TC_MIA_094_FetchPanicContained(t *testing.T) {
	idp := jwtauthtest.NewIdP(t)
	reg := prometheus.NewRegistry()
	client := &http.Client{Transport: panicTransport{base: idp.Client().Transport}}
	e := newCacheEnvFor(t, idp, client, WithMetrics(reg, "auth"))
	token := tokenOf(idp, "k1")

	_, err := e.validate(token)
	requireCode(t, err, ErrKeysUnavailable)
	e.clk.Advance(31 * time.Second)
	_, err = e.validate(token)
	requireCode(t, err, ErrKeysUnavailable)

	assert.InDelta(t, 2, metricValue(t, reg, "auth_jwks_fetch_total", map[string]string{"issuer": "a", "result": "panic"}), 0)
	lines := linesOf(e.logs, "jwks fetch panicked")
	require.Len(t, lines, 2)
	for _, l := range lines {
		assert.Equal(t, zapcore.ErrorLevel, l.Level)
		m := l.ContextMap()
		assert.Equal(t, "boom", m["panic"])
		stack, _ := m["stack"].(string)
		assert.Contains(t, stack, "RoundTrip")
	}
	assert.Empty(t, linesOf(e.logs, "jwks fetch failed"))
	assert.EqualValues(t, 2, idp.DiscoveryHits())
}

// TC-MIA-095: Cache-Control has no effect
func Test_TC_MIA_095_CacheControlIgnored(t *testing.T) {
	e := newCacheEnv(t)
	e.idp.SetHeader("Cache-Control", "max-age=1")
	e.idp.SetHeader("Expires", "Thu, 01 Jan 1970 00:00:00 GMT")
	e.warm(t)
	token := tokenOf(e.idp, "k1")
	e.clk.Advance(10 * time.Second)
	for range 10 {
		_, err := e.validate(token)
		require.NoError(t, err)
	}
	assert.EqualValues(t, 1, e.idp.JWKSHits())
}

// TC-MIA-096: Prefetch returns at once and fetches once for each issuer
func Test_TC_MIA_096_Prefetch(t *testing.T) {
	client := &http.Client{}
	a := jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	b := jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	releaseA, releaseB := a.Gate(), b.Gate()
	defer releaseA()
	defer releaseB()
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", a), issuerOf(t, "b", b)},
		WithHTTPClient(client), timingsWithWait(5*time.Second))
	require.NoError(t, err)

	start := time.Now()
	v.Prefetch(context.Background())
	assert.Less(t, time.Since(start), 100*time.Millisecond)
	waitJWKSWaiting(t, a, 1)
	waitJWKSWaiting(t, b, 1)

	token := tokenOf(a, "k1")
	done := make(chan error, 1)
	go func() {
		_, err := v.Validate(context.Background(), token)
		done <- err
	}()
	releaseA()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Validate did not return")
	}
	assert.EqualValues(t, 1, a.JWKSHits())
}

// TC-MIA-097: a token without kid
func Test_TC_MIA_097_TokenWithoutKid(t *testing.T) {
	noKid := map[string]any{"kid": nil}
	t.Run("one key", func(t *testing.T) {
		e := newCacheEnv(t)
		e.warm(t)
		_, err := e.validate(e.idp.Sign("k1", claimsOf(e.idp, nil), noKid))
		require.NoError(t, err)
		assert.EqualValues(t, 1, e.idp.JWKSHits())
	})
	t.Run("two keys", func(t *testing.T) {
		idp := jwtauthtest.NewIdP(t)
		idp.AddKey("")
		e := newCacheEnvFor(t, idp, idp.Client())
		e.warm(t)
		_, err := e.validate(idp.Sign("k1", claimsOf(idp, nil), noKid))
		requireCode(t, err, ErrInvalid)
		assert.EqualValues(t, 1, idp.JWKSHits())
	})
	t.Run("two keys after cooldown", func(t *testing.T) {
		idp := jwtauthtest.NewIdP(t)
		idp.AddKey("")
		e := newCacheEnvFor(t, idp, idp.Client())
		e.warm(t)
		e.clk.Advance(31 * time.Second)
		_, err := e.validate(idp.Sign("k1", claimsOf(idp, nil), noKid))
		requireCode(t, err, ErrInvalid)
		assert.EqualValues(t, 1, idp.JWKSHits())
	})
	t.Run("empty kid is a kid", func(t *testing.T) {
		e := newCacheEnv(t)
		e.warm(t)
		_, err := e.validate(e.idp.Sign("k1", claimsOf(e.idp, nil), map[string]any{"kid": ""}))
		requireCode(t, err, ErrUnknownKID)
		assert.EqualValues(t, 1, e.idp.JWKSHits())
	})
	t.Run("null kid is a kid miss after cooldown", func(t *testing.T) {
		e := newCacheEnv(t)
		e.warm(t)
		e.clk.Advance(31 * time.Second)
		_, err := e.validate(e.idp.Sign("k1", claimsOf(e.idp, nil), map[string]any{"kid": jsonNull{}}))
		requireCode(t, err, ErrUnknownKID)
		assert.EqualValues(t, 2, e.idp.JWKSHits())
	})
}

// TC-MIA-098: a slow IdP does not delay another issuer
func Test_TC_MIA_098_SlowIdPDoesNotDelayOther(t *testing.T) {
	client := &http.Client{}
	a := jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	b := jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", a), issuerOf(t, "b", b)},
		WithHTTPClient(client), timingsWithWait(5*time.Second))
	require.NoError(t, err)
	tokA, tokB := tokenOf(a, "k1"), tokenOf(b, "k1")
	_, err = v.Validate(context.Background(), tokB)
	require.NoError(t, err)

	release := a.Gate()
	defer release()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = v.Validate(context.Background(), tokA)
	}()
	waitJWKSWaiting(t, a, 1)
	start := time.Now()
	_, err = v.Validate(context.Background(), tokB)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 100*time.Millisecond)
	select {
	case <-done:
		t.Fatal("the call for A returned before the release")
	default:
	}
	release()
	<-done
}

// TC-MIA-099: stale keys wait for a refresh
func Test_TC_MIA_099_StaleKeysWaitForRefresh(t *testing.T) {
	stale := func(t *testing.T) *cacheEnv {
		t.Helper()
		e := newCacheEnv(t)
		e.warm(t)
		e.clk.Advance(testTTL + time.Second)
		return e
	}
	t.Run("1 removed key", func(t *testing.T) {
		e := stale(t)
		tok1 := tokenOf(e.idp, "k1")
		e.idp.RemoveKey("k1")
		e.idp.AddKey("")
		_, err := e.validate(tok1)
		requireCode(t, err, ErrUnknownKID)
		assert.EqualValues(t, 2, e.idp.JWKSHits())
	})
	t.Run("2 new key", func(t *testing.T) {
		e := stale(t)
		e.idp.RemoveKey("k1")
		k2 := e.idp.AddKey("")
		_, err := e.validate(tokenOf(e.idp, k2))
		require.NoError(t, err)
		assert.EqualValues(t, 2, e.idp.JWKSHits())
	})
	t.Run("3 slow refresh", func(t *testing.T) {
		e := stale(t)
		token := tokenOf(e.idp, "k1")
		release := e.idp.Gate()
		defer release()
		start := time.Now()
		_, err := e.validate(token)
		elapsed := time.Since(start)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, elapsed, 200*time.Millisecond)
		assert.Less(t, elapsed, time.Second)
		assert.EqualValues(t, 1, e.idp.JWKSWaiting())
	})
	t.Run("4 failed refresh", func(t *testing.T) {
		e := stale(t)
		token := tokenOf(e.idp, "k1")
		e.idp.FailJWKS(http.StatusInternalServerError)
		_, err := e.validate(token)
		require.NoError(t, err)
		assert.EqualValues(t, 2, e.idp.JWKSHits())
		assert.Len(t, linesOf(e.logs, "jwks fetch failed"), 1)
		for _, l := range e.logs.All() {
			assert.NotEqual(t, zapcore.ErrorLevel, l.Level, l.Message)
		}
	})
	t.Run("5 cooldown after failure", func(t *testing.T) {
		e := stale(t)
		token := tokenOf(e.idp, "k1")
		e.idp.FailJWKS(http.StatusInternalServerError)
		_, err := e.validate(token)
		require.NoError(t, err)
		start := time.Now()
		_, err = e.validate(token)
		require.NoError(t, err)
		assert.Less(t, time.Since(start), 50*time.Millisecond)
		assert.EqualValues(t, 2, e.idp.JWKSHits())
	})
	t.Run("6 and 7 no wait after a failure", func(t *testing.T) {
		e := stale(t)
		token := tokenOf(e.idp, "k1")
		e.idp.FailJWKS(http.StatusInternalServerError)
		_, err := e.validate(token)
		require.NoError(t, err)
		e.idp.FailJWKS(0)
		e.idp.RemoveKey("k1")
		e.idp.AddKey("")
		e.clk.Advance(31 * time.Second)
		release := e.idp.Gate()
		defer release()

		start := time.Now()
		_, err = e.validate(token)
		require.NoError(t, err)
		assert.Less(t, time.Since(start), 50*time.Millisecond)
		waitJWKSWaiting(t, e.idp, 1)

		hits := e.idp.JWKSHits()
		n := fetchCount(e.logs)
		release()
		waitFetches(t, e.logs, n+1)
		assert.Equal(t, hits, e.idp.JWKSHits())
		_, err = e.validate(token)
		requireCode(t, err, ErrUnknownKID)
	})
}
