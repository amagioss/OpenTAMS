package jwtauthtest

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func get(t *testing.T, c *http.Client, url string) (status int, header http.Header, body []byte) {
	t.Helper()
	resp, err := c.Get(url)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, resp.Header, body
}

func fetchJWKS(t *testing.T, p *IDP) jwk.Set {
	t.Helper()
	status, _, body := get(t, p.Client(), p.IssuerURL()+jwksPath)
	require.Equal(t, http.StatusOK, status)
	set, err := jwk.Parse(body)
	require.NoError(t, err)
	return set
}

func kids(t *testing.T, set jwk.Set) []string {
	t.Helper()
	var out []string
	for i := range set.Len() {
		key, ok := set.Key(i)
		require.True(t, ok)
		kid, _ := key.KeyID()
		out = append(out, kid)
	}
	return out
}

func decodeSegment(t *testing.T, seg string) map[string]any {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(seg)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	return m
}

func TestIdP_DiscoveryDocument(t *testing.T) {
	p := NewIDP(t)
	status, hdr, body := get(t, p.Client(), p.IssuerURL()+discoveryPath)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, hdr.Get("Content-Type"), "application/json")
	var doc map[string]any
	require.NoError(t, json.Unmarshal(body, &doc))
	assert.Equal(t, p.IssuerURL(), doc["issuer"])
	assert.Equal(t, p.IssuerURL()+"/jwks", doc["jwks_uri"])
	assert.True(t, strings.HasPrefix(p.IssuerURL(), "https://127.0.0.1:"))
	assert.True(t, strings.HasPrefix(doc["jwks_uri"].(string), "https://"))
}

func TestIdP_PlainHTTPAdvertisesHTTP(t *testing.T) {
	p := NewIDP(t, PlainHTTP())
	assert.True(t, strings.HasPrefix(p.IssuerURL(), "http://"))
	_, _, body := get(t, p.Client(), p.IssuerURL()+discoveryPath)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(body, &doc))
	assert.True(t, strings.HasPrefix(doc["jwks_uri"].(string), "http://"))
}

func TestIdP_UnknownPathIsNotFound(t *testing.T) {
	p := NewIDP(t)
	status, _, _ := get(t, p.Client(), p.IssuerURL()+"/other")
	assert.Equal(t, http.StatusNotFound, status)
}

func TestIdP_JWKSFollowsAddAndRemove(t *testing.T) {
	p := NewIDP(t)
	assert.Equal(t, []string{"k1"}, kids(t, fetchJWKS(t, p)))

	k2 := p.AddKey("")
	k3 := p.AddKey("ES256")
	assert.Equal(t, "k2", k2)
	assert.Equal(t, "k3", k3)
	assert.Equal(t, []string{"k1", "k2", "k3"}, kids(t, fetchJWKS(t, p)))

	p.RemoveKey("k2")
	assert.Equal(t, []string{"k1", "k3"}, kids(t, fetchJWKS(t, p)))

	assert.Equal(t, "k4", p.AddKey("EdDSA"), "a removed ID is not reused")
}

func TestIdP_JWKSKeyMetadata(t *testing.T) {
	p := NewIDP(t)
	p.AddKey("PS384")
	set := fetchJWKS(t, p)
	key, ok := set.Key(1)
	require.True(t, ok)
	alg, _ := key.Algorithm()
	assert.Equal(t, "PS384", alg.String())
	use, _ := key.KeyUsage()
	assert.Equal(t, "sig", use)
}

func TestIdP_SignedTokensVerifyAgainstPublishedKey(t *testing.T) {
	algs := []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA"}
	p := NewIDP(t)
	for _, alg := range algs {
		t.Run(alg, func(t *testing.T) {
			kid := p.AddKey(alg)
			tok := p.Sign(kid, map[string]any{"sub": "svc-a"}, nil)
			parts := strings.Split(tok, ".")
			require.Len(t, parts, 3)
			header := decodeSegment(t, parts[0])
			assert.Equal(t, alg, header["alg"])
			assert.Equal(t, kid, header["kid"])
			assert.Equal(t, "svc-a", decodeSegment(t, parts[1])["sub"])

			set := fetchJWKS(t, p)
			key, ok := set.LookupKeyID(kid)
			require.True(t, ok)
			sigAlg, ok := jwa.LookupSignatureAlgorithm(alg)
			require.True(t, ok)
			payload, err := jws.Verify([]byte(tok), jws.WithKey(sigAlg, key))
			require.NoError(t, err)
			assert.JSONEq(t, `{"sub":"svc-a"}`, string(payload))
		})
	}
}

