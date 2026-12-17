---
status: "proposed"
date: 2026-12-11
decision-makers: OpenTAMS maintainers
consulted: OpenTAMS maintainers
informed: OpenTAMS contributors
---

# Use an own JWKS key cache on go-jwt-middleware v3

## Context and Problem Statement

`pkg/jwtauth` verifies tokens with `github.com/auth0/go-jwt-middleware/v2` and its `jwks.CachingProvider`, one for each issuer. v2 uses `gopkg.in/go-jose/go-jose.v2`, which is no longer supported. No advisory applies to either today.

With N internal issuers ([ADR-0043](0043-multiple-internal-jwt-issuers-from-a-mounted-file.md)), the behaviour of the key cache decides whether a problem at one IdP affects the callers of other issuers. **What the code does today** (v2.3.1, `jwks/provider.go:162-221`, and `pkg/jwtauth/jwtauth.go:98-113`):

* `Validate` tries each issuer in sequence. A token for the last issuer goes through each other issuer first.
* The cache holds its write lock during the network fetch. All requests for that issuer wait for the fetch.
* After a failed background refresh, the cache deletes the keys. Then each request fetches again, one after the other, on its own request context. During an IdP outage, each request waits for a failed fetch and then gets 401.
* A token with a new `kid` gets 401 until the TTL ends. There is no fetch on an unknown `kid`.
* The JWKS body has no size limit.
* Each failure gives 401. The client cannot tell "your token is wrong" from "the server cannot get keys".

go-jwt-middleware v3 (v3.4.1) uses `lestrrat-go/jwx` v3. Its `CachingProvider` refreshes in the background, but it has no limit on the age of stale keys, no cooldown after a failed fetch, no limit on the JWKS body, and no limit on the time that a request waits. Its validator finds some error codes by a search in the jwx error text.

How does `pkg/jwtauth` get and keep the signing keys of N issuers?

This ADR is `proposed`. The change that adds it also implements it in `pkg/jwtauth`. The status changes to `accepted` when that change merges.

## Considered Options

* Keep v2 and its `CachingProvider`
* v3 with its `CachingProvider` (or `MultiIssuerProvider`, which makes one `CachingProvider` for each issuer)
* The v3 JWKS provider and jwx v3, with an own key cache in `pkg/jwtauth`

## Decision Outcome

Chosen option: "The v3 JWKS provider and jwx v3, with an own key cache in `pkg/jwtauth`", because it is the only option that isolates the issuers, bounds the fetch load, and tells "no keys" from "unknown key" without the error text of a library.

The cache:

1. Routes each token to the issuers with the same `iss`. An unknown `iss` causes no fetch.
2. Keeps one immutable snapshot for each issuer in an `atomic.Pointer`. A published key set never changes.
3. Fetches with the non-caching v3 `jwks.Provider` (OIDC discovery and JWKS on each fetch), with a 15 s timeout on a context that no request can cancel, and a 1 MiB body limit.
4. Runs at most one fetch for each issuer (`singleflight.DoChan`). A request waits for it for at most 2 s.
5. Starts a 30 s cooldown after each fetch, success or failure.
6. Has no timer. A request starts each fetch: in the background without a wait after 0.8 × TTL, with a wait after TTL (the request uses the old keys if this refresh fails or is slow, and at once with no wait if a fetch failed since the last success), and with a wait when the keys are missing or a token has an unknown `kid`.
7. Keeps the last keys during an outage, up to 4 × TTL. A successful response with zero keys is not an outage: it replaces the keys, and the issuer then gets 503 until the IdP publishes keys again.
8. Recovers a panic in the fetch, logs it, and starts the cooldown.
9. Gives a class for each failure: no keys (503 with `Retry-After: 5` or `30`), unknown `kid` (401), and others.

The external issuer gets the same behaviour.

The token check calls jwx v3 directly. It decodes the claims one time, selects the issuers by the parsed `iss`, verifies the signature with `jws.Verify` and the key set of the snapshot (a key `alg` other than the issuer algorithm is refused), and examines the claims with `jwt.Validate`. This is the pattern of the jwx key-provider example and of Nimbus `JWTClaimsSetAwareJWSKeySelector`. go-jwt-middleware v3 gives only the JWKS fetch (`jwks.NewProvider`).

### Consequences

* Good, because a slow or failed IdP affects only the tokens of its own issuer.
* Good, because the fetch load is bounded: one fetch at a time and at most one each 30 s for each issuer, also for tokens with random `kid` values.
* Good, because a key rotation needs no wait for the TTL.
* Good, because a client gets 503 with `Retry-After` when the server cannot get keys, and does not ask its IdP for new tokens again and again.
* Good, because the module no longer depends on go-jose v2.
* Bad, because the project owns about 300 lines of concurrent code, with its tests (races, a cold cache under load, a panic in the fetch).
* Bad, because `Validate` is about 23% slower than on v2. jwx converts the key to a raw key on each check, and go-jose v2 converted it one time (NFR-MIA-P1).
* Bad, because the response for the external issuer changes during an IdP outage: 503 in place of 401. The release notes must state it.
* Bad, because the server trusts a key that the IdP removed for up to 4 × TTL after a failed fetch, until the next successful fetch (TTL while all fetches succeed). `AUTH_JWKS_TTL` has a limit of 1 h for this reason.
* Bad, because on an issuer with no traffic, the first request after the TTL waits for one fetch. This wait is the cost of "TTL during normal operation" without a timer.

## More Information

* Design, rules, and tests: [`docs/design/multi-issuer-auth/`](../design/multi-issuer-auth/README.md) (BR-MIA-30 to BR-MIA-57, BR-MIA-90 to BR-MIA-92). The library facts with file and line: [`tech-stack-decisions.md`](../design/multi-issuer-auth/nfr-requirements/tech-stack-decisions.md).
* Related: [ADR-0029](0029-authentication-behind-a-provider-interface.md), [ADR-0003](0003-pkg-holds-context-agnostic-libraries.md) (`pkg/jwtauth` stays without OpenTAMS context).
* Rejected options:
  * Keep v2: go-jose v2 is not supported, and the v2 cache has the problems in the context.
  * v3 `CachingProvider`: no stale limit, no cooldown after a failure, no JWKS body limit, no wait limit, and no way to classify a failure without the error text.
  * v3 `MultiIssuerProvider`: one `CachingProvider` for each issuer, so the same gaps. Also one validator for all issuers, with one audience list.
  * The v3 validator, one for each issuer, on the own cache: it decodes the token five times (38% slower than v2), and the routing needs an own pre-parse in front of it.
