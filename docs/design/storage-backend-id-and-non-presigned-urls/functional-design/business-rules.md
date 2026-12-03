---
unit: storage backend ID and non-presigned URLs
stage: Functional Design
status: Draft
---

# Business Rules — storage backend ID and non-presigned URLs

Each rule has an identifier `BR-SB-nn`. The tests in [`test-plan.md`](test-plan.md) name the rules that they test. The Go names in these rules are defined in [`business-logic-model.md`](business-logic-model.md).

Terms:

- **Effective ID**: the storage ID that a process uses after startup (BR-SB-01).
- **Controlled entry**: a `get_urls` entry that the server makes for an object that it allocated. A segment with no stored `get_urls` is controlled (shape rule, ADR-0026).
- **BYOS entry**: a `get_urls` entry that a Client registered with the segment.
- **Unsigned URL**: the URL of an object with no signature query string.

## Storage backend identity and registry

### BR-SB-01: The effective ID

At startup, `serve` and `gc` compute the effective ID with the same function, `storagebackend.EffectiveID`.

| `OPENTAMS_OBJECT_STORE_ID` | Effective ID | `id_source` |
|---|---|---|
| Set (not empty) | The value of the variable | `OPENTAMS_OBJECT_STORE_ID` |
| Not set, or empty | `uuid.NewSHA1(ns, []byte(E + "/" + B)).String()` | `derived` |

- `ns` is `6ba7b810-9dad-11d1-80b4-00c04fd430c8`.
- `E` is the normalised endpoint (BR-SB-04). `E` is the empty string when `OBJECT_STORE_ENDPOINT` is not set.
- `E` comes only from `OBJECT_STORE_ENDPOINT`. The endpoint settings of the AWS SDK are not an input (BR-SB-09).
- `B` is `OBJECT_STORE_BUCKET`, as given.
- The result is lowercase.

Example: `E = "http://minio:9000"` and `B = "media-prod"` give the input `http://minio:9000/media-prod`. `E = ""` and `B = "media-prod"` give the input `/media-prod`.

### BR-SB-02: The format of the override

If `OPENTAMS_OBJECT_STORE_ID` is set, its value must match this pattern. It is the pattern of `api/schemas/uuid.json`:

```
^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$
```

If the value does not match, `config.Load` returns an error, and the process stops with exit code 1. Rationale: the request validator applies the same pattern to `storage_id` and to `accept_storage_ids`. A value in a different form (uppercase, or UUID version 6 to 8) makes each request that sends the ID back fail with 400.

### BR-SB-03: The format of the endpoint

If `OBJECT_STORE_ENDPOINT` is set, `config.Load` parses it with `net/url.Parse`. The value is valid only if all of these conditions are true:

- The scheme is `http` or `https`, in any letter case.
- The host is not empty.
- The URL has no user information.
- The path is empty or `/`.
- The URL has no query. `RawQuery` is empty and `ForceQuery` is false.
- The URL has no fragment.
- The URL is not opaque.

If one condition is false, `config.Load` returns an error, and the process stops with exit code 1. The error does not contain the value (BR-SB-71).

### BR-SB-04: The normalised endpoint

`config.Load` replaces `ObjectStoreEndpoint` with its normalised form. All users of the value get the normalised form: the ID (BR-SB-01), the S3 client (`BaseEndpoint`), and the tag `_opentams_endpoint_url` (BR-SB-10).

| Step | Rule |
|---|---|
| 1 | Write the scheme in lowercase. |
| 2 | Write the host in lowercase. Keep the brackets of an IPv6 address. |
| 3 | Remove the port if it is the default port of the scheme: `80` for `http`, `443` for `https`. Keep each other port. |
| 4 | Remove the path `/`. |
| 5 | The result is `<scheme>://<host>` or `<scheme>://<host>:<port>`. |

