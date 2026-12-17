---
unit: M6 internal/auth, pkg/jwtauth, internal/config, internal/httpx/middleware, Helm chart
stage: Functional Design
status: Complete
---

# Business Rules — multiple internal JWT issuers

Each rule has an identifier `BR-MIA-NN`. The code must obey each rule. The terms (issuer entry, issuers file, snapshot, usable keys, kid miss, and more) have the meanings in [`../README.md`](../README.md#terms). The algorithms are in [`business-logic-model.md`](business-logic-model.md). The exact texts of errors, logs, and metrics are in [`interface-spec.md`](interface-spec.md). Each rule has one or more tests in [`test-plan.md`](test-plan.md).

These rules replace the rules of the older designs where they disagree. The older designs are [`../../internal-auth/`](../../internal-auth/functional-design/business-rules.md) (BR-AUTH-02, BR-AUTH-03, BR-AUTH-04) and [`../../pkg-jwtauth/`](../../pkg-jwtauth/functional-design/business-rules.md) (BR-JWT-03, BR-JWT-04, BR-JWT-07). Section 12 of the logic model lists the text changes for those documents.

## 1. The issuers file

### BR-MIA-01: `AUTH_ISSUERS_FILE` gives the path of the issuers file
The environment variable `AUTH_ISSUERS_FILE` holds the path of one YAML file. Only `opentams serve` reads this variable (BR-MIA-11). If the variable is not set or is empty, the server has no internal issuers. Then only the external issuer authenticates callers.

The application has no default path. The Helm chart sets the path (BR-MIA-82).

### BR-MIA-02: The file has one fixed shape
The file contains one YAML document. The document is a mapping with one key, `internal`. The value of `internal` is a list. Each item of the list is one internal issuer entry with these four keys:

| Key | YAML type | Meaning |
|---|---|---|
| `name` | string | The name of the issuer. Logs and metrics use it. |
| `issuerURL` | string | The OIDC issuer URL. It must be equal to the `iss` claim of the tokens, character for character. |
| `audience` | string | The value that the `aud` claim of the token must contain. |
| `allowedSubjects` | list of strings | The `sub` claims that this issuer can authenticate. |

The keys use camelCase. All four keys are mandatory in each entry.

*Decision: the top-level key is `internal`, not a bare list. Rationale: a later change can add a key `external` to the same file without a break. Rejected: a bare list (a later key needs a new file shape).*

*Decision: one `audience` string, not a list. Rationale: no current need for two audiences. A later change can add a key `audiences` without a break. Rejected: a list now.*

### BR-MIA-03: The decode is strict
The decoder rejects each key that the shape of BR-MIA-02 does not contain, at all levels of the document. Use `yaml.v3` with `Decoder.KnownFields(true)`. Do not use `yaml.Node.Decode`, because it does not apply `KnownFields`.

The decoder also rejects a file that contains more than one YAML document.

An empty file, a file with only comments, and a file with `internal:` and no list are not decode errors. They have zero entries, and BR-MIA-04 rule 1 rejects them.

### BR-MIA-04: Each entry obeys seven rules
After a successful decode, the loader examines the entries:

1. The list has one or more entries.
2. `name` is a DNS label (RFC 1123): 1 to 63 characters, only `a`–`z`, `0`–`9`, and `-`, and the first and the last character are a letter or a digit.
3. No two entries have the same `name`.
4. `issuerURL` is an absolute URL: `url.Parse` succeeds, the scheme is `http` or `https`, the host is not empty, the text contains no `?` and no `#`, and `u.String()` is equal to the text. *Rationale: an `iss` value has no query and no fragment (OpenID Connect Core 1.0, section 2). Routing compares `IssuerURL.String()` with `iss` (BR-MIA-30), so the parsed form must be equal to the text of the file. For example, `url.Parse("https://x/y#").String()` is `https://x/y`.*
5. No two entries have the same `issuerURL`. The comparison is an exact string comparison.
6. `audience` is not empty.
7. `allowedSubjects` has one or more items, and no item is an empty string.

One more rule applies across the file and the environment:

8. If `AUTH_EXTERNAL_ISSUER_URL` is set, no entry has an `issuerURL` equal to `AUTH_EXTERNAL_ISSUER_URL` together with an `audience` equal to `AUTH_EXTERNAL_AUDIENCE`. The comparison is an exact string comparison.

*Decision (rule 8): reject an internal entry that is identical to the external issuer. Rationale: the two issuers then accept exactly the same tokens, and the external issuer accepts every subject. Thus the allowlist of the entry has no effect, but the file says that it has. Rejected: permit it silently.*

*Decision (rule 2): a DNS label. Rationale: the name goes into metric labels and log fields. A DNS label cannot contain `_`. Thus no name can be equal to the metric value `_unmatched` (BR-MIA-76), and no name needs to be reserved.*

### BR-MIA-05: The loader has three stages, and each stage stops the next
1. **Access.** The loader opens and reads the file. If this fails, the error names the path and the loader stops.
2. **Decode.** The loader decodes the file once (BR-MIA-03). If this fails, the error keeps the line number from `yaml.v3`, and the loader stops.
3. **Rules.** The loader applies BR-MIA-04 to all entries. It collects all rule errors and returns them together.

Each error from the file starts with `AUTH_ISSUERS_FILE: `. A rule error names the entry as `internal[<index>] (<name>)`, with a zero-based index. If the name is empty, the error names the entry as `internal[<index>]`. The exact texts are in the interface specification, section 2.3.

`config.Load` returns the file errors together with all other configuration errors, as it does today (`errors.Join`). The server does not start.

*Decision: Go error wrapping with one prefix, and the path only in the access error. Rationale: the access error is the only error where the path helps. A decode error already gives the line. Rejected: GNU style `file:line:` on each line. Rejected: a second parse to find line numbers for rule errors.*

### BR-MIA-06: The server logs the result of the load
After the logger exists, `opentams serve` writes one log line at level INFO:

- If the file is configured: the message `internal issuers loaded`, with the fields `path`, `count`, and `issuers`. `issuers` is a list with one object for each entry: `{name, issuerURL}`.
- If `AUTH_ISSUERS_FILE` is not set: the message `internal issuers: none configured`.

The line does not contain the allowed subjects or the audiences.

### BR-MIA-07: The old internal-issuer variables have no effect
The server does not read `AUTH_INTERNAL_ISSUER_URL`, `AUTH_INTERNAL_AUDIENCE`, or `AUTH_INTERNAL_ALLOWED_SUBJECTS`. It does not warn when they are set.

Consequence: after an upgrade that keeps only the old variables, each internal caller gets 401 with `auth_failure = unknown_issuer`. If the old `AUTH_INTERNAL_ISSUER_URL` was equal to `AUTH_EXTERNAL_ISSUER_URL` (the current code permits this, `internal/config/config.go:189-207`), the tokens go to the external issuer, fail its audience check, and get `auth_failure = invalid`. The ADR and the release notes must state this consequence (interface specification, section 9).

*Decision: replace the variables. Do not keep them as aliases, and do not detect them. Rationale: the maintainers control all current clients and deployments, and they migrate together. A check for old names is code that has value for one upgrade only. Rejected: aliases (two ways to configure one thing). Rejected: a startup error when an old variable is set.*

### BR-MIA-08: Development mode reads the file, but the issuers have no effect
If `APP_ENV=development` and `AUTH_ISSUERS_FILE` is set, `config.Load(ProcessServe)` reads and examines the file with BR-MIA-03 to BR-MIA-05. Then `buildAuth` uses the `DevProvider`, which accepts each bearer token. The file has no effect on requests. Rule 8 of BR-MIA-04 does not apply when `AUTH_EXTERNAL_ISSUER_URL` is empty.

## 2. Configuration for each process

### BR-MIA-10: Each command tells `config.Load` which process it is
`config.Load` takes one required argument of type `config.Process`. The values are `ProcessServe`, `ProcessGC`, and `ProcessMigrate`. Each cobra command passes its constant:

| Command | Calls `Load` at | Passes |
|---|---|---|
| `opentams serve` | `cmd/opentams/serve.go` (through `loadConfig`) | `config.ProcessServe` |
| `opentams gc` | `cmd/opentams/gc.go` (through `loadConfig`) | `config.ProcessGC` |
| `opentams migrate up`, `down`, `version`, `force` | `cmd/opentams/migrate.go` (4 calls) | `config.ProcessMigrate` |

If the argument is not one of the three values, `Load` returns the error `config: unknown process <value>`.

*Decision: a typed argument. Rationale: the command line already knows the process. Rejected: an environment variable for the role (it can disagree with the command). Rejected: reading `os.Args` in `config`. Rejected: a list of needs for each caller (the rule "which process uses which variable" then has no single place).*

### BR-MIA-11: Each process reads and examines only its own variables
`Load` reads, parses, and validates each variable only for the processes in this table. A process ignores the other variables, also when their values are not valid. The fields of an ignored group keep their zero values.

| Group | Variables | `serve` | `gc` | `migrate` |
|---|---|---|---|---|
| Database | `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, `DB_PASSWORD`, `DB_SSLMODE`, `DB_POOL_MIN`, `DB_POOL_MAX` | yes | yes | yes |
| Application | `APP_ENV`, `LOG_LEVEL` | yes | yes | yes |
| Listener | `SERVER_PORT`, `SERVER_GRACEFUL_SHUTDOWN_PERIOD` | yes | yes | no |
| Object store | `OBJECT_STORE_BUCKET`, `OBJECT_STORE_REGION`, `OBJECT_STORE_ENDPOINT`, `OBJECT_STORE_ACCESS_KEY_ID`, `OBJECT_STORE_SECRET_ACCESS_KEY`, `OBJECT_STORE_PRESIGN_EXPIRY`, `OPENTAMS_OBJECT_STORE_ID`, `STORAGE_BACKEND_PROVIDER`, `STORAGE_BACKEND_PRODUCT` | yes | yes | no |
| TLS and rate limit | `SERVER_TLS_CERT_FILE`, `SERVER_TLS_KEY_FILE`, `SERVER_RATE_LIMIT_RPS`, `SERVER_RATE_LIMIT_BURST` | yes | no | no |
| Idempotency | `IDEMPOTENCY_KEY_TTL`, `IDEMPOTENCY_STALE_THRESHOLD`, `IDEMPOTENCY_REAPER_INTERVAL` | yes | no | no |
| Authentication | `AUTH_EXTERNAL_ISSUER_URL`, `AUTH_EXTERNAL_AUDIENCE`, `AUTH_ISSUERS_FILE`, `AUTH_JWKS_TTL` | yes | no | no |
| GC | `GC_POLL_INTERVAL`, `GC_BATCH_SIZE`, `GC_ALLOCATION_GRACE` | no | yes | no |

The validation rules of each group do not change, except BR-MIA-12 and the removal of the `AUTH_INTERNAL_*` rules (BR-MIA-07).

Each change in this table is a relaxation: a process stops requiring a variable that it does not use. No deployment that starts today stops starting because of this table.

*Decision: scope all groups in this change. Rationale: the argument of BR-MIA-10 exists after this change, and the remaining cost is a small number of conditions and tests. The external-issuer check blocked `gc` and `migrate` without a reason. Rejected: scope only the authentication group.*

### BR-MIA-12: `AUTH_JWKS_TTL` has a minimum and a maximum
`AUTH_JWKS_TTL` has the default `15m`. The value must be 30 s or more, and 1 h or less. Else `Load` returns the error in the interface specification, section 2.2.

*Decision: a minimum of 30 s. Rationale: it is equal to the fetch cooldown (BR-MIA-49). A smaller value makes each request start a refresh, and the stale limit (4 × TTL) becomes almost zero.*

*Decision: a maximum of 1 h. Rationale: the TTL is also the longest time that the server trusts a key after the IdP removes it. During an IdP outage, this time is 4 × TTL. A value of more than 1 h is usually a typing error (`15h` for `15m`). At 1 h, the fetch load is at most 30 fetches each day for each issuer and pod (one each 0.8 × TTL with steady traffic), which is small. Rejected: no maximum. Rejected: 24 h (`15h` passes, and a removed key stays trusted for up to 4 days during an outage).*

This rule is a breaking change for a deployment with a value of more than 1 h. The release notes must name it.

### BR-MIA-13: The external issuer stays mandatory for `serve` in production
If `APP_ENV` is not `development`, `opentams serve` requires `AUTH_EXTERNAL_ISSUER_URL` and `AUTH_EXTERNAL_AUDIENCE`, as today. `opentams gc` and `opentams migrate` do not require them (BR-MIA-11).

## 3. Authentication policy (`internal/auth`)

### BR-MIA-20: `Principal` has one issuer field, `IssuerName`
`Principal` has the fields `Subject` and `IssuerName`. `IssuerName` is the configured name of the issuer that accepted the token: `external`, or the `name` of an internal entry. The `DevProvider` returns `{Subject: "dev", IssuerName: "dev"}`. The field `IssuerType` is removed.

*Decision: one field. Rationale: with N internal issuers, "internal" alone does not identify the issuer, and no code reads a type separately from the name. BR-AUTH-03 gave the old two-value meaning. It does not apply after this change. Rejected: `IssuerType` and `IssuerName` together.*

### BR-MIA-21: A token from an issuer other than `external` needs an allowed subject
If the issuer that accepted the token is not `external`, the `sub` claim must be in the `allowedSubjects` of that issuer. If it is not, the result is the outcome `not_allowed` (403). The external issuer has no allowlist.

The rule tests "not `external`". It does not test "is an internal name". Thus an issuer that has no allowlist by a mistake rejects each token.

*Decision: this direction of the test. Rationale: it fails closed. Rejected: "if the name is in the internal map, examine the allowlist, else permit" (it fails open).*

A token without `sub` is valid for `pkg/jwtauth`, and `ValidatedToken.Subject` is `""` (RFC 7519 makes `sub` optional; v2 did the same). For an internal issuer, `""` is never in `allowedSubjects` (BR-MIA-04 item 7), so the result is `not_allowed`. The external issuer accepts the token, and `Principal.Subject` and the log field `auth_subject` are `""`.

*Decision: keep this behaviour. Rationale: the IdP signed the token, and the subject is used only for logs and the request context. Rejected: require `sub` in `internal/auth` (an OpenTAMS rule) or with `jwt.WithRequiredClaim("sub")` in `pkg/jwtauth` (it changes the library for each caller).*

### BR-MIA-22: Each allowlist applies only to its own issuer
A subject in the allowlist of issuer A is not permitted on a token from issuer B. The comparison is an exact, case-sensitive string comparison. There are no wildcards.

*Rationale: two Kubernetes clusters can issue the same subject, for example `system:serviceaccount:media:loader`. Only the pair (issuer, subject) identifies the caller.*

### BR-MIA-23: One constructor builds the validator and the allowlists together
`auth.NewJWTProvider` takes one `auth.Config` value. It builds the `pkg/jwtauth` validator and the allowlist map from the same list of issuers. No other code path makes a `JWTProvider` with issuers, and the fields of `JWTProvider` are not exported.

*Decision: one constructor. Rationale: the validator and the allowlists cannot then disagree. Rejected: a constructor that takes a validator and a separate subject list (today). Rejected: an unexported test constructor (tests then examine a path that production does not use).*

### BR-MIA-24: The external issuer has the fixed name `external`
In production, `buildAuth` registers the external issuer with the name `external`, then each internal entry with its `name`, in file sequence. If an internal entry has the name `external`, `jwtauth` refuses the duplicate name (BR-MIA-31). Then `opentams serve` stops at startup with the error in the interface specification, section 2.4.

### BR-MIA-25: The provider maps each validator result to one outcome
| `jwtauth` result | Outcome (`auth_failure`) | Response |
|---|---|---|
| Success, issuer `external` | `ok` | Request continues |
| Success, other issuer, subject allowed | `ok` | Request continues |
| Success, other issuer, subject not allowed | `not_allowed` | 403 `forbidden` |
| `ErrMalformed` | `malformed` | 401 `unauthorized` |
| `ErrNoMatch` | `unknown_issuer` | 401 `unauthorized` |
| `ErrInvalid` | `invalid` | 401 `unauthorized` |
| `ErrUnknownKID` | `unknown_kid` | 401 `unauthorized` |
| `ErrExpired` | `expired` | 401 `token-expired` |
| `ErrKeysUnavailable` | `keys_unavailable` | 503 `dependency-unavailable` |
| Other error | `invalid` | 401 `unauthorized` |

The response texts are in the interface specification, section 4.

### BR-MIA-26: The provider error carries the outcome
Each error from `JWTProvider.Authenticate` is an `*auth.Failure`. It carries the outcome, the issuer name (when the token was routed to an issuer), the verified subject (only for `not_allowed`), the retry delay (only for `keys_unavailable`), and the `*apperror.AppError` for the response. The middleware reads these values (BR-MIA-61, BR-MIA-70, BR-MIA-76).

## 4. Token routing and failure classes (`pkg/jwtauth`)

### BR-MIA-30: The validator routes a token by its `iss` claim
Before it verifies a token, `Validate` parses the token one time with jwx v3, without verification. `jws.Parse` with `jws.WithCompact()` gives the header and the payload. The claims decoder of jwx (`json.Unmarshal` into `jwt.New()`) gives the claims. `Validate` then selects the candidate issuers: the configured issuers whose `IssuerURL.String()` is equal to the parsed `iss`. The comparison is exact. A trailing `/` is significant. The later steps use these claims and do not decode them again. The signature check (`jws.Verify`, BR-MIA-39) parses the compact token one more time, because jwx verifies a token and not a parsed message.

`Validate` does no key work and no signature work for the other issuers. If no issuer is a candidate, `Validate` returns `ErrNoMatch` without a key fetch and without a signature check.

*Decision: route by `iss` with a map. Rationale: the cost of a request does not increase with the number of issuers, and a slow IdP cannot delay the tokens of a different issuer. Rejected: try each issuer in sequence (today: a token for issuer k first goes through issuers 1 to k−1, and each of them can wait on a key fetch).*

*Decision: decode the claims one time with jwx, and select the keys from the parsed claims. This is the pattern of the jwx key-provider example (`docs/01-jwt.md` of jwx v3) and of Nimbus `JWTClaimsSetAwareJWSKeySelector`. Rationale: the project owns no token parser, and the claims are decoded one time. Rejected: an own pre-parse in front of the go-jwt-middleware v3 validator (the token is decoded five times, `Validate` is 38% slower than v2, and two parsers decide the edge cases). Rejected: `jwt.Parse` on the payload (it decodes the JSON one more time to guess the format, and it reads a payload with the members of a JWS JSON serialization as a nested JWS).*

### BR-MIA-31: Names are unique, and issuer URLs can repeat
`jwtauth.New` and `jwtauth.NewWithOptions` return an error if two `IssuerConfig` values have the same `Name`. Multiple values can have the same `IssuerURL` (for example, the external issuer and an internal entry on one IdP with two audiences). Then each of them is a candidate for that `iss`, in registration sequence. The number of candidates for one `iss` has no limit. The rules of this design must not depend on a maximum number of candidates.

### BR-MIA-32: The validator puts each failure into one class
| Class (`ErrCode`) | Condition |
|---|---|
| `malformed` | `jws.Parse` with `jws.WithCompact()` refuses the token, or the claims decoder of jwx refuses the payload. For example: the token does not have three parts separated by `.`, a part is not base64, the header or the payload is not a JSON object, or a registered header member (`alg`, `kid`, `typ`, and more) or a registered claim (`iss`, `sub`, `aud`, `exp`, `nbf`, `iat`, `jti`) has a type that jwx does not accept. The tech-stack decisions, section 1a, list the cases with `null`. |
| `no_match` | `iss` is absent, empty, or `null`. Or no configured issuer has an `IssuerURL` equal to `iss`. |
| `keys_unavailable` | The token has candidates, and no candidate has usable keys after BR-MIA-51 and BR-MIA-53. |
| `unknown_kid` | The token has a `kid`, a candidate has usable keys, and the `kid` is not in them after BR-MIA-53. |
| `expired` | A candidate examined the token and rejected it, and the `exp` that jwx parsed is earlier than the current time. jwx reads `exp` from a JSON number, or from a string that contains a number or an RFC 3339 time. |
| `invalid` | A candidate examined the token and rejected it for a different reason: signature, `aud`, `alg`, `nbf`, `iat`, and more. |

The classes `malformed` and `no_match` never cause a key fetch.

jwx also decodes a part with `=` padding or with the standard base64 alphabet, and the signature covers the decoded header and payload. Thus one token can have more than one string form, and each form passes. go-jose v2 also accepted the `=` padding. The token string is not a key for a cache or for replay detection (tech-stack decisions, section 1a).

*Decision: separate `malformed` from `no_match`. Rationale: "the client sends something that is not a JWT" and "the token comes from an issuer that we do not have" have different owners. Envoy (`JwtBadFormat`, `JwtUnknownIssuer`) and go-jwt-middleware v3 (`token_malformed`, `invalid_issuer`) also separate them. Both put a token without `iss` with the issuer errors, and so does this rule. The client gets the same 401 for both (RFC 6750 `invalid_token`).*

### BR-MIA-33: `expired` applies only to a routed token
`Validate` returns `ErrExpired` only if the token has a candidate, the candidate has usable keys, and the candidate rejected the token. The expiry test uses the `exp` of the parse of BR-MIA-30. The signature of the token is not valid at that time, and the result is only a class for the response and the metrics. A token with an unknown `iss` and a past `exp` gets `no_match`, not `expired`.

### BR-MIA-34: With multiple candidates, one result wins
If a token has multiple candidates, `Validate` examines them in registration sequence and returns the first success. If no candidate succeeds, it returns the error of the highest class in this sequence: `keys_unavailable`, `unknown_kid`, `expired`, `invalid`. If two candidates have the same class, the error of the earlier candidate wins. Its `Issuer` field names that candidate.

### BR-MIA-35: Each issuer has one signature algorithm
`IssuerConfig` has a field `Algorithm` of type string. The zero value means `RS256`. The permitted values are `RS256`, `RS384`, `RS512`, `PS256`, `PS384`, `PS512`, `ES256`, `ES384`, `ES512`, and `EdDSA`. For a different value, including each `HS*` value, `New` returns an error. OpenTAMS does not expose this field. It always uses `RS256`.

*Decision: asymmetric algorithms only, one for each issuer. Rationale: a symmetric secret in a JWKS-based validator makes no sense. One algorithm per issuer blocks algorithm confusion. Rejected: expose the algorithm in the OpenTAMS configuration (no need today).*

### BR-MIA-36: `ValidationError` tells the caller the issuer and the retry delay
`ValidationError` has two new fields:

- `Issuer string`: the `Name` of the candidate whose error `Validate` returns. It is empty for `malformed` and `no_match`.
- `RetryAfter time.Duration`: set only for `keys_unavailable` (BR-MIA-53).

### BR-MIA-37: The public API keeps its signatures, and the behaviour of `New` and `Validate` changes
These items keep their current form: `Validator`, `Validate`, `ValidatedToken`, `ErrCode`, `ValidationError.Code`, `ErrExpired`, `ErrNoMatch`, `MultiIssuerValidator`, and `New(cacheTTL time.Duration, issuers ...IssuerConfig)`. The change adds: `NewWithOptions`, the options of the interface specification section 8, `IssuerConfig.Algorithm`, `ErrMalformed`, `ErrInvalid`, `ErrUnknownKID`, `ErrKeysUnavailable`, `ValidationError.Issuer`, `ValidationError.RetryAfter`, and `Prefetch`. Thus code that calls the package still compiles.

The behaviour changes for a current caller:

1. `Validate` returns `ErrMalformed`, `ErrInvalid`, `ErrUnknownKID`, or `ErrKeysUnavailable` where it returned `ErrNoMatch` before (`jwtauth.go:109-112` today). `ErrNoMatch` now means only "no configured issuer has the `iss` of the token".
2. `Validate` returns `ErrExpired` only for a token with a candidate (BR-MIA-33). Before, it returned `ErrExpired` for each token with a past `exp`.
3. `New` returns an error for two issuers with the same `Name`, for an `Algorithm` that is not permitted (BR-MIA-35), for an empty value in `Audience`, and for a TTL under 30 s (BR-MIA-42). Before, it accepted them (`jwtauth.go:83-94` today).

The only callers in this repository are `internal/auth` and `cmd/opentams`, and this change updates both. The release notes name these changes for other callers (interface specification, section 9, item 10).

`New(ttl, issuers...)` gives the same result as `NewWithOptions(issuers, WithCacheTTL(ttl))`.

### BR-MIA-38: A wrong `alg` is `invalid` before key work
For each candidate, `Validate` compares the `alg` of the token header with the algorithm of the candidate (BR-MIA-35) before it reads the key cache. If `alg` is absent or different, the result for that candidate is `invalid`. That candidate does no key work, starts no fetch, and does no signature check.

If jwx refuses the `alg` member (for example `null`, a number, or an empty string), the class is `malformed` (BR-MIA-32).

*Rationale: without this rule, the kid-miss step of the cache comes first, and a token with a wrong `alg` and a random `kid` can start a fetch. The go-jwt-middleware v3 validator also rejects a wrong `alg` before it gets keys (`validator/validator.go:207-227`).*

### BR-MIA-39: Each issuer examines only its own audience and algorithm
A token passes only if its `aud` contains an audience of the issuer that verifies it, and its `alg` is the algorithm of that issuer. The audience or the algorithm of a different configured issuer does not make the token valid.

To obey this rule, each candidate examines the token with the values of that issuer only:

1. The header `alg` against the algorithm of the issuer (BR-MIA-38).
2. The signature with the keys of the issuer: `jws.Verify` with `jws.WithKeySet` (BR-MIA-91). If the key that jwx used has an `alg`, that `alg` must be the algorithm of the issuer. `jws.WithKeyUsed` gives the key. jwx verifies with the `alg` of the key when the key has one, and not with the `alg` of the header. Thus step 1 alone does not fix the algorithm.
3. The claims with `jwt.Validate` and `jwt.WithIssuer` of the issuer. jwx examines `iss`, `exp`, `nbf`, and `iat`, with no clock skew.
4. The audience: one value of the parsed `aud` must be equal to one audience of the issuer.

*Decision: each issuer examines a token with its own values. Rationale: a check with one flat list for all issuers accepts a token of issuer A with the audience of issuer B, and each algorithm for each issuer. The go-jwt-middleware v3 validator has such flat lists (`validator/validator.go:627-643`). Rejected: one shared check (the model of the v3 `MultiIssuerProvider`).*

## 5. The key cache (`pkg/jwtauth`)

### BR-MIA-40: Each issuer entry has its own key cache
The validator keeps one key cache for each `IssuerConfig`, keyed by `Name`. Two entries with the same `IssuerURL` have two caches and fetch separately.

*Decision: one cache for each name. Rationale: the metrics and the logs are for each name. The double fetch occurs only when two entries share one IdP, and its cost is small. Rejected: one cache for each URL (a fetch then has two names).*

### BR-MIA-41: The cache holds one immutable snapshot
The cache of an issuer holds one pointer to a snapshot. A snapshot has these values: the key set (a `jwk.Set` of `github.com/lestrrat-go/jwx/v3`, or nil), `fetchedAt`, `refreshAt`, `expiresAt`, `staleUntil`, `cooldownUntil`, and `lastErr`.

- A snapshot does not change after the cache publishes it. A new value is a new snapshot.
- The cache replaces the pointer in one atomic step (`atomic.Pointer`).
- No code calls `AddKey`, `RemoveKey`, `Clear`, or `Set` on a published key set, or `Set` on a key in it.

*Rationale: a request reads one complete snapshot. A change in place lets a request see an empty or partial set, and then a valid token gets a false `unknown_kid`. Also, in jwx v3.0.13 the key getters take no lock (`jwk/rsa_gen.go:114-118`), so a change to a key during a verification is a data race.*

### BR-MIA-42: A key set is fresh, due, stale, or expired
Let TTL be the cache TTL (`AUTH_JWKS_TTL` in OpenTAMS). After a successful fetch at time T:

| State | Time | Keys usable? | Effect on a request |
|---|---|---|---|
| Fresh | T ≤ now < T + 0.8 × TTL | Yes | Use the keys. No fetch. |
| Due | T + 0.8 × TTL ≤ now < T + TTL | Yes | Use the keys at once. Start a refresh in the background, and do not wait for it (BR-MIA-50 case 3). |
| Stale | T + TTL ≤ now < T + 4 × TTL | Yes, if the refresh does not give new keys | If no fetch failed since the last success (`lastErr` is nil): start a refresh or join the running one, and wait for it (BR-MIA-50 case 5, BR-MIA-51). After the wait, use the new keys. If the refresh failed, or did not complete in the wait, use the old keys. If a fetch failed since the last success: use the old keys at once, and start a fetch if the cooldown permits, with no wait. If the cooldown blocks a new refresh and no refresh runs, use the old keys at once, with no wait. |
| Expired | now ≥ T + 4 × TTL | No | As "no usable keys" (BR-MIA-50 case 2): start a fetch or join the running one, and wait for it. The result is 503 only if no keys are usable after the wait (BR-MIA-53). |

`refreshAt = T + 0.8 × TTL`. `expiresAt = T + TTL`. `staleUntil = T + 4 × TTL`. "Usable keys" means: the snapshot has a key set with one or more keys, and now < `staleUntil`.

`New` and `NewWithOptions` refuse a TTL under the cooldown of 30 s (BR-MIA-49). With a TTL under 7.5 s, `staleUntil` comes before the end of the cooldown: the keys stop being usable while the cooldown blocks the next fetch, and each request gets 503 until the cooldown ends.

*Decision: the TTL must be at least the cooldown. Rationale: Nimbus `JWKSourceBuilder.build()` also refuses a cache TTL that is not longer than its rate limit (30 s by default). It is the same lower limit as `AUTH_JWKS_TTL` in OpenTAMS. Rejected: a cooldown of min(30 s, TTL / 4) (the cooldown is then not a fixed value, and a short TTL makes more fetches).*

*Decision: a stale limit of 4 × TTL (1 h at the default TTL). Rationale: requests continue during a short IdP outage. A removed key stops being trusted after a known time. Rejected: 10 × TTL (2.5 h of trust in a removed key). Rejected: no limit.*

*Decision: requests start each refresh. There is no timer. Refresh in the background at 0.8 × TTL, and wait for a refresh after TTL. Rationale: if a request uses stale keys without a wait, an issuer with no traffic keeps its old keys, and a key that the IdP removed is accepted for up to 4 × TTL while the IdP is healthy. With the wait after TTL, a removed key stops being trusted within one TTL while all fetches succeed, also on an issuer with no traffic. The refresh at 0.8 × TTL keeps the wait away from an issuer with steady traffic. The v3 `CachingProvider` uses the same model: a background refresh at 80 % of the TTL, and a blocking fetch after the TTL (`jwks/provider.go:269-279`, `:340`). Rejected: a timer for each issuer (a goroutine, a stop at shutdown, and a test clock with timers, for the same result). Cost: on an issuer with no traffic, the first request after TTL waits for one fetch.*

*Decision: no wait for stale keys after a failed fetch. Rationale: an IdP that does not answer holds each fetch for up to 15 s (BR-MIA-44). With a wait, each request of the issuer during these 15 s waits 2 s, and this repeats after each cooldown until the stale limit. Without a wait, the stale keys answer at once. Fetches still start only when requests arrive, at most one for each cooldown of 30 s. An issuer with no traffic makes no fetch, and no client is affected. Consequence: after a failed fetch, a key that the IdP removed is trusted until the next successful fetch, at most until the stale limit (4 × TTL). With steady traffic, the next fetch starts 30 s after the failure. On an issuer with sparse traffic, the next request uses the old keys at once, also long after the failure. This is the trust time of an IdP outage (ADR-0044).*

### BR-MIA-43: A fetch uses OIDC discovery and then the JWKS
Each fetch calls the non-caching provider of go-jwt-middleware v3 (`jwks.Provider`) with the issuer URL and the HTTP client of BR-MIA-45. Each fetch first gets `<issuerURL>/.well-known/openid-configuration`, and then the `jwks_uri` of that document. The cache does not keep the `jwks_uri` between fetches.

The v3 provider rejects a discovery document whose `issuer` is not equal to the configured issuer URL (`internal/oidc/oidc.go:102`). It also rejects an `http` `jwks_uri` when the issuer URL uses `https` (`oidc.go:119-128`). These rejections are fetch errors.

*Decision: discovery on each fetch. Rationale: fetches are rare (at most one each 0.8 × TTL, and kid misses at most each 30 s). A moved JWKS URL then needs no extra rule. Rejected: keep the `jwks_uri` (it needs own discovery code, about 30 lines, and a rule for when to discover again).*

### BR-MIA-44: A fetch has one timeout of 15 s and does not belong to a request
A fetch runs on a context that has no parent cancellation (`context.WithoutCancel`) and a timeout of 15 s. The 15 s cover discovery and the JWKS together. A request that waits for a fetch can stop waiting (BR-MIA-51). The fetch continues and fills the cache.

*Rationale: with a request timeout on the fetch, an IdP that needs 3 s never fills a cold cache.*

### BR-MIA-45: The HTTP client uses the standard transport and limits each body to 1 MiB
The fetch client uses a clone of `http.DefaultTransport`. Thus `HTTPS_PROXY`, `HTTP_PROXY`, and `NO_PROXY` apply. The transport of the client limits the body of each response to 1 MiB (1,048,576 bytes). When a reader asks for more than 1 MiB, the body returns the error of the interface specification, section 8.4. The body reads at most 1 MiB + 1 byte from the network to find this condition.

The v3 provider reads all of the JWKS body (`jwks/provider.go:132`), so a JWKS body of more than 1 MiB makes the fetch fail with this error. The v3 provider reads at most 1 MiB of the discovery body by itself (`internal/oidc/oidc.go:73-75`), so the limit of this rule never shows on the discovery body. A discovery body of more than 1 MiB fails as a JSON decode error, or succeeds if the JSON object ends before 1 MiB.

If the caller gives a client with `WithHTTPClient`, the limit applies to that client too.

### BR-MIA-46: At most one fetch runs for each issuer
The cache starts fetches through `singleflight.Group.DoChan` (`golang.org/x/sync`), with the issuer name as the key. A caller that asks for a fetch while one runs joins that fetch. It does not start a second one.

### BR-MIA-47: The fetch function publishes its result before it returns
The function that `DoChan` runs stores the new snapshot before it returns. No caller of `DoChan` stores the result. Thus each waiter that `DoChan` releases sees the new snapshot.

*Rationale: `DoChan` releases the waiters right after the function returns (`singleflight.go:158`, `:176-177`), and it runs the function in its own goroutine. If a waiter stored the result, and all waiters stopped waiting after 2 s, nobody stores it.*

### BR-MIA-48: The publish step keeps the old keys after each failure
The publish step always runs after a fetch. It makes the new snapshot from the old snapshot and the fetch result:

| Fetch result | New snapshot |
|---|---|
| Success: a `jwk.Set` with one or more keys, or with zero keys | The new set. `fetchedAt = now`, `refreshAt = now + 0.8 × TTL`, `expiresAt = now + TTL`, `staleUntil = now + 4 × TTL`, `cooldownUntil = now + 30 s`, `lastErr = nil`. |
| Failure: an error, a recovered panic (BR-MIA-54), a nil set, or a value that is not a `jwk.Set` | The old set, `fetchedAt`, `refreshAt`, `expiresAt`, and `staleUntil`. `cooldownUntil = now + 30 s`. `lastErr` = the error. |

A failure never replaces a key set. A failure never extends `staleUntil`.

A set with zero keys is a success. It replaces the old keys, and the issuer then has no usable keys: each request gets 503 (BR-MIA-53), and each request after the cooldown starts a new fetch. When the IdP publishes keys again, the issuer works again within about 30 s. A JWKS whose keys all have a key type that jwx does not support is a failure: the v3 provider then returns the parse error (`jwks/provider.go:152-166`), and the old keys stay.

*Decision: a set with zero keys removes the keys. Rationale: the IdP decides which keys are valid. An empty set lets it revoke all keys at once. The other libraries do the same: go-oidc replaces its cache with the empty list (`oidc/jwks.go:221-223`), jwkset replaces all keys "in case of key revocation" (`storage.go:288`), and the v3 provider returns an empty set as valid. Rejected: keep the old keys (an IdP cannot revoke all keys for up to 4 × TTL). Cost: an IdP that publishes an empty set by mistake makes its issuer give 503 at once.*

### BR-MIA-49: After each fetch, a cooldown of 30 s starts
After each completed fetch, success or failure, no new fetch starts for that issuer until `cooldownUntil`. This applies to all triggers of BR-MIA-50.

*Rationale: a caller can send tokens with random `kid` values. Without a cooldown after a failure, each such token starts a fetch while the IdP fails.*

### BR-MIA-50: Five events can start a fetch
A fetch starts only if no fetch runs for that issuer and now ≥ `cooldownUntil`:

1. **Prefetch.** `Prefetch(ctx)` starts one fetch for each issuer and returns at once (BR-MIA-56).
2. **No usable keys.** A request routed to the issuer finds no usable keys (no key set yet, a key set with zero keys, or expired keys).
3. **Due keys.** A request routed to the issuer finds keys in the state "due" (BR-MIA-42). The request uses the keys and does not wait.
4. **Kid miss.** A request routed to the issuer has the correct `alg` (BR-MIA-38) and a `kid` that is not in the usable keys.
5. **Stale keys.** A request routed to the issuer finds keys in the state "stale" (BR-MIA-42). The request waits only if no fetch failed since the last success (BR-MIA-51).

There is no timer. A fetch starts only through these five events.

### BR-MIA-51: A request waits for a fetch for at most 2 s
In cases 2, 4, and 5 of BR-MIA-50, a request waits for the running fetch, also if the fetch started before the request. The wait ends at the first of these events: the fetch completes, the wait deadline passes, or the request context ends. In case 3, the request does not wait. If no fetch runs and the cooldown blocks a new one, the request does not wait. In case 5, the request then uses the stale keys at once.

In case 5, the request waits only if `lastErr` of the snapshot is nil. If `lastErr` is not nil (a fetch failed since the last success), the request starts a fetch if the cooldown permits, does not wait for it, and uses the stale keys at once. Cases 2 and 4 always wait as described.

`Validate` sets one wait deadline for each token: 2 s after `Validate` starts. All candidates of the token (BR-MIA-31) use this deadline. Thus a token waits at most 2 s in total, for any number of candidates. If the deadline has passed, a candidate does not wait.

After the wait, the request reads the snapshot again.

### BR-MIA-52: A token without `kid` never causes a kid miss
If the token header has no `kid`, the cache does not start a fetch for a kid miss. The signature check uses the key set as it is. If the set has exactly one key, jwx uses that key (`jws.WithUseDefault(true)`). If the set has two or more keys, the result is `invalid`. A token without `kid` can still start a fetch through case 2, 3, or 5 of BR-MIA-50.

A `kid` that is empty or `null` is a `kid` with the value `""` (jwx). If no key has that ID, it is a kid miss.

### BR-MIA-53: The result after the wait
| Snapshot after the wait | Token `kid` | Result |
|---|---|---|
| Usable keys | Absent, or in the keys | Verify the token |
| Usable keys | Present, and not in the keys | `unknown_kid` |
| No usable keys, and a fetch runs | Any | `keys_unavailable`, `RetryAfter = 5 s` |
| No usable keys, and no fetch runs | Any | `keys_unavailable`, `RetryAfter = 30 s` |

In case 5 of BR-MIA-50, stale keys are still usable after a failed or slow refresh. Thus the first two rows apply, and the request uses the old keys.

*Decision: 503 for "no usable keys", and 401 for an unknown `kid`. Rationale: with no keys, the server cannot verify any token of that issuer. A 401 then makes clients get new tokens again and again from an IdP that already has a problem. With keys, an unknown `kid` comes from the token, and a caller can choose any `kid`. A 503 for it lets each caller make the server send 5xx responses and start alerts.*

*Decision: two constant values for `Retry-After`. Rationale: RFC 9110 gives `Retry-After` as a hint and says nothing about random values. AWS and gRPC add jitter in the client. A constant relative value keeps the time distribution of the requests: a client rejected at T0 + 5 s comes back at T0 + 35 s, and a client rejected at T0 + 20 s at T0 + 50 s. Rejected: "the remaining cooldown" (an absolute time, so all clients come back at the same second). Rejected: random values from the server (not the documented practice, and not necessary with a relative value).*

### BR-MIA-54: The cache recovers a panic in the fetch, and nowhere else
The fetch has two layers:

1. `fetchKeys` does the HTTP calls and the parse. It has named results `(set jwk.Set, err error)`, a deferred `recover()`, and assigns the named results with `=`. If `recover()` returns a non-nil value, `fetchKeys` sets `err` to the error of the interface specification section 8.4, and logs the panic value and `debug.Stack()` at ERROR.
2. The function that `DoChan` runs calls `fetchKeys` and then always calls the publish step with its result.

The publish step has no code that can panic. The cache does not recover panics outside `fetchKeys`.

*Rationale: with `DoChan`, a panic in the function stops the process (`singleflight.go:163-168`). The JWKS comes from a different system. A parser panic must not stop all pods. A `recover` in the same function as the publish step skips the publish step, and then the cooldown does not start.*

### BR-MIA-55: The cache ignores `Cache-Control`
The cache uses only the TTL. It ignores `Cache-Control` and `Expires` headers of the IdP.

*Rationale: the IdP cannot extend the time that the server trusts a removed key. The kid-miss fetch already covers key rotation.*

### BR-MIA-56: The server fetches all keys at startup without waiting
After `buildAuth`, `opentams serve` calls `Prefetch` on the provider. `Prefetch` starts one fetch for each issuer and returns at once. The startup does not wait for the fetches. `/readyz` does not examine the keys. A request that arrives during the prefetch joins the running fetch (BR-MIA-51).

### BR-MIA-57: Readiness does not depend on the IdPs
`/readyz` examines only the database and the object store, as today (BR-HLTH-02). An IdP that is not available does not take pods out of service.

## 6. HTTP behaviour (`internal/httpx/middleware`)

### BR-MIA-60: A request without a bearer token gets 401
If the `Authorization` header is absent, does not start with `Bearer `, or has an empty token, the middleware returns 401 `unauthorized` with the current detail text. The outcome is `missing_token`. The middleware does not call the provider.

### BR-MIA-61: The middleware sends the error of the provider
If the provider returns an error, the middleware puts the `*apperror.AppError` of that error on the gin context, without a change. Thus 403 `forbidden`, 401 `token-expired`, and 503 `dependency-unavailable` get to the client. If the error is not an `*auth.Failure`, or is an `*auth.Failure` with a nil `AppErr`, the middleware sends 401 `unauthorized` "token is not valid" with the outcome `invalid` and the issuer label `_unmatched`.

This rule corrects a bug: today the middleware replaces each provider error with 401 `unauthorized` "authentication failed" (`internal/httpx/middleware/middleware.go:35-38`). That bug contradicts ADR-0029.

If the error is not an `*auth.Failure` (for example, a different `Provider` implementation), the middleware uses 401 `unauthorized` with the detail `token is not valid` and the outcome `invalid`.

### BR-MIA-62: A 503 for missing keys has a `Retry-After` header
For the outcome `keys_unavailable`, the response has the header `Retry-After` with the integer number of seconds from `Failure.RetryAfter`: `5` or `30`. No other outcome sets `Retry-After`.

### BR-MIA-63: The 403 detail names the verified subject and the issuer URL
For `not_allowed`, the detail is `subject "<sub>" is not permitted for issuer "<issuerURL>"`. `<sub>` is the verified `sub` claim. `<issuerURL>` is the configured `issuerURL` of the issuer that verified the token. The detail does not contain the token or the issuer name.

*Decision: the subject and the issuer URL. Rationale: both values come from a verified token and are already known to the caller. They tell the caller which entry of the file to change. Rejected: the configured name (it is internal operator information). Rejected: no detail (the caller cannot find the cause).*

## 7. Logs

### BR-MIA-70: The request log gets the authentication fields
The middleware adds fields to the request log line through `httplog.AddFields`:

| Outcome | Fields |
|---|---|
| `ok` | `auth_subject`, `auth_issuer` |
| `not_allowed` | `auth_subject`, `auth_issuer`, `auth_failure` |
| Each other failure | `auth_failure` |

`auth_issuer` is the configured name. The log never contains the token. A log line for a failure other than `not_allowed` contains no claim value, at any level.

This rule implements REQ-SEC-12, which the code does not obey today: no log line contains `auth_subject`.

*Rationale: for a rejected token, the claims are not verified. A log of an unverified `iss` lets a caller write any text into the log. Spring Security and Envoy also log a fixed text. go-oidc shows `iss` only after the signature check.*

### BR-MIA-71: `auth_failure` has eight values
`missing_token`, `malformed`, `unknown_issuer`, `invalid`, `expired`, `unknown_kid`, `keys_unavailable`, `not_allowed`. The metric label `outcome` uses the same values, plus `ok`.

### BR-MIA-72: The key cache logs each fetch problem and each key change
| Event | Level | Message |
|---|---|---|
| A fetch failed | WARN | `jwks fetch failed` |
| A fetch panicked | ERROR | `jwks fetch panicked` |
| A fetch succeeded with zero keys | WARN | `jwks keys empty` (in place of `jwks keys updated`) |
| A fetch succeeded, and the set of `kid` values changed | INFO | `jwks keys updated` |
| A fetch succeeded, and the set of `kid` values did not change | DEBUG | `jwks keys updated` |
| A request has no usable keys after the wait, and the snapshot has an old key set with keys (the stale limit passed) | ERROR | `jwks keys expired` |

The fields are in the interface specification, section 5.2. The first successful fetch counts as a change.

The cache writes `jwks keys expired` after the wait of BR-MIA-51 (or at once, if the request does not wait), and only if the request still has no usable keys. Thus an issuer with no traffic for a long time, whose next fetch succeeds in the wait, writes no ERROR. The cache writes this line one time for each key set that expires. It does not write it again until a successful fetch gives a new key set. A request that examined a key set that a successful fetch has since replaced does not write the line. The field `last_error` is the text of `lastErr` of the snapshot (the last failed fetch since the last success), or `""` if no fetch failed since the last success (for example, the fetch still runs).

The `error` field holds at most 1,024 bytes of the error text. A longer text is cut at 1,024 bytes, and the field ends with `...(truncated)`. *Rationale: on an HTTP status that is not 2xx, the v3 discovery code puts up to 1 MiB of the response body into the error text (`internal/oidc/oidc.go:77-80`).*

The fetch logs are rare: at most one fetch each 30 s for each issuer (BR-MIA-49).

## 8. Metrics

### BR-MIA-76: One counter records each authentication outcome
`opentams_auth_requests_total` has the labels `issuer` and `outcome`. The middleware increments it once for each request that goes through the authentication middleware. The type that owns the counter is in `internal/auth`. The middleware calls it, because only the middleware sees `missing_token`.

| Outcome | `issuer` label |
|---|---|
| `missing_token`, `malformed`, `unknown_issuer` | `_unmatched` |
| `ok`, `not_allowed` | The name of the issuer that accepted the token |
| `invalid`, `expired`, `unknown_kid`, `keys_unavailable` | `Failure.Issuer` (the candidate of BR-MIA-34) |

*Decision: `_unmatched` for requests that no issuer matched. Rationale: the value is explicit in dashboards and alert texts, and the underscore makes it impossible as a configured name (BR-MIA-04 rule 2). OpenTelemetry uses the same pattern (`_OTHER`). Rejected: an empty value (Prometheus treats it as an absent label, a dashboard shows a blank row, and `issuer=~".+"` drops it). Rejected: `unknown` (needs a reserved name). Rejected: `_OTHER` (wrong for a request with no token).*

### BR-MIA-77: The key cache has three metrics for each issuer
`pkg/jwtauth` registers these metrics when the caller gives a registerer (interface specification, section 6):

- `jwks_fetch_total{issuer, result}`, with `result` = `success`, `error`, or `panic`. The constructor makes the three series of each issuer with the value 0. *Rationale: `increase()` does not count the first sample of a new series. Without these zero series, the first failed fetch or the first panic of an issuer is not counted, and the alerts of the interface specification section 7 do not fire for it.*
- `jwks_fetch_duration_seconds{issuer}`, a histogram of each completed fetch.
- `jwks_last_success_timestamp_seconds{issuer}`, the Unix time of the last successful fetch.

OpenTAMS registers them with the subsystem `auth` through `Registry.NamespacedRegisterer()`. Thus the full names start with `opentams_auth_`.

The fetch duration metric satisfies REQ-REL-16 (a latency metric on each external dependency call).

### BR-MIA-78: The label values are bounded
`issuer` has N + 2 values (N internal names, `external`, `_unmatched`). In development mode (BR-MIA-08), the `DevProvider` accepts each token, and the only values are `dev` and `_unmatched`. `outcome` has 9 values (`ok` and the 8 values of BR-MIA-71). `result` has 3 values. No label contains a claim value.

## 9. Helm chart

### BR-MIA-80: `auth.internal` is a list of issuers
`auth.internal` has one key, `issuers`, with the default `[]`. Each item has the keys `name`, `issuerURL`, `audience`, and `allowedSubjects`. A list that is not empty turns internal authentication on. The keys `auth.internal.enabled`, `auth.internal.issuerURL`, `auth.internal.audience`, and `auth.internal.allowedSubjects` are removed.

### BR-MIA-81: A ConfigMap holds the issuers file
If `auth.internal.issuers` is not empty, the chart renders the ConfigMap `<fullname>-auth` from `templates/auth-configmap.yaml`. Its data key `issuers.yaml` holds the document `internal: <the list>`, with the keys as given in the values.

### BR-MIA-82: Only the `serve` Deployment mounts the file
If `auth.internal.issuers` is not empty, `templates/deployment.yaml` (the `serve` Deployment):

- Mounts the ConfigMap read-only at `/etc/opentams/auth`.
- Sets `AUTH_ISSUERS_FILE=/etc/opentams/auth/issuers.yaml` in the container environment, outside the shared `opentams.env` helper.
- Has the pod annotation `checksum/auth` with the SHA-256 of the rendered ConfigMap template. A change of the list thus starts a rolling update.

`templates/gc-deployment.yaml` and `templates/migrate-job.yaml` do not mount the file and do not get `AUTH_ISSUERS_FILE`. The migrate Job is a pre-install hook, and it must not need the ConfigMap.

*Decision: a restart for each change, through the checksum annotation. Rationale: no hot reload code. Rejected: hot reload (it needs file watching and a safe swap of the validator).*

### BR-MIA-83: The values schema examines each entry
`values.schema.json` gives `auth.internal.issuers` as an array of objects. Each object has `required: [name, issuerURL, audience, allowedSubjects]` and `additionalProperties: false`. `name` has the pattern `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`. `issuerURL` and `audience` have `minLength: 1`. `allowedSubjects` has `minItems: 1`, with items of `minLength: 1`.

The schema does not add `additionalProperties: false` to `auth.internal`. Thus old keys such as `auth.internal.enabled` do not stop the render (BR-MIA-07).

The schema examines each field alone. The templates examine the rules across entries and the issuer URL (BR-MIA-84).

### BR-MIA-84: The templates refuse the rules that the schema cannot express
Remove the current `fail` checks for `auth.internal` from `opentams.validate` (`templates/_helpers.tpl:119-126`). Add a helper `opentams.validateIssuers`, called from `opentams.validate`. For each entry of `auth.internal.issuers`, it fails the render with the text of the interface specification, section 3.1, at the first of these checks that the entry does not pass. The checks run in this order:

1. Its `name` is equal to the `name` of an earlier entry.
2. Its `name` is `external` (BR-MIA-24).
3. Its `issuerURL` does not parse with Sprig `urlParse`, its scheme is not `http` or `https`, its host is empty, or the text contains `?` or `#` (BR-MIA-04 rule 4). Or its `issuerURL` does not start with the scheme in lowercase (`http://` or `https://`), or it has a character that is not in the URL characters of RFC 3986 (`A-Z a-z 0-9 - . _ ~ : / ? # [ ] @ ! $ & ' ( ) * + , ; = %`). These are the changes that Go makes in `url.URL.String()`: it writes the scheme in lowercase, and it percent-encodes the other characters (BR-MIA-04 rule 4, last part).
4. Its `issuerURL` is equal to the `issuerURL` of an earlier entry.
5. `auth.external.issuerURL` is not empty, and the entry has the same `issuerURL` and the same `audience` as `auth.external` (BR-MIA-04 rule 8).

All comparisons are exact string comparisons, as in the application. `urlParse` calls the Go `url.Parse` (Sprig v3.3.0 `url.go:22-27`), the parser of the application. If it fails, it panics, and the render stops with its error.

`opentams.validate` runs for each render (`deployment.yaml:1`, `migrate-job.yaml:2`). Thus a failed check stops `helm template`, `helm install`, and `helm upgrade` before Helm changes an object. `helm lint` does not stop: in lint mode Helm replaces `fail` with an INFO log line and exits 0. Only a values schema violation makes `helm lint` fail.

The application keeps all its checks (BR-MIA-04, BR-MIA-24). Two cases pass the chart and still stop the server at startup:

- An `issuerURL` with a userinfo part that Go changes when it parses it, for example `https://a!b@idp` (Go percent-encodes `!` in a userinfo part). Issuer URLs do not have a userinfo part (RFC 3986 section 3.2.1 deprecates it).
- An `extraEnv` entry that sets `AUTH_EXTERNAL_ISSUER_URL` or `AUTH_EXTERNAL_AUDIENCE`. `extraEnv` comes after the variables of the chart (`_helpers.tpl:202-204`). Check 5 compares with `auth.external`, not with this value.

*Decision: check the last part of rule 3 with the URL characters of RFC 3986, and not with a round trip (`urlJoin (urlParse x)` equal to `x`). Rationale: Sprig `urlParse` gives the decoded path and drops the raw path that Go keeps, so a round trip refuses URLs that the application accepts (`https://x/%41`, `https://x/a!b`). A test with 200,000 random URLs found no URL that this check refuses and the application accepts. Rejected: a copy of the rules of `net/url` for each part of the URL in the template.*

The chart README documents both cases.

*Decision: check at render time. Rationale: the ConfigMap is shared. If a bad list gets to the ConfigMap, new pods stop at startup, and each old pod that restarts during the rollout reads the same file and stops too. A check at render time stops the upgrade before the ConfigMap changes. Rejected: a ConfigMap name with a hash of its content and `helm.sh/resource-policy: keep` (old ConfigMaps collect and need a cleanup, for a rare case). Rejected: no template check (the application finds the error only after the ConfigMap changed). Rejected: a `fail` check on `extraEnv` names (an override of a value that the chart sets is rare and deliberate, so the chart README documents it).*

### BR-MIA-85: The notes, the example, and the CI values use the list
`templates/NOTES.txt` shows the name and the `issuerURL` of each internal issuer. `examples/internal-client.yaml`, `ci/full-values.yaml`, and the chart `README.md` use `auth.internal.issuers`.

## 10. Health

### BR-MIA-88: The health package has no JWKS probe
Remove `JWKSProbe`, `Options.JWKS`, and the `jwtauth` component from `internal/httpx/health`. `/health/details` reports only `metastore` and `objectstore`.

*Decision: remove it. Rationale: nothing connects the probe today. If it were connected, it gives one flag for all issuers with no name (probes are pass or fail, and `ComponentStatus` has no message). One failed internal issuer then makes the full `/health/details` `unhealthy` (`worstOf`), but most traffic works. Also, `/health/details` needs a bearer token, so a caller whose issuer has no keys cannot get to it. The metrics of BR-MIA-77 show the state of each issuer. Rejected: connect it. Rejected: keep the unused interface.*

## 11. Library

### BR-MIA-90: `pkg/jwtauth` uses go-jwt-middleware v3
`pkg/jwtauth` uses `github.com/auth0/go-jwt-middleware/v3` (v3.4.1 or later) only for the non-caching JWKS provider (`jwks.NewProvider`). It does not use the v3 validator. It calls `github.com/lestrrat-go/jwx/v3` directly to parse the token, verify the signature, and validate the claims (BR-MIA-30, BR-MIA-39). The module removes `github.com/auth0/go-jwt-middleware/v2` and `gopkg.in/go-jose/go-jose.v2`. Only `pkg/jwtauth` imports these modules.

*Rationale: go-jose v2 is not supported ("Version 2 of this library is no longer supported", its README). The last v2 release of go-jwt-middleware was v2.3.1 (2025-11-21). No advisory applies to v2 today, but the next go-jose advisory will probably have no v2 correction.*

### BR-MIA-91: The signature check uses the jwx v3 `jwk.Set` of the cache
A snapshot of the cache holds a `jwk.Set` from `github.com/lestrrat-go/jwx/v3/jwk`. The signature check gives this set to `jws.Verify` with `jws.WithKeySet(set, jws.WithUseDefault(true), jws.WithInferAlgorithmFromKey(true))`, and jwx selects the key by `kid`. This is the key selection of the go-jwt-middleware v3 validator (`validator/validator.go:295-313`).

### BR-MIA-92: The classification does not use error texts
The cache and the validator decide `malformed`, `no_match`, `keys_unavailable`, `unknown_kid`, and `expired` from typed data: the parse of BR-MIA-30 (`Headers.Algorithm`, `Headers.KeyID`, `Token.Issuer`, `Token.Expiration`), the snapshot, and `jwk.Set.LookupKeyID`. They do not read the text of an error. The go-jwt-middleware v3 validator finds some codes by a search in the error text of jwx (`validator/validator.go:320-333`), and a jwx update can change that text.
