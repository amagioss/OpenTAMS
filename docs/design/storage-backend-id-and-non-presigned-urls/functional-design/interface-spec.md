---
unit: storage backend ID and non-presigned URLs
stage: Functional Design
status: Draft
---

# Interface Specification — storage backend ID and non-presigned URLs

This document is the external contract of the change. It has one section for each interface surface. A Client developer can use sections 1 and 2. An operator can use sections 3 to 8.

| Surface | Status |
|---|---|
| TAMS HTTP API | Changed (section 1) |
| Object-store access by Clients | New contract (section 2) |
| Configuration (environment variables) | Changed (section 3) |
| CLI `tamsctl` | Changed (section 4) |
| CLI `opentams gc` help text | Changed (section 5) |
| Structured logs | Changed (section 6) |
| Prometheus metrics and alerts | No change (section 7) |
| Helm chart | Documentation only (section 8) |
| Webhooks, event streams, SDK | No change. This change adds no such surface. |

## 1. TAMS HTTP API

Authentication does not change. All endpoints keep their bearer JWT authentication and authorization. All paths are relative to `/tams/v1`.

### 1.1 `POST /flows/{flowId}/storage`

New request fields:

| Field | Type | Required | Meaning |
|---|---|---|---|
| `storage_id` | string, `uuid.json` format | No | A backend `id` from `/service/storage-backends`. If it is absent, the server uses the default backend. |
| `presigned` | boolean | No | `true` or absent: signed `put_url`s. `false`: unsigned `put_url`s. |

Request:

```http
POST /tams/v1/flows/7f0d…/storage
Content-Type: application/json

{"limit": 1, "presigned": false}
```

Response for `presigned: false`:

```http
HTTP/1.1 201 Created
Content-Type: application/json

{
  "media_objects": [
    {
      "object_id": "1b7f0d3e-4c55-4a8e-9a43-0f6f7e1c2d90",
      "put_url": {
        "url": "https://media-prod.s3.eu-west-1.amazonaws.com/1b7f0d3e-4c55-4a8e-9a43-0f6f7e1c2d90",
        "content-type": "video/mp2t"
      }
    }
  ]
}
```

Response for `presigned` absent or `true`: each item has the signed URL and `"presigned": true`.

An item without a `presigned` field has an unsigned URL (upstream rule: "If this parameter is unset, the URL is NOT pre-signed.").

Errors (new):

| Condition | Status | Problem type |
|---|---|---|
| `storage_id` is a valid UUID, and no backend has it | 400 | `https://github.com/amagioss/opentams/problems/unknown-storage-id` |
| `storage_id` does not match `uuid.json` | 400 | The existing validator response |
| An `object_ids` entry has an allocation on the same flow for a different backend (BR-SB-24). An absent `storage_id` means the default backend. | 400 | `https://github.com/amagioss/opentams/problems/object-wrong-storage` |

Example:

```json
{
  "type": "https://github.com/amagioss/opentams/problems/unknown-storage-id",
  "title": "Unknown Storage ID",
  "status": 400,
  "detail": "storage_id \"0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77\" is not a Storage Backend of this service. GET /service/storage-backends lists them."
}
```

```json
{
  "type": "https://github.com/amagioss/opentams/problems/object-wrong-storage",
  "title": "Object Allocated to Another Storage Backend",
  "status": 400,
  "detail": "object_id \"1b7f0d3e-4c55-4a8e-9a43-0f6f7e1c2d90\" is allocated to a different storage backend; use a new object_id"
}
```

For one `object_ids` entry, `object-deleting` comes first, then `object-wrong-flow`, then `object-wrong-storage`. One such entry fails the whole request, and the request changes no allocation.

### 1.2 `GET /flows/{flowId}/segments`: `get_urls`

A controlled object has up to two entries, in this order:

| Entry | `url` | `presigned` |
|---|---|---|
| Presigned | The URL of the object with a signature query string | `true` |
| Unsigned | The URL of the object, with no query string | Not present |

The `s3://` entry is removed. The URL uses the scheme of the store endpoint.

Query parameters:

