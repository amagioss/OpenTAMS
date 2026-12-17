# OpenTAMS Helm Chart

Production-grade Helm chart for the **OpenTAMS API server** — a cloud-agnostic
BBC TAMS v8.0 implementation.

The chart deploys the **server only**. Postgres and the S3-compatible object
store are **external** (bring your own managed services). For local dev/demo use
`deployments/docker/docker-compose.yml`.

## TL;DR

```bash
# 1. Provision the Secret out-of-band (see "Secrets" below) — the chart never creates one.
kubectl create secret generic opentams-secrets \
  --from-literal=DB_PASSWORD='...' \
  --from-literal=OBJECT_STORE_ACCESS_KEY_ID='...' \
  --from-literal=OBJECT_STORE_SECRET_ACCESS_KEY='...'

# 2. Install.
helm install opentams deployments/helm/opentams \
  --set secrets.existingSecret=opentams-secrets \
  --set database.host=postgres.example.com \
  --set objectStore.bucket=my-tams-bucket \
  --set objectStore.region=us-east-1 \
  --set auth.external.issuerURL=https://issuer.example.com/ \
  --set auth.external.audience=opentams
```

## Requirements

- Kubernetes >= 1.25
- An external Postgres database and an S3-compatible object store
- A pre-provisioned Kubernetes Secret (see [Secrets](#secrets))

## Config model

Most operator-facing config is expressed as **structured values** (e.g.
`database.host`, `app.env`) that the chart renders inline into each pod's `env:`
via the `opentams.env` helper. Env is inline, so any value change mutates the
pod template and triggers a rollout natively. The one ConfigMap is the internal
issuers file (see "Auth"). It exists only when `auth.internal.issuers` is not
empty, and a checksum annotation on the `serve` pods restarts them when it changes.

Defaults live in `values.yaml`. Where a value is left empty and the binary has
its own default (`internal/config/config.go`), the chart omits the env var so
the binary default applies.

### Advanced tuning via `extraEnv`

The chart deliberately does **not** surface every env var as a first-class
value, so a future change to a binary default isn't silently pinned by the
chart. Override these through `extraEnv` if needed:

| Env var | `config.go` default |
|---------|--------------------|
| `SERVER_GRACEFUL_SHUTDOWN_PERIOD` | 30s |
| `AUTH_JWKS_TTL` | 15m |
| `IDEMPOTENCY_KEY_TTL` | 1h |
| `IDEMPOTENCY_STALE_THRESHOLD` | 60s |
| `IDEMPOTENCY_REAPER_INTERVAL` | 1m |
| `OPENTAMS_OBJECT_STORE_ID` | default |

```yaml
extraEnv:
  - name: AUTH_JWKS_TTL
    value: "5m"
```

`extraEnv` applies to the API pods and to the GC pods. Thus an
`OPENTAMS_OBJECT_STORE_ID` override gives the same value to both, as the GC
requires. The `GC_*` variables are first-class values (see
[Garbage collection](#garbage-collection)).
`SERVER_RATE_LIMIT_RPS` / `SERVER_RATE_LIMIT_BURST` are read by the binary but
ignored — OpenTAMS has no rate limiter. Put one in front of the service
(ingress controller or API gateway) if you need one.

## Secrets

**The chart never creates a Secret.** Provision it via IaC / External Secrets
Operator / Vault / SealedSecrets **before** `helm install` (it is read by the
pre-install migrate hook), and pass its name as `secrets.existingSecret`.

Required keys (verbatim names):

| Key | Required | Notes |
|-----|----------|-------|
| `DB_PASSWORD` | **yes** | pod fails to start if missing |
| `OBJECT_STORE_ACCESS_KEY_ID` | optional | omit under Workload Identity |
| `OBJECT_STORE_SECRET_ACCESS_KEY` | optional | omit under Workload Identity |

The object-store keys are referenced with `optional: true` — when absent, the
pod still starts and the AWS SDK falls back to its ambient credential chain
(IRSA / GKE Workload Identity / AKS).

**Secret rotation** is not chart-managed; after rotating the Secret run:

```bash
kubectl rollout restart deployment/<release>-opentams
kubectl rollout restart deployment/<release>-opentams-gc   # when gc.enabled
```

## Workload Identity

Default posture is **ambient credentials** (no object-store keys in the Secret).
Annotate the ServiceAccount and leave the keys out:

```yaml
serviceAccount:
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::123456789012:role/opentams
    # or: iam.gke.io/gcp-service-account: opentams@project.iam.gserviceaccount.com
```

## Auth

Two kinds of JWT issuer (REQ-ARCH-12):

- **External** (`auth.external.*`). Required when `app.env != development`.
  This is the main surface for human and API clients.
- **Internal** (`auth.internal.issuers`). Optional. Use it for service-to-service
  callers. The default is an empty list, which turns internal authentication off.
  A list that is not empty turns it on.

### Internal issuers

`auth.internal.issuers` is a list. Each entry has four keys. All four are required.

```yaml
auth:
  internal:
    issuers:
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

When the list is not empty, the chart:

- renders the ConfigMap `<fullname>-auth` with the key `issuers.yaml`. Its content is `internal:` followed by your list;
- mounts the ConfigMap read-only at `/etc/opentams/auth` in the `serve` Deployment only, and sets `AUTH_ISSUERS_FILE=/etc/opentams/auth/issuers.yaml` there;
- adds the pod annotation `checksum/auth`. A change of the list starts a rolling update.

The `gc` Deployment and the `migrate` Job do not get the file.

The server applies these rules to each entry:

1. The list has at least one entry.
2. `name` is a DNS label. It has 1 to 63 characters from `a-z`, `0-9`, and `-`. It starts and ends with a letter or a digit.
3. No two entries have the same `name`.
4. `issuerURL` is an absolute `http` or `https` URL with a host, with no `?` and no `#`. Go must not change the text when it parses it.
5. No two entries have the same `issuerURL`.
6. `audience` is not empty.
7. `allowedSubjects` has at least one item. No item is empty.

Also, the name `external` is reserved. If `auth.external.issuerURL` is set, no entry
can have the same `issuerURL` and `audience` as `auth.external`.

If the file breaks a rule, `opentams serve` stops at startup. Sample errors:

```text
AUTH_ISSUERS_FILE: open /etc/opentams/auth/issuers.yaml: no such file or directory
AUTH_ISSUERS_FILE: yaml: line 4: did not find expected key
AUTH_ISSUERS_FILE: internal[1] (m2m): audience: is required
```

The first is an access error. The second is a decode error. The third is a rule error.

### Issuer URL must match exactly

`issuerURL` must be equal to the `iss` claim of the token, character for character.
A trailing `/` makes a different issuer. To see the `iss` of a token, decode its payload:

```bash
cut -d. -f2 <<<"$TOKEN" | base64 -d 2>/dev/null | jq -r .iss
```

If `base64` reports an error, add `=` padding to the payload. Compare the result with
the `issuerURL` in the startup log line `internal issuers loaded`.

### Issuers in a different cluster

For an issuer in a different cluster, make sure of these three items:

1. The cluster publishes its OIDC issuer.
2. The `serve` pods can get to `<issuerURL>/.well-known/openid-configuration` and to the `jwks_uri` in it. Check the network policy, the egress proxy, and DNS.
3. The `issuer` in the discovery document is equal to `issuerURL`.

### Caveat: what the IdP grants

The allowlist has subjects only. An IdP that gives tokens for this audience to more
subjects than you intend does not open access, because each subject must be on the list.
An IdP that lets a client choose its own `sub` value defeats the allowlist. Use an
issuer that controls the `sub` claim.

### Key cache TTL

`AUTH_JWKS_TTL` is also the longest time that the server trusts a key after the IdP
removes it. During an IdP outage, this time is 4 times the TTL. The server reads the
keys at startup in the background. It reads them again on an unknown `kid`, at most
once each 30 s. Set the TTL with `extraEnv` (see "Advanced tuning via `extraEnv`").

### Client behaviour

If the server has no usable keys for an issuer, it returns 503 with `Retry-After`.
The client must wait that number of seconds plus a random delay. Then it sends the
request again.

### Chart checks

`helm template`, `helm install`, and `helm upgrade` refuse a bad issuer list before
they change an object. The chart refuses a duplicate `name`, the name `external`, an `issuerURL` that
is not an absolute `http` or `https` URL or has a query or fragment, a duplicate
`issuerURL`, and an entry with the same `issuerURL` and `audience` as `auth.external`.
`helm lint` shows these as an INFO line, not as an error. Use `helm template` to see
the failure.

Two cases pass the chart and stop the server at startup:

- An `issuerURL` with a user name in it that Go changes when it parses it, for example `https://a!b@idp.example.com`. Issuer URLs do not contain a user name.
- An `extraEnv` entry that sets `AUTH_EXTERNAL_ISSUER_URL` or `AUTH_EXTERNAL_AUDIENCE`. The chart compares the list with `auth.external`, not with this value.

Do not set these two variables in `extraEnv`. Use `auth.external`.

### Internal auth and projected ServiceAccount tokens

A client projects a ServiceAccount token with the `audience` of its issuer entry,
reads it from `/var/run/secrets/tokens/...`, and sends it as
`Authorization: Bearer ...`. OpenTAMS validates it against the `issuerURL` of the
entry. See `examples/internal-client.yaml`.

Validation alone is not enough. The `sub` of the token
(`system:serviceaccount:<namespace>:<name>`) must also appear verbatim in
`allowedSubjects` of the entry. A token with another subject gets **403 Forbidden**.
There is no "allow all" mode.

> **Limitation: the in-cluster issuer does not work.** The JWKS validator uses the
> default HTTP client (no cluster CA, no bearer token, `pkg/jwtauth`). The in-cluster
> issuer `https://kubernetes.default.svc` therefore does not work. Set `issuerURL` to
> the cluster's **published** OIDC issuer (EKS, GKE, or AKS managed issuer, or a
> self-hosted issuer with a system-trusted TLS certificate and anonymous JWKS).

### Upgrading from one internal issuer

The chart replaced `auth.internal.enabled`, `auth.internal.issuerURL`,
`auth.internal.audience`, and `auth.internal.allowedSubjects` with the list
`auth.internal.issuers`. The chart does not stop on the old keys. They have no effect.

The server also ignores `AUTH_INTERNAL_ISSUER_URL`, `AUTH_INTERNAL_AUDIENCE`, and
`AUTH_INTERNAL_ALLOWED_SUBJECTS`. It does not warn about them. If you keep only the
old keys, each internal caller gets 401.

To upgrade, move the old values into one list entry:

```yaml
auth:
  internal:
    issuers:
      - name: internal            # a new key: choose a DNS label
        issuerURL: <old issuerURL>
        audience: <old audience>
        allowedSubjects: <old allowedSubjects>
```

All changes of this release (the same list as `docs/configuration.md`):

1. **Breaking: internal issuers move to a file.** `AUTH_INTERNAL_ISSUER_URL`, `AUTH_INTERNAL_AUDIENCE`, and `AUTH_INTERNAL_ALLOWED_SUBJECTS` have no effect. Put each internal issuer in the file at `AUTH_ISSUERS_FILE`. The server does not warn about the old variables. If you keep only the old variables, each internal caller gets 401.
2. **Breaking: Helm values.** `auth.internal.enabled`, `auth.internal.issuerURL`, `auth.internal.audience`, and `auth.internal.allowedSubjects` are replaced by the list `auth.internal.issuers`. The chart does not stop on the old keys. They have no effect.
3. **Breaking: `AUTH_JWKS_TTL` limits.** The value must be from 30 s to 1 h. A value outside this range stops the server at startup.
4. **Changed: errors reach the client.** A token that is not on the allowlist gets 403 `forbidden`. An expired token gets 401 `token-expired`. Before, both got 401 `unauthorized` "authentication failed".
5. **Changed: an IdP outage gives 503.** If the server has no usable keys for the issuer of a token, the response is 503 `dependency-unavailable` with `Retry-After`. An IdP that publishes a key set with zero keys gets the same result at once: the server drops the old keys of that issuer. This also applies to the external issuer. Before, the response was 401. Clients must obey `Retry-After` and add their own random delay.
6. **Changed: key rotation.** A token with a new `kid` makes the server get the keys again, at most once each 30 s for each issuer. When the keys are older than `AUTH_JWKS_TTL`, a request waits up to 2 s for new keys. Thus a key that the IdP removed stops being accepted within one TTL while the IdP is available. After a failed fetch, requests do not wait: they use the old keys until the next successful fetch, for at most 4 x `AUTH_JWKS_TTL`.
7. **Changed: `gc` and `migrate` need fewer variables.** They no longer require the authentication, TLS, idempotency, or (for `migrate`) object-store variables.
8. **Changed: `/health/details`** no longer has a `jwtauth` component. It never had one in practice.
9. **Dependency:** `github.com/auth0/go-jwt-middleware` moves from v2 to v3, and only its JWKS fetch is used. The library that checks signatures moves from `go-jose` v2 (no longer supported) to `lestrrat-go/jwx` v3.
10. **Changed: `pkg/jwtauth` behaviour, with the same function signatures.** `Validate` returns `ErrMalformed`, `ErrInvalid`, `ErrUnknownKID`, or `ErrKeysUnavailable` where it returned `ErrNoMatch`. `ErrNoMatch` now means only "no configured issuer has the `iss` of the token". `Validate` returns `ErrExpired` only for a token of a configured issuer. `New` returns an error for two issuers with the same name, for a TTL under 30 s, for an algorithm that is not permitted, and for an empty audience value. Code that compares the result with `ErrNoMatch` must handle the new codes.

## TLS

TLS is terminated at the Ingress by default (`ingress.tls`, REQ-SEC-07). For
ingress-less topologies, enable server-level TLS:

```yaml
server:
  tls:
    enabled: true
    existingSecret: opentams-tls   # kubernetes.io/tls secret
```

## Migrations

A forward-only `pre-install,pre-upgrade` hook Job runs `/opentams migrate up`
before the Deployment's pods start. A failed migration blocks the rollout (the
server refuses to boot on a stale schema — REQ-DEV-05/05a).

DB rollback is **manual**:

```bash
kubectl run opentams-migrate-down --rm -it --image=<image> -- migrate down 1
```

> **`helm template | kubectl apply` does NOT honor hooks.** The hook annotations
> become inert, so the migrate Job runs concurrently with the Deployment and
> pods may crash-loop on the schema gate until it finishes. Render-and-apply
> users must run `migrate up` as a separate step first. Hook-aware GitOps
> (Argo CD sync-phases, Flux Helm controller) and plain `helm install/upgrade`
> honor it.

## Values

| Key | Default | Description |
|-----|---------|-------------|
| `image.repository` | `ghcr.io/amagioss/opentams` | Image repo |
| `image.tag` | `""` | Defaults to `.Chart.AppVersion` |
| `image.pullPolicy` | `IfNotPresent` | |
| `replicaCount` | `2` | Ignored if `autoscaling.enabled` |
| `serviceAccount.create` | `true` | |
| `serviceAccount.annotations` | `{}` | Workload Identity annotations |
| `serviceAccount.automountServiceAccountToken` | `false` | Server doesn't call kube API |
| `app.env` | `production` | `APP_ENV` (`production`/`development`) |
| `app.logLevel` | `info` | `LOG_LEVEL` |
| `server.port` | `8080` | `SERVER_PORT` + containerPort |
| `server.tls.enabled` | `false` | Optional server-level TLS |
| `server.tls.existingSecret` | `""` | `kubernetes.io/tls` secret |
| `database.host` | `""` | **Required** — `DB_HOST` |
| `database.port` | `5432` | `DB_PORT` |
| `database.name` | `opentams` | `DB_NAME` |
| `database.user` | `opentams` | `DB_USER` |
| `database.sslMode` | `require` | `DB_SSLMODE` |
| `database.pool.min` / `.max` | `2` / `10` | `DB_POOL_MIN`/`MAX` |
| `objectStore.bucket` | `""` | **Required** — `OBJECT_STORE_BUCKET` |
| `objectStore.region` | `""` | **Required** — `OBJECT_STORE_REGION` |
| `objectStore.endpoint` | `""` | `OBJECT_STORE_ENDPOINT` (empty = AWS S3) |
| `objectStore.presignExpiry` | `1h` | `OBJECT_STORE_PRESIGN_EXPIRY` |
| `objectStore.backend.provider` | `s3` | `STORAGE_BACKEND_PROVIDER` |
| `objectStore.backend.product` | `s3` | `STORAGE_BACKEND_PRODUCT` |
| `auth.external.issuerURL` | `""` | Required in prod |
| `auth.external.audience` | `""` | Required in prod |
| `auth.internal.issuers` | `[]` | List of internal issuers. Each entry has `name`, `issuerURL`, `audience`, and `allowedSubjects` |
| `secrets.existingSecret` | `""` | **Required** — chart never creates a Secret |
| `migration.enabled` | `true` | pre-install/upgrade hook Job |
| `migration.backoffLimit` | `3` | |
| `migration.activeDeadlineSeconds` | `300` | |
| `service.type` | `ClusterIP` | |
| `service.port` | `80` | |
| `ingress.enabled` | `false` | |
| `autoscaling.enabled` | `false` | |
| `autoscaling.minReplicas` / `.maxReplicas` | `2` / `10` | |
| `autoscaling.targetCPUUtilizationPercentage` | `70` | |
| `podDisruptionBudget.enabled` | `true` | |
| `podDisruptionBudget.minAvailable` | `1` | |
| `serviceMonitor.enabled` | `false` | Prometheus Operator |
| `networkPolicy.enabled` | `false` | |
| `networkPolicy.ingressNamespaceSelector` | `{}` | Namespace of the ingress controller. API pods only. |
| `networkPolicy.monitoringNamespaceSelector` | `{}` | Namespace of Prometheus. API and GC pods. |
| `resources` | requests 100m/128Mi, limits 500m/256Mi | |
| `extraEnv` | `[]` | Advanced tuning passthrough |

When `networkPolicy.enabled` is true, the policies deny all other ingress
(default-deny). The install fails if both selectors are empty. If
`monitoringNamespaceSelector` is empty, Prometheus gets no scrape access to the
API pods or the GC pods, and the install notes print a warning.

See `values.yaml` for the complete annotated surface and `values.schema.json`
for type/enum constraints.

## Garbage collection

When `gc.enabled` is true, the chart deploys the GC worker (`opentams gc`) as its
own Deployment `<fullname>-gc`, with a Service, and a ServiceMonitor and a
NetworkPolicy when `serviceMonitor.enabled` and `networkPolicy.enabled` are true.
The GC pods use the same image, ServiceAccount, Secret, and `opentams.env`
variables as the API pods. Their label is `app.kubernetes.io/name: <name>-gc`, so
the API Service does not select them. The GC serves only `/healthz`, `/readyz`,
and `/metrics` on `server.port`.

| Key | Default | Maps to / notes |
|-----|---------|-----------------|
| `gc.enabled` | `true` | Deploys the GC resources |
| `gc.replicaCount` | `1` | `0` stops the GC |
| `gc.pollInterval` | `15m` | `GC_POLL_INTERVAL` |
| `gc.batchSize` | `1000` | `GC_BATCH_SIZE` (1..1000) |
| `gc.allocationGrace` | `5m` | `GC_ALLOCATION_GRACE` |
| `gc.resources` | requests 100m/128Mi, limits 500m/256Mi | Container resources of the GC pods |

Operator procedures and alerts: [`docs/runbooks/gc.md`](../../../docs/runbooks/gc.md).

## Out of scope / known limitations

- **In-cluster `kubernetes.default.svc` OIDC issuer is unsupported.** Internal
  issuers need a published issuer.
- **DB rollback** is not automated by Helm rollback — run `migrate down N`.
- **No bundled Postgres/MinIO** — bring your own managed services.
- **Secret provisioning is out of scope** — the chart references a mandated
  `existingSecret`.
- **`helm template | kubectl apply` does not honor the migration hook** — run
  `migrate up` separately first.