| Input | Normalised |
|---|---|
| `http://minio:9000` | `http://minio:9000` |
| `http://minio:9000/` | `http://minio:9000` |
| `HTTPS://Storage.GoogleAPIs.com` | `https://storage.googleapis.com` |
| `https://minio:443` | `https://minio` |
| `http://minio:80/` | `http://minio` |
| `http://[::1]:9000` | `http://[::1]:9000` |

Two different host names for one store (for example `minio` and `minio.media.svc.cluster.local`) give two IDs. Normalisation cannot make them equal. The operator gives `serve` and `gc` the same value (BR-SB-52).

### BR-SB-05: Metadata is not an ID input

`STORAGE_BACKEND_PROVIDER`, `OBJECT_STORE_REGION`, and `STORAGE_BACKEND_PRODUCT` are not inputs to the effective ID. A correction to them does not change the ID.

### BR-SB-06: The registry

A `storagebackend.Registry` holds the backends by ID and the ID of the default backend. In this change it holds one backend, and that backend is the default.

- `serve` and `gc` build the registry at startup with `storagebackend.FromConfig`.
- These callers get the backend from the registry: storage allocation (BR-SB-20), the `get_urls` projection (BR-SB-40), `/service/storage-backends` (BR-SB-10), the GC wiring, and the segment service wiring.
- No caller reads `cfg.ObjectStoreID` except `storagebackend.FromConfig`.

### BR-SB-07: The startup log line

After `serve` or `gc` builds the registry, it writes one log line at level INFO for each backend:

| Field | Value |
|---|---|
| message | `storage backend` |
| `storage_id` | The effective ID |
| `id_source` | `derived` or `OPENTAMS_OBJECT_STORE_ID` |
| `label` | The label (BR-SB-11) |
| `default` | `true` for the default backend |

### BR-SB-08: The ID changes only with its inputs

The effective ID changes only when `OPENTAMS_OBJECT_STORE_ID`, the normalised endpoint, or `OBJECT_STORE_BUCKET` changes. A restart with the same values gives the same ID.

### BR-SB-09: The endpoint settings of the AWS SDK

The AWS SDK can take an endpoint from `AWS_ENDPOINT_URL`, from `AWS_ENDPOINT_URL_S3`, or from `endpoint_url` (also in a `services` section) in the AWS config file. If `OBJECT_STORE_ENDPOINT` is empty, the S3 client uses that endpoint (`internal/objectstore/objectstore.go:136-142`, and `resolveBaseEndpoint` in the SDK). If `OBJECT_STORE_ENDPOINT` is set, it replaces the SDK settings.

- The effective ID (BR-SB-01) and the tag `_opentams_endpoint_url` (BR-SB-10) ignore the SDK settings.
- The URLs use the endpoint of the S3 client. Thus presigned and unsigned URLs go to the endpoint from the SDK settings.
- An endpoint from the SDK settings gets no validation (BR-SB-03), no normalisation (BR-SB-04), and no forced path-style.
- `OBJECT_STORE_ENDPOINT` is the only supported way to use a store that is not AWS S3. The SDK settings are for a different endpoint of the same AWS bucket, for example a VPC interface endpoint. The derived ID is correct for that use, because the bucket is the same.
- The SDK settings alone do not stop startup. A combination that the endpoint resolver rejects stops startup as BR-SB-30 says. An example is `AWS_ENDPOINT_URL` with `AWS_USE_FIPS_ENDPOINT=true`.

If `OBJECT_STORE_ENDPOINT` is empty and `client.Options().BaseEndpoint` is not nil after the S3 client is built, `serve` and `gc` write one WARN line at startup. This condition covers all SDK sources, the AWS config file included. When `OBJECT_STORE_ENDPOINT` is set, there is no WARN.

| Field | Value |
|---|---|
| message | `object store endpoint set by AWS SDK settings: storage_id and tags assume AWS S3. Set OBJECT_STORE_ENDPOINT if the store is not AWS S3` |
| `check` | `AWS_ENDPOINT_URL, AWS_ENDPOINT_URL_S3, endpoint_url in the AWS config file` |

The line never contains the endpoint value (same reason as BR-SB-71).