func TestIdP_ECDSASignatureIsRawFixedSize(t *testing.T) {
	p := NewIDP(t)
	sizes := map[string]int{"ES256": 64, "ES384": 96, "ES512": 132}
	for alg, size := range sizes {
		kid := p.AddKey(alg)
		for range 5 {
			parts := strings.Split(p.Sign(kid, map[string]any{"sub": "x"}, nil), ".")
			sig, err := base64.RawURLEncoding.DecodeString(parts[2])
			require.NoError(t, err)
			assert.Len(t, sig, size, alg)
		}
	}
}

func TestIdP_SignHeaderOverrides(t *testing.T) {
	p := NewIDP(t)
	claims := map[string]any{"sub": "x"}

	t.Run("override alg and kid", func(t *testing.T) {
		parts := strings.Split(p.Sign("k1", claims, map[string]any{"alg": "HS256", "kid": "other"}), ".")
		h := decodeSegment(t, parts[0])
		assert.Equal(t, "HS256", h["alg"])
		assert.Equal(t, "other", h["kid"])
	})
	t.Run("nil removes a field", func(t *testing.T) {
		parts := strings.Split(p.Sign("k1", claims, map[string]any{"alg": nil, "kid": nil}), ".")
		h := decodeSegment(t, parts[0])
		assert.NotContains(t, h, "alg")
		assert.NotContains(t, h, "kid")
	})
	t.Run("extra field", func(t *testing.T) {
		parts := strings.Split(p.Sign("k1", claims, map[string]any{"crit": []string{"x"}}), ".")
		assert.Contains(t, decodeSegment(t, parts[0]), "crit")
	})
	t.Run("removed key still signs", func(t *testing.T) {
		p.RemoveKey("k1")
		tok := p.Sign("k1", claims, nil)
		assert.Len(t, strings.Split(tok, "."), 3)
	})
}

func TestIdP_SignWithUnpublishedKey(t *testing.T) {
	p := NewIDP(t)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	tok := p.SignWith(other, "RS256", "k1", map[string]any{"sub": "x"}, nil)

	set := fetchJWKS(t, p)
	key, ok := set.LookupKeyID("k1")
	require.True(t, ok)
	_, err = jws.Verify([]byte(tok), jws.WithKey(jwa.RS256(), key))
	assert.Error(t, err, "the published key must not verify a token of another key")

	pub, err := jwk.Import(other.Public())
	require.NoError(t, err)
	_, err = jws.Verify([]byte(tok), jws.WithKey(jwa.RS256(), pub))
	assert.NoError(t, err)
}

func TestIdP_HitCounters(t *testing.T) {
	p := NewIDP(t)
	assert.EqualValues(t, 0, p.DiscoveryHits())
	assert.EqualValues(t, 0, p.JWKSHits())
	get(t, p.Client(), p.IssuerURL()+discoveryPath)
	get(t, p.Client(), p.IssuerURL()+discoveryPath)
	get(t, p.Client(), p.IssuerURL()+jwksPath)
	assert.EqualValues(t, 2, p.DiscoveryHits())
	assert.EqualValues(t, 1, p.JWKSHits())
}

func TestIdP_GateHoldsAndReleases(t *testing.T) {
	p := NewIDP(t)
	release := p.Gate()

	done := make(chan int, 2)
	for range 2 {
		go func() {
			resp, err := p.Client().Get(p.IssuerURL() + jwksPath)
			if err != nil {
				t.Errorf("get: %v", err)
				done <- 0
				return
			}
			_ = resp.Body.Close()
			done <- resp.StatusCode
		}()
	}
	require.Eventually(t, func() bool { return p.JWKSWaiting() == 2 }, 5*time.Second, 5*time.Millisecond)
	assert.EqualValues(t, 2, p.JWKSHits(), "hits include waiting requests")
	select {
	case <-done:
		t.Fatal("a request finished while the gate was closed")
	case <-time.After(50 * time.Millisecond):
	}

	get(t, p.Client(), p.IssuerURL()+discoveryPath)
	assert.EqualValues(t, 1, p.DiscoveryHits(), "the gate does not affect discovery")

	release()
	release()
	for range 2 {
		assert.Equal(t, http.StatusOK, <-done)
	}
	assert.EqualValues(t, 0, p.JWKSWaiting())

	status, _, _ := get(t, p.Client(), p.IssuerURL()+jwksPath)
	assert.Equal(t, http.StatusOK, status, "no hold after release")
}

