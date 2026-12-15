package jwtauth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/amagioss/opentams/pkg/jwtauth/jwtauthtest"
)

// TC-MIA-050: the result rank of the candidates
func Test_TC_MIA_050_CandidateRank(t *testing.T) {
	ranked := []ErrCode{ErrKeysUnavailable, ErrUnknownKID, ErrExpired, ErrInvalid}
	for i, hi := range ranked {
		for _, lo := range ranked[i+1:] {
			t.Run(string(hi)+" over "+string(lo), func(t *testing.T) {
				h := &ValidationError{Code: hi, Issuer: "h"}
				l := &ValidationError{Code: lo, Issuer: "l"}
				assert.Same(t, h, higher(h, l))
				assert.Same(t, h, higher(l, h))
			})
		}
		t.Run(string(hi)+" same class", func(t *testing.T) {
			first := &ValidationError{Code: hi, Issuer: "first"}
			second := &ValidationError{Code: hi, Issuer: "second"}
			assert.Same(t, first, higher(first, second))
		})
	}
	t.Run("fold", func(t *testing.T) {
		var worst *ValidationError
		for _, e := range []*ValidationError{
			{Code: ErrInvalid, Issuer: "a"}, {Code: ErrUnknownKID, Issuer: "b"},
			{Code: ErrKeysUnavailable, Issuer: "c"}, {Code: ErrUnknownKID, Issuer: "d"},
		} {
			worst = higher(worst, e)
		}
		assert.Equal(t, ErrKeysUnavailable, worst.Code)
		assert.Equal(t, "c", worst.Issuer)
	})
	t.Run("fold same class", func(t *testing.T) {
		var worst *ValidationError
		for _, name := range []string{"a", "b", "c"} {
			worst = higher(worst, &ValidationError{Code: ErrInvalid, Issuer: name})
		}
		assert.Equal(t, "a", worst.Issuer)
	})
}

// TC-MIA-079: the default client uses a clone of the standard transport
func Test_TC_MIA_079_DefaultTransportClone(t *testing.T) {
	c := newFetchClient(nil)
	lt, ok := c.Transport.(bodyLimitTransport)
	require.True(t, ok, "transport is %T", c.Transport)
	assert.EqualValues(t, 1<<20, lt.limit)
	base, ok := lt.base.(*http.Transport)
	require.True(t, ok, "base is %T", lt.base)
	assert.NotSame(t, http.DefaultTransport, base)
	assert.NotNil(t, base.Proxy)
	assert.Equal(t, 10*time.Second, base.TLSHandshakeTimeout)
	assert.Zero(t, c.Timeout)
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (c *countingReader) Close() error { return nil }

// TC-MIA-081: the body limit reads at most limit + 1 bytes
func Test_TC_MIA_081_BodyLimitReadsAtMostLimitPlusOne(t *testing.T) {
	const limit = 1 << 20
	t.Run("2 MiB", func(t *testing.T) {
		src := &countingReader{r: bytes.NewReader(make([]byte, 2<<20))}
		_, err := io.ReadAll(newLimitedBody(src, limit))
		require.ErrorIs(t, err, errBodyTooLarge)
		assert.LessOrEqual(t, src.n, int64(limit+1))
	})
	t.Run("exactly 1 MiB", func(t *testing.T) {
		src := &countingReader{r: bytes.NewReader(make([]byte, limit))}
		b, err := io.ReadAll(newLimitedBody(src, limit))
		require.NoError(t, err)
		assert.Len(t, b, limit)
	})
	assert.EqualError(t, errBodyTooLarge, "jwks: response body exceeds 1 MiB")
}

func newTestCache(fetch func(context.Context) (any, error)) *keyCache {
	clk := newTestClock()
	return newKeyCache(keyCacheConfig{
		name:      "a",
		issuerURL: "https://idp.example.com",
		ttl:       testTTL,
		tm:        defaultTimings(),
		now:       clk.Now,
		fetch:     fetch,
		log:       zap.NewNop(),
	})
}

// TC-MIA-087: fetch results: failures, and the empty set
func Test_TC_MIA_087_FetchResults(t *testing.T) {
	rows := []struct {
		name    string
		fetch   func(context.Context) (any, error)
		wantErr string
	}{
		{"nil nil", func(context.Context) (any, error) { return nil, nil }, "jwks: fetch returned no keys"},
		{"empty set", func(context.Context) (any, error) { return jwk.NewSet(), nil }, ""},
		{"string", func(context.Context) (any, error) { return "x", nil }, "jwks: key provider returned string, want jwk.Set"},
		{"error", func(context.Context) (any, error) { return nil, errors.New("boom") }, "jwks: fetch https://idp.example.com: boom"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			c := newTestCache(r.fetch)
			set, kids, err := c.fetchKeys(context.Background())
			c.publish(set, kids, err, time.Millisecond)
			s := c.cur.Load()
			if r.wantErr == "" {
				require.NoError(t, s.lastErr)
				require.NotNil(t, s.set)
				assert.Zero(t, s.set.Len())
				assert.NotNil(t, s.kids)
				assert.Empty(t, s.kids)
				return
			}
			require.EqualError(t, s.lastErr, r.wantErr)
			assert.Nil(t, s.set)
		})
	}
	t.Run("publish nil set and no error", func(t *testing.T) {
		c := newTestCache(nil)
		old := jwk.NewSet()
		c.cur.Store(&snapshot{set: old, kids: []string{}})
		c.publish(nil, nil, nil, 0)
		s := c.cur.Load()
		require.EqualError(t, s.lastErr, "jwks: fetch returned no keys")
		assert.Same(t, old, s.set)
	})
}

