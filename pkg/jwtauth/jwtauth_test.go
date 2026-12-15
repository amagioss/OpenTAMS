package jwtauth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/amagioss/opentams/pkg/jwtauth/jwtauthtest"
)

func hitsOf(idps ...*jwtauthtest.IdP) int64 {
	var n int64
	for _, p := range idps {
		n += p.JWKSHits() + p.DiscoveryHits()
	}
	return n
}

// TC-MIA-040: the constructor errors have the texts of interface spec 8.3
func Test_TC_MIA_040_ConstructorErrors(t *testing.T) {
	u := mustURL(t, "https://idp.example.com")
	aud := []string{"opentams"}
	cases := []struct {
		name    string
		issuers []IssuerConfig
		opts    []Option
		want    string
	}{
		{"empty name", []IssuerConfig{{Name: "", IssuerURL: u, Audience: aud}}, nil,
			`jwtauth: issuer name is required`},
		{"duplicate name", []IssuerConfig{{Name: "a", IssuerURL: u, Audience: aud}, {Name: "a", IssuerURL: u, Audience: aud}}, nil,
			`jwtauth: duplicate issuer name "a"`},
		{"nil issuer URL", []IssuerConfig{{Name: "a", Audience: aud}}, nil,
			`jwtauth: issuer "a": issuer URL is required`},
		{"HS256", []IssuerConfig{{Name: "a", IssuerURL: u, Audience: aud, Algorithm: "HS256"}}, nil,
			`jwtauth: issuer "a": algorithm "HS256" is not supported`},
		{"none", []IssuerConfig{{Name: "a", IssuerURL: u, Audience: aud, Algorithm: "none"}}, nil,
			`jwtauth: issuer "a": algorithm "none" is not supported`},
		{"rs256", []IssuerConfig{{Name: "a", IssuerURL: u, Audience: aud, Algorithm: "rs256"}}, nil,
			`jwtauth: issuer "a": algorithm "rs256" is not supported`},
		{"TTL 0", nil, []Option{WithCacheTTL(0)},
			`jwtauth: cache TTL must be positive, got 0s`},
		{"TTL -1s", nil, []Option{WithCacheTTL(-time.Second)},
			`jwtauth: cache TTL must be positive, got -1s`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := NewWithOptions(tc.issuers, tc.opts...)
			require.EqualError(t, err, tc.want)
			assert.Nil(t, v)
		})
	}
	t.Run("WithMetrics twice on one registry", func(t *testing.T) {
		reg := prometheus.NewRegistry()
		issuers := []IssuerConfig{{Name: "a", IssuerURL: u, Audience: aud}}
		_, err := NewWithOptions(issuers, WithMetrics(reg, "auth"))
		require.NoError(t, err)
		_, err = NewWithOptions(issuers, WithMetrics(reg, "auth"))
		require.Error(t, err)
		assert.Regexp(t, `^jwtauth: register metrics: `, err.Error())
	})
	t.Run("validator refuses the issuer", func(t *testing.T) {
		_, err := NewWithOptions([]IssuerConfig{{Name: "a", IssuerURL: u}})
		require.Error(t, err)
		assert.Regexp(t, `^jwtauth: issuer "a": `, err.Error())
	})
}