*Decision: a WARN, and startup continues. Rationale: a VPC endpoint for the same AWS bucket is a correct use, and a startup error breaks it. IRSA sets no endpoint setting. Rejected: a startup error. Rejected: derive `E` from `client.Options().BaseEndpoint`. That gives two endpoint sources, and the ID then depends on the path to the bucket, not on the bucket.*

## `/service/storage-backends`

### BR-SB-10: The response body

`GET /service/storage-backends` returns one item for each backend of the registry, sorted by `id`. In this change the list has one item.

| Field | Value |
|---|---|
| `id` | The effective ID |
| `default_storage` | `true` for the default backend. Not present for each other backend ("If this parameter is not set, assume `false`", upstream example `api/examples/storage-backends-get-200.json`). In this change the one backend is the default. |
| `label` | The label (BR-SB-11) |
| `provider` | `STORAGE_BACKEND_PROVIDER` |
| `region` | `OBJECT_STORE_REGION` |
| `store_product` | `STORAGE_BACKEND_PRODUCT` |
| `store_type` | `http_object_store` |
| `tags._opentams_store_name` | `OBJECT_STORE_BUCKET` |
| `tags._opentams_endpoint_url` | The normalised endpoint (BR-SB-04). The tag is present only when `OBJECT_STORE_ENDPOINT` is set. |
| `availability_zone` | Not present |

Tag names follow AppNote0003 (`_<service_name>_<tag_name>`). Each tag value is a string.

### BR-SB-11: The label

The label is `<provider>.<region>:<store_product>:opentams`, from the three metadata values. It is the same string in `/service/storage-backends` and on each controlled `get_urls` entry.

### BR-SB-12: Values made one time

`storagebackend.FromConfig` makes the ID, the label, and the tags one time. The handler makes the `/service/storage-backends` body and the shared field values of controlled entries one time, in `handlers.New`. No request computes them again.

## Allocation: `POST /flows/{flowId}/storage`

### BR-SB-20: `storage_id` in the request

The checks run in this sequence. The first check that fails gives the response.

| # | Check | Response |
|---|---|---|
| 1 | The request validator: `storage_id` must match `uuid.json` | 400 (existing validator response) |
| 2 | The handler: exactly one of `limit` and `object_ids` (`internal/httpx/handlers/storage.go:30-36`) | 400 (existing) |
| 3 | The flow exists | 404 (existing) |
| 4 | The flow is not read-only | 403 `read-only` (existing) |
| 5 | The size bound (`validateAllocateSize`) | 400 (existing) |
| 6 | `storage_id` is absent, or the registry has a backend with that ID | 400 `unknown-storage-id` (BR-SB-70) |

When `storage_id` is absent, the server uses the default backend.

### BR-SB-21: `presigned` in the request

| `presigned` in the request | `put_url.url` | `presigned` on each response item |
|---|---|---|
| Absent | Signed PUT URL (`PresignPutURL`) | `true` |
| `true` | Signed PUT URL | `true` |
| `false` | Unsigned URL (`ObjectURL`, BR-SB-30) | Not present |

`put_url.content-type` is present in each case. Its value is the codec of the flow, or `application/octet-stream` (existing rule, `internal/service/storage/storage.go:118-120`).

### BR-SB-22: The allocation row gets the backend ID

`AllocateObjects` writes the ID of the selected backend in `allocations.storage_id`. Registration then copies it to `objects.storage_id` (BR-GC-17). BR-SB-24 adds one row to the decision table of BR-GC-03. No other rule of the GC design changes.

### BR-SB-23: No signature for an unsigned allocation

With `presigned: false`, the storage service makes no signature and no network call.

### BR-SB-24: Re-requests

The requested backend is the backend of the `storage_id` in the request. If the request has no `storage_id`, the requested backend is the default backend.

This rule adds one row to the decision table of BR-GC-03 (`docs/design/internal-gc/functional-design/business-rules.md:33-46`). The new row comes after row 4 (different flow) and before row 5 (same flow, new expiry):

