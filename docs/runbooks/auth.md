# Runbooks — authentication

Status: draft. These runbooks apply to the server with multiple internal issuers ([design](../design/multi-issuer-auth/README.md)), which the code implements. Servers from before this change have one internal issuer and none of the metrics of this page. Validate the runbooks after the first production deployment (REQ-OBS-08).

Each runbook has the format of REQ-OBS-08: Symptoms, Dashboard view, Investigation steps, Recovery verification. The metrics, the log messages, and the alerts are in the [interface specification](../design/multi-issuer-auth/functional-design/interface-spec.md).

In the commands, `<ns>` is the namespace and `<fullname>` is the full name of the chart (`opentams.fullname`). The `serve` Deployment is `<fullname>`. The image has no shell. Call the binary directly, or read the logs.

The `issuer` label and the `auth_issuer` log field hold the configured name: `external`, or the `name` of an internal entry. `_unmatched` means that no issuer matched the request.

## A1. Requests of one issuer get 503 (alerts AuthKeysUnavailable, AuthJWKSFetchFailing, AuthJWKSFetchPanic)

**Symptoms.** Clients of one issuer get 503 `dependency-unavailable` with `Retry-After`. Clients of other issuers are not affected. `AuthJWKSFetchFailing` can fire before clients get errors: the requests then still succeed with the old keys, until the stale limit.

**Dashboard view.**
- `sum by (issuer) (rate(opentams_auth_requests_total{outcome="keys_unavailable"}[5m]))`.
- `time() - opentams_auth_jwks_last_success_timestamp_seconds`, for each issuer and pod.
- `sum by (issuer, result) (rate(opentams_auth_jwks_fetch_total[15m]))`.
- `histogram_quantile(0.99, sum by (issuer, le) (rate(opentams_auth_jwks_fetch_duration_seconds_bucket[15m])))`.

**Investigation steps.**
1. Find the issuer name in the `issuer` label of the alert.
2. Read the logs of a `serve` pod: `kubectl -n <ns> logs deploy/<fullname> | grep '"jwks '`. Find `jwks fetch failed` for that issuer. The `error` field gives the cause.
3. If the error contains `context deadline exceeded` or a connection error, the pod cannot get to the IdP. Examine the network policy, the egress proxy (`HTTPS_PROXY`, `NO_PROXY`), and DNS. Go to step 6.
4. If the error contains `issuer mismatch`, go to A5. If the log has `jwks keys empty` for the issuer, the IdP publishes a key set with zero keys, and the server trusts no key of that issuer. Contact the owner of the IdP. When the IdP publishes keys again, requests succeed again within about 30 s.
5. If the error contains `received HTTP` or `request returned status`, the IdP answered with an error. Contact the owner of the IdP.
6. From a pod in the same namespace and network policy, get `<issuerURL>/.well-known/openid-configuration`, then the `jwks_uri` of that document.
7. If the alert is `AuthJWKSFetchPanic`, find `jwks fetch panicked`. Record the `panic` and `stack` fields, and open a bug report. The server stays up, and it tries again after 30 s.
8. While the IdP has a problem, the server uses the last keys for up to 4 × `AUTH_JWKS_TTL`. Until the first fetch fails, a request can wait up to 2 s for it. After the first failure, requests use the old keys at once, and each request after a cooldown of 30 s starts a new fetch. After the stale limit, `jwks keys expired` appears, and each request of that issuer gets 503.

**Recovery verification.** `jwks keys updated` appears for the issuer. `opentams_auth_jwks_last_success_timestamp_seconds` increases on each pod. The rate of `outcome="keys_unavailable"` for the issuer goes to 0.

## A2. Many `unknown_kid` failures

**Symptoms.** `opentams_auth_requests_total{outcome="unknown_kid"}` increases for one issuer. Clients get 401 `unauthorized` `token is not valid`. There is no alert for this case, because a client can choose any `kid`.

**Dashboard view.** `sum by (issuer) (rate(opentams_auth_requests_total{outcome="unknown_kid"}[5m]))` next to `outcome="ok"` for the same issuer.

**Investigation steps.**
1. If `ok` also decreases for that issuer, the IdP probably rotated its keys. The server fetches the keys again on an unknown `kid`, at most once each 30 s for each issuer. Find `jwks keys updated` for the issuer: the `kids` field gives the keys that the server has.
2. Decode the header of a failing token (the first part, base64url) and compare its `kid` with the `kids` of step 1.
3. If the `kid` is not in the JWKS of the IdP (step 6 of A1), the client uses a token from a different IdP or an old signing key. Contact the client.
4. If `ok` does not decrease, and the failures come from few clients, a client sends tokens that are not valid. Find the clients from the access log: `auth_failure = unknown_kid`, with `request_id` and the source address.

**Recovery verification.** The rate of `outcome="unknown_kid"` goes back to its usual level.

## A3. Requests get 403 after a configuration change

**Symptoms.** Clients get 403 `forbidden` with the detail `subject "<sub>" is not permitted for issuer "<issuerURL>"`. `opentams_auth_requests_total{outcome="not_allowed"}` increases.

