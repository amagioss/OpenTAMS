// Package jwtauthtest is a test helper. It provides a fake OIDC identity
// provider that serves a discovery document and a JWKS, and that signs tokens.
// Only _test.go files must import it.
//
// The helper builds compact JWS tokens by hand (RFC 7515, RFC 7518), so that a
// test can make a token with a wrong or absent "alg", or with a "kid" that is
// not the ID of the signing key.
package jwtauthtest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/lestrrat-go/jwx/v3/jwk"
)

const (
	discoveryPath = "/.well-known/openid-configuration"
	jwksPath      = "/jwks"
)

type idpConfig struct {
	plainHTTP bool
	shared    *http.Client
}

// IdPOption changes how NewIdP builds the IdP.
type IdPOption func(*idpConfig) //nolint:revive // names IdP, IdPOption, NewIdP are fixed by the design (logic model section 7)

// PlainHTTP makes the IdP serve plain HTTP, for New() with the default client.
func PlainHTTP() IdPOption { return func(c *idpConfig) { c.plainHTTP = true } }

// SharedClient adds the certificate of the IdP to the root pool of c.
func SharedClient(c *http.Client) IdPOption { return func(cfg *idpConfig) { cfg.shared = c } }

type keyEntry struct {
	alg    string
	signer crypto.Signer
}

// IdP is a fake OIDC identity provider.
type IdP struct { //nolint:revive // name fixed by the design (logic model section 7)
	t      testing.TB
	server *httptest.Server
	client *http.Client

	discoveryHits atomic.Int64
	jwksHits      atomic.Int64
	jwksWaiting   atomic.Int64

	mu              sync.Mutex
	keys            map[string]keyEntry // every key ever made, for signing
	published       []string            // kids in the JWKS, in order
	nextID          int
	jwksDoc         []byte
	jwksOverride    []byte
	discoveryIssuer string
	jwksURI         string
	headers         map[string]string
	failJWKS        int
	failDiscStatus  int
	failDiscBody    []byte
	releases        []func()
	activeGate      chan struct{}

	closeOnce sync.Once
}