| # | Condition | Result |
|---|---|---|
| 4a | An allocation row for X exists for the same flow, and its `storage_id` is not the ID of the requested backend | Reject the request: 400 `object-wrong-storage` (BR-SB-72) |

- For one ID, the sequence of the checks is: `object-deleting`, then `object-wrong-flow`, then `object-wrong-storage`. Rows 1 to 4 of BR-GC-03 do not change.
- One rejected ID fails the whole request, as for `object-wrong-flow`. The rejected request changes no row. The `expires_at` of the row stays the same.
- A re-request never changes the `storage_id` of an allocation row.
- On success, the requested backend is the backend of the row. Thus the response `storage_id` and the log field `storage_id` (BR-SB-25) name the backend of the row.
- A re-request can use a different `presigned` value. The response uses the value of the new request.

With one backend, a row has a different `storage_id` only in two cases. An old pod wrote it during the upgrade (BR-SB-50), or the operator changed the identity (BR-SB-52). The Client then uses a new `object_id`.

*Decision: keep re-request rule (a) of ADR-0041, and add the storage check. An absent `storage_id` means the default backend (the strict reading). Rationale: an old presigned PUT URL stays valid until it expires. Registration copies `storage_id` from the allocation row to the object row (BR-GC-17, `internal/metastore/segments.go:41-43`). If a re-request changes the row, the object row can name a store that does not hold the bytes. The bytes in the old store then have no row, and no LIST finds them (ADR-0041). Rejected: change `storage_id` on a re-request (the reason above). Rejected: the backend of the row for an absent `storage_id` (the lenient reading). The ID of the row can be absent from the registry, and then the server cannot make a URL for it. Rejected: `object-exists`. It means "registered" (BR-GC-70, REQ-BEH-25a), and a Client can read it as "skip the upload". Rejected: reject each re-request (the strict upstream reading of "must be new and not already in use"). It breaks REQ-BEH-25a and removes the retry path.*

Upstream TAMS does not define re-requests. ADR-0041 rule (a) is the lenient reading, and ADR-0041 says to examine it again before v1.0.0.

### BR-SB-25: The allocation log line

The handler writes the existing INFO line `storage allocated` (`internal/httpx/handlers/storage.go:70`) with these fields: `flow_id` (existing), `count` (existing), `storage_id` (the selected backend), and `presigned` (the mode of the response).

## URL construction

### BR-SB-30: The unsigned URL

The unsigned URL of an object is `base + "/" + httpbinding.EscapePath(objectID, false)`.

- `base` is the URL of the bucket. `objectstore.NewS3Store` resolves it one time with `s3.NewDefaultEndpointResolverV2().ResolveEndpoint`. The inputs come from `(*s3.Client).Options()`: `Region`, `BaseEndpoint`, `UsePathStyle`, and the FIPS and dual-stack states. `base` has no trailing `/`.
- If the resolution returns an error, `NewS3Store` returns an error. The process stops at startup (NFR-SB-R2).

| Store | `OBJECT_STORE_ENDPOINT` | Unsigned URL of `k1` in bucket `media-prod` |
|---|---|---|
| AWS S3 | not set | `https://media-prod.s3.eu-west-1.amazonaws.com/k1` |
| AWS S3, bucket `media.prod` | not set | `https://s3.eu-west-1.amazonaws.com/media.prod/k1` |
| GCS (S3 interoperability) | `https://storage.googleapis.com` | `https://storage.googleapis.com/media-prod/k1` |
| MinIO | `http://minio:9000` | `http://minio:9000/media-prod/k1` |

### BR-SB-31: Agreement with the presigned URL

For the same `object_id`, the unsigned URL equals the presigned URL with its query string removed. TC-SB-030 tests this rule.

### BR-SB-32: No signature, no network

`ObjectURL` makes no signature and no network call. It cannot fail.

### BR-SB-33: The key

The key of a controlled object is its `object_id`, at the root of the bucket, with no prefix. If a later change adds a prefix, it also adds the tag `_opentams_key_prefix`. An absent tag means an empty prefix.

