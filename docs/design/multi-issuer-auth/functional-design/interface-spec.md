---
unit: M6 internal/auth, pkg/jwtauth, internal/config, internal/httpx/middleware, Helm chart
stage: Functional Design
status: Complete
---

# Interface Specification — multiple internal JWT issuers

This document gives the external contract of the change: configuration, Helm values, HTTP responses, logs, metrics, alerts, the Go API of `pkg/jwtauth`, and the release notes. Each text in `code` format is exact. The tests compare these texts. The rules `BR-MIA-*` are in [`business-rules.md`](business-rules.md).

## 1. Surfaces

| Surface | Who uses it | Section |
|---|---|---|
| Environment variables and the issuers file | Operator | 2 |
| Helm values | Operator | 3 |
| HTTP responses of the TAMS API | Service integrator, external client | 4 |
| Structured logs | Support, operator | 5 |
| Prometheus metrics and alerts | Operator | 6, 7 |
| Go API of `pkg/jwtauth` | Maintainer, other Go services | 8 |
| Release notes and operator documentation | Operator | 9, 10 |

`/health/details` changes too: it no longer has a `jwtauth` component (BR-MIA-88). The OpenAPI schema of `/health/details` does not name components, so it does not change.

## 2. Configuration

### 2.1 Environment variables

| Variable | Change | Default | Read by | Rule |
|---|---|---|---|---|
| `AUTH_ISSUERS_FILE` | New | (empty) | `serve` | Path of the issuers file. Empty means no internal issuers. BR-MIA-01 |
| `AUTH_JWKS_TTL` | Changed | `15m` | `serve` | 30 s to 1 h, both included. BR-MIA-12 |
| `AUTH_EXTERNAL_ISSUER_URL` | Scope changed | (empty) | `serve` | Required for `serve` when `APP_ENV` is not `development`. BR-MIA-13 |
| `AUTH_EXTERNAL_AUDIENCE` | Scope changed | (empty) | `serve` | As `AUTH_EXTERNAL_ISSUER_URL` |
| `AUTH_INTERNAL_ISSUER_URL` | Removed | — | none | No effect. BR-MIA-07 |
| `AUTH_INTERNAL_AUDIENCE` | Removed | — | none | No effect |
| `AUTH_INTERNAL_ALLOWED_SUBJECTS` | Removed | — | none | No effect |

The scope of all other variables follows BR-MIA-11. The standard proxy variables `HTTPS_PROXY`, `HTTP_PROXY`, and `NO_PROXY` apply to the key fetches (BR-MIA-45).

### 2.2 Errors of `config.Load` that are not about the file

| Condition | Error text |
|---|---|
| `AUTH_JWKS_TTL` is less than 30 s or more than 1 h | `AUTH_JWKS_TTL: must be between 30s and 1h, got <value>` (for example `got 2h0m0s`, `got 10s`) |
| `AUTH_JWKS_TTL` is not a Go duration | The current text of `getDuration` for this variable |
| The `Process` argument is not one of the three values | `config: unknown process <value>` (for example `config: unknown process 7`) |

### 2.3 The issuers file

Example:

```yaml
internal:
  - name: cluster-a
    issuerURL: https://oidc.cluster-a.example.com
    audience: opentams
    allowedSubjects:
      - system:serviceaccount:media:loader
      - system:serviceaccount:media:reader
  - name: m2m
    issuerURL: https://idp.example.com/realms/m2m
    audience: opentams-m2m
    allowedSubjects:
      - svc-transcoder
```

The Go type for one entry:

```go
// internal/config
type InternalIssuer struct {
	Name            string   `yaml:"name"`
	IssuerURL       string   `yaml:"issuerURL"`
	Audience        string   `yaml:"audience"`
	AllowedSubjects []string `yaml:"allowedSubjects"`
}
```

