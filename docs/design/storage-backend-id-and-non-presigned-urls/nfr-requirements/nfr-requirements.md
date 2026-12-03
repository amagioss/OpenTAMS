---
unit: storage backend ID and non-presigned URLs
stage: NFR Requirements
status: Draft
---

# Requirements — storage backend ID and non-presigned URLs (FURPS)

This document uses the FURPS structure: Functionality, Usability, Reliability, Performance, and Serviceability. Each requirement has an identifier. Section 8 gives the acceptance criteria. The test plan ([`../functional-design/test-plan.md`](../functional-design/test-plan.md)) has one or more tests for each criterion.

A decision note has this form: *Decision. Rationale. Rejected.*

## 1. Problem statement and scope

Clients that use a storage SDK (for example the AWS S3 SDK with IAM credentials) want to read and write media without presigned URLs. The SDK gives features that one presigned URL cannot give: multipart upload, parallel transfers, and built-in retries.

Before this change:

- `POST /flows/{flowId}/storage` always returned a presigned `put_url` (`internal/service/storage/storage.go:133`). The server ignored the `storage_id` in the request body (`internal/httpx/handlers/storage.go:38-41`).
- Controlled `get_urls` had an `s3://<bucket>/<key>` entry and a presigned HTTPS entry (`internal/httpx/handlers/segments.go:701-722`). An `s3://` URI is not an HTTP URL.
- Controlled `get_urls` had no `storage_id`. `BackendInfo.StorageID` was never set (`internal/objectstore/objectstore.go:155-158`).
- `GET /service/storage-backends` returned an `id` derived from provider, region, and bucket (`internal/httpx/handlers/root.go:42`). This `id` did not match the `storage_id` on the rows (`"default"` from `OPENTAMS_OBJECT_STORE_ID`). The response had no `default_storage`, `label`, or `tags`.
- The handler parsed `verbose_storage`, `accept_get_urls`, and `accept_storage_ids`, but did not apply them.

Upstream bbc/tams PR #222 added the `presigned` flag for `put_url`s. ADR-0055 added `tags` to Storage Backends. This change takes both into the vendored TAMS 8.0 schemas now. The discussion in bbc/tams issue #257 is still open. OpenTAMS-specific details use implementation-specific tags (AppNote0003). A different upstream outcome changes only those tags.

This change adds:

1. One effective storage ID everywhere: rows, `get_urls`, `/service/storage-backends`, and the GC.
2. A backend registry. All callers find the backend through it. A later multi-backend change fills the registry in a different way, and the callers stay the same.
3. The `presigned` flag on `POST /flows/{flowId}/storage`, and unsigned URLs.
4. The `get_urls` query parameters that upstream defines.

The out-of-scope list is in section 9.

## 2. Personas

| Persona | Need |
|---|---|
| SDK client developer | Uploads and downloads with a storage SDK and IAM credentials. Needs the bucket, the endpoint, the region, and the key rule, with no URL parsing. |
| HTTP client developer | Uploads and downloads with presigned URLs only (for example `tools/opentamsplay`). Needs no change and a usable first `get_urls` entry. |
| Operator (DevOps) | Configures the object store, upgrades, and changes the endpoint or the bucket later. Needs clear startup errors, one procedure, and an ID that `serve` and `gc` agree on. |
| Support engineer | Answers "my upload failed" and "GC does not delete". Needs log fields and a way to see the effective ID. |
| Security reviewer | Needs no secrets in logs or responses, and a clear list of what an unsigned write gives up. |

## 3. Functionality

The functional rules are in [`../functional-design/business-rules.md`](../functional-design/business-rules.md). This section gives the summary and the main decisions.

| Area | Rules |
|---|---|
| Storage backend identity and registry | BR-SB-01 to BR-SB-09 |
| `/service/storage-backends` | BR-SB-10 to BR-SB-12 |
| Allocation (`storage_id`, `presigned`) | BR-SB-20 to BR-SB-25 |
| URL construction | BR-SB-30 to BR-SB-34 |
| `get_urls` projection | BR-SB-40 to BR-SB-48 |
| Upgrade and identity changes | BR-SB-50 to BR-SB-53 |
| `tamsctl` and tools | BR-SB-60 to BR-SB-63 |
| Errors | BR-SB-70 to BR-SB-72 |

