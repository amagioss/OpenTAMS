---
unit: M6 internal/auth, pkg/jwtauth, internal/config, internal/httpx/middleware, Helm chart
stage: NFR Requirements
status: Proposed
---

# Requirements — multiple internal JWT issuers (FURPS)

Each requirement has an identifier `NFR-MIA-*` and one or more tests (`TC-MIA-*`, [`../functional-design/test-plan.md`](../functional-design/test-plan.md)). The rules `BR-MIA-*` are in [`../functional-design/business-rules.md`](../functional-design/business-rules.md). A decision note has the form *Decision. Rationale. Rejected.*

## 1. Problem statement and scope

OpenTAMS accepts tokens from one external issuer (end users and partners) and from at most one internal issuer (service accounts). The internal issuer is set with three environment variables: `AUTH_INTERNAL_ISSUER_URL`, `AUTH_INTERNAL_AUDIENCE`, and `AUTH_INTERNAL_ALLOWED_SUBJECTS`.

Services in more than one cluster, or behind more than one IdP, need more than one internal issuer. Each Kubernetes cluster has its own ServiceAccount issuer. Thus one OpenTAMS deployment that serves two clusters needs two internal issuers, each with its own subject allowlist.

The current code also has problems that this change must correct, because the new behaviour depends on them:

- The middleware replaces each provider error with 401 "authentication failed" (`internal/httpx/middleware/middleware.go:35-38`). A 403 and an expired-token 401 never reach the client.
- The validator tries each issuer in sequence (`pkg/jwtauth/jwtauth.go:98-113`). With N issuers, a token for the last issuer first goes through N − 1 other issuers, and each can wait on a key fetch.
- `pkg/jwtauth` uses `go-jose` v2, which is no longer supported.
- `config.Load` examines the authentication variables for `gc` and `migrate`, which do not authenticate requests.

| In scope | Not in scope |
|---|---|
| N internal issuers, each with a name, an issuer URL, an audience, and a subject allowlist | More than one external issuer |
| The issuers in a mounted YAML file, made by the Helm chart from a values list | Hot reload of the file |
| Routing of a token to its issuer by `iss` | A TTL for each issuer |
| An own key cache on go-jwt-middleware v3 | Wildcards in subject allowlists |
| 401, 403, and 503 responses that the client can act on | Roles or permissions (RBAC) |
| Metrics, logs, alerts, and a runbook | A list of audiences for each issuer |
| `config.Load` for each process | The `make vuln` advisories on `main` (a separate change) |
| Removal of the unused JWKS health probe | The `SIGHUP` `LOG_LEVEL` problem (a separate change) |

## 2. Personas and surfaces

| Persona | Need |
|---|---|
| Operator (DevOps) | Adds an internal issuer with a values change. Gets a clear startup error for a bad entry. Sees the state of each issuer in metrics and alerts. |
| Service integrator | Gets a token from an internal IdP and calls OpenTAMS. Needs to know why a call fails: wrong subject (403), expired (401), IdP problem (503). |
| External client | Calls with a token of the external issuer. Needs `Retry-After` on a 503. |
| Security reviewer | Needs fail-closed rules, no open issuer by a mistake, no token or unverified claim in the logs, and bounded trust in a removed key. |
| Support engineer | Answers "why did my call fail?" from the request log and the runbook. |
| Maintainer | Changes the code later. Needs rules, tests, and decision records. |

Surfaces: environment variables and the issuers file, Helm values, HTTP error responses, logs, metrics and alerts, the Go API of `pkg/jwtauth`, and `/health/details` (a removal). The interface specification gives each surface.

## 3. Functionality