`config.Config` gets the fields `AuthIssuersFile string` and `AuthInternalIssuers []InternalIssuer`. It loses `AuthInternalIssuerURL`, `AuthInternalAudience`, and `AuthInternalAllowedSubjects`.

Error texts. In this table, `<p>` is the path, `<i>` is the zero-based index, and `<n>` is the name. If the name is empty, the error has `internal[<i>]` and no `(<n>)`.

| Stage | Condition | Error text |
|---|---|---|
| Access | The file does not exist | `AUTH_ISSUERS_FILE: open <p>: no such file or directory` |
| Access | Other read error | `AUTH_ISSUERS_FILE: ` followed by the `*fs.PathError` text |
| Decode | YAML syntax error | `AUTH_ISSUERS_FILE: ` followed by the `yaml.v3` text, which contains `line <line>:` |
| Decode | Unknown key | `AUTH_ISSUERS_FILE: ` followed by the `yaml.v3` text, which contains `line <line>: field <key> not found in type` |
| Decode | Two or more YAML documents | `AUTH_ISSUERS_FILE: the file must contain exactly one YAML document` |
| Rules | Zero entries | `AUTH_ISSUERS_FILE: internal: at least one issuer is required` |
| Rules | `name` is empty | `AUTH_ISSUERS_FILE: internal[<i>]: name: is required` |
| Rules | `name` is not a DNS label | `AUTH_ISSUERS_FILE: internal[<i>] (<n>): name: must be a DNS label (1-63 characters from a-z, 0-9 and "-", starting and ending with a letter or digit)` |
| Rules | `name` repeats | `AUTH_ISSUERS_FILE: internal[<i>] (<n>): name: duplicates internal[<j>]` |
| Rules | `issuerURL` is empty | `AUTH_ISSUERS_FILE: internal[<i>] (<n>): issuerURL: is required` |
| Rules | `issuerURL` is not absolute `http` or `https`, has a query or a fragment, or changes when parsed | `AUTH_ISSUERS_FILE: internal[<i>] (<n>): issuerURL: must be an absolute http or https URL with no query or fragment, got "<value>"` |
| Rules | `issuerURL` repeats | `AUTH_ISSUERS_FILE: internal[<i>] (<n>): issuerURL: duplicates internal[<j>]` |
| Rules | `audience` is empty | `AUTH_ISSUERS_FILE: internal[<i>] (<n>): audience: is required` |
| Rules | `allowedSubjects` is empty or absent | `AUTH_ISSUERS_FILE: internal[<i>] (<n>): allowedSubjects: at least one subject is required` |
| Rules | An item of `allowedSubjects` is empty | `AUTH_ISSUERS_FILE: internal[<i>] (<n>): allowedSubjects[<k>]: must not be empty` |
| Rules | Same pair as the external issuer | `AUTH_ISSUERS_FILE: internal[<i>] (<n>): issuerURL and audience: must not equal AUTH_EXTERNAL_ISSUER_URL and AUTH_EXTERNAL_AUDIENCE` |

`<j>` is the index of the first entry with the same value. For a duplicate, only the later entry gets the error.

### 2.4 Startup errors from `buildAuth`

| Condition | Error text |
|---|---|
| Two issuers have the same name (for example an internal entry named `external`) | `auth: build JWT validator: jwtauth: duplicate issuer name "<name>"` |
| A different error from `jwtauth.NewWithOptions` | `auth: build JWT validator: ` followed by that error |

`buildAuth` adds `build JWT validator: ` (as today, `cmd/opentams/serve.go:288`). `newAPIServer` adds `auth: ` (as today, `cmd/opentams/serve.go:180`).

## 3. Helm values

```yaml
auth:
  external:               # required when app.env != development
    issuerURL: ""         # AUTH_EXTERNAL_ISSUER_URL
    audience: ""          # AUTH_EXTERNAL_AUDIENCE
  internal:
    # Internal (service-to-service) issuers. An empty list turns internal
    # authentication off. Each issuerURL must be a published OIDC issuer that
    # the serve pods can reach.
    issuers: []
    # - name: cluster-a
    #   issuerURL: https://oidc.cluster-a.example.com
    #   audience: opentams
    #   allowedSubjects:
    #     - system:serviceaccount:media:loader
```