| Parameter | Effect |
|---|---|
| `presigned=true` | Only presigned entries |
| `presigned=false` | Only entries that are not presigned. The server signs no URL. |
| `presigned` absent | Both |
| `verbose_storage=true` | Controlled entries also have `storage_id`, `provider`, `region`, `store_type`, `store_product`, and `tags` |
| `verbose_storage` absent or `false` | Entries have only `url`, `presigned`, and `label`. A BYOS entry also has `controlled: false`. |
| `accept_get_urls=<label>,...` | Only entries with one of these labels. An entry with no label is removed. |
| `accept_get_urls=` (empty) | No `get_urls` |
| `accept_storage_ids=<id>,...` | Only entries with one of these `storage_id`s. BYOS entries are removed. |
| `accept_storage_ids=` (empty) | 400 from the request validator |

If a request has two or more of these parameters, an entry must match all of them. If no entry matches, the segment has no `get_urls`.

Example with `verbose_storage=true`, for a MinIO backend:

```json
"get_urls": [
  {
    "url": "http://minio:9000/media-prod/1b7f0d3e-4c55-4a8e-9a43-0f6f7e1c2d90?X-Amz-Algorithm=...",
    "label": "minio.us-east-1:s3:opentams",
    "presigned": true,
    "storage_id": "5d0f6a64-8a3e-5c21-9b7e-0c4d2e1f3a58",
    "provider": "minio",
    "region": "us-east-1",
    "store_type": "http_object_store",
    "store_product": "s3",
    "tags": {
      "_opentams_store_name": "media-prod",
      "_opentams_endpoint_url": "http://minio:9000"
    }
  },
  {
    "url": "http://minio:9000/media-prod/1b7f0d3e-4c55-4a8e-9a43-0f6f7e1c2d90",
    "label": "minio.us-east-1:s3:opentams",
    "storage_id": "5d0f6a64-8a3e-5c21-9b7e-0c4d2e1f3a58",
    "provider": "minio",
    "region": "us-east-1",
    "store_type": "http_object_store",
    "store_product": "s3",
    "tags": {
      "_opentams_store_name": "media-prod",
      "_opentams_endpoint_url": "http://minio:9000"
    }
  }
]
```

The `storage_id` values in the examples of this document are examples. Compute a real value with BR-SB-01.

### 1.3 `GET /service/storage-backends`

```json
[
  {
    "id": "6f1c3a52-9b0e-5d7a-8c41-2e9f0b7d1a33",
    "default_storage": true,
    "label": "aws.eu-west-1:s3:opentams",
    "provider": "aws",
    "region": "eu-west-1",
    "store_product": "s3",
    "store_type": "http_object_store",
    "tags": {
      "_opentams_store_name": "media-prod"
    }
  }
]
```

| Field | Meaning |
|---|---|
| `id` | The `storage_id`, in the `uuid.json` format |
| `default_storage` | `true` on the default backend. The server uses this backend when a request has no `storage_id`. The field is not present on other backends. |
| `label` | `<provider>.<region>:<store_product>:opentams`. Controlled `get_urls` entries have the same label. |
| `tags._opentams_store_name` | The bucket name |
| `tags._opentams_endpoint_url` | The store endpoint: scheme, host, and optional port, with no path and no trailing `/`. Present only for a custom endpoint. |

### 1.4 `GET /service`

No change. `min_object_timeout` and `min_presigned_url_timeout` have the value of `OBJECT_STORE_PRESIGN_EXPIRY`.

## 2. Object-store access by Clients

A Client moves the bytes of a Media Object to and from the object store directly. The OpenTAMS server does not proxy bytes.

| Mode | Who authenticates to the store | Client needs |
|---|---|---|
| Presigned (default) | The server signs each URL | An HTTP client only |
| Non-presigned | The Client, with its own credentials | Store credentials, and usually a storage SDK |

The server does not issue store credentials. The operator gives them to the Client out of band (for example an IAM role).

### 2.1 Discover the backend