| ID | Requirement | Rules | Tests |
|---|---|---|---|
| NFR-MIA-F1 | The server accepts tokens from one external issuer and from N ≥ 0 internal issuers. | BR-MIA-01, -02, -24 | 001, 002, 110, 111 |
| NFR-MIA-F2 | Each internal issuer has its own subject allowlist. A subject on the list of issuer A is not permitted on a token of issuer B. | BR-MIA-21, -22 | 111, 112, 113, 114 |
| NFR-MIA-F3 | The issuers come from one YAML file, named by `AUTH_ISSUERS_FILE`. The decode is strict, and the rules of BR-MIA-04 apply. | BR-MIA-03, -04, -05 | 003–018 |
| NFR-MIA-F4 | `AUTH_INTERNAL_*` has no effect. | BR-MIA-07 | 019, 035, 177, 203 |
| NFR-MIA-F5 | `config.Load` reads and examines only the variables of its process. | BR-MIA-10, -11, -13 | 021–025, 033, 034 |
| NFR-MIA-F6 | The server routes each token to the issuers with the same `iss`. Each issuer examines only its own audience and algorithm. | BR-MIA-30, -31, -39 | 044–049, 057 |
| NFR-MIA-F7 | The client gets 403 for a subject that is not permitted, 401 `token-expired` for an expired token, and 503 with `Retry-After` when no keys are usable. | BR-MIA-25, -53, -60–63 | 117, 130–134 |
| NFR-MIA-F8 | `pkg/jwtauth` uses go-jwt-middleware v3 and has no v2 or go-jose v2 dependency. Its function signatures do not change. The release notes name its behaviour changes (BR-MIA-37). | BR-MIA-37, -90, -91 | 042, 043, 054, 056, 200, 201 |
| NFR-MIA-F9 | The Helm chart takes a list of internal issuers and gives the file only to the `serve` pods. | BR-MIA-80–85 | 170–179 |

*Decision: N internal issuers and one external issuer (scope a). Rationale: the need is for more service-account issuers. Rejected: (b) more external issuers (no stated need). Rejected: (c) one list for all issuers with a policy for each (breaks each deployment, and a mistake in the policy opens an issuer to all subjects).*

*Decision: a mounted file, named by an environment variable. Rationale: a list of entries with a list of subjects in each does not fit in flat variables. A JSON value in one variable is hard to quote and to read. Numbered variables let a typing error in the prefix remove an issuer silently. TLS already uses an environment variable that names a mounted file (`SERVER_TLS_CERT_FILE`). Rejected: JSON in one variable. Rejected: numbered variables. ADR-0043 records the change to ADR-0030.*

*Decision: replace `AUTH_INTERNAL_*`. Rationale: the maintainers control all current deployments and clients. Rejected: keep the variables as one more way to configure the same thing.*

*Decision: the fixed rule "not `external` needs an allowed subject". Rationale: fails closed. Rejected: "an internal name needs an allowed subject" (fails open for an issuer that is not in the map).*

*Non-goals: more external issuers, hot reload, a TTL for each issuer, wildcard subjects, RBAC, an audience list.*

## 4. Usability

| ID | Requirement | Rules | Tests |
|---|---|---|---|
| NFR-MIA-U1 | Each error about the issuers file starts with `AUTH_ISSUERS_FILE: `, names the entry by index and name, and keeps the line number of a YAML error. All rule errors appear together. | BR-MIA-05 | 003–017 |
| NFR-MIA-U2 | The server logs the loaded issuers (name and URL) at startup. | BR-MIA-06 | 032 |
| NFR-MIA-U3 | `helm lint`, `helm install`, and `helm upgrade` refuse an entry that breaks the values schema. `helm template`, `helm install`, and `helm upgrade` refuse an entry that breaks a template check, before Helm changes an object. `helm lint` shows a template check failure as an INFO line and exits 0. | BR-MIA-83, -84 | 176, 178, 180 |
| NFR-MIA-U4 | Each failure has a distinct problem type and a detail that the caller can act on. The 403 detail names the verified subject and the issuer URL. | BR-MIA-25, -61, -63 | 112, 117, 131, 134 |
| NFR-MIA-U5 | The operator documents give the file format, the exact-match rule for `iss` with a command to decode it, a cross-cluster checklist, the IdP grant caveat, the meaning of the TTL, and the client behaviour on 503. The release notes give the ten items of interface specification section 9. | — | 204, 206 |
| NFR-MIA-U6 | `pkg/jwtauth` has package documentation and a runnable example. | BR-MIA-37 | 104 |

*Decision: the reader is an unexported helper in `internal/config`. Rationale: one caller. Rejected: a package in `pkg/`.*

*Decision: no guidance about audience values in the documents. Rationale: the right value depends on the IdP, and a general rule can be wrong.*

## 5. Reliability

