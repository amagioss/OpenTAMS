---
unit: M6 internal/auth, pkg/jwtauth, internal/config, internal/httpx/middleware, Helm chart
stage: NFR Requirements
status: Complete
---

# Tech Stack Decisions — multiple internal JWT issuers

## 1. Libraries

| Library | Version | Used for | Change |
|---|---|---|---|
| `github.com/auth0/go-jwt-middleware/v3` | v3.4.1 | `jwks.Provider` (discovery and JWKS fetch, no cache) only | Replaces v2.3.1 |
| `github.com/lestrrat-go/jwx/v3` | v3.0.13 (required by v3.4.1) | Parse of the token (`jws.Parse`, claims decoder), signature check (`jws.Verify` with the `jwk.Set` of the cache), claim checks (`jwt.Validate`), and `jws` in the fake IdP | New direct dependency |
| `gopkg.in/go-jose/go-jose.v2` | — | — | Removed (was indirect through v2) |
| `golang.org/x/sync/singleflight` | v0.22.0 | One fetch at a time for each issuer (`DoChan`) | Already a direct dependency |
| `gopkg.in/yaml.v3` | v3.0.1 | Strict decode of the issuers file (`KnownFields(true)`) | Already a direct dependency (`go.mod:29`) |
| `github.com/prometheus/client_golang` | current | Metrics | No change |
| `go.uber.org/zap` | current | Logs | No change |

## 1a. jwx v3 parse and checks

*Decision: call jwx directly. Decode the claims one time, select the issuer by the parsed `iss`, verify with `jws.Verify`, and examine the claims with `jwt.Validate` (BR-MIA-30, BR-MIA-39).*

This is the replacement that jwx gives for the `jwt.WithKeySetProvider` of jwx v2 (`Changes-v2.md:365-375`, and the example `Example_jwt_parse_with_key_provider_use_token` in `docs/01-jwt.md`). Nimbus has the same pattern (`JWTClaimsSetAwareJWSKeySelector`, recommended in the Spring Security documentation for multi-tenancy).

Facts that the design depends on (v3.0.13, verified in the module source):

| Fact | Where | Effect on the design |
|---|---|---|
| `jws.Parse` with `jws.WithCompact()` accepts only the compact serialization | `jws/jws.go:265-321` | BR-MIA-30, BR-MIA-32 |
| `jwt.Parse` guesses the format with one more JSON decode, and a payload with JWS members is read as a JWS | `jwt/jwt.go:332`, `format.go:52-100` | The claims are decoded with `json.Unmarshal` into `jwt.New()`, the call that `jwt.ParseString` makes after a verification |
| `jws.WithKeySet` with `WithUseDefault(true)` and `WithInferAlgorithmFromKey(true)` selects the key by `kid`, or the only key of the set for a token with no `kid` | `jws/key_provider.go:112-207` | BR-MIA-52, BR-MIA-91 |
| When a key of the set has an `alg`, `jws.WithKeySet` verifies with that `alg`, not with the `alg` of the header | `jws/key_provider.go:120-126` | BR-MIA-39 step 2: `jws.WithKeyUsed` gives the key, and a key `alg` that is not the issuer algorithm is refused (TC-MIA-060). Without this, a JWKS key with `"alg": "HS256"` or `"PS256"` overrides the algorithm of the issuer. |
| `jws.Verify` parses the token again, and signs over the decoded header and payload, encoded again with base64url without padding | `jws/verify_context.go:109`, `:140-155` | BR-MIA-30: the claims are decoded one time, the JWS is parsed two times |
| The base64 decoder of jwx accepts padded and standard base64 | `internal/base64/base64.go:88-133` | BR-MIA-32: one token can have more than one string form |
| `jwt.Validate` examines `iat`, `exp`, and `nbf` by default, with a clock skew of 0 | `jwt/validate.go:53-63` | BR-MIA-39, same skew as v2 |
| The verifier converts a `jwk.Key` to a raw key on each call | `jws/jwsbb/verify.go:64`, `internal/keyconv/keyconv.go:45-52` | The cost of NFR-MIA-P1. Nimbus also converts on each call (`JWSVerificationKeySelector.selectJWSKeys`). |
| A `NumericDate` accepts a number, or a string with a number or an RFC 3339 time | `jwt/internal/types/date.go:62-72`, `:110-131` | BR-MIA-32 (`expired`) |

Results of the parse for the edge cases (measured with the fake IdP, TC-MIA-047, TC-MIA-048, TC-MIA-052, TC-MIA-097):

| Member | Value | Result |
|---|---|---|
| `alg` | `null`, a number, `""` | `malformed` |
| `alg` | absent | `invalid` (BR-MIA-38) |
| `kid` | a number | `malformed` |
| `kid` | `null`, `""` | the `kid` `""`, a kid miss (BR-MIA-52) |
| `typ` | a number | `malformed` |
| `iss` | `null`, `""`, absent | `no_match` |
| `iss` | a number | `malformed` |
| `sub` | `null` | absent |
| `aud`, `exp`, `nbf`, `iat` | `null` | `malformed` |
| `aud` | a number, `[1]` | `malformed` |
| `exp` | `true` | `malformed` |
| `exp` | `"1"` | `expired` |
| `jti` | a number | `malformed` |
| A part | `=` padding, or the standard base64 alphabet | the same result as the part without them |

## 2. go-jwt-middleware v3

*Decision: upgrade to v3, and use only its non-caching provider.*

Facts that the design depends on (v3.4.1, verified in the module source):

| Fact | Where | Effect on the design |
|---|---|---|
| The validator decodes the token five times: `jws.Parse`, the `iss` for the issuer check, `jwt.ParseString`, and the supplementary claims | `validator/validator.go:203`, `:231`, `:317`, `:403` | Not used: with an own pre-parse for the routing, `Validate` was 38% slower than v2 |
| The validator has one flat audience list and one flat algorithm list | `validator/validator.go:207-227`, `:627-643` | Not used: BR-MIA-39 needs the values of each issuer |
| Some error codes come from a search in the jwx error text | `validator/validator.go:320-333` | BR-MIA-92: the classes come from typed data |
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
| v3 validator, one for each issuer, behind an own pre-parse | The token is decoded five times. `Validate` was 38% slower than v2 (`benchstat`, count 15). The pre-parse and jwx decided the edge cases with different rules. |
| jwx, with an own token parser and an own cache of raw keys | `Validate` was 5% slower than v2, but the project owns a JSON scanner for untrusted input and a copy of the key selection of jwx. |
| `go-jose` v4 (the library of go-oidc and Kubernetes) | It converts the keys one time when it reads the JWKS, so it is probably faster (not measured). The fetch of go-jwt-middleware v3 gives a jwx `jwk.Set`, so this change also changes the fetch and ADR-0044. |

The upgrade stays in the library family that the code uses today.