Rendered objects when `auth.internal.issuers` is not empty:

| Object | Content |
|---|---|
| ConfigMap `<fullname>-auth` | `data.issuers.yaml` = `internal:` followed by the list, in YAML |
| `serve` Deployment, container env | `AUTH_ISSUERS_FILE=/etc/opentams/auth/issuers.yaml` |
| `serve` Deployment, volume | `auth` from ConfigMap `<fullname>-auth` |
| `serve` Deployment, volume mount | `/etc/opentams/auth`, `readOnly: true` |
| `serve` Deployment, pod annotation | `checksum/auth: <sha256 of the rendered auth-configmap.yaml>` |

When the list is empty, the chart renders none of these objects. The `gc` Deployment and the `migrate` Job never get them.

### 3.1 Template errors (BR-MIA-84)

`<i>` and `<j>` are list indexes, from 0. `<j>` is the earlier entry.

| Check | Error text |
|---|---|
| Duplicate name | `auth.internal.issuers[<i>]: name "<name>" duplicates issuers[<j>]` |
| Duplicate issuer URL | `auth.internal.issuers[<i>]: issuerURL duplicates issuers[<j>]` |
| Name `external` | `auth.internal.issuers[<i>]: name "external" is reserved for the external issuer` |
| Same pair as the external issuer | `auth.internal.issuers[<i>]: issuerURL and audience must not equal auth.external.issuerURL and auth.external.audience` |
| URL scheme, host, `?`, or `#` | `auth.internal.issuers[<i>]: issuerURL must be an absolute http or https URL with no query or fragment, got "<value>"` |
| URL scheme not in lowercase, or a character outside the RFC 3986 URL characters | `auth.internal.issuers[<i>]: issuerURL must have a lowercase scheme and only RFC 3986 URL characters, got "<value>"` |
| URL does not parse | The Sprig error, which contains `unable to parse url:` and the Go error |

## 4. HTTP responses

All error bodies use the current RFC 9457 format of `internal/apperror` (`type`, `title`, `status`, `detail`, `instance`, `request_id`), with `Content-Type: application/problem+json`. The type URI is `https://github.com/amagioss/opentams/problems/<code>`.

| Outcome | Status | `code` (type suffix) | `title` | `detail` | Extra header |
|---|---|---|---|---|---|
| `missing_token` | 401 | `unauthorized` | `Unauthorized` | `missing or malformed Authorization header` | — |
| `malformed` | 401 | `unauthorized` | `Unauthorized` | `token is not valid` | — |
| `unknown_issuer` | 401 | `unauthorized` | `Unauthorized` | `token is not valid` | — |
| `invalid` | 401 | `unauthorized` | `Unauthorized` | `token is not valid` | — |
| `unknown_kid` | 401 | `unauthorized` | `Unauthorized` | `token is not valid` | — |
| `expired` | 401 | `token-expired` | `Token Expired` | `token has expired` | — |
| `not_allowed` | 403 | `forbidden` | `Forbidden` | `subject "<sub>" is not permitted for issuer "<issuerURL>"` | — |
| `keys_unavailable` | 503 | `dependency-unavailable` | `Dependency Unavailable` | `signing keys for the token issuer are not available` | `Retry-After: 5` or `Retry-After: 30` |

Example of a 403 body:

```json
{
  "type": "https://github.com/amagioss/opentams/problems/forbidden",
  "title": "Forbidden",
  "status": 403,
  "detail": "subject \"system:serviceaccount:media:writer\" is not permitted for issuer \"https://oidc.cluster-a.example.com\"",
  "instance": "/tams/v1/flows",
  "request_id": "6f0c…"
}
```