### BR-SB-34: Addressing

The server does not force an addressing style.

- With no endpoint, the SDK default applies: virtual-hosted, and path-style for a bucket name that cannot be a host name (for example a name with dots).
- With an endpoint, the S3 client uses path-style (`UsePathStyle = true`, as today, `internal/objectstore/objectstore.go:136-142`).

## `get_urls` projection: `GET /flows/{flowId}/segments`

### BR-SB-40: The backend of a controlled entry

Each controlled entry uses the default backend of the registry. The read path does not read `objects.storage_id`, and `ListSegments` keeps its query.

### BR-SB-41: The filters for controlled entries

The handler evaluates the filters one time for each request. The inputs come from `domain.ListParams` (`internal/domain/segment_params.go:53-68`).

| Input | Value | Meaning |
|---|---|---|
| `Presigned` | `nil` | Keep presigned and unsigned entries |
| `Presigned` | `true` | Keep presigned entries only |
| `Presigned` | `false` | Keep unsigned entries only |
| `AcceptGetURLs` | `nil` (parameter absent) | No label filter |
| `AcceptGetURLs` | empty, not `nil` (parameter empty) | Keep no entry |
| `AcceptGetURLs` | one label or more | Keep an entry only if its label is in the list |
| `AcceptStorageIDs` | `nil` or empty | No storage ID filter |
| `AcceptStorageIDs` | one ID or more | Keep an entry only if its `storage_id` is in the list |

`conversion.csvSplit` returns an empty, non-nil slice for an empty parameter (`internal/httpx/conversion/segment_params.go:177-180`). The request validator rejects an empty `accept_storage_ids` before the handler (BR-SB-47).

For the default backend `b`:

```
labelOK  = AcceptGetURLs == nil || contains(AcceptGetURLs, b.Label)
idOK     = len(AcceptStorageIDs) == 0 || contains(AcceptStorageIDs, b.ID)
keepPresigned = (Presigned == nil || *Presigned)  && labelOK && idOK
keepUnsigned  = (Presigned == nil || !*Presigned) && labelOK && idOK
```

Examples, with label `aws.eu-west-1:s3:opentams` and effective ID `3f2a…`:

| Query | Controlled entries | Presign calls for each controlled segment |
|---|---|---|
| (none) | presigned, unsigned | 1 |
| `presigned=true` | presigned | 1 |
| `presigned=false` | unsigned | 0 |
| `accept_get_urls=` | none | 0 |
| `accept_get_urls=aws.eu-west-1:s3:opentams` | presigned, unsigned | 1 |
| `accept_get_urls=my-cdn` | none | 0 |
| `accept_storage_ids=3f2a…` | presigned, unsigned | 1 |
| `accept_storage_ids=<other ID>` | none | 0 |
| `accept_storage_ids=3f2a…&presigned=false` | unsigned | 0 |

### BR-SB-42: Sign only what the response keeps

The handler calls `PresignGetURL` only if `keepPresigned` is true. This rule replaces the references `REQ-HTTP-22` and `INV-HTTP-04c` in the code. No document defines those references.

### BR-SB-43: The sequence of controlled entries

When both controlled entries survive, the presigned entry is first and the unsigned entry is second.

### BR-SB-44: The fields of a controlled entry

| Field | `verbose_storage` false or absent | `verbose_storage=true` |
|---|---|---|
| `url` | yes | yes |
| `label` | yes | yes |
| `presigned` | `true` on the presigned entry. Not present on the unsigned entry. | Same |
| `storage_id` | no | yes |
| `provider`, `region`, `store_type`, `store_product` | no | yes |
| `tags` | no | yes (BR-SB-10) |
| `controlled` | no (absent means `true`) | no |
| `availability_zone` | no | no |

### BR-SB-45: BYOS entries

A BYOS entry has `url`, `label` (only if the stored label is not empty), and `controlled: false`. It has `controlled: false` in both modes of `verbose_storage`. `verbose_storage` adds no field.

