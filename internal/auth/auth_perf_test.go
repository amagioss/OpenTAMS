//go:build perf

package auth_test

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/amagioss/opentams/internal/auth"
	"github.com/amagioss/opentams/internal/perftest"
	"github.com/amagioss/opentams/pkg/jwtauth/jwtauthtest"
)

const perfCalls = 10000

type perfFixture struct {
	p      *auth.JWTProvider
	ext    *jwtauthtest.IDP
	idps   []*jwtauthtest.IDP
	client *http.Client
}

func newPerfFixture(t *testing.T, n int) *perfFixture {
	t.Helper()
	f := &perfFixture{client: &http.Client{}}
	f.ext = jwtauthtest.NewIDP(t, jwtauthtest.SharedClient(f.client))
	cfg := auth.Config{
		ExternalIssuerURL: mustURL(t, f.ext.IssuerURL()),
		ExternalAudience:  "opentams-ext",
		CacheTTL:          15 * time.Minute,
		HTTPClient:        f.client,
	}
	for i := range n {
		idp := jwtauthtest.NewIDP(t, jwtauthtest.SharedClient(f.client))
		f.idps = append(f.idps, idp)
		cfg.Internal = append(cfg.Internal, auth.InternalIssuer{
			Name: fmt.Sprintf("issuer-%d", i), IssuerURL: mustURL(t, idp.IssuerURL()),
			Audience: "opentams", AllowedSubjects: []string{"svc-a"},
		})
	}
	p, err := auth.NewJWTProvider(cfg)
	require.NoError(t, err)
	f.p = p
	return f
}

func authP99(t *testing.T, p *auth.JWTProvider, raw string) time.Duration {
	t.Helper()
	ctx := context.Background()
	_, err := p.Authenticate(ctx, raw)
	require.NoError(t, err)
	samples := make([]time.Duration, perfCalls)
	for i := range samples {
		start := time.Now()
		_, err := p.Authenticate(ctx, raw)
		samples[i] = time.Since(start)
		require.NoError(t, err)
	}
	return perftest.P99(samples)
}

func authBudget() time.Duration {
	return perftest.EnvOverrideMS("OPENTAMS_PERF_AUTH_VALIDATE_MS", 1)
}

// TC-MIA-190: warm authentication p99 is less than 1 ms.
func Test_TC_MIA_190_WarmAuthenticationP99(t *testing.T) {
	f := newPerfFixture(t, 50)
	last := f.idps[len(f.idps)-1]

	internalP99 := authP99(t, f.p, token(last, "opentams", "svc-a"))
	externalP99 := authP99(t, f.p, token(f.ext, "opentams-ext", "anyone"))

	t.Logf("p99 internal (issuer 50 of 50): %s, external: %s, budget: %s", internalP99, externalP99, authBudget())
	require.Less(t, internalP99, authBudget())
	require.Less(t, externalP99, authBudget())
}

// TC-MIA-191: the cost does not grow with the number of issuers.
func Test_TC_MIA_191_CostIndependentOfIssuerCount(t *testing.T) {
	for _, n := range []int{1, 10, 50} {
		t.Run(fmt.Sprintf("%d_issuers", n), func(t *testing.T) {
			f := newPerfFixture(t, n)
			got := authP99(t, f.p, token(f.idps[n-1], "opentams", "svc-a"))

			t.Logf("p99 with %d internal issuers: %s", n, got)
			require.Less(t, got, authBudget())
		})
	}
}

// TC-MIA-193: a dead IdP does not slow another issuer.
func Test_TC_MIA_193_DeadIdPDoesNotSlowOtherIssuer(t *testing.T) {
	f := newPerfFixture(t, 2)
	a, b := f.idps[0], f.idps[1]
	tokenB := token(b, "opentams", "svc-a")
	tokenA := token(a, "opentams", "svc-a")
	_, err := f.p.Authenticate(context.Background(), tokenB)
	require.NoError(t, err)
	release := a.Gate()
	t.Cleanup(release)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = f.p.Authenticate(context.Background(), tokenA)
				}
			}
		}()
	}
	t.Cleanup(func() {
		close(stop)
		release()
		wg.Wait()
	})

	got := authP99(t, f.p, tokenB)

	t.Logf("p99 for issuer B while A is gated: %s", got)
	require.Less(t, got, authBudget())
}