Read `GET /service/storage-backends` (section 1.3). Cache the response. Read it again at startup. The `id` changes only when the operator changes the bucket, the endpoint, or the configured ID. A Client that only reads segments can send `verbose_storage=true` and get the same fields on each controlled entry.

If `_opentams_endpoint_url` is absent, the store is AWS S3. Use the default endpoint of the storage SDK for `region`, or the endpoint for your network (for example a VPC interface endpoint or a FIPS endpoint).

The tag shows only `OBJECT_STORE_ENDPOINT`. The server can use an AWS SDK endpoint setting for a different endpoint of the same AWS bucket. The tag and the `id` do not show that endpoint (BR-SB-09). `OBJECT_STORE_ENDPOINT` is the only supported way to use a store that is not AWS S3.

### 2.2 Write: presigned

1. Send `PUT` to `put_url.url` with the object bytes as the body.
2. Set the `Content-Type` header to `put_url.content-type` exactly. A different value gives 403 from the store.
3. Finish the `PUT` before the URL expires (`min_presigned_url_timeout` of `GET /service`).

A presigned URL writes one key only. It does not support multipart upload.

### 2.3 Write: non-presigned

With a storage SDK:

| SDK setting | Value |
|---|---|
| Bucket | `tags._opentams_store_name` |
| Key | `object_id` |
| Region | `region` |
| Endpoint | `tags._opentams_endpoint_url` if present, else the SDK default |
| Addressing | Path-style for a custom endpoint |
| Credentials | Your own |

Do not parse `put_url.url` to get the bucket and the key. Use the tags and the `object_id`.

With plain HTTP: send `PUT` to `put_url.url` and add your own authentication (for example SigV4).

Rules:

- Write only to keys that `POST /flows/{flowId}/storage` allocated. The server does not know about other keys, and the GC does not delete them.
- Do not overwrite an object. In TAMS, media is immutable after it is written.
- `put_url.content-type` is a recommendation. The store does not enforce it. Set the content type of the object to the same value.
- The URL does not expire. The allocation expires (section 2.4).

### 2.4 Register the segment

Send `POST /flows/{flowId}/segments` with the `object_id` and no `get_urls`. The `X-Idempotency-Key` header is required.

Register after the upload is completed and before the allocation expires (`min_object_timeout` of `GET /service`). To extend an allocation, request the same `object_id` again in `object_ids` mode. The request must select the same backend as the first request: send the same `storage_id`, or none if the backend is the default. The server sets a new expiry time and returns a new `put_url` (BR-GC-03, row 5). If the allocation belongs to a different backend, the server returns 400 `object-wrong-storage` and does not change the allocation (BR-SB-24). Then allocate a new `object_id`.

The response lists each failed segment in `failed_segments`:

| Error | Cause |
|---|---|
| `object-not-allocated` | The `object_id` has no allocation. It was never allocated, or the GC removed the expired allocation. |
| `object-wrong-flow` | The `object_id` is allocated for a different Flow. |
| `object-deleting` | The GC is deleting the bytes of this `object_id`. |

If a segment fails with `object-not-allocated` or `object-deleting`, the bytes can be lost. Do these steps:

1. Allocate a new `object_id`.
2. Upload the bytes again, to the new key.
3. Register the segment with the new `object_id`.

Do not register the old `object_id` again without a new upload.

### 2.5 Read

To read with a storage SDK, use bucket `tags._opentams_store_name`, key `object_id`, and the endpoint rule of section 2.1. To read with plain HTTP and no credentials, use the entry with `presigned: true` before it expires. Select an entry by its `presigned` field, not by its position.

What an unsigned URL gives up, compared with a presigned URL:

| Presigned | Unsigned |
|---|---|
| Writes one key only | Writes each key that the IAM policy of the Client permits |
| `Content-Type` is a signed header (a different value gives 403) | Any `Content-Type` |
| Expires (`OBJECT_STORE_PRESIGN_EXPIRY`) | No expiry. It is valid while the credentials of the Client are valid. |

The allocation lifetime and GC sweep 2 still apply.

### 2.6 Errors from the store

The Client sends `PUT` and `GET` requests to the store, not to OpenTAMS. OpenTAMS does not see these requests, and its logs do not show their errors. The store gives 403 for these causes. The names are for AWS S3.