| Filter | Effect on BYOS entries |
|---|---|
| `presigned=true` | Remove all. A stored entry is not presigned. |
| `presigned=false` or absent | Keep |
| `AcceptGetURLs` `nil` | Keep |
| `AcceptGetURLs` empty | Remove all |
| `AcceptGetURLs` list | Keep an entry only if its label is in the list. An entry with no label is removed. |
| `AcceptStorageIDs` one ID or more | Remove all. A BYOS entry has no `storage_id`. |

### BR-SB-46: No entry left

If no entry survives, the segment has no `get_urls` field (existing rule, `internal/httpx/handlers/segments.go:678-683`).

### BR-SB-47: Values that the validator rejects

The request validator (`internal/server/server.go:166`) rejects these values with 400 before the handler:

- An empty `accept_storage_ids`.
- An `accept_storage_ids` entry in uppercase, or with UUID version 6, 7, or 8.

The handler does not repeat these checks.

### BR-SB-48: A signature error

If `PresignGetURL` returns an error for a segment, the handler removes only the presigned entry of that segment. The unsigned entry stays if `keepUnsigned` is true. If no entry is left, the segment has no `get_urls` (BR-SB-46). The other segments of the page do not change.

The handler writes at most one WARN line for each request, after the page is complete:

| Field | Value |
|---|---|
| message | `URL projection: presign failed` |
| `failed_segments` | The number of segments with a signature error |
| `object_id` | The `object_id` of the first such segment |
| `error` | The error of the first such segment |

*Decision: one WARN line for each request. Rationale: a signature error usually comes from credentials that are not available, and then each segment of the page fails. One line for each segment gives up to 1000 lines for each request. Rejected: one line for each segment (the behaviour before this change). Rejected: all IDs in one line (log pipelines cut long lines). Trade-off: the line names only the first `object_id`. The presign path makes no call to the store. Its known errors (credentials that are not available, a cancelled context, no presign client) do not depend on the object.*

TAMS gives no rule for a signature error. Rationale: an unsigned URL cannot fail (BR-SB-32), and it is correct for a Client with store credentials. This rule agrees with NFR-SB-R5. It replaces the existing rule, which removed all controlled entries of the segment (`internal/httpx/handlers/segments.go:668-675`).

## Upgrade and identity changes

### BR-SB-50: The upgrade

No migration file changes the rows. The release notes give this procedure:

1. Stop `gc` (runbook R6).
2. Get the new ID. Start the new `serve` in a test environment with the production values, or compute BR-SB-01.
3. Run the forward SQL in one transaction:

   ```sql
   BEGIN;
   UPDATE objects     SET storage_id = '<new-id>' WHERE storage_id = '<old-id>';
   UPDATE allocations SET storage_id = '<new-id>' WHERE storage_id = '<old-id>';
   COMMIT;
   ```

4. Deploy the new `serve`. Keep `gc` stopped (with Helm, keep `gc.replicaCount=0`). Wait until no pod of the old `serve` runs.
5. Run the forward SQL of step 3 again. The SQL is idempotent. This run moves the rows that old pods wrote after step 3.
6. Make sure that no row has the old ID. Both counts must be 0:

   ```sql
   SELECT (SELECT count(*) FROM objects     WHERE storage_id = '<old-id>') AS objects,
          (SELECT count(*) FROM allocations WHERE storage_id = '<old-id>') AS allocations;
   ```

7. Start the new `gc`.
8. Make sure that the startup lines of `serve` and `gc` show the same `storage_id` (BR-SB-07).

`<old-id>` is `default`, or the earlier value of `OPENTAMS_OBJECT_STORE_ID`. A rollback uses the same steps with the reverse SQL, which has `<old-id>` and `<new-id>` exchanged.

During steps 4 and 5, a re-request for an allocation that an old pod wrote after step 3 gets 400 `object-wrong-storage` (BR-SB-24). The Client can use a new `object_id`. Or it can send the same request again after step 5, because step 5 gives the row the new ID.

