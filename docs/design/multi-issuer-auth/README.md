---
unit: M6 internal/auth, pkg/jwtauth, internal/config, internal/httpx/middleware, Helm chart
stage: Design index
status: Proposed
---

# Multiple internal JWT issuers — design index

This folder is the complete design for more than one internal JWT issuer in OpenTAMS. It is the input for the code change. A reader with no other project context must be able to write the code and the tests from this folder and the documents that it links.

Status: implemented on the branch `feat/multi-issuer-auth`. The code accepts one external issuer and zero or more internal issuers from the file at `AUTH_ISSUERS_FILE`. The old variables `AUTH_INTERNAL_ISSUER_URL`, `AUTH_INTERNAL_AUDIENCE`, and `AUTH_INTERNAL_ALLOWED_SUBJECTS` have no effect. Where this design and the code differ, the code is correct (`AGENTS.md`).

The text follows ASD-STE100 Simplified Technical English in pragmatic mode. Code, identifiers, commands, and quoted text keep their original form.

## Read the documents in this sequence

| Step | Document | What it gives you |
|---|---|---|
| 1 | [`nfr-requirements/nfr-requirements.md`](nfr-requirements/nfr-requirements.md) | The problem, the scope, the personas, and the FURPS requirements with acceptance criteria |
| 2 | [`functional-design/business-rules.md`](functional-design/business-rules.md) | Each rule `BR-MIA-*` that the code must obey |
| 3 | [`functional-design/interface-spec.md`](functional-design/interface-spec.md) | The external contract: configuration, Helm values, HTTP responses, logs, metrics, alerts, the Go API of `pkg/jwtauth`, and the release notes |
| 4 | [`functional-design/business-logic-model.md`](functional-design/business-logic-model.md) | The work sequence, the algorithms, the package layout, the Helm templates, and the list of files and documents to change |
| 5 | [`functional-design/test-plan.md`](functional-design/test-plan.md) | Each test `TC-MIA-*` with its input and its expected result, and the map from rules to tests |
| 6 | [`nfr-requirements/tech-stack-decisions.md`](nfr-requirements/tech-stack-decisions.md) | The libraries, and the library facts that the design depends on |
| 7 | [`../../runbooks/auth.md`](../../runbooks/auth.md) | The operator runbook for authentication problems |

Related decision records:

- [ADR-0043](../../adr/0043-multiple-internal-jwt-issuers-from-a-mounted-file.md) (proposed): read the internal issuers from a mounted file.
- [ADR-0044](../../adr/0044-own-jwks-key-cache-on-go-jwt-middleware-v3.md) (proposed): own key cache on go-jwt-middleware v3.
- [ADR-0029](../../adr/0029-authentication-behind-a-provider-interface.md): authentication behind a `Provider` interface.
- [ADR-0030](../../adr/0030-configuration-from-the-environment-only.md): configuration from the environment only. ADR-0043 changes it for the issuers file.
- [ADR-0003](../../adr/0003-pkg-holds-context-agnostic-libraries.md): `pkg/` holds libraries with no OpenTAMS context. `pkg/jwtauth` and `pkg/jwtauth/jwtauthtest` obey it.

Older designs that this design changes: [`../internal-auth/`](../internal-auth/), [`../pkg-jwtauth/`](../pkg-jwtauth/), [`../internal-config/`](../internal-config/), [`../internal-httpx-health/`](../internal-httpx-health/), [`../internal-httpx-middleware/`](../internal-httpx-middleware/). The logic model, section 12, lists the changes.

## Scope

| Area | Change |
|---|---|
| `internal/config` | `Load(p Process)`, the issuers file, the scope of each variable group, and limits on `AUTH_JWKS_TTL` |
| `pkg/jwtauth` | go-jwt-middleware v3, routing by `iss`, own key cache, new error classes, and metrics and logs |
| `pkg/jwtauth/jwtauthtest` | New: a fake OIDC IdP for tests |
| `internal/auth` | One constructor for the validator and the allowlists, an allowlist for each issuer, `Failure`, and the request counter |
| `internal/httpx/middleware` | Pass the provider error to the client, `Retry-After`, log fields, and the request counter |
| `internal/server` | `Deps.AuthMetrics` |
| `internal/httpx/health` | Remove the unused JWKS probe |
| `cmd/opentams` | Each command gives its process to `config.Load`, `buildAuth`, and startup prefetch and log |
| Helm chart | `auth.internal.issuers`, a ConfigMap mounted only in the `serve` pods, and a checksum annotation |
| Documents | Configuration, requirements, older designs, chart README, API description, runbook |

## Terms

| Term | Meaning |
|---|---|
| External issuer | The issuer of `AUTH_EXTERNAL_ISSUER_URL`. Its name is always `external`. It accepts each subject. |
| Internal issuer | An issuer of the issuers file. It accepts only the subjects on its allowlist. |
| Issuers file | The YAML file at `AUTH_ISSUERS_FILE` (BR-MIA-02). |
| Issuer entry | One item of the `internal` list in the issuers file. |
| Name | The configured name of an issuer. Logs and metrics use it. |
| Candidate | A configured issuer whose issuer URL is equal to the `iss` claim of a token (BR-MIA-30). |
| Key cache | The cache of signing keys of one issuer (BR-MIA-40). |
| Snapshot | One immutable value of a key cache: the key set and its times (BR-MIA-41). |
| Fresh, due, stale, expired | The four states of a key set (BR-MIA-42). Due: a request starts a background refresh. Stale: a request waits for a refresh, and uses the old keys only if the refresh fails. |
| Usable keys | A snapshot with a key set of one or more keys, before its stale limit. |
| Stale limit | 4 × TTL after the last successful fetch. After it, the keys are not usable. |
| Fetch | One OIDC discovery request and one JWKS request for one issuer (BR-MIA-43). |
| Cooldown | 30 s after each fetch, in which no new fetch starts for that issuer (BR-MIA-49). |
| Kid miss | A token whose `kid` is not in the usable keys of its issuer. |
| Outcome | The result of authentication for one request: `ok` or one of the eight failure values (BR-MIA-71). |
| `_unmatched` | The `issuer` label value for a request that no issuer matched (BR-MIA-76). |
| Process | The command that loads the configuration: `serve`, `gc`, or `migrate` (BR-MIA-10). |