Clients must use `Retry-After` on a 503 and add their own random delay (jitter) to it. Section 10 gives this text for the client documentation.

## 5. Logs

### 5.1 Request log fields

The request log line of `pkg/httplog` gets these fields (BR-MIA-70):

| Field | Type | Present when |
|---|---|---|
| `auth_subject` | string | Outcome `ok` or `not_allowed`. The verified `sub` claim. |
| `auth_issuer` | string | Outcome `ok` or `not_allowed`. The configured issuer name. |
| `auth_failure` | string | Each outcome other than `ok`. One of the eight values of BR-MIA-71. |

### 5.2 Key cache logs

The logger is the one that the caller gives with `WithLogger`. In OpenTAMS it is the server logger.

| Message | Level | Fields |
|---|---|---|
| `jwks fetch failed` | WARN | `issuer` (name), `issuer_url`, `error` (at most 1,024 bytes, BR-MIA-72), `duration_ms` |
| `jwks fetch panicked` | ERROR | `issuer`, `issuer_url`, `panic` (the value as `%v`), `stack` (`debug.Stack()` as a string) |
| `jwks keys empty` | WARN | `issuer`, `issuer_url`. The IdP published a key set with zero keys. The issuer has no usable keys until the IdP publishes keys again (BR-MIA-48). |
| `jwks keys updated` | INFO if the `kid` set changed, else DEBUG | `issuer`, `issuer_url`, `kids` (a sorted list of strings. A key without `kid` appears as `""`.) |
| `jwks keys expired` | ERROR | `issuer`, `issuer_url`, `last_success` (RFC 3339 time), `last_error` |

### 5.3 Startup logs

| Message | Level | Fields |
|---|---|---|
| `internal issuers loaded` | INFO | `path`, `count`, `issuers` (list of `{"name": …, "issuerURL": …}`) |
| `internal issuers: none configured` | INFO | — |

## 6. Metrics

All metrics are registered through `Registry.NamespacedRegisterer()`, so the prefix `opentams_` comes from the registry.

| Full name | Type | Labels | Help text | Owner |
|---|---|---|---|---|
| `opentams_auth_requests_total` | counter | `issuer`, `outcome` | `Requests that went through authentication, by issuer and outcome.` | `internal/auth` (called by the middleware) |
| `opentams_auth_jwks_fetch_total` | counter | `issuer`, `result` | `JWKS fetches (discovery and key set), by issuer and result.` | `pkg/jwtauth` |
| `opentams_auth_jwks_fetch_duration_seconds` | histogram | `issuer` | `Time of one JWKS fetch (discovery and key set), by issuer.` | `pkg/jwtauth` |
| `opentams_auth_jwks_last_success_timestamp_seconds` | gauge | `issuer` | `Unix time of the last successful JWKS fetch, by issuer. 0 before the first success.` | `pkg/jwtauth` |

Label values:

| Label | Values |
|---|---|
| `issuer` | `external`, each internal name, and `_unmatched` (only on `opentams_auth_requests_total`) |
| `outcome` | `ok`, `missing_token`, `malformed`, `unknown_issuer`, `invalid`, `expired`, `unknown_kid`, `keys_unavailable`, `not_allowed` |
| `result` | `success`, `error`, `panic` |

Histogram buckets (seconds): `0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 15`.

`pkg/jwtauth` registers the gauge series of each issuer, and the `jwks_fetch_total` series of each issuer for `success`, `error`, and `panic`, with the value 0 when the validator is made. Thus an issuer that never had a successful fetch is visible, and `increase()` counts the first failed fetch and the first panic (BR-MIA-77).

## 7. Alerts (documented only, because the chart has no PrometheusRule)