*Decision: run the SQL before and after the rollout. Rationale: an old `serve` pod writes the old ID until it stops (`internal/service/storage/storage.go:142`). The first run moves the rows that exist before the rollout, so few re-requests get `object-wrong-storage`. The second run moves the rows that old pods wrote during the rollout. Rejected: one run before the rollout. The rows of old pods keep the old ID, and the GC skips them. Rejected: one run after the rollout. Then each open allocation from before the upgrade gets `object-wrong-storage` on a re-request until the run.*

### BR-SB-51: Rows that the operator does not rewrite

If the operator does not run the SQL:

- Reads continue. Controlled `get_urls` carry the new ID (BR-SB-40).
- The GC skips rows with the old ID. Their bytes stay in the bucket.
- A re-request of an allocation with the old ID gets 400 `object-wrong-storage` (BR-SB-24).
- The gauge `opentams_gc_backlog{state="unknown_storage"}` counts such rows only after they are released (`ref_count = 0`) or expired (`internal/metastore/gc.go:160-164, 257-259`). Live objects with the old ID are not counted.

### BR-SB-52: Later identity changes

If `OPENTAMS_OBJECT_STORE_ID` is not set, a later change of `OBJECT_STORE_ENDPOINT` or `OBJECT_STORE_BUCKET` gives a new ID. A change of `OPENTAMS_OBJECT_STORE_ID` also gives a new ID. If `OPENTAMS_OBJECT_STORE_ID` is set, a move to a new, empty bucket keeps the ID. Then the GC does not skip the old rows. It sends their deletes to the new bucket and removes the rows. The bytes stay in the old bucket. Runbook R8 gives the procedure:

| The bytes | Action |
|---|---|
| Stayed in place (for example a new host name for the same store), or the operator copied them | Run the SQL of BR-SB-50 with the old and the new ID |
| Did not move (a new, empty bucket) | Do not run the SQL. The old rows belong to a store that the server no longer uses. |

CAUTION: Do not move to a new, empty bucket while old media must stay readable. The read path uses only the default backend (BR-SB-40). After the move, old controlled segments get URLs in the new bucket, and the store returns an error (403 or 404) for them. They stay unreadable until the operator copies their bytes to the new bucket. After the copy, row 1 applies. No data is lost: the bytes stay in the old bucket, and the GC skips the old ID. Open allocations with the old ID get 400 `object-wrong-storage` on a re-request (BR-SB-24).

`serve` and `gc` must get the same three values. The Helm chart gives the same environment to both (`deployments/helm/opentams/templates/_helpers.tpl:145`).

### BR-SB-53: Breaking changes

The release notes list these changes:

| Change | Who is affected |
|---|---|
| Controlled `get_urls` have no `s3://` entry | Clients that read `s3://` entries |
| The presigned entry is first | Clients that select an entry by position |
| `verbose_storage`, `accept_get_urls`, and `accept_storage_ids` change `get_urls` | Clients that send them |
| An empty `accept_storage_ids` gives 400 | Clients that send it |
| The `id` of `/service/storage-backends` changes one time | Clients that store it |
| `storage_id` on `POST /flows/{flowId}/storage` selects a backend. An unknown value gives 400. | Clients that send a wrong value |
| A re-request of an allocation that has a different `storage_id` gives 400 `object-wrong-storage` (BR-SB-24) | Clients that re-request during the upgrade (BR-SB-50) or after an identity change (BR-SB-52) |
| `OPENTAMS_OBJECT_STORE_ID` must match `uuid.json`, and it has no default | Deployments that set a value that is not a UUID |
| `OBJECT_STORE_ENDPOINT` must have no path, query, fragment, or user information | Deployments that set such a value |

An `OPENTAMS_OBJECT_STORE_ID` or an `OBJECT_STORE_ENDPOINT` that is not valid stops `serve`, `gc`, and each `migrate` subcommand (NFR-SB-R1). With Helm and `migration.enabled: true` (the default), `helm upgrade` stops at the migrate hook, before a pod changes.

The release notes also give the note on re-requests during the upgrade (BR-SB-50) and the WARN for the SDK endpoint settings (BR-SB-09).