*Decision: derive the ID from the normalised endpoint and the bucket. `OPENTAMS_OBJECT_STORE_ID` can override it. Rationale: the ID tells a Client where the bytes are. The endpoint and the bucket give that place, so a change of either one gives a new ID. Upstream ADR-0032 selects UUID identifiers (option 2c) and backends that the deployment configures (option 6a). It does not define how to make the UUID. Region, provider, and product are metadata, and a correction to them must not change the ID. Rejected: a mandatory ID (more configuration for every operator). Rejected: the old provider, region, and bucket input.*

*Decision: controlled `get_urls` carry the effective ID of the default backend. The read path does not read `objects.storage_id`. Rationale: when the operator follows the upgrade procedure, the result is the same as a read of the row. It costs no query, and a missed step of the upgrade procedure affects only the GC, not reads. That is true for the upgrade, where the bytes stay in the same bucket. After a move to a new, empty bucket, old controlled segments are not readable until the operator copies their bytes (BR-SB-52). Rejected: a join onto `objects` for each segment. It adds a join on the busiest read, and a missed upgrade step removes all controlled `get_urls`. The multi-backend change adds the join, where it is necessary.*

*Decision: implement `verbose_storage`, `accept_get_urls`, and `accept_storage_ids` in this change. Rationale: they are in the projection function that this change rewrites, and the documentation already says that they are implemented. Rejected: `verbose_storage` only (the documented conformance decreases). Rejected: none (non-verbose output breaks the upstream rule).*

*Decision: build the unsigned URL with the SDK endpoint resolver and the SDK key escaping, with no signing. Rationale: `presigned=false` must not sign (BR-SB-42), and the SDK selects the addressing form. Rejected: presign the URL and remove the query string. It signs when `presigned=false`.*