**Dashboard view.** `sum by (issuer) (rate(opentams_auth_requests_total{outcome="not_allowed"}[5m]))`.

**Investigation steps.**
1. From the access log, find the lines with `auth_failure = not_allowed`. The fields `auth_subject` and `auth_issuer` give the subject and the issuer name.
2. Find the entry with that `name` in `auth.internal.issuers` of the Helm values. Make sure that `allowedSubjects` contains the subject exactly. The comparison is case-sensitive and has no wildcards.
3. A subject on the list of one issuer is not permitted for another issuer. If the client moved to a different cluster, add the subject to the entry of the new issuer.
4. Make sure that the pods use the current list: the pod annotation `checksum/auth` changes with the list, and Helm restarts the pods. Compare the `issuers` of the startup log line `internal issuers loaded` with the values.

**Recovery verification.** A request from the client succeeds. The access log has `auth_subject` and `auth_issuer` and no `auth_failure` for it.

## A4. `serve` does not start because of the authentication configuration

**Symptoms.** The `serve` pods restart. The log has `configuration invalid` or `failed to initialize auth provider`.

**Dashboard view.** `kube_pod_container_status_restarts_total` for the `serve` pods.

**Investigation steps.**
1. Read the log of the last start: `kubectl -n <ns> logs deploy/<fullname> --previous`.
2. An error that starts with `AUTH_ISSUERS_FILE: open` means that the file is not mounted. Make sure that the ConfigMap `<fullname>-auth` exists and that `auth.internal.issuers` is not empty.
3. An error that starts with `AUTH_ISSUERS_FILE: ` and contains `line` is a YAML error. The line is in the rendered ConfigMap: `kubectl -n <ns> get configmap <fullname>-auth -o yaml`.
4. An error of the form `AUTH_ISSUERS_FILE: internal[<i>] (<name>): <key>: …` names the entry and the key. Correct the values and upgrade the release.
5. An error `AUTH_JWKS_TTL: must be between 30s and 1h` names the value. Set a value in that range.
6. An error `jwtauth: duplicate issuer name "external"` means that an internal entry has the name `external`. Rename it.
7. The chart refuses most bad lists at `helm upgrade` (BR-MIA-84). Two cases pass the chart and stop the server: an `issuerURL` that Go changes when it parses it (for example, a space in the path), and an `extraEnv` entry that sets `AUTH_EXTERNAL_ISSUER_URL` or `AUTH_EXTERNAL_AUDIENCE`. Examine the values for these two cases.

**Recovery verification.** The pods are ready. The log has `internal issuers loaded` with the expected `count`.

## A5. Discovery issuer mismatch

**Symptoms.** Requests of one issuer get 503 (A1). `jwks fetch failed` has an `error` that contains `issuer mismatch: metadata issuer "<a>" does not match token issuer "<b>"`.

**Dashboard view.** As A1.

**Investigation steps.**
1. The `issuer` of the discovery document must be equal to `issuerURL`, character for character. A trailing `/` is a difference.
2. Get the discovery document from the pod network (A1, step 6). Read its `issuer`.
3. Decode the payload of a client token and read its `iss`: `cut -d. -f2 <<<"$TOKEN" | base64 -d 2>/dev/null | jq -r .iss`. Add `=` padding if `base64` reports an error.
4. Set `issuerURL` in the values to the value of both. If the discovery `issuer` and the token `iss` differ, the IdP is not configured correctly. Contact the owner of the IdP.

**Recovery verification.** As A1.

## A6. A client reports a 401

**Symptoms.** A client reports 401 on a call. This runbook is the authentication part of the REQ-OBS-08 runbook 4, "User-reported failure triage".

**Dashboard view.** `sum by (issuer, outcome) (rate(opentams_auth_requests_total{outcome!="ok"}[5m]))`.

**Investigation steps.**
1. Get the `request_id` from the error response of the client. Find the access-log line with that `request_id`.
2. Read `auth_failure`, and continue with the row of this table:

| `auth_failure` | Type in the response | Meaning | Owner |
|---|---|---|---|
| `missing_token` | `unauthorized` | No `Authorization: Bearer` header | Client code |
| `malformed` | `unauthorized` | The token is not a JWT, or a registered claim (`exp`, `aud`, and more) has a wrong type | Client code |
| `unknown_issuer` | `unauthorized` | No configured issuer has the `iss` of the token, or the token has no `iss` | The client token, or the configuration: compare `iss` (A5, step 3) with the values |
| `invalid` | `unauthorized` | Signature, audience, `alg`, or `nbf` is not correct | The client token |
| `expired` | `token-expired` | The token expired | The client: get a new token |
| `unknown_kid` | `unauthorized` | The `kid` is not in the keys of the issuer | The IdP or the client (A2) |

3. The log does not contain the token or its claims for these failures. If you need the claims, get the token from the client and decode it yourself.

**Recovery verification.** The client call succeeds. The access log has `auth_subject` and `auth_issuer` for its `request_id`.