| ID | Requirement | Rules | Tests |
|---|---|---|---|
| NFR-MIA-R1 | A failure or a slow IdP of one issuer does not change the result or the latency for a token of another issuer. | BR-MIA-30, -40 | 044, 098, 193 |
| NFR-MIA-R2 | During an IdP outage, the server keeps the last keys for up to 4 × TTL. While all fetches succeed, a key that the IdP removed stops being accepted within one TTL, also on an issuer with no traffic. After a failed fetch, requests with stale keys do not wait: the old keys answer at once until the next successful fetch or the stale limit. | BR-MIA-42, -48, -50 | 073, 085, 086, 099 |
| NFR-MIA-R3 | The fetch load is bounded: one fetch at a time for each issuer, and a cooldown of 30 s after each fetch, for all triggers. | BR-MIA-46, -49, -50 | 083, 084, 088, 089, 091 |
| NFR-MIA-R4 | A request waits for keys for at most 2 s. A fetch stops after 15 s. A response body is at most 1 MiB. | BR-MIA-44, -45, -51 | 058, 077, 078, 080, 081 |
| NFR-MIA-R5 | No data race: requests read an immutable snapshot, and no code changes a published key set. | BR-MIA-41 | 041, 084, 092, 093 |
| NFR-MIA-R6 | A panic in a fetch does not stop the process, and the cooldown starts. | BR-MIA-54 | 087, 094 |
| NFR-MIA-R7 | The server fails closed: no usable keys gives 503, never an accepted token. A key set with zero keys from the IdP removes the old keys. An issuer with no allowlist accepts no subject. | BR-MIA-21, -48, -53 | 086, 089, 115 |
| NFR-MIA-R8 | Readiness does not depend on the IdPs. | BR-MIA-57 | 160 |

*Decision: an own key cache with jwx v3 (option D). Rationale: the v3 `CachingProvider` has no stale limit, no cooldown after a failure, no per-request wait limit, and no body limit on the JWKS. It also has no hook to classify "no keys" and "unknown kid". Rejected: the v3 `CachingProvider` as it is. Rejected: v2 with changes (go-jose v2 is not supported). ADR-0044 records it.*

*Decision: OIDC discovery on each fetch. Rationale: fetches are rare, and a moved JWKS URL needs no extra rule. Rejected: keep the `jwks_uri`.*

*Decision: a stale limit of 4 × TTL, and a TTL from 30 s to 1 h. Rationale: BR-MIA-12 and BR-MIA-42.*

*Decision: 503 for no keys, 401 for an unknown `kid`. Rationale: BR-MIA-53.*

*Decision: constant `Retry-After` values 5 and 30, no random part. Rationale: RFC 9110 gives `Retry-After` as a hint. Clients add jitter (AWS, gRPC). A relative value keeps the spread of the clients. Rejected: the remaining cooldown (an absolute time).*

*Decision: a fetch at startup in the background, not in the readiness probe. Rationale: an IdP outage must not stop a rollout or take pods out of service. Rejected: wait for keys at startup.*

*Decision: the external issuer gets the same cache behaviour. Rationale: one code path. The release notes name the change (401 becomes 503 during an outage).*

## 6. Performance

| ID | Requirement | Tests |
|---|---|---|
| NFR-MIA-P1 | `Validate` on v3 is not more than 25% slower than on v2 (`benchstat`, count 10). If it is, the maintainers decide before the merge. | 194 |
| NFR-MIA-P2 | A warm `Authenticate` has a p99 of less than 1 ms (`OPENTAMS_PERF_AUTH_VALIDATE_MS`). | 190 |
| NFR-MIA-P3 | The budget of P2 applies with 1, 10, and 50 internal issuers. | 191 |
| NFR-MIA-P4 | A token with an unknown `iss`, and a malformed token, cause zero key fetches and zero signature checks. | 045, 048, 192 |
| NFR-MIA-P5 | An issuer whose IdP does not answer does not slow the tokens of another issuer. | 098, 193 |
| NFR-MIA-P6 | The pull request reports the parallel benchmark (`b.RunParallel`). | 194 |

*Decision: a budget of 25% for NFR-MIA-P1 (the first budget was 10%, then 20%). The maintainers accepted the measured +22.7% (2026-12-17). Rationale: the RSA check costs the same on v2 and v3. The difference is that jwx converts the key to a raw key on each check, as Nimbus does, and go-jose converts it one time. Only an own cache of raw keys or an own parser gets under 10% with jwx, and this design keeps no own token code (BR-MIA-30). The check of the key `alg` (BR-MIA-39 step 2) adds about 1 µs. The difference is about 11 µs for each request. Rejected: an own cache of raw keys. Rejected: a change to go-jose v4 (tech-stack decisions, section 5).*

*Rationale for the 1 ms budget: the request budget for URL generation is p99 < 20 ms (`docs/requirements.md:565`), and authentication runs on each request.*

## 7. Serviceability