func TestIdP_GateReleasedOnCleanup(t *testing.T) {
	t.Run("inner", func(t *testing.T) {
		p := NewIDP(t)
		p.Gate()
		go func() {
			resp, err := p.Client().Get(p.IssuerURL() + jwksPath)
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
		require.Eventually(t, func() bool { return p.JWKSWaiting() == 1 }, 5*time.Second, 5*time.Millisecond)
	})
}

func TestIdP_FailJWKS(t *testing.T) {
	p := NewIDP(t)
	p.FailJWKS(http.StatusServiceUnavailable)
	status, _, _ := get(t, p.Client(), p.IssuerURL()+jwksPath)
	assert.Equal(t, http.StatusServiceUnavailable, status)
	status, _, _ = get(t, p.Client(), p.IssuerURL()+discoveryPath)
	assert.Equal(t, http.StatusOK, status, "discovery is not affected")
	p.FailJWKS(0)
	status, _, _ = get(t, p.Client(), p.IssuerURL()+jwksPath)
	assert.Equal(t, http.StatusOK, status)
	assert.EqualValues(t, 2, p.JWKSHits())
}

func TestIdP_FailDiscovery(t *testing.T) {
	p := NewIDP(t)
	p.FailDiscovery(http.StatusBadGateway, []byte("boom"))
	status, _, body := get(t, p.Client(), p.IssuerURL()+discoveryPath)
	assert.Equal(t, http.StatusBadGateway, status)
	assert.Equal(t, "boom", string(body))
	p.FailDiscovery(0, nil)
	status, _, _ = get(t, p.Client(), p.IssuerURL()+discoveryPath)
	assert.Equal(t, http.StatusOK, status)
	assert.EqualValues(t, 2, p.DiscoveryHits())
}

func TestIdP_SetJWKSBody(t *testing.T) {
	p := NewIDP(t)
	p.SetJWKSBody([]byte(`not json`))
	_, _, body := get(t, p.Client(), p.IssuerURL()+jwksPath)
	assert.Equal(t, "not json", string(body))
	p.SetJWKSBody(nil)
	assert.Equal(t, []string{"k1"}, kids(t, fetchJWKS(t, p)))
}

func TestIdP_SetDiscoveryIssuerAndJWKSURI(t *testing.T) {
	p := NewIDP(t)
	p.SetDiscoveryIssuer("https://other.example")
	p.SetJWKSURI("http://insecure.example/jwks")
	_, _, body := get(t, p.Client(), p.IssuerURL()+discoveryPath)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(body, &doc))
	assert.Equal(t, "https://other.example", doc["issuer"])
	assert.Equal(t, "http://insecure.example/jwks", doc["jwks_uri"])
}

func TestIdP_SetHeader(t *testing.T) {
	p := NewIDP(t)
	p.SetHeader("Cache-Control", "max-age=600")
	_, hdr, _ := get(t, p.Client(), p.IssuerURL()+discoveryPath)
	assert.Equal(t, "max-age=600", hdr.Get("Cache-Control"))
	_, hdr, _ = get(t, p.Client(), p.IssuerURL()+jwksPath)
	assert.Equal(t, "max-age=600", hdr.Get("Cache-Control"))
}

func TestIdP_SharedClientTrustsCertificate(t *testing.T) {
	plain := &http.Client{}
	p := NewIDP(t, SharedClient(plain))
	status, _, _ := get(t, plain, p.IssuerURL()+discoveryPath)
	assert.Equal(t, http.StatusOK, status)

	untrusting := &http.Client{}
	_, err := untrusting.Get(p.IssuerURL() + discoveryPath)
	assert.Error(t, err, "a client that did not share does not trust the certificate")
}

func TestIdP_CloseStopsServer(t *testing.T) {
	p := NewIDP(t)
	p.Close()
	p.Close()
	_, err := p.Client().Get(p.IssuerURL() + jwksPath)
	assert.Error(t, err)
}