// TC-MIA-091: the refresh examines the cooldown again
func Test_TC_MIA_091_RefreshChecksCooldown(t *testing.T) {
	var calls atomic.Int64
	c := newTestCache(func(context.Context) (any, error) {
		calls.Add(1)
		return jwk.NewSet(), nil
	})
	s := &snapshot{cooldownUntil: c.now().Add(10 * time.Second)}
	c.cur.Store(s)
	c.refresh(context.Background())
	assert.Zero(t, calls.Load())
	assert.Same(t, s, c.cur.Load())
}

// TC-MIA-090: Retry-After is 5 s when the wait ends before the started fetch
// marks itself as running. GOMAXPROCS(1) keeps the fetch goroutine from
// running before keys returns.
func Test_TC_MIA_090_RetryAfterFetchJustStarted(t *testing.T) {
	rows := []struct {
		name     string
		ctx      func() context.Context
		deadline func() time.Time
	}{
		{"deadline passed", context.Background, func() time.Time { return time.Now().Add(-time.Second) }},
		{"request cancelled", func() context.Context {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx
		}, func() time.Time { return time.Now().Add(time.Minute) }},
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			for range 20 {
				gate := make(chan struct{})
				c := newTestCache(func(context.Context) (any, error) {
					<-gate
					return nil, errors.New("closed")
				})
				_, verr := c.keys(r.ctx(), "k1", true, r.deadline())
				close(gate)
				require.NotNil(t, verr)
				require.Equal(t, ErrKeysUnavailable, verr.Code)
				require.Equal(t, 5*time.Second, verr.RetryAfter)
			}
		})
	}
}

// TC-MIA-073: "jwks keys expired" comes once for each expired key set, also
// when a request reports an old set after a newer set was published.
func Test_TC_MIA_073_ExpiredLogOncePerKeySet(t *testing.T) {
	c := newTestCache(nil)
	log, logs := newLogs()
	c.log = log
	expired := func() int { return len(linesOf(logs, "jwks keys expired")) }

	c.publish(jwk.NewSet(), []string{"k1"}, nil, 0)
	first := c.cur.Load()
	c.reportExpired(first)
	c.reportExpired(first)
	require.Equal(t, 1, expired(), "one line for the first expired set")

	c.publish(nil, nil, errors.New("boom"), 0)
	c.reportExpired(c.cur.Load())
	require.Equal(t, 1, expired(), "a failed fetch keeps the same key set")

	c.publish(jwk.NewSet(), []string{"k1"}, nil, 0)
	second := c.cur.Load()
	c.reportExpired(first)
	require.Equal(t, 1, expired(), "a late report of the replaced set writes no line")

	c.reportExpired(second)
	require.Equal(t, 2, expired(), "the next expired set writes its own line")
	c.reportExpired(second)
	assert.Equal(t, 2, expired())
}

type countingValidator struct {
	inner tokenValidator
	calls atomic.Int64
}

func (c *countingValidator) ValidateToken(ctx context.Context, token string) (any, error) {
	c.calls.Add(1)
	return c.inner.ValidateToken(ctx, token)
}

// TC-MIA-192: unknown and malformed tokens do no signature check
func Test_TC_MIA_192_UnknownAndMalformedNoSignatureCheck(t *testing.T) {
	client := &http.Client{}
	idps := make([]*jwtauthtest.IdP, 3)
	issuers := make([]IssuerConfig, 3)
	for i := range idps {
		idps[i] = jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
		issuers[i] = issuerOf(t, strings.Repeat("x", i+1), idps[i])
	}
	other := jwtauthtest.NewIdP(t)
	v, err := NewWithOptions(issuers, WithHTTPClient(client))
	require.NoError(t, err)
	counters := make([]*countingValidator, 0, len(v.ordered))
	for _, is := range v.ordered {
		cv := &countingValidator{inner: is.validator}
		is.validator = cv
		counters = append(counters, cv)
	}
	unknown := tokenOf(other, "k1")
	for range 1000 {
		_, err := v.Validate(context.Background(), unknown)
		requireCode(t, err, ErrNoMatch)
		_, err = v.Validate(context.Background(), "a.b")
		requireCode(t, err, ErrMalformed)
	}
	for _, cv := range counters {
		assert.Zero(t, cv.calls.Load())
	}
	assert.Zero(t, hitsOf(append(idps, other)...))
}