// NewIdP starts an IdP with one RS256 key "k1". It closes the IdP in t.Cleanup.
func NewIdP(t testing.TB, opts ...IdPOption) *IdP { //nolint:revive // name fixed by the design (logic model section 7)
	t.Helper()
	var cfg idpConfig
	for _, o := range opts {
		o(&cfg)
	}
	p := &IdP{t: t, keys: map[string]keyEntry{}, headers: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc(discoveryPath, p.serveDiscovery)
	mux.HandleFunc(jwksPath, p.serveJWKS)
	if cfg.plainHTTP {
		p.server = httptest.NewServer(mux)
	} else {
		p.server = httptest.NewTLSServer(mux)
	}
	p.client = p.server.Client()
	if cfg.shared != nil {
		p.trustIn(cfg.shared)
		p.client = cfg.shared
	}
	p.discoveryIssuer = p.server.URL
	p.jwksURI = p.server.URL + jwksPath

	p.AddKey("")

	t.Cleanup(p.Close)
	t.Cleanup(p.releaseAll)
	return p
}

func (p *IdP) trustIn(c *http.Client) {
	var tr *http.Transport
	if existing, ok := c.Transport.(*http.Transport); ok && existing != nil {
		tr = existing
	} else {
		tr = http.DefaultTransport.(*http.Transport).Clone()
		c.Transport = tr
	}
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	pool := tr.TLSClientConfig.RootCAs
	if pool == nil {
		pool = x509.NewCertPool()
	}
	if cert := p.server.Certificate(); cert != nil {
		pool.AddCert(cert)
	}
	tr.TLSClientConfig.RootCAs = pool
}

// IssuerURL returns the base URL of the IdP.
func (p *IdP) IssuerURL() string { return p.server.URL }

// Client returns an HTTP client that trusts the test certificate.
func (p *IdP) Client() *http.Client { return p.client }

// AddKey makes and publishes a key. An empty alg means RS256. It returns the key ID.
func (p *IdP) AddKey(alg string) string {
	if alg == "" {
		alg = "RS256"
	}
	signer := newSigner(p.t, alg)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextID++
	kid := fmt.Sprintf("k%d", p.nextID)
	p.keys[kid] = keyEntry{alg: alg, signer: signer}
	p.published = append(p.published, kid)
	p.rebuildJWKSLocked()
	return kid
}

// RemoveKey removes a key from the JWKS. The IdP can still sign with it.
func (p *IdP) RemoveKey(kid string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := make([]string, 0, len(p.published))
	for _, k := range p.published {
		if k != kid {
			kept = append(kept, k)
		}
	}
	p.published = kept
	p.rebuildJWKSLocked()
}

func (p *IdP) rebuildJWKSLocked() {
	set := jwk.NewSet()
	for _, kid := range p.published {
		entry := p.keys[kid]
		key, err := jwk.Import(entry.signer.Public())
		if err != nil {
			p.t.Errorf("jwtauthtest: import public key %s: %v", kid, err)
			continue
		}
		if err := key.Set(jwk.KeyIDKey, kid); err != nil {
			p.t.Errorf("jwtauthtest: set kid: %v", err)
		}
		if err := key.Set(jwk.AlgorithmKey, entry.alg); err != nil {
			p.t.Errorf("jwtauthtest: set alg: %v", err)
		}
		if err := key.Set(jwk.KeyUsageKey, "sig"); err != nil {
			p.t.Errorf("jwtauthtest: set use: %v", err)
		}
		if err := set.AddKey(key); err != nil {
			p.t.Errorf("jwtauthtest: add key: %v", err)
		}
	}
	doc, err := json.Marshal(set)
	if err != nil {
		p.t.Errorf("jwtauthtest: marshal JWKS: %v", err)
		return
	}
	p.jwksDoc = doc
}

// Sign signs claims with the published or removed key kid. The header gets alg
// from the key and kid from the argument. An entry of header overrides them,
// and a nil value removes the field.
func (p *IdP) Sign(kid string, claims, header map[string]any) string {
	p.t.Helper()
	p.mu.Lock()
	entry, ok := p.keys[kid]
	p.mu.Unlock()
	if !ok {
		p.t.Fatalf("jwtauthtest: no key %q", kid)
	}
	return p.SignWith(entry.signer, entry.alg, kid, claims, header)
}

// SignWith signs with a key that the IdP does not publish. alg selects the
// signature algorithm and is the default "alg" header.
func (p *IdP) SignWith(key crypto.Signer, alg, kid string, claims, header map[string]any) string {
	p.t.Helper()
	h := map[string]any{"alg": alg, "typ": "JWT"}
	if kid != "" {
		h["kid"] = kid
	}
	for k, v := range header {
		if v == nil {
			delete(h, k)
			continue
		}
		h[k] = v
	}
	hb, err := json.Marshal(h)
	if err != nil {
		p.t.Fatalf("jwtauthtest: marshal header: %v", err)
	}
	cb, err := json.Marshal(claims)
	if err != nil {
		p.t.Fatalf("jwtauthtest: marshal claims: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(cb)
	sig, err := signJWS(key, alg, []byte(signingInput))
	if err != nil {
		p.t.Fatalf("jwtauthtest: sign: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// DiscoveryHits counts the discovery requests received.
func (p *IdP) DiscoveryHits() int64 { return p.discoveryHits.Load() }

// JWKSHits counts the JWKS requests received, including those held by the gate.
func (p *IdP) JWKSHits() int64 { return p.jwksHits.Load() }

// JWKSWaiting counts the JWKS requests that the gate holds now.
func (p *IdP) JWKSWaiting() int64 { return p.jwksWaiting.Load() }

// Gate makes the next JWKS requests block until release is called.
func (p *IdP) Gate() (release func()) {
	gate := make(chan struct{})
	var once sync.Once
	release = func() {
		once.Do(func() {
			p.mu.Lock()
			if p.activeGate == gate {
				p.activeGate = nil
			}
			p.mu.Unlock()
			close(gate)
		})
	}
	p.mu.Lock()
	p.releases = append(p.releases, release)
	p.activeGate = gate
	p.mu.Unlock()
	return release
}

// FailJWKS makes the JWKS path answer with status. 0 turns failure off.
func (p *IdP) FailJWKS(status int) {
	p.mu.Lock()
	p.failJWKS = status
	p.mu.Unlock()
}

// FailDiscovery makes the discovery path answer with status and body. A status
// of 0 turns failure off.
func (p *IdP) FailDiscovery(status int, body []byte) {
	p.mu.Lock()
	p.failDiscStatus = status
	p.failDiscBody = body
	p.mu.Unlock()
}

// SetJWKSBody sets a raw JWKS body. nil restores the document of the keys.
func (p *IdP) SetJWKSBody(b []byte) {
	p.mu.Lock()
	if b == nil {
		p.jwksOverride = nil
	} else {
		p.jwksOverride = append([]byte{}, b...)
	}
	p.mu.Unlock()
}

// SetDiscoveryIssuer sets the "issuer" value of the discovery document.
func (p *IdP) SetDiscoveryIssuer(iss string) {
	p.mu.Lock()
	p.discoveryIssuer = iss
	p.mu.Unlock()
}

// SetJWKSURI sets the "jwks_uri" value of the discovery document.
func (p *IdP) SetJWKSURI(uri string) {
	p.mu.Lock()
	p.jwksURI = uri
	p.mu.Unlock()
}

// SetHeader adds a header to the discovery and JWKS responses.
func (p *IdP) SetHeader(key, value string) {
	p.mu.Lock()
	p.headers[key] = value
	p.mu.Unlock()
}

// Close stops the server now. Held requests are released first.
func (p *IdP) Close() {
	p.closeOnce.Do(func() {
		p.releaseAll()
		p.server.Close()
	})
}

func (p *IdP) releaseAll() {
	p.mu.Lock()
	releases := append([]func(){}, p.releases...)
	p.mu.Unlock()
	for _, release := range releases {
		release()
	}
}

func (p *IdP) writeHeadersLocked(w http.ResponseWriter) {
	for k, v := range p.headers {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "application/json")
}

func (p *IdP) serveDiscovery(w http.ResponseWriter, _ *http.Request) {
	p.discoveryHits.Add(1)
	p.mu.Lock()
	p.writeHeadersLocked(w)
	status, body := p.failDiscStatus, p.failDiscBody
	doc := map[string]any{"issuer": p.discoveryIssuer, "jwks_uri": p.jwksURI}
	p.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		if _, err := w.Write(body); err != nil {
			p.t.Errorf("jwtauthtest: write discovery failure: %v", err)
		}
		return
	}
	if err := json.NewEncoder(w).Encode(doc); err != nil {
		p.t.Errorf("jwtauthtest: write discovery: %v", err)
	}
}

func (p *IdP) serveJWKS(w http.ResponseWriter, r *http.Request) {
	p.jwksHits.Add(1)
	p.mu.Lock()
	gate := p.activeGate
	p.mu.Unlock()
	if gate != nil {
		p.jwksWaiting.Add(1)
		select {
		case <-gate:
		case <-r.Context().Done():
		}
		p.jwksWaiting.Add(-1)
	}
	p.mu.Lock()
	p.writeHeadersLocked(w)
	fail := p.failJWKS
	body := p.jwksDoc
	if p.jwksOverride != nil {
		body = p.jwksOverride
	}
	p.mu.Unlock()
	if fail != 0 {
		w.WriteHeader(fail)
		return
	}
	if _, err := w.Write(body); err != nil && !peerClosed(err) {
		p.t.Errorf("jwtauthtest: write JWKS: %v", err)
	}
}

// peerClosed reports a write error caused by a client that stopped reading,
// for example after the body limit of the validator.
func peerClosed(err error) bool {
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, net.ErrClosed)
}

func newSigner(t testing.TB, alg string) crypto.Signer {
	t.Helper()
	var (
		key crypto.Signer
		err error
	)
	switch alg {
	case "RS256", "RS384", "RS512", "PS256", "PS384", "PS512":
		key, err = rsa.GenerateKey(rand.Reader, 2048)
	case "ES256":
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "ES384":
		key, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	case "ES512":
		key, err = ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	case "EdDSA":
		_, key, err = ed25519.GenerateKey(rand.Reader)
	default:
		t.Fatalf("jwtauthtest: unsupported alg %q", alg)
	}
	if err != nil {
		t.Fatalf("jwtauthtest: generate %s key: %v", alg, err)
	}
	return key
}

func hashFor(alg string) (crypto.Hash, error) {
	switch alg {
	case "RS256", "PS256", "ES256":
		return crypto.SHA256, nil
	case "RS384", "PS384", "ES384":
		return crypto.SHA384, nil
	case "RS512", "PS512", "ES512":
		return crypto.SHA512, nil
	}
	return 0, fmt.Errorf("unsupported alg %q", alg)
}

func signJWS(key crypto.Signer, alg string, input []byte) ([]byte, error) {
	if alg == "EdDSA" {
		return key.Sign(rand.Reader, input, crypto.Hash(0))
	}
	h, err := hashFor(alg)
	if err != nil {
		return nil, err
	}
	hasher := h.New()
	hasher.Write(input)
	digest := hasher.Sum(nil)
	switch alg[:2] {
	case "RS":
		return key.Sign(rand.Reader, digest, h)
	case "PS":
		return key.Sign(rand.Reader, digest, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: h})
	default:
		return signECDSARaw(key, alg, digest, h)
	}
}

func signECDSARaw(key crypto.Signer, alg string, digest []byte, h crypto.Hash) ([]byte, error) {
	der, err := key.Sign(rand.Reader, digest, h)
	if err != nil {
		return nil, err
	}
	var parsed struct{ R, S *big.Int }
	if _, err := asn1.Unmarshal(der, &parsed); err != nil {
		return nil, fmt.Errorf("parse ECDSA signature: %w", err)
	}
	size := map[string]int{"ES256": 32, "ES384": 48, "ES512": 66}[alg]
	out := make([]byte, 2*size)
	parsed.R.FillBytes(out[:size])
	parsed.S.FillBytes(out[size:])
	return out, nil
}