| Alert | Expression | For | Runbook |
|---|---|---|---|
| `AuthKeysUnavailable` | `sum by (issuer) (increase(opentams_auth_requests_total{outcome="keys_unavailable"}[5m])) > 0` | — | A1 |
| `AuthJWKSFetchFailing` | `sum by (issuer) (increase(opentams_auth_jwks_fetch_total{result="error"}[30m])) > 1 unless on (issuer) sum by (issuer) (increase(opentams_auth_jwks_fetch_total{result="success"}[30m])) > 0` | — | A1 |
| `AuthJWKSFetchPanic` | `increase(opentams_auth_jwks_fetch_total{result="panic"}[15m]) > 0` | — | A1 |

`AuthJWKSFetchFailing` fires when an issuer has two or more failed fetches and no successful fetch in 30 min. One failed fetch does not fire it, because the next fetch usually succeeds. Fetches start only when requests arrive (BR-MIA-50), at most one each 30 s. Thus the alert also fires for an issuer with sparse traffic: two failed fetches 20 min apart are enough. The expression uses `unless`, not `== 0`, so that it works without a `success` series. With steady traffic, the alert fires at the later of: 30 min after the last success, and the second failed fetch. At the default TTL, this is before the stale limit (4 × TTL = 1 h) makes the keys unusable. With a TTL of less than about 8 min, the stale limit comes first, and `AuthKeysUnavailable` fires first. An issuer with no traffic makes no fetch, so its alert cannot fire, and no client is affected.

Do not alert on the age of `opentams_auth_jwks_last_success_timestamp_seconds`: an issuer with no traffic has an old value and a healthy IdP. The gauge is for dashboards.

There is no alert on `unknown_kid`. A caller can choose any `kid`, so an alert on it is noise. The dashboard shows it (runbook A2).

## 8. Go API of `pkg/jwtauth`

### 8.1 Types

```go
type IssuerConfig struct {
	Name      string   // caller-assigned; unique; echoed in ValidatedToken.MatchedIssuer
	IssuerURL *url.URL // must equal the token "iss" claim exactly
	Audience  []string // the token "aud" must contain one of these
	Algorithm string   // "" means "RS256"; see BR-MIA-35 for the permitted values
}

type ValidatedToken struct { // unchanged
	Subject       string
	MatchedIssuer string
}

type ErrCode string

const (
	ErrExpired         ErrCode = "expired"          // unchanged
	ErrNoMatch         ErrCode = "no_match"         // unchanged value; now also "iss missing"
	ErrMalformed       ErrCode = "malformed"        // new
	ErrInvalid         ErrCode = "invalid"          // new
	ErrUnknownKID      ErrCode = "unknown_kid"      // new
	ErrKeysUnavailable ErrCode = "keys_unavailable" // new
)

type ValidationError struct {
	Code       ErrCode
	Issuer     string        // new: candidate name; "" for malformed and no_match
	RetryAfter time.Duration // new: only for keys_unavailable (5s or 30s)
}

// Error returns "jwtauth: validation failed: <code>" (unchanged).
func (e *ValidationError) Error() string

type Validator interface { // unchanged
	Validate(ctx context.Context, rawToken string) (*ValidatedToken, error)
}
```

### 8.2 Constructors, options, and methods

```go
// Unchanged signature. Equal to NewWithOptions(issuers, WithCacheTTL(cacheTTL)).
func New(cacheTTL time.Duration, issuers ...IssuerConfig) (*MultiIssuerValidator, error)

func NewWithOptions(issuers []IssuerConfig, opts ...Option) (*MultiIssuerValidator, error)

type Option func(*options)

func WithCacheTTL(d time.Duration) Option                         // default 15m; must be > 0
func WithHTTPClient(c *http.Client) Option                        // default: clone of http.DefaultTransport, no client timeout
func WithLogger(l *zap.Logger) Option                             // default: zap.NewNop()
func WithMetrics(reg prometheus.Registerer, subsystem string) Option // default: no metrics

func (m *MultiIssuerValidator) Validate(ctx context.Context, rawToken string) (*ValidatedToken, error)

// Prefetch starts one key fetch for each issuer and returns at once.
func (m *MultiIssuerValidator) Prefetch(ctx context.Context)
```