| ID | Requirement | Rules | Tests |
|---|---|---|---|
| NFR-MIA-S1 | `opentams_auth_requests_total{issuer, outcome}` counts each request through authentication. Requests that no issuer matched have `issuer="_unmatched"`. | BR-MIA-71, -76, -78 | 121, 130, 137, 138 |
| NFR-MIA-S2 | `opentams_auth_jwks_fetch_total`, `…_fetch_duration_seconds`, and `…_last_success_timestamp_seconds` show the fetches of each issuer. | BR-MIA-77 | 100, 103 |
| NFR-MIA-S3 | Logs: the request log has `auth_subject`, `auth_issuer`, or `auth_failure`. The cache logs each failed fetch, each panic, each key change, and the expiry of the keys. No log contains a token or an unverified claim. | BR-MIA-70, -72 | 073, 075, 101, 102, 135, 136 |
| NFR-MIA-S4 | `docs/runbooks/auth.md` has six scenarios: A1 503 for one issuer, A2 many `unknown_kid`, A3 403 after a configuration change, A4 the server does not start, A5 discovery issuer mismatch, and A6 a client reports a 401. | — | 205 |
| NFR-MIA-S5 | The alerts `AuthKeysUnavailable`, `AuthJWKSFetchFailing`, and `AuthJWKSFetchPanic` are documented with their expressions. | — | 205 |
| NFR-MIA-S6 | `/health/details` has no JWKS component. | BR-MIA-88 | 161 |

*Decision: the `issuer` label is the configured name. Rationale: bounded, and known to the operator. Rejected: the issuer URL (long, and it can contain a path).*

*Decision: `_unmatched` for requests that no issuer matched. Rationale: BR-MIA-76.*

*Decision: `missing_token`, `malformed`, and `unknown_issuer` are separate outcomes. Rationale: they have different owners (client code, client token, configuration). Envoy and go-jwt-middleware v3 also separate them.*

*Decision: no alert on `unknown_kid`. Rationale: a caller can choose any `kid`.*

*Decision: remove the JWKS health probe. Rationale: BR-MIA-88.*

## 8. Acceptance criteria

| ID | Criterion | Tests |
|---|---|---|
| AC-MIA-01 | An operator sets two internal issuers in the Helm values. A token of each issuer with an allowed subject is accepted, with the issuer name in the request log. | 111, 135, 171, 172 |
| AC-MIA-02 | A token of issuer B with a subject that only issuer A permits gets 403 with the subject and the URL of B in the detail. | 113, 134 |
| AC-MIA-03 | A bad issuers file stops `opentams serve` with an error that names the entry and the problem. | 009–017 |
| AC-MIA-04 | `opentams gc` and `opentams migrate` start without the authentication variables. | 022, 025, 033, 034 |
| AC-MIA-05 | When the IdP of one issuer does not answer, its callers get 503 with `Retry-After`, the callers of other issuers are not affected, and `/readyz` gives 200. | 089, 090, 098, 132, 160 |
| AC-MIA-06 | After a key rotation, a token with the new `kid` is accepted after one fetch. | 084, 092 |
| AC-MIA-07 | Tokens with random `kid` values cause at most one fetch each 30 s for each issuer. | 088, 089 |
| AC-MIA-08 | An expired token gets 401 `token-expired`, and a subject that is not permitted gets 403 `forbidden`. | 117, 131 |
| AC-MIA-09 | The metrics show the outcome of each request and the fetches of each issuer. | 100, 137 |
| AC-MIA-10 | The request log has `auth_subject` and `auth_issuer` on success, and `auth_failure` on failure. | 135 |
| AC-MIA-11 | A warm `Authenticate` has a p99 of less than 1 ms with 50 internal issuers. | 190, 191 |
| AC-MIA-12 | The module has go-jwt-middleware v3 and no v2 and no go-jose v2. | 200 |
| AC-MIA-13 | A change of the issuers list in the Helm values restarts the `serve` pods. | 174 |

## 9. Deferred items and open questions

| Item | Status |
|---|---|
| `make vuln` fails on `main` with 24 reachable advisories (stdlib, `x/net`, otel, `klauspost/compress`, `kin-openapi`). None is in the JWT libraries. | Separate change. This change must add no new advisory. |
| `SIGHUP` reload of `LOG_LEVEL` | Separate change. |
| More than one external issuer | Not planned. The top-level key `internal` lets a later change add `external` to the file. |
| A list of audiences for each issuer | Not planned. A later change can add `audiences` next to `audience`. |
| Hot reload of the issuers file | Not planned. A change restarts the pods (BR-MIA-82). |
| `AGENTS.md` says `make api-check` fails on `main`. It passes (verified 2026-12-11). | Correct in this change or in a separate one (logic model section 12). |