*Decision: do not mandate path-style addressing. Rationale: path-style sends all requests for a bucket to one host name, and the SDK default for AWS is virtual-hosted. The tags give each SDK Client the bucket and the endpoint, so no Client parses URLs. Rejected: path-style for all stores. Note: the open upstream discussion (bbc/tams#257) proposes a SHOULD for parsable URL forms. A SHOULD permits this exception. ADR-0042 records the reason.*

*Decision: the controlled presigned entry is first, and the unsigned entry is second. Rationale: a simple HTTP Client often takes `get_urls[0]`. With an unsigned first entry, that Client gets 403. Rejected: unsigned first.*

*Decision: an entry that a Client registered (BYOS) always has `controlled: false`, also when `verbose_storage` is false. Rationale: upstream non-verbose output has only `url`, `presigned`, and `label`, and an absent `controlled` means `true`. Together these rules make a BYOS URL look controlled. Rejected: the literal upstream text. `docs/conformance.md` records the divergence.*

*Decision: an empty `accept_storage_ids` gives 400. Rationale: the schema `uuid-list.json` is the contract, and its pattern needs one UUID or more. The upstream prose says that an empty value means "no filter". The prose can be wrong. The schema cannot. Rejected: a change to the vendored schema.*

*Decision: the override must match the TAMS UUID format (`uuid.json`): lowercase hexadecimal, version 1 to 5. Rationale: the request validator applies the same pattern. An override in a different form makes every request that sends the ID back fail with 400. Rejected: any UUID that `uuid.Parse` accepts.*

## 4. Usability

- **NFR-SB-U1**: An unknown `storage_id` on `POST /flows/{flowId}/storage` gives 400 with the problem type `unknown-storage-id`. The detail names the ID and the endpoint that lists the backends (BR-SB-70).
- **NFR-SB-U2**: The log line `storage allocated` has the fields `count`, `storage_id`, and `presigned` (BR-SB-25). Support can see that a Client selected the unsigned mode.
- **NFR-SB-U3**: A configuration error names the variable and the rule. The endpoint error never shows the value, because the value can hold user information (BR-SB-71).
- **NFR-SB-U4**: `serve` and `gc` each write one INFO line at startup with `storage_id`, `id_source`, and `label` (BR-SB-07). Support compares the two processes.
- **NFR-SB-U5**: `tamsctl` sends `presigned`, `accept_get_urls`, and `accept_storage_ids` only when the user gives the flag, also with the value `false` or an empty value. `tamsctl service storage-backends` shows the backends. The help text of each new flag says what it does (BR-SB-60 to BR-SB-62).
- **NFR-SB-U6**: The object-store access contract (interface specification, section 2) lists the errors that come from the store and not from OpenTAMS. OpenTAMS has no log of these errors.
- **NFR-SB-U7**: The contract states the TAMS rule that media is immutable after it is written. It does not require or recommend `If-None-Match`.

*Decision: the contract states only the TAMS immutability rule. Rationale: the mechanism (`If-None-Match: *` with a bucket policy) depends on the store and on the policy, and TAMS defines no mechanism. A bucket policy that requires the header for all principals also blocks the presigned uploads of the server. Rejected: a recommendation of `If-None-Match` (an OpenTAMS convention reads as contract). Rejected: a mandate. It stays a possible later change.*

## 5. Reliability

- **NFR-SB-R1**: A configuration that is not valid stops `serve`, `gc`, and each `migrate` subcommand at startup with exit code 1 (BR-SB-02, BR-SB-03). Each command validates the full configuration (each one calls `config.Load`). In Helm, the migrate Job is a `pre-install,pre-upgrade` hook (`deployments/helm/opentams/templates/migrate-job.yaml:10`) and gets the same environment as the other pods. Thus with `migration.enabled: true` (the default), `helm upgrade` stops at the hook, before a pod changes. With `migration.enabled: false`, `/readyz` of the first new pod never becomes ready, so the rolling update stops there.
- **NFR-SB-R2**: The base URL of the backend is resolved one time at startup. A resolution error stops the process (BR-SB-30). No request can fail because of endpoint resolution.
- **NFR-SB-R3**: If the operator does not rewrite the rows at upgrade, reads continue to work. The GC skips the rows with the old ID. The gauge `opentams_gc_backlog{state="unknown_storage"}` counts them only after they are released or expired (BR-SB-51).
- **NFR-SB-R4**: Endpoint normalisation removes the default port. Two strings for one store (for example `https://minio` and `https://minio:443`) give one ID (BR-SB-04).
- **NFR-SB-R5**: Unsigned URLs and `presigned=false` do not depend on the signing credentials. If the credentials are not available, only presigned entries and presigned `put_url`s fail.
- **NFR-SB-R6**: The contract tells a Client that gets `object-not-allocated` or `object-deleting` to allocate a new `object_id`, upload again, and register. The Client never registers the old ID again without a new upload.
- **NFR-SB-R7**: A re-request never changes the `storage_id` of an allocation. A re-request for an allocation of a different backend gets 400 `object-wrong-storage`, and the row does not change (BR-SB-24).

*Decision: the lifecycle rule for incomplete multipart uploads is in the operator documentation only. Rationale: it is a bucket setting of the operator. GC cannot see incomplete uploads. Rejected: a change to the reference Terraform in this change.*

*Decision: accept orphan objects from late unsigned writes. Rationale: a Client can write after sweep 2 deleted its allocation, because an unsigned URL has no expiry. Such bytes cost storage and cause no data loss. Rejected: cleanup by bucket inventory in this change (deferred).*

## 6. Performance

- **NFR-SB-P1**: The segment read keeps one query with no join. `SCN-HTTP-PERF-01` (GET p99 ≤ 50 ms for a 100-segment page) must still pass.
- **NFR-SB-P2**: An unsigned URL costs one string join and one key escape. It makes no signature and no network call. Measured on an Apple M1 Pro: 0.23 µs and 4 allocations for each URL. A presigned GET URL costs 24.7 µs and 341 allocations.
- **NFR-SB-P3**: The handler decides one time for each request which controlled entries survive the filters. It signs only if the presigned entry survives (BR-SB-41, BR-SB-42).
- **NFR-SB-P4**: The `/service/storage-backends` body, the label, the tags, and the base URL are built one time at startup (BR-SB-12).
- **NFR-SB-P5**: A new performance test, `SCN-HTTP-PERF-05`, measures a 1000-segment page with a real presign client in two cases: no filter, and `presigned=false`. The budgets come from a baseline (section 6, decision note). The baseline is local: 8 runs on an Apple M1 Pro. The highest p99 is 50.3 ms with no filter and 8.1 ms with `presigned=false`. The budgets are 100 ms and 16 ms. The `presigned=false` budget has small headroom in absolute terms, so a slower machine can fail it. Use `OPENTAMS_PERF_HTTP_GET_1000_UNSIGNED_P99_MS` to raise it there. Override them with `OPENTAMS_PERF_HTTP_GET_1000_P99_MS` and `OPENTAMS_PERF_HTTP_GET_1000_UNSIGNED_P99_MS`. Measure again on the CI runner class and update the budgets.

*Decision: set the budgets of `SCN-HTTP-PERF-05` from a baseline. The baseline is local (Apple M1 Pro) until someone measures p99 again on the CI runner class. Each budget is two times the measured value. The test header and this document record the values. Rationale: real numbers, not estimates. Rejected: fixed budgets in this document.*

*Decision: a unit test counts the presign calls for each filter case. Rationale: a count is deterministic. A time is not. The count guards NFR-SB-P3.*

## 7. Serviceability

- **NFR-SB-S1**: `OPENTAMS_OBJECT_STORE_ID` has no default. When it is not set, the ID is derived. The process reads both variables only at startup.
- **NFR-SB-S2**: No new metric. The existing gauge `opentams_gc_backlog{state="unknown_storage"}` and the documented alert `GCUnknownStorage` show an ID mismatch for released and expired rows.
- **NFR-SB-S3**: Runbook R5 in `docs/runbooks/gc.md` compares the stored IDs with the effective ID from the startup line or from `tamsctl service storage-backends`.
- **NFR-SB-S4**: A new runbook R8 in `docs/runbooks/gc.md` gives the procedure to change the storage identity. It names each change that gives a new ID. It gives the decision "did the bytes move?", the order of the steps, the forward and reverse SQL, and the checks after the change.
- **NFR-SB-S5**: `docs/configuration.md` tells the operator that a change of `OBJECT_STORE_ENDPOINT`, `OBJECT_STORE_BUCKET`, or `OPENTAMS_OBJECT_STORE_ID` changes the storage ID, and links to R8. It gives the lifecycle rule for incomplete multipart uploads.
- **NFR-SB-S6**: The release notes contain the upgrade procedure (BR-SB-50), the override format rule (BR-SB-02), and the list of breaking changes (BR-SB-53).
- **NFR-SB-S7**: If the S3 client gets its endpoint from the AWS SDK settings and not from `OBJECT_STORE_ENDPOINT`, `serve` and `gc` log one WARN at startup. The line does not contain the endpoint (BR-SB-09).

*Decision: R8 is a procedure in `docs/runbooks/gc.md`, not a new file. Rationale: the risk of an identity change is a GC risk (the GC matches rows by ID), and the alert `GCUnknownStorage` already leads to that file. The file already has procedures (R6, R7). Rejected: a new runbook file (useful later, when more backend procedures exist). Rejected: only a step in R5 (a planned change is not an alert response).*

*Decision: no new metric. Rationale: the existing gauge covers the GC risk, and logs cover the allocation mode. Rejected: a counter of allocations by mode.*

## 8. Acceptance criteria

| ID | Criterion | Tests |
|---|---|---|
| AC-SB-01 | With no `OPENTAMS_OBJECT_STORE_ID`, the effective ID is `UUIDv5(6ba7b810-9dad-11d1-80b4-00c04fd430c8, E + "/" + B)`. Equivalent endpoint strings give the same ID. A change of the bucket or the endpoint gives a different ID. | TC-SB-001 to TC-SB-004 |
| AC-SB-02 | An `OPENTAMS_OBJECT_STORE_ID` that does not match `uuid.json` stops the process at startup. A valid value is the effective ID. | TC-SB-005, TC-SB-006 |
| AC-SB-03 | An `OBJECT_STORE_ENDPOINT` with a path, a query, a fragment, user information, no host, or a scheme other than `http` or `https` stops the process. The error text does not contain the value. | TC-SB-010 to TC-SB-016 |
| AC-SB-04 | `GET /service/storage-backends` returns one item with `id` equal to the effective ID, `default_storage: true`, the label, and the tags of BR-SB-10. A backend that is not the default has no `default_storage` field. | TC-SB-040, TC-SB-041, TC-SB-042 |
| AC-SB-05 | `POST /flows/{flowId}/storage` with no `storage_id` writes allocation rows with the effective ID. With the effective ID, it succeeds. With a different valid UUID, it returns 400 `unknown-storage-id` and writes no row. | TC-SB-050 to TC-SB-052 |
| AC-SB-06 | `POST /flows/{flowId}/storage` with no `presigned` or `presigned: true` returns signed `put_url`s with `presigned: true`. With `presigned: false`, it returns URLs with no query string and no `presigned` field, and makes no signature. | TC-SB-053 to TC-SB-055 |
| AC-SB-07 | For AWS S3, a bucket with dots, GCS, and MinIO, and for keys with a space, `/`, `+`, `?`, and non-ASCII characters, the unsigned URL equals the presigned URL without its query string. | TC-SB-030 |
| AC-SB-08 | Controlled `get_urls` have no `s3://` entry. With no filter, the presigned entry is first and the unsigned entry is second. | TC-SB-060 |
| AC-SB-09 | Each row of the filter table in BR-SB-41 gives the entries and the number of presign calls that the table gives. | TC-SB-061 to TC-SB-070 |
| AC-SB-10 | With `verbose_storage=true`, controlled entries have `storage_id`, `provider`, `region`, `store_type`, `store_product`, and `tags`. With `verbose_storage` false, they have only `url`, `label`, and `presigned`. BYOS entries always have `controlled: false`. | TC-SB-071 to TC-SB-073 |
| AC-SB-11 | An empty `accept_storage_ids` returns 400. An uppercase UUID or a version 7 UUID in `accept_storage_ids` returns 400. | TC-SB-074 |
| AC-SB-12 | With MinIO, an SDK `PUT` with the bucket from `_opentams_store_name` and the key `object_id` stores an object that a registered segment then serves through its unsigned and presigned entries. | TC-SB-090 |
| AC-SB-13 | `serve` and `gc` log the same `storage_id` for the same configuration, and the GC sweeps rows with that ID. | TC-SB-080, TC-SB-081 |
| AC-SB-14 | `tamsctl` sends `presigned=false`, an empty `accept_get_urls`, `storage_id`, and `presigned` in the body when the user gives the flags. `tamsctl service storage-backends` calls `GET /service/storage-backends`. Each new flag and command has the help text of the interface spec, section 4. | TC-SB-100 to TC-SB-105 |
| AC-SB-15 | `make api-check` passes after the schema backport and the regeneration. | TC-SB-120 |
| AC-SB-16 | A re-request of an `object_ids` entry whose allocation row has a different `storage_id` returns 400 `object-wrong-storage` and does not change the row. An absent `storage_id` means the default backend. A different flow returns `object-wrong-flow` first. A re-request with a different `presigned` value succeeds and uses the new value. | TC-SB-058, TC-SB-059, TC-SB-076, TC-SB-085, TC-SB-086, TC-SB-093, TC-SB-094 |
| AC-SB-17 | With an empty `OBJECT_STORE_ENDPOINT` and an SDK endpoint setting, startup logs one WARN without the value, and the ID is the ID for no endpoint. With `OBJECT_STORE_ENDPOINT` set, there is no WARN. | TC-SB-083, TC-SB-084 |

## 9. Deferred items and open questions

These items are not in this change.

| Item | Why deferred | Where it continues |
|---|---|---|
| More than one storage backend | No current need. The registry and the callers are ready. The read path then needs `objects.storage_id` for each segment. | A later design |
| A database table for storage backends | Decided when multiple backends are built. | A later design |
| ADR-0055 tag filters (`tag.*` and `tag_exists.*` on `/service/storage-backends`, `storage_backend_tag.*` and `storage_backend_tag_exists.*` on segments) | The tags in this change are informational. No Client needs a filter. | `docs/conformance.md` |
| A mandate for `If-None-Match: *` | It depends on the store, and a policy for all principals blocks presigned uploads. | NFR-SB-U7 |
| Orphan cleanup by bucket inventory | Orphans cost storage and cause no data loss. | NFR-SB-R6 decision note |
| A key prefix (`_opentams_key_prefix`) | No current need. The rule for later: key = prefix + `object_id`, and an absent tag means an empty prefix. | ADR-0042 |
| A public endpoint separate from `OBJECT_STORE_ENDPOINT` | The URL uses the same endpoint as today. | — |
| Server-minted credentials (STS) | Per-key scope for SDK Clients. | — |
| Versioned buckets: GC deletes add a delete marker, and old versions keep their bytes (`deployments/terraform/aws/main.tf:57-62`, `internal/objectstore/objectstore.go:296`) | It is a GC problem, not a problem of this change. | A separate issue |
| Upstream issues (optional): `controlled` and `verbose_storage`, empty `accept_storage_ids` prose and schema, `uuid.json` and UUID versions 6 to 8 | Each is one point for bbc/tams. | — |