`WithMetrics(reg, "auth")` registers `auth_jwks_fetch_total`, `auth_jwks_fetch_duration_seconds`, and `auth_jwks_last_success_timestamp_seconds` on `reg`. With an empty subsystem, the names have no `auth_` part.

### 8.3 Constructor errors

| Condition | Error text |
|---|---|
| `Name` is empty | `jwtauth: issuer name is required` |
| Two issuers with one `Name` | `jwtauth: duplicate issuer name "<name>"` |
| `IssuerURL` is nil or empty | `jwtauth: issuer "<name>": issuer URL is required` |
| `Audience` has no value | `jwtauth: issuer "<name>": audience is required` |
| `Audience` has an empty value | `jwtauth: issuer "<name>": audience must not be empty` |
| `Algorithm` is not permitted | `jwtauth: issuer "<name>": algorithm "<alg>" is not supported` |
| TTL is less than 30 s (the cooldown), including 0 or less | `jwtauth: cache TTL must be at least 30s, got <value>` |
| `WithMetrics` registration fails | `jwtauth: register metrics: <error>` |

Zero issuers is not an error. Then `Validate` returns `malformed` or `no_match` for each token.

### 8.4 Fetch errors (in `lastErr`, logs, and tests)

| Condition | Error text |
|---|---|
| The JWKS body is more than 1 MiB | contains `jwks: response body exceeds 1 MiB` (BR-MIA-45) |
| The fetch panicked | `jwks: fetch panicked: <value>` |
| The provider returned a type that is not `jwk.Set` | `jwks: key provider returned <type>, want jwk.Set` |
| The provider returned a nil set and no error | `jwks: fetch returned no keys` |
| A different error (discovery, HTTP status, issuer mismatch, timeout, parse) | `jwks: fetch <issuerURL>: <error of the v3 provider>` |

### 8.5 Fixed values (unexported constants)

| Value | Constant |
|---|---|
| Fetch timeout (discovery and JWKS together) | 15 s |
| Longest wait of a request for a fetch | 2 s |
| Cooldown after each fetch | 30 s |
| Stale limit | 4 × TTL |
| Body limit for each response | 1 MiB (1,048,576 bytes) |
| `RetryAfter` while a fetch runs | 5 s |
| `RetryAfter` when no fetch runs | 30 s |

## 9. Release notes

The project has no changelog file. The GitHub release page lists the commits (`.goreleaser.yml`, `changelog.use: github`). Thus put these items in three places: the pull request description, a `BREAKING CHANGE:` footer in the commit message (Conventional Commits, `feat(auth)!:`), and the section "Upgrading from one internal issuer" of the chart `README.md` and of `docs/configuration.md`.

The items:

1. **Breaking: internal issuers move to a file.** `AUTH_INTERNAL_ISSUER_URL`, `AUTH_INTERNAL_AUDIENCE`, and `AUTH_INTERNAL_ALLOWED_SUBJECTS` have no effect. Put each internal issuer in the file at `AUTH_ISSUERS_FILE`. The server does not warn about the old variables. If you keep only the old variables, each internal caller gets 401.
2. **Breaking: Helm values.** `auth.internal.enabled`, `auth.internal.issuerURL`, `auth.internal.audience`, and `auth.internal.allowedSubjects` are replaced by the list `auth.internal.issuers`. The chart does not stop on the old keys. They have no effect.
3. **Breaking: `AUTH_JWKS_TTL` limits.** The value must be from 30 s to 1 h. A value outside this range stops the server at startup.
4. **Changed: errors reach the client.** A token that is not on the allowlist gets 403 `forbidden`. An expired token gets 401 `token-expired`. Before, both got 401 `unauthorized` "authentication failed".
5. **Changed: an IdP outage gives 503.** If the server has no usable keys for the issuer of a token, the response is 503 `dependency-unavailable` with `Retry-After`. An IdP that publishes a key set with zero keys gets the same result at once: the server drops the old keys of that issuer. This also applies to the external issuer. Before, the response was 401. Clients must obey `Retry-After` and add their own random delay.
6. **Changed: key rotation.** A token with a new `kid` makes the server get the keys again, at most once each 30 s for each issuer. When the keys are older than `AUTH_JWKS_TTL`, a request waits up to 2 s for new keys. Thus a key that the IdP removed stops being accepted within one TTL while the IdP is available. After a failed fetch, requests do not wait: they use the old keys until the next successful fetch, for at most 4 × `AUTH_JWKS_TTL`.
7. **Changed: `gc` and `migrate` need fewer variables.** They no longer require the authentication, TLS, idempotency, or (for `migrate`) object-store variables.
8. **Changed: `/health/details`** no longer has a `jwtauth` component. It never had one in practice.
9. **Dependency:** `github.com/auth0/go-jwt-middleware` moves from v2 to v3, and only its JWKS fetch is used. The library that checks signatures moves from `go-jose` v2 (no longer supported) to `lestrrat-go/jwx` v3.
10. **Changed: `pkg/jwtauth` behaviour, with the same function signatures.** `Validate` returns `ErrMalformed`, `ErrInvalid`, `ErrUnknownKID`, or `ErrKeysUnavailable` where it returned `ErrNoMatch`. `ErrNoMatch` now means only "no configured issuer has the `iss` of the token". `Validate` returns `ErrExpired` only for a token of a configured issuer. `New` returns an error for two issuers with the same name, for a TTL under 30 s, for an algorithm that is not permitted, and for an empty audience value. Code that compares the result with `ErrNoMatch` must handle the new codes (BR-MIA-37).

## 10. Operator documentation (content for `docs/configuration.md` and the chart README)

The documentation must give these items. Do not add guidance about the choice of audience values.

1. The file format of section 2.3, with the example, the rules of BR-MIA-04, and three sample errors (one access, one decode, one rule).
2. **Issuer URL must match exactly.** The `issuerURL` must be equal to the `iss` claim, character for character. A trailing `/` is a different issuer. To see the `iss` of a token, decode its payload: `cut -d. -f2 <<<"$TOKEN" | base64 -d 2>/dev/null | jq -r .iss`. (Add `=` padding if `base64` reports an error.) Compare it with the `issuerURL` in the startup log line `internal issuers loaded`.
3. **Cross-cluster checklist.** For an issuer in a different cluster, make sure of these three items. The cluster publishes its OIDC issuer. The `serve` pods can get to `<issuerURL>/.well-known/openid-configuration` and to the `jwks_uri` in it (network policy, egress proxy, DNS). The `issuer` in the discovery document is equal to `issuerURL`.
4. **IdP grant caveat.** The allowlist has subjects only. An IdP that gives tokens for this audience to more subjects than intended does not open access, because each subject must be on the list. An IdP that lets a client choose its own `sub` value defeats the allowlist. Use an issuer that controls the `sub` claim.
5. **TTL.** `AUTH_JWKS_TTL` is also the longest time that the server trusts a key after the IdP removes it (4 × TTL during an IdP outage). The server reads the keys at startup in the background, and again on an unknown `kid`, at most once each 30 s.
6. **Client behaviour.** On 503 with `Retry-After`, wait that number of seconds plus a random delay, and then send the request again.
7. **Chart checks (chart README).** `helm template`, `helm install`, and `helm upgrade` refuse a bad issuer list before they change an object (section 3.1). `helm lint` shows the failure as an INFO line and exits 0. Two cases pass the chart and stop the server at startup: an `issuerURL` with a userinfo part that Go changes when it parses it (for example `https://a!b@idp`), and an `extraEnv` entry that sets `AUTH_EXTERNAL_ISSUER_URL` or `AUTH_EXTERNAL_AUDIENCE`. Do not set these two variables in `extraEnv`. Use `auth.external`.