*Decision: accept these breaks. Rationale: the Clients that these changes affect are in our control. The policy for versions before 1.0.0 (`CONTRIBUTING.md:250`) permits a break with a release note. The policy is the condition, not the reason. Rejected: keep the `s3://` entry. It is not an HTTP URL, and TAMS defines `url` as a URL for a GET request.*

## `tamsctl` and tools

### BR-SB-60: `tamsctl storage create`

| Flag | Request body |
|---|---|
| `--storage-id <uuid>` | `"storage_id": "<uuid>"`. Absent when the flag is not given. |
| `--presigned` or `--presigned=true` | `"presigned": true` |
| `--presigned=false` | `"presigned": false` |
| no `--presigned` | No `presigned` field |

### BR-SB-61: `tamsctl segment get`

`tamsctl` sends a query parameter when the user gives its flag, with each value that the user gives:

| Flag | Query parameter |
|---|---|
| `--presigned=true` or `--presigned=false` | `presigned=true` or `presigned=false` |
| `--accept-get-urls ""` | `accept_get_urls=` (empty) |
| `--accept-get-urls a,b` | `accept_get_urls=a,b` |
| `--accept-storage-ids <ids>` | `accept_storage_ids=<ids>`. An empty value goes to the server, which returns 400. |
| `--verbose-storage` | `verbose_storage=true` (existing) |

When the user does not give a flag, `tamsctl` does not send the parameter.

### BR-SB-62: `tamsctl service storage-backends`

A new command `tamsctl service storage-backends` calls `GET /service/storage-backends`. It prints the body as JSON by default. With `-o table`, the existing table renderer shows one row for each backend. It has no pagination.

### BR-SB-63: The tools

`tools/opentamsplay` and `tools/opentamsassemble` remove the `s3://` case from `pickGetURL`. Each one selects the first entry with `presigned: true`. If no entry has `presigned: true`, each one selects the first entry with an `http` or `https` URL.

In `tools/opentamsassemble`, both steps skip each entry that `isFetchableURL` rejects (`tools/opentamsassemble/main.go:231-239`), as `pickGetURL` does today (line 220). Thus a presigned entry that is not fetchable does not stop the selection. The selection continues with the next entry.

## Errors

### BR-SB-70: `unknown-storage-id`

| Property | Value |
|---|---|
| Code | `apperror.ErrUnknownStorageID` = `unknown-storage-id` |
| Status | 400 |
| Title | `Unknown Storage ID` |
| Detail | `storage_id "<id>" is not a Storage Backend of this service. GET /service/storage-backends lists them.` |

The handler logs it at WARN (existing rule for a 400 `AppError`, `internal/httpx/handlers/storage.go:49-52`).

### BR-SB-71: Configuration errors

`config.Load` adds these errors to its list (existing style, `internal/config/config.go:234-236`):

| Condition | Error text |
|---|---|
| BR-SB-02 fails | `OPENTAMS_OBJECT_STORE_ID: must be a lowercase UUID of version 1 to 5 (the TAMS uuid format), got "<value>"` |
| BR-SB-03 fails | `OBJECT_STORE_ENDPOINT: must be an absolute http or https URL with a host and an optional port, and no path, query, fragment, or user information` |

The endpoint error does not contain the value. A value with user information can hold a secret.

### BR-SB-72: `object-wrong-storage`

| Property | Value |
|---|---|
| Code | `apperror.ErrObjectWrongStorage` = `object-wrong-storage` |
| Metastore error | `metastore.ErrObjectWrongStorage` |
| Type | `https://github.com/amagioss/opentams/problems/object-wrong-storage` |
| Status | 400 |
| Title | `Object Allocated to Another Storage Backend` |
| Detail | `object_id "<id>" is allocated to a different storage backend; use a new object_id` |

The detail names the object ID only, as BR-GC-72 does for `object-wrong-flow`. The handler logs it at WARN (existing rule for a 400 `AppError`, `internal/httpx/handlers/storage.go:49-52`).