// TC-MIA-041: each permitted algorithm verifies a token, concurrently
func Test_TC_MIA_041_EachAlgorithmVerifies(t *testing.T) {
	algs := []struct{ name, cfg, key string }{
		{"RS256 empty", "", "RS256"},
		{"RS256", "RS256", "RS256"},
		{"RS384", "RS384", "RS384"},
		{"RS512", "RS512", "RS512"},
		{"PS256", "PS256", "PS256"},
		{"PS384", "PS384", "PS384"},
		{"PS512", "PS512", "PS512"},
		{"ES256", "ES256", "ES256"},
		{"ES384", "ES384", "ES384"},
		{"ES512", "ES512", "ES512"},
		{"EdDSA", "EdDSA", "EdDSA"},
	}
	for _, a := range algs {
		t.Run(a.name, func(t *testing.T) {
			idp := jwtauthtest.NewIdP(t)
			kid := idp.AddKey(a.key)
			idp.RemoveKey("k1")
			cfg := issuerOf(t, "a", idp)
			cfg.Algorithm = a.cfg
			v, err := NewWithOptions([]IssuerConfig{cfg}, WithHTTPClient(idp.Client()))
			require.NoError(t, err)
			token := tokenOf(idp, kid)

			const workers = 8
			errs := make(chan error, workers)
			var wg sync.WaitGroup
			for range workers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					tok, err := v.Validate(context.Background(), token)
					if err == nil && tok.Subject != "svc-a" {
						err = errors.New("subject " + tok.Subject)
					}
					errs <- err
				}()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				assert.NoError(t, err)
			}
		})
	}
}

// TC-MIA-042: zero issuers is not an error
func Test_TC_MIA_042_ZeroIssuers(t *testing.T) {
	v, err := NewWithOptions(nil)
	require.NoError(t, err)
	idp := jwtauthtest.NewIdP(t)
	_, err = v.Validate(context.Background(), tokenOf(idp, "k1"))
	requireCode(t, err, ErrNoMatch)
	_, err = v.Validate(context.Background(), "abc")
	requireCode(t, err, ErrMalformed)
}

// TC-MIA-043: New and NewWithOptions agree
func Test_TC_MIA_043_NewAndNewWithOptionsAgree(t *testing.T) {
	idp := jwtauthtest.NewIdP(t, jwtauthtest.PlainHTTP())
	cfg := issuerOf(t, "a", idp)
	v1, err := New(time.Minute, cfg)
	require.NoError(t, err)
	v2, err := NewWithOptions([]IssuerConfig{cfg}, WithCacheTTL(time.Minute), WithHTTPClient(idp.Client()))
	require.NoError(t, err)
	token := tokenOf(idp, "k1")
	t1, err := v1.Validate(context.Background(), token)
	require.NoError(t, err)
	t2, err := v2.Validate(context.Background(), token)
	require.NoError(t, err)
	assert.Equal(t, t1, t2)
	assert.Equal(t, &ValidatedToken{Subject: "svc-a", MatchedIssuer: "a"}, t1)
}

func threeIDPs(t *testing.T) (client *http.Client, a, b, c *jwtauthtest.IdP) {
	t.Helper()
	client = &http.Client{}
	a = jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	b = jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	c = jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	return client, a, b, c
}

// TC-MIA-044: a token goes only to the issuer of its iss
func Test_TC_MIA_044_RouteByIss(t *testing.T) {
	client, a, b, c := threeIDPs(t)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", a), issuerOf(t, "b", b), issuerOf(t, "c", c)},
		WithHTTPClient(client))
	require.NoError(t, err)
	tok, err := v.Validate(context.Background(), tokenOf(c, "k1"))
	require.NoError(t, err)
	assert.Equal(t, "c", tok.MatchedIssuer)
	assert.Zero(t, hitsOf(a, b))
}

// TC-MIA-045: an unknown iss does no key work
func Test_TC_MIA_045_UnknownIssNoKeyWork(t *testing.T) {
	client, a, b, other := threeIDPs(t)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", a), issuerOf(t, "b", b)}, WithHTTPClient(client))
	require.NoError(t, err)
	_, err = v.Validate(context.Background(), tokenOf(other, "k1"))
	ve := requireCode(t, err, ErrNoMatch)
	assert.Empty(t, ve.Issuer)
	assert.Zero(t, hitsOf(a, b, other))
}

// TC-MIA-046: the iss comparison is exact
func Test_TC_MIA_046_IssExact(t *testing.T) {
	idp := jwtauthtest.NewIdP(t)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", idp)}, WithHTTPClient(idp.Client()))
	require.NoError(t, err)
	token := idp.Sign("k1", claimsOf(idp, map[string]any{"iss": idp.IssuerURL() + "/"}), nil)
	_, err = v.Validate(context.Background(), token)
	requireCode(t, err, ErrNoMatch)
	assert.Zero(t, hitsOf(idp))
}

