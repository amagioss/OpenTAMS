# OpenTAMS Configuration Reference

OpenTAMS reads configuration exclusively from environment variables — no config files, no YAML, no flags-vs-env precedence trickery. This document is the authoritative list.

The README's [Configuration table](../README.md#configuration) is a curated 9-row summary of the most-touched variables; this document is the full surface.

> Conventions used below:
>
> - **Required** has three values:
>   - **Yes** — the application refuses to start if missing in **any** mode (production or development).
>   - **Yes (prod only)** — required when `APP_ENV != development`; relaxed in `development` mode.
>   - **No** — optional everywhere.
> - Some variables come in **both-or-neither pairs** — supplying exactly one of the pair is a startup error. These are flagged in the row's Description.
> - **Default** is the value used when the variable is unset. Defaults are chosen so a fresh `make run` (which brings up storage via `make stack` then starts the server on the host) works with zero manual configuration.
> - **Validation cross-checks** beyond per-row required/range are listed in the [Cross-variable constraints](#cross-variable-constraints) section at the end of this document. Failing any of them produces an `errors.Join` of every failure, so an operator with three things wrong sees all three at once, not one at a time.

## Application meta

| Variable | Default | Required | Description |
|---|---|---|---|
| `APP_ENV` | `production` | No | One of `production` or `development`. `development` relaxes external-auth requirements (DevProvider accepts any token) and lowers the `DB_SSLMODE` default to `prefer`. Any value other than `development` is treated as production. Set to `production` (or simply leave unset) for any deployment that takes outside traffic. |
| `LOG_LEVEL` | `info` | No | One of `debug` / `info` / `warn` / `error`. Hot-reloadable: send `SIGHUP` to the process and the new value of `LOG_LEVEL` from the environment is picked up without a restart. |

## Server

| Variable | Default | Required | Description |
|---|---|---|---|
| `SERVER_PORT` | `8080` | No | TCP port the HTTP listener binds to. Validated to be in `1–65535`. |
| `SERVER_TLS_CERT_FILE` | (empty) | No (pair) | Path to a PEM-encoded TLS certificate. If both this and `SERVER_TLS_KEY_FILE` are set, OpenTAMS serves HTTPS instead of HTTP. Most production deployments terminate TLS in a load balancer or service mesh and leave both unset. **Both-or-neither pair with `SERVER_TLS_KEY_FILE`.** |
| `SERVER_TLS_KEY_FILE` | (empty) | No (pair) | Path to the matching PEM-encoded private key. **Both-or-neither pair with `SERVER_TLS_CERT_FILE`.** |
| `SERVER_GRACEFUL_SHUTDOWN_PERIOD` | `30s` | No | After SIGTERM, the server stops accepting new connections and gives in-flight requests up to this long to finish before forcibly closing them. Tune to your slowest legitimate handler. |

## Database (PostgreSQL)

| Variable | Default | Required | Description |
|---|---|---|---|
| `DB_HOST` | (empty) | **Yes** | PostgreSQL host. Required in all modes — there is no in-memory fallback. |
| `DB_PORT` | `5432` | No | Validated to be in `1–65535`. |
| `DB_NAME` | (empty) | **Yes** | Database name. Required in all modes. |
| `DB_USER` | (empty) | **Yes** | Username. Required in all modes. |
| `DB_PASSWORD` | (empty) | **Yes** | Password. Required in all modes. We never log this; `(*Config).Redacted()` is what `serve` prints at startup. |
| `DB_SSLMODE` | `require` (prod), `prefer` (dev) | No | Maps to libpq `sslmode`. Allowed: `disable` / `allow` / `prefer` / `require` / `verify-ca` / `verify-full`. Production deployments should use `verify-full` against a known CA; the default of `require` is permissive but encrypts in transit. |
| `DB_POOL_MIN` | `2` | No | `pgxpool` minimum connections. Must be ≥ 1, and must be strictly less than `DB_POOL_MAX` (see [Cross-variable constraints](#cross-variable-constraints)). |
| `DB_POOL_MAX` | `10` | No | `pgxpool` maximum connections. Tune to your Postgres `max_connections` budget; OpenTAMS holds at most this many connections per pod. |

Schema migrations are applied via `opentams migrate up` (or [`golang-migrate`](https://github.com/golang-migrate/migrate) directly). The server refuses to start if the schema version is missing, dirty, or older than what this OpenTAMS binary expects (REQ-DEV-05a).

## Object store (S3-compatible)

| Variable | Default | Required | Description |
|---|---|---|---|
| `OBJECT_STORE_BUCKET` | (empty) | **Yes** | Bucket name. OpenTAMS does not create the bucket; it must exist. Required in all modes. |
| `OBJECT_STORE_REGION` | (empty) | **Yes** | Region for SigV4 signing. For non-AWS S3-compatible stores (MinIO, Ceph, GCS-via-S3) any non-empty string works; `us-east-1` is conventional. Required in all modes. |
| `OBJECT_STORE_ENDPOINT` | (empty) | No | Override URL for non-AWS endpoints (`http://minio:9000`, etc.). Leave empty for AWS S3. |
| `OBJECT_STORE_ACCESS_KEY_ID` | (empty) | No (pair) | Access key. **Both-or-neither pair with `OBJECT_STORE_SECRET_ACCESS_KEY`** — supplying exactly one is a startup error. Both can be left empty for workloads using IAM instance-profile or IRSA (EKS) credentials, in which case the AWS SDK's default credential chain takes over. |
| `OBJECT_STORE_SECRET_ACCESS_KEY` | (empty) | No (pair) | Secret key. **Both-or-neither pair with `OBJECT_STORE_ACCESS_KEY_ID`.** Same IRSA/instance-profile escape hatch as above. |
| `OBJECT_STORE_PRESIGN_EXPIRY` | `1h` | No | Presigned URL TTL handed out by `POST /flows/{flowId}/storage`. It is also the lifetime of an allocation, and `GET /service` advertises it as `min_object_timeout` and `min_presigned_url_timeout`. Must be at least `300s`; a smaller value is a startup error. Longer = more retry tolerance, shorter = tighter security posture. |
| `OPENTAMS_OBJECT_STORE_ID` | `default` | No | Storage ID of the controlled object store. `serve` writes it on each allocation and each controlled object row; `gc` deletes bytes only for rows with this storage ID. Set the same value for `serve` and `gc`. An empty value gives the default. |
| `STORAGE_BACKEND_PROVIDER` | (empty) | **Yes** | Free-form provider label exposed via `GET /service/storage-backends` (e.g. `aws`, `gcp`, `minio`). Required in all modes. Surface for capability-discovery clients; OpenTAMS itself doesn't switch on it. |
| `STORAGE_BACKEND_PRODUCT` | `s3` | No | Free-form product label, same purpose. |

## Authentication

| Variable | Default | Required | Description |
|---|---|---|---|
| `AUTH_EXTERNAL_ISSUER_URL` | (empty) | **Yes (prod only)** | OIDC issuer URL for end-user / partner traffic. OpenTAMS fetches `<issuer>/.well-known/openid-configuration` and the JWKS in the background at startup. There is no refresh timer: a request starts the next fetch when the keys are due (after 80% of `AUTH_JWKS_TTL`) or when the token has an unknown `kid`. A request that arrives before the first fetch completes waits at most 2 s for it. Optional in `APP_ENV=development` (the dev provider stands in). |
| `AUTH_EXTERNAL_AUDIENCE` | (empty) | **Yes (prod only)** | Audience claim required on incoming JWTs. Tokens with a non-matching `aud` are rejected. Optional in `development`. |
| `AUTH_ISSUERS_FILE` | (empty) | No | Path of a YAML file that lists the internal (service-to-service) issuers. Only `serve` reads it. If unset, there are no internal issuers and only the external issuer authenticates callers. See [Internal issuers file](#internal-issuers-file). |
| `AUTH_JWKS_TTL` | `15m` | No | How long the keys of an issuer stay fresh. Must be from `30s` to `1h`; a value outside this range is a startup error. It is also the longest time that the server trusts a key after the IdP removes it (4 x TTL during an IdP outage). The keys are also fetched again on an unknown `kid`, at most once each 30 s for each issuer. |

In `APP_ENV=development`, all auth knobs are optional and the dev provider is selected automatically — any `Authorization: Bearer <whatever>` succeeds. The production code path errors out at startup if the external auth pair is missing, so dev configuration cannot accidentally ship to prod.

## Idempotency

These knobs control the `internal/idempotency` package's behaviour. The defaults are tuned for "human retry tolerance plus a generous safety margin".

| Variable | Default | Required | Description |
|---|---|---|---|
| `IDEMPOTENCY_KEY_TTL` | `1h` | No | How long a completed idempotency key is cached. A retry of the same key + same body within this window replays the cached response; outside the window the key is treated as new. Must be strictly greater than `IDEMPOTENCY_STALE_THRESHOLD`. Trade-off: longer = more retry safety against very slow clients, shorter = smaller `idempotency_keys` table. |
| `IDEMPOTENCY_STALE_THRESHOLD` | `60s` | No | A key acquired (`Acquire` returned `StatusAcquired`) but never `Complete`d or `Release`d after this duration is considered abandoned and reaped. Should be longer than your slowest reasonable handler latency to avoid false positives. Must be strictly less than `IDEMPOTENCY_KEY_TTL`. |
| `IDEMPOTENCY_REAPER_INTERVAL` | `1m` | No | How often the background reaper goroutine runs. Lower = faster cleanup of expired and stale keys at the cost of more reaper queries against Postgres. |

All three idempotency durations must be positive (`> 0`).

## Rate limiting (`SERVER_RATE_LIMIT_*`)

**Rate limiting is not implemented.** These variables are parsed and validated at
startup and then ignored. There is no rate-limiting middleware, no 429 response, and no
`Retry-After` header. Setting them changes nothing. Put a rate limiter in front of
OpenTAMS — an ingress controller or API gateway — if you need one.

| Variable | Default | Required | Description |
|---|---|---|---|
| `SERVER_RATE_LIMIT_RPS` | `1000` | No | Intended token-bucket refill rate. Currently ignored. |
| `SERVER_RATE_LIMIT_BURST` | `100` | No | Intended burst capacity above the RPS limit. Currently ignored. |

## Garbage collection (`internal/gc`)

These variables configure `opentams gc` ([design](design/internal-gc/README.md),
[runbooks](runbooks/gc.md)). `serve` parses and validates them too, but does not use them.
The GC deletes the bytes of released objects (`ref_count = 0`, sweep 1) and of expired
allocations that no segment registered (sweep 2). It does not find bytes that have no row
and no allocation, for example bytes uploaded before the GC release. Do **not** substitute
an S3 lifecycle policy for the GC: a lifecycle rule cannot see that a segment on a
different flow still refers to the bytes, and it will delete live data.

| Variable | Default | Required | Description |
|---|---|---|---|
| `GC_POLL_INTERVAL` | `15m` | No | The idle time of each sweep between two cycles. Must be positive. |
| `GC_BATCH_SIZE` | `1000` | No | The maximum number of rows in one batch. Must be between 1 and 1000 (1000 is the maximum of one S3 `DeleteObjects` call). |
| `GC_ALLOCATION_GRACE` | `5m` | No | The time after the expiry of an allocation before sweep 2 deletes its bytes. Must not be negative. |

The GC also reads the database and object-store variables above, `OPENTAMS_OBJECT_STORE_ID`,
`SERVER_PORT` (its admin listener for `/healthz`, `/readyz`, and `/metrics`), and
`SERVER_GRACEFUL_SHUTDOWN_PERIOD`.

## Putting it together

A minimal production environment for OpenTAMS:

```bash
APP_ENV=production
LOG_LEVEL=info

DB_HOST=postgres.prod.internal
DB_NAME=opentams
DB_USER=opentams
DB_PASSWORD=$(vault kv get -field=password ...)
DB_SSLMODE=verify-full

OBJECT_STORE_BUCKET=opentams-prod-media
OBJECT_STORE_REGION=us-east-1
# Credentials supplied via IRSA / instance profile — env keys left empty.

AUTH_EXTERNAL_ISSUER_URL=https://auth.example.com
AUTH_EXTERNAL_AUDIENCE=opentams-prod
```

Everything else falls through to defaults that we believe are reasonable for production. The exhaustive list of dev-vs-prod-different behaviour: `DB_SSLMODE` default (`require` vs `prefer`) and the `AUTH_EXTERNAL_*` requirement (required in production, optional in development). Every other variable behaves identically in both modes.

## Cross-variable constraints

These are validated at startup in addition to the per-row Required/range checks above. Failing any of them produces a startup error that names the offending pair.

| Constraint | Why it exists |
|---|---|
| `DB_POOL_MIN ≥ 1` | The pool must be willing to hold at least one connection or `pgxpool` cannot serve any request. |
| `DB_POOL_MIN < DB_POOL_MAX` | Equal min and max would mean a fixed-size pool that can't grow under load; if you genuinely want that, set `DB_POOL_MAX = DB_POOL_MIN + 1`. |
| `IDEMPOTENCY_STALE_THRESHOLD < IDEMPOTENCY_KEY_TTL` | The reaper would otherwise prune live in-flight rows before their TTL elapses, breaking the cached-response replay window. |
| `SERVER_PORT`, `DB_PORT ∈ 1..65535` | Port-range sanity check. |
| All three `IDEMPOTENCY_*` durations > 0 | Negative or zero durations would make the reaper either spin or never run. |
| `SERVER_TLS_CERT_FILE` and `SERVER_TLS_KEY_FILE` are both-or-neither | Half-configured TLS would silently degrade to plain HTTP, which is a security footgun. |
| `OBJECT_STORE_ACCESS_KEY_ID` and `OBJECT_STORE_SECRET_ACCESS_KEY` are both-or-neither | Same shape: half-configured static credentials would silently fall back to the AWS SDK default chain in a way the operator didn't intend. |

### Internal issuers file

`AUTH_ISSUERS_FILE` holds one YAML document with the key `internal`. Each list item is one internal issuer. All four keys are required. The server rejects other keys.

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

Rules:

1. The list has at least one entry.
2. `name` is a DNS label: 1 to 63 characters from `a-z`, `0-9` and `-`, starting and ending with a letter or digit. Names are unique. `external` is reserved for the external issuer. If `APP_ENV` is not `development`, an entry with this name stops the server at startup. In `development` the dev provider replaces JWT validation, so the server does not examine the name.
3. `issuerURL` is an absolute `http` or `https` URL with no query and no fragment. Go must not change it when it parses it. `issuerURL` values are unique.
4. `audience` is not empty.
5. `allowedSubjects` has at least one item. No item is empty. The comparison is exact: case-sensitive, no wildcards.
6. No entry has the same `issuerURL` and `audience` as `AUTH_EXTERNAL_ISSUER_URL` and `AUTH_EXTERNAL_AUDIENCE`.

The server shows all errors at once. Sample errors:

- Access: `AUTH_ISSUERS_FILE: open /etc/opentams/issuers.yaml: no such file or directory`
- Decode: `AUTH_ISSUERS_FILE: yaml: unmarshal errors:` followed by `line 5: field audiences not found in type config.InternalIssuer` (the exact text comes from the YAML library)
- Rule: `AUTH_ISSUERS_FILE: internal[0] (cluster-a): audience: is required`

The startup log line `internal issuers loaded` has the `path`, the `count`, and the `name` and `issuerURL` of each entry. The startup line `opentams starting` prints the configuration with `Redacted()`. That output includes the internal issuers with their audiences and allowed subjects. It hides only the database password and the object-store keys.

Operator notes:

- **Issuer URL must match exactly.** The `issuerURL` must be equal to the `iss` claim, character for character. A trailing `/` is a different issuer. To see the `iss` of a token, decode its payload: `cut -d. -f2 <<<"$TOKEN" | base64 -d 2>/dev/null | jq -r .iss`. Add `=` padding if `base64` reports an error. Compare it with the `issuerURL` in the log line `internal issuers loaded`.
- **Cross-cluster checklist.** For an issuer in a different cluster, make sure of these three items. The cluster publishes its OIDC issuer. The `serve` pods can get to `<issuerURL>/.well-known/openid-configuration` and to the `jwks_uri` in it (network policy, egress proxy, DNS). The `issuer` in the discovery document is equal to `issuerURL`.
- **IdP grant caveat.** The allowlist has subjects only. An IdP that gives tokens for this audience to more subjects than intended does not open access, because each subject must be on the list. An IdP that lets a client choose its own `sub` value defeats the allowlist. Use an issuer that controls the `sub` claim.
- **Client behaviour.** On 503 with `Retry-After`, wait that number of seconds plus a random delay, and then send the request again.
- **Per-process variables.** `gc` reads only the database, application, listener, object-store, and `GC_*` variables. `migrate` reads only the database and application variables. Neither needs `AUTH_*`.

### Upgrading from one internal issuer

1. **Breaking: internal issuers move to a file.** `AUTH_INTERNAL_ISSUER_URL`, `AUTH_INTERNAL_AUDIENCE`, and `AUTH_INTERNAL_ALLOWED_SUBJECTS` have no effect. Put each internal issuer in the file at `AUTH_ISSUERS_FILE`. The server does not warn about the old variables. If you keep only the old variables, each internal caller gets 401.
2. **Breaking: Helm values.** `auth.internal.enabled`, `auth.internal.issuerURL`, `auth.internal.audience`, and `auth.internal.allowedSubjects` are replaced by the list `auth.internal.issuers`. The chart does not stop on the old keys. They have no effect.
3. **Breaking: `AUTH_JWKS_TTL` limits.** The value must be from 30 s to 1 h. A value outside this range stops the server at startup.
4. **Changed: errors reach the client.** A token that is not on the allowlist gets 403 `forbidden`. An expired token gets 401 `token-expired`. Before, both got 401 `unauthorized` "authentication failed".
5. **Changed: an IdP outage gives 503.** If the server has no usable keys for the issuer of a token, the response is 503 `dependency-unavailable` with `Retry-After`. An IdP that publishes a key set with zero keys gets the same result at once: the server drops the old keys of that issuer. This also applies to the external issuer. Before, the response was 401. Clients must obey `Retry-After` and add their own random delay.
6. **Changed: key rotation.** A token with a new `kid` makes the server get the keys again, at most once each 30 s for each issuer. When the keys are older than `AUTH_JWKS_TTL`, a request waits up to 2 s for new keys. Thus a key that the IdP removed stops being accepted within one TTL while the IdP is available. After a failed fetch, requests do not wait: they use the old keys until the next successful fetch, for at most 4 x `AUTH_JWKS_TTL`.
7. **Changed: `gc` and `migrate` need fewer variables.** They no longer require the authentication, TLS, idempotency, or (for `migrate`) object-store variables.
8. **Changed: `/health/details`** no longer has a `jwtauth` component. It never had one in practice.
9. **Dependency:** `github.com/auth0/go-jwt-middleware` moves from v2 to v3, and only its JWKS fetch is used. The library that checks signatures moves from `go-jose` v2 (no longer supported) to `lestrrat-go/jwx` v3.
10. **Changed: `pkg/jwtauth` behaviour, with the same function signatures.** `Validate` returns `ErrMalformed`, `ErrInvalid`, `ErrUnknownKID`, or `ErrKeysUnavailable` where it returned `ErrNoMatch`. `ErrNoMatch` now means only "no configured issuer has the `iss` of the token". `Validate` returns `ErrExpired` only for a token of a configured issuer. `New` returns an error for two issuers with the same name, for a TTL of 0 or less, for an algorithm that is not permitted, and for an empty audience value. Code that compares the result with `ErrNoMatch` must handle the new codes.

## Where this is enforced in code

`internal/config/config.go` is the single source of truth. `Load()` reads every variable, applies defaults, runs every per-row requirement check (including the production-only ones), enforces the cross-variable constraints listed above, and returns either a valid `*Config` or an `errors.Join` of every validation failure (so an operator with three things wrong sees all three at once, not one at a time).

If you change the configuration surface, also update:

1. This document.
2. The README's Configuration summary table.
3. `deployments/docker/.env.example` (the local-development credentials that the Quickstart leans on).
4. The relevant section of [`docs/requirements.md`](requirements.md) (REQ-CONF-01 et al.) — that's the spec, not just code-side.
