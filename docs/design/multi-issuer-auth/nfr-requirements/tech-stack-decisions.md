---
unit: M6 internal/auth, pkg/jwtauth, internal/config, internal/httpx/middleware, Helm chart
stage: NFR Requirements
status: Proposed
---

# Tech Stack Decisions — multiple internal JWT issuers

## 1. Libraries

| Library | Version | Used for | Change |
|---|---|---|---|
| `github.com/auth0/go-jwt-middleware/v3` | v3.4.1 | `validator.Validator` (claims and signature), `jwks.Provider` (discovery and JWKS fetch, no cache) | Replaces v2.3.1 |
| `github.com/lestrrat-go/jwx/v3` | v3.0.13 (required by v3.4.1) | The `jwk.Set` of the key function, `LookupKeyID`, and `jws` in the fake IdP | New direct dependency |
| `gopkg.in/go-jose/go-jose.v2` | — | — | Removed (was indirect through v2) |
| `golang.org/x/sync/singleflight` | v0.22.0 | One fetch at a time for each issuer (`DoChan`) | Already a direct dependency |
| `gopkg.in/yaml.v3` | v3.0.1 | Strict decode of the issuers file (`KnownFields(true)`) | Already a direct dependency (`go.mod:29`) |
| `github.com/prometheus/client_golang` | current | Metrics | No change |
| `go.uber.org/zap` | current | Logs | No change |

## 2. go-jwt-middleware v3

*Decision: upgrade to v3, and use only its validator and its non-caching provider.*

Facts that the design depends on (v3.4.1, verified in the module source):

| Fact | Where | Effect on the design |
|---|---|---|
| `WithKeyFunc(func(context.Context) (any, error))` | `validator/option.go:20` | The key function returns our `jwk.Set` |
| A `jwk.Set` gives selection by `kid`, `WithUseDefault(true)`, and `WithInferAlgorithmFromKey(true)`. Each other type is one raw key. | `validator/validator.go:295-313` | BR-MIA-52, BR-MIA-91 |
| The validator examines `alg` against the permitted list before the key function | `validator/validator.go:207-227` | BR-MIA-38 copies the order |
| The validator examines `iss` before the key function | `validator/validator.go:231-251` | No fetch for a wrong `iss` |
| Some error codes come from a search in the jwx error text | `validator/validator.go:320-333` | BR-MIA-92: the classes come from our data |
| Clock skew default is 0 | `validator/validator.go:151` | Same as v2 today |
| `jwks.Provider.KeyFunc` does discovery and fetch on each call. The result is a `jwk.Set`. | `jwks/provider.go:82-109` | The fetcher of the cache (BR-MIA-43) |
| `fetchJWKS` reads the body with `io.ReadAll` and no limit. It skips keys that jwx cannot parse. | `jwks/provider.go:115-140` | BR-MIA-45 adds the limit. A set of only unknown keys is empty, which is a failure (BR-MIA-48). |
| Discovery reads at most 1 MiB. On a non-2xx status, it puts the body (up to 1 MiB) in the error text | `internal/oidc/oidc.go:73-80` | BR-MIA-45, BR-MIA-72 (error cut at 1,024 bytes) |
| Discovery refuses an `issuer` different from the issuer URL | `internal/oidc/oidc.go:102` | BR-MIA-43 |
| Discovery refuses an `http` `jwks_uri` for an `https` issuer | `internal/oidc/oidc.go:119-128` | BR-MIA-43 |
| `CachingProvider` refreshes at 80% of the TTL with a 30 s timeout, has no stale limit and no cooldown after a failure | `jwks/provider.go` | Not used (ADR-0044) |

Why v3, and not v2 with changes:

- `go-jose` v2 is not supported ("Version 2 of this library is no longer supported", its README). The next advisory in it will probably have no v2 correction.
- The last v2 release of go-jwt-middleware was v2.3.1 (2025-11-21). v3.4.1 was released 2026-12-08.
- No open advisory applies to v2 or to `go-jose` v2.6.3 today (OSV, checked 2026-12-10). The upgrade is preventive.

## 3. jwx v3 thread safety

*Decision: publish a new `jwk.Set` for each fetch, and never change a published set or key.*

| Fact | Where |
|---|---|
| The set type has a `sync.RWMutex`. `AddKey`, `RemoveKey`, `Clear`, and `LookupKeyID` take it. `Keys()` does not. | `jwk/interface.go:121-126`, `jwk/set.go:278` |
| The verify path only reads the set and the keys | `jws/key_provider.go:112-210`, `jws/jws.go:99-108`, `jwk/convert.go:373-399` |
| Key getters such as `rsaPublicKey.N()` take no lock | `jwk/rsa_gen.go:114-118` |
| The lock guard in RSA `Export` is inverted (`if !ok { locker.rlock() }`) | `jwk/rsa.go:135-139`, `:215-219` |

Thus a read during a change of a key is a data race. An immutable snapshot (BR-MIA-41) removes the problem without a dependency on the locks of jwx.

## 4. singleflight

| Fact | Where | Effect |
|---|---|---|
| `DoChan` runs the function in a new goroutine | `singleflight.go:138` | The fetch continues after a waiter stops (BR-MIA-44) |
| The channel has a buffer of 1 | `singleflight.go:122` | A caller that does not read it does not block a goroutine |
| Waiters are released after the function returns | `singleflight.go:158`, `:176-177` | The function publishes the snapshot (BR-MIA-47) |
| A panic in the function is re-raised in a new goroutine and cannot be recovered | `singleflight.go:163-168` | The fetch recovers its own panics (BR-MIA-54) |
| On `runtime.Goexit` nothing is sent | `singleflight.go:171-172` | Do not recover `Goexit` |

## 5. Rejected alternatives

| Alternative | Why rejected |
|---|---|
| v3 `CachingProvider` | No stale limit, no cooldown after a failure, no body limit on the JWKS, no per-request wait limit, no way to tell "no keys" from "unknown kid" without the error text |
| v3 `MultiIssuerProvider` | It makes one `CachingProvider` for each issuer (`jwks/multi_issuer_provider.go:197-240`), so it has the same gaps. It is made for one validator with a list of issuers, and that validator has one audience list for all issuers. This design needs one audience and one allowlist for each issuer. |

Other JWT libraries were not examined. The upgrade stays in the library family that the code uses today.