// TC-MIA-047: a token without iss is no_match
func Test_TC_MIA_047_NoIss(t *testing.T) {
	idp := jwtauthtest.NewIdP(t)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", idp)}, WithHTTPClient(idp.Client()))
	require.NoError(t, err)
	rows := map[string]map[string]any{
		"absent": claimsOf(idp, map[string]any{"iss": nil}),
		"empty":  claimsOf(idp, map[string]any{"iss": ""}),
	}
	for name, claims := range rows {
		t.Run(name, func(t *testing.T) {
			_, err := v.Validate(context.Background(), idp.Sign("k1", claims, nil))
			requireCode(t, err, ErrNoMatch)
			assert.Zero(t, hitsOf(idp))
		})
	}
}

// jsonNull marshals to the JSON literal null.
type jsonNull struct{}

func (jsonNull) MarshalJSON() ([]byte, error) { return []byte("null"), nil }

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

// TC-MIA-048: malformed tokens
func Test_TC_MIA_048_Malformed(t *testing.T) {
	idp := jwtauthtest.NewIdP(t)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", idp)}, WithHTTPClient(idp.Client()))
	require.NoError(t, err)
	iss := idp.IssuerURL()
	goodHeader := b64(`{"alg":"RS256","kid":"k1"}`)
	goodPayload := b64(`{"iss":"` + iss + `","aud":"opentams","sub":"svc-a"}`)
	rows := map[string]string{
		"two parts":         "a.b",
		"four parts":        "a.b.c.d",
		"header not base64": "%%%." + goodPayload + ".sig",
		"header padding":    base64.URLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"k1"}`)) + "=." + goodPayload + ".sig",
		"header not json":   b64("not-json") + "." + goodPayload + ".sig",
		"header null":       b64("null") + "." + goodPayload + ".sig",
		"header array":      b64("[]") + "." + goodPayload + ".sig",
		"payload null":      goodHeader + "." + b64("null") + ".sig",
		"iss number":        goodHeader + "." + b64(`{"iss":5}`) + ".sig",
		"kid number":        b64(`{"alg":"RS256","kid":5}`) + "." + goodPayload + ".sig",
		"alg number":        b64(`{"alg":5,"kid":"k1"}`) + "." + goodPayload + ".sig",
		"iss null":          goodHeader + "." + b64(`{"iss":null,"aud":"opentams","sub":"svc-a"}`) + ".sig",
		"kid null":          b64(`{"alg":"RS256","kid":null}`) + "." + goodPayload + ".sig",
		"alg null":          b64(`{"alg":null,"kid":"k1"}`) + "." + goodPayload + ".sig",
	}
	for name, token := range rows {
		t.Run(name, func(t *testing.T) {
			_, err := v.Validate(context.Background(), token)
			ve := requireCode(t, err, ErrMalformed)
			assert.Empty(t, ve.Issuer)
			assert.Zero(t, hitsOf(idp))
		})
	}
}

// TC-MIA-049: three entries with one issuer URL
func Test_TC_MIA_049_ThreeEntriesOneURL(t *testing.T) {
	idp := jwtauthtest.NewIdP(t)
	v, err := NewWithOptions([]IssuerConfig{
		issuerOf(t, "x", idp, "aud-x"), issuerOf(t, "y", idp, "aud-y"), issuerOf(t, "z", idp, "aud-z"),
	}, WithHTTPClient(idp.Client()))
	require.NoError(t, err)
	tok, err := v.Validate(context.Background(), idp.Sign("k1", claimsOf(idp, map[string]any{"aud": "aud-z"}), nil))
	require.NoError(t, err)
	assert.Equal(t, "z", tok.MatchedIssuer)
	assert.EqualValues(t, 3, idp.JWKSHits())
}

// TC-MIA-051: a valid token
func Test_TC_MIA_051_ValidToken(t *testing.T) {
	idp := jwtauthtest.NewIdP(t)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "cluster-a", idp)}, WithHTTPClient(idp.Client()))
	require.NoError(t, err)
	tok, err := v.Validate(context.Background(), tokenOf(idp, "k1"))
	require.NoError(t, err)
	assert.Equal(t, "svc-a", tok.Subject)
	assert.Equal(t, "cluster-a", tok.MatchedIssuer)
}

// TC-MIA-052: an expired token of a known issuer
func Test_TC_MIA_052_ExpiredKnownIssuer(t *testing.T) {
	idp := jwtauthtest.NewIdP(t)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", idp)}, WithHTTPClient(idp.Client()))
	require.NoError(t, err)
	token := idp.Sign("k1", claimsOf(idp, map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}), nil)
	_, err = v.Validate(context.Background(), token)
	ve := requireCode(t, err, ErrExpired)
	assert.Equal(t, "a", ve.Issuer)
}

// TC-MIA-053: an expired token of an unknown issuer
func Test_TC_MIA_053_ExpiredUnknownIssuer(t *testing.T) {
	client, a, _, other := threeIDPs(t)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", a)}, WithHTTPClient(client))
	require.NoError(t, err)
	token := other.Sign("k1", claimsOf(other, map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}), nil)
	_, err = v.Validate(context.Background(), token)
	requireCode(t, err, ErrNoMatch)
}

// TC-MIA-054: wrong audience, bad signature, future nbf, and a rejected token with an exp that is not a number are invalid
func Test_TC_MIA_054_Invalid(t *testing.T) {
	idp := jwtauthtest.NewIdP(t)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", idp)}, WithHTTPClient(idp.Client()))
	require.NoError(t, err)
	unpublished, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	rows := []struct {
		name  string
		token string
	}{
		{"aud other", idp.Sign("k1", claimsOf(idp, map[string]any{"aud": "other"}), nil)},
		{"bad signature", idp.SignWith(unpublished, "RS256", "k1", claimsOf(idp, nil), nil)},
		{"future nbf", idp.Sign("k1", claimsOf(idp, map[string]any{"nbf": time.Now().Add(5 * time.Minute).Unix()}), nil)},
		{"exp null", idp.Sign("k1", claimsOf(idp, map[string]any{"exp": jsonNull{}, "aud": "other"}), nil)},
		{"exp string", idp.Sign("k1", claimsOf(idp, map[string]any{"exp": "1", "aud": "other"}), nil)},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			_, err := v.Validate(context.Background(), r.token)
			ve := requireCode(t, err, ErrInvalid)
			assert.Equal(t, "a", ve.Issuer)
		})
	}
	assert.EqualValues(t, 1, idp.JWKSHits())
}

// TC-MIA-055: a wrong alg does no key work
func Test_TC_MIA_055_WrongAlgNoKeyWork(t *testing.T) {
	rows := map[string]map[string]any{
		"RS384 random kid": {"alg": "RS384", "kid": "random"},
		"no alg":           {"alg": nil},
	}
	for name, header := range rows {
		t.Run(name, func(t *testing.T) {
			idp := jwtauthtest.NewIdP(t)
			v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", idp)}, WithHTTPClient(idp.Client()))
			require.NoError(t, err)
			_, err = v.Validate(context.Background(), idp.Sign("k1", claimsOf(idp, nil), header))
			ve := requireCode(t, err, ErrInvalid)
			assert.Equal(t, "a", ve.Issuer)
			assert.Zero(t, hitsOf(idp))
		})
	}
}

// TC-MIA-056: ValidationError fields
func Test_TC_MIA_056_ValidationErrorFields(t *testing.T) {
	assert.Equal(t, "jwtauth: validation failed: invalid", (&ValidationError{Code: ErrInvalid}).Error())

	idp := jwtauthtest.NewIdP(t)
	v, err := NewWithOptions([]IssuerConfig{issuerOf(t, "a", idp)}, WithHTTPClient(idp.Client()))
	require.NoError(t, err)
	tokens := map[ErrCode]string{
		ErrMalformed:  "a.b",
		ErrNoMatch:    idp.Sign("k1", claimsOf(idp, map[string]any{"iss": "https://other.example.com"}), nil),
		ErrExpired:    idp.Sign("k1", claimsOf(idp, map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}), nil),
		ErrInvalid:    idp.Sign("k1", claimsOf(idp, map[string]any{"aud": "other"}), nil),
		ErrUnknownKID: idp.Sign("k1", claimsOf(idp, nil), map[string]any{"kid": "zz"}),
	}
	for code, token := range tokens {
		t.Run(string(code), func(t *testing.T) {
			_, err := v.Validate(context.Background(), token)
			ve := requireCode(t, err, code)
			assert.Zero(t, ve.RetryAfter)
		})
	}
}

// TC-MIA-057: an issuer does not accept the audience or the algorithm of another issuer
func Test_TC_MIA_057_NoCrossIssuerAudienceOrAlg(t *testing.T) {
	client := &http.Client{}
	idpA := jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	idpB := jwtauthtest.NewIdP(t, jwtauthtest.SharedClient(client))
	kES := idpA.AddKey("ES256")
	a := issuerOf(t, "a", idpA, "aud-a")
	a.Algorithm = "RS256"
	b := issuerOf(t, "b", idpB, "aud-b")
	b.Algorithm = "ES256"
	v, err := NewWithOptions([]IssuerConfig{a, b}, WithHTTPClient(client))
	require.NoError(t, err)

	row1 := idpA.Sign("k1", claimsOf(idpA, map[string]any{"aud": "aud-b"}), nil)
	row2 := idpA.Sign(kES, claimsOf(idpA, map[string]any{"aud": "aud-a"}), nil)
	row3 := idpA.Sign("k1", claimsOf(idpA, map[string]any{"aud": "aud-a"}), nil)

	t.Run("RS256 with aud of b", func(t *testing.T) {
		_, err := v.Validate(context.Background(), row1)
		ve := requireCode(t, err, ErrInvalid)
		assert.Equal(t, "a", ve.Issuer)
	})
	t.Run("ES256 key of A", func(t *testing.T) {
		_, err := v.Validate(context.Background(), row2)
		ve := requireCode(t, err, ErrInvalid)
		assert.Equal(t, "a", ve.Issuer)
	})
	t.Run("control", func(t *testing.T) {
		tok, err := v.Validate(context.Background(), row3)
		require.NoError(t, err)
		assert.Equal(t, "a", tok.MatchedIssuer)
	})
	assert.Zero(t, hitsOf(idpB))
}

// TC-MIA-058: the candidates of one token share one wait
func Test_TC_MIA_058_CandidatesShareOneWait(t *testing.T) {
	idp := jwtauthtest.NewIdP(t)
	release := idp.Gate()
	defer release()
	v, err := NewWithOptions([]IssuerConfig{
		issuerOf(t, "a", idp, "aud-a"), issuerOf(t, "b", idp, "aud-b"), issuerOf(t, "c", idp, "aud-c"),
	}, WithHTTPClient(idp.Client()), timingsWithWait(500*time.Millisecond))
	require.NoError(t, err)
	token := tokenOf(idp, "k1")

	start := time.Now()
	_, err = v.Validate(context.Background(), token)
	elapsed := time.Since(start)
	ve := requireCode(t, err, ErrKeysUnavailable)
	assert.Equal(t, "a", ve.Issuer)
	assert.Equal(t, 5*time.Second, ve.RetryAfter)
	assert.GreaterOrEqual(t, elapsed, 500*time.Millisecond)
	assert.Less(t, elapsed, 900*time.Millisecond)
}