| Mode | Cause | Action |
|---|---|---|
| Unsigned | The request has no credentials. | Use the presigned entry, or sign the request. |
| Unsigned | The role has no permission, or a bucket policy denies the request. | Ask the operator for the permissions of section 2.7. |
| Unsigned | The bucket uses SSE-KMS, and the role has no permission for the key. | Ask the operator for the KMS permissions of section 2.7. |
| Unsigned, read | The object does not exist, and the role has no `s3:ListBucket`. | Make sure that the segment and the `object_id` are correct. With `s3:ListBucket`, the store gives 404. |
| Presigned | The URL expired. | For a read, get the segment again. For a write, request the same `object_id` again (section 2.4). |
| Presigned, write | The `Content-Type` header is not `put_url.content-type`. | Send `put_url.content-type` exactly. |
| Presigned | The server credentials expired or changed before the URL expired. | Get a new URL. If the error continues, tell the operator. |

### 2.7 Store permissions for non-presigned Clients

The operator grants these permissions on the bucket `_opentams_store_name`. The names are for AWS S3.

| Task | Permissions |
|---|---|
| Write | `s3:PutObject`, `s3:AbortMultipartUpload` (multipart upload uses `s3:PutObject`) |
| Read | `s3:GetObject` |
| Read (optional) | `s3:ListBucket`. A missing object then gives 404, not 403. It also lets the Client list all keys. |
| SSE-KMS bucket | Write: `kms:GenerateDataKey` and `kms:Decrypt`. Read: `kms:Decrypt`. |

Writers get write-only access. Writers do not get `s3:DeleteObject`, because only the GC deletes objects (ADR-0020). All keys are at the root of the bucket, so a policy cannot limit a Client to one Flow.

An incomplete multipart upload is not an object. The GC does not see it, and the store charges for its parts. The operator adds a lifecycle rule that aborts incomplete multipart uploads, for example after 7 days.

### 2.8 Changes for current Clients

The list is in BR-SB-53. A Client needs no change if all of these statements are true:

- It does not read `s3://` entries.
- It does not select a `get_urls` entry by position.
- It does not send `verbose_storage`, `accept_get_urls`, or `accept_storage_ids`.
- It does not store the `id` of the storage backend.

## 3. Configuration

| Variable | Default | Change |
|---|---|---|
| `OPENTAMS_OBJECT_STORE_ID` | none (was `default`) | Optional. If set, it must be a lowercase UUID of version 1 to 5 (`uuid.json`), and it is the effective ID. If not set, the ID is derived (BR-SB-01). Read at startup only. |
| `OBJECT_STORE_ENDPOINT` | none | If set, it must be an absolute `http` or `https` URL with a host and an optional port, and no path, query, fragment, or user information. The process uses the normalised form (BR-SB-04). |
| `OBJECT_STORE_BUCKET` | none | No change in format. A change gives a new storage ID (runbook R8). |

`serve` and `gc` must get the same values of these three variables.

`serve`, `gc`, and each `migrate` subcommand validate these variables at startup. In Helm, the migrate Job is a `pre-install,pre-upgrade` hook (`deployments/helm/opentams/templates/migrate-job.yaml:10`). Thus a value that is not valid stops `helm upgrade` at the hook, before a pod changes (if `migration.enabled` is true, the default).

If `OBJECT_STORE_ENDPOINT` is empty, the AWS SDK can supply an endpoint (`AWS_ENDPOINT_URL`, `AWS_ENDPOINT_URL_S3`, or `endpoint_url` in the AWS config file). The ID and the tags ignore it, and startup logs a WARN (BR-SB-09). That endpoint gets no validation, no normalisation, and no forced path-style.

Startup errors (exit code 1):

```
OPENTAMS_OBJECT_STORE_ID: must be a lowercase UUID of version 1 to 5 (the TAMS uuid format), got "minio-prod"
OBJECT_STORE_ENDPOINT: must be an absolute http or https URL with a host and an optional port, and no path, query, fragment, or user information
```

## 4. CLI `tamsctl`

```
tamsctl storage create --flow-id <id> (--limit N | --object-id a ...) [--storage-id <uuid>] [--presigned[=true|false]]
tamsctl segment get    --flow-id <id> [...] [--presigned=true|false] [--accept-get-urls <labels>] [--accept-storage-ids <ids>] [--verbose-storage]
tamsctl service storage-backends [-o json|yaml|table]
```

| Command | Method and path |
|---|---|
| `service storage-backends` | `GET /service/storage-backends` |

`tamsctl` sends `presigned`, `accept_get_urls`, and `accept_storage_ids` only when the user gives the flag. It sends the value that the user gives, also `false` or an empty value (BR-SB-60, BR-SB-61).

Help texts (NFR-SB-U5). The flags `--accept-get-urls` and `--accept-storage-ids` of `segment get` keep their help texts (`cmd/tamsctl/segment.go:103-104`).

| Command | Flag | Help text |
|---|---|---|
| `storage create` | `--storage-id` | `storage backend id (a UUID from 'tamsctl service storage-backends'); the default backend when not given` |
| `storage create` | `--presigned` | `true = presigned put_urls, false = unsigned put_urls (sent only when given; the server default is presigned)` |
| `segment get` | `--presigned` | `filter get_urls: true = presigned only, false = unsigned only (sent only when given)` |
| `service` | (command) | `Query the service` |
| `service storage-backends` | (command) | `List the storage backends of the service` |

## 5. CLI `opentams gc` help text

The entry for `OPENTAMS_OBJECT_STORE_ID` in `opentams gc --help`:

```
  OPENTAMS_OBJECT_STORE_ID  optional storage ID: a lowercase UUID. If it is not
                            set, the ID is derived from OBJECT_STORE_ENDPOINT and
                            OBJECT_STORE_BUCKET. 'opentams serve' must get the
                            same values.
```

## 6. Structured logs

| Process | Level | Message | Fields |
|---|---|---|---|
| `serve`, `gc` | INFO | `storage backend` | `storage_id`, `id_source` (`derived` or `OPENTAMS_OBJECT_STORE_ID`), `label`, `default` |
| `serve`, `gc` | WARN | `object store endpoint set by AWS SDK settings: storage_id and tags assume AWS S3. Set OBJECT_STORE_ENDPOINT if the store is not AWS S3` | `check: AWS_ENDPOINT_URL, AWS_ENDPOINT_URL_S3, endpoint_url in the AWS config file`. Only when `OBJECT_STORE_ENDPOINT` is empty and the SDK supplied an endpoint. Never the endpoint value (BR-SB-09). |
| `serve`, `gc` | ERROR | `failed to initialize storage backends` | `error`, `retry_safe: false`, `check: OBJECT_STORE_* variables` |
| `serve` | INFO | `storage allocated` | `flow_id`, `count`, `storage_id`, `presigned` (the last two are new) |
| `serve` | WARN | `AllocateStorage rejected` | existing, also for `unknown-storage-id` and `object-wrong-storage` |
| `serve` | WARN | `URL projection: presign failed` | `failed_segments`, `object_id` and `error` of the first failed segment. At most one line for each request. The failed segments keep their unsigned entries (BR-SB-48). |

## 7. Prometheus metrics and alerts

No new metric. The existing gauge `opentams_gc_backlog{state="unknown_storage"}` shows rows with a storage ID that differs from the effective ID. It counts such rows only after they are released or expired. The documented alert `GCUnknownStorage` (`docs/design/internal-gc/functional-design/interface-spec.md:183`) uses this gauge. Runbook R5 handles the alert. Runbook R8 gives the procedure for a planned identity change.

The counter of service errors gets the new codes `unknown-storage-id` and `object-wrong-storage` as label values.

## 8. Helm chart

No value changes. The chart gives the same environment to the API pods and the GC pods (`deployments/helm/opentams/templates/_helpers.tpl:145`). The chart README changes the default of `OPENTAMS_OBJECT_STORE_ID` to "derived from the endpoint and the bucket" and gives the UUID format of an override.
