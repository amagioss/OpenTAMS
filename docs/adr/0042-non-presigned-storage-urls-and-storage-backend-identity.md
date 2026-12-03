---
status: "accepted"
date: 2026-12-03
decision-makers: OpenTAMS maintainers
consulted: OpenTAMS maintainers
informed: OpenTAMS contributors
---

# Give each storage backend one derived ID, and offer unsigned object URLs

## Context and Problem Statement

Clients that use a storage SDK with IAM credentials want to read and write media without presigned URLs. The SDK gives multipart upload, parallel transfers, and built-in retries. One presigned URL cannot give them.

Before this change, the server had three problems:

- `POST /flows/{flowId}/storage` always returned a presigned `put_url`, and it ignored `storage_id` in the request.
- Controlled `get_urls` had an `s3://<bucket>/<key>` entry. An `s3://` URI is not an HTTP URL, and TAMS defines `url` as a URL for a GET request.
- `GET /service/storage-backends` returned an `id` that did not match the `storage_id` on the rows of `objects` and `allocations`. The GC matches rows by `storage_id`, so an ID that differs between components hides rows from the GC.

Upstream bbc/tams PR #222 (merge commit `4dee8f8`) added the `presigned` flag for `put_url`. Upstream ADR-0055 added `tags` to Storage Backends. The discussion in bbc/tams issue #257 is still open. Implementation-specific details use tags that follow AppNote0003 (`_<service_name>_<tag_name>`). A different upstream outcome changes only those tags.

How does OpenTAMS identify a storage backend in a stable way, and how does it give an SDK client what it needs, with no break for a client that uses presigned URLs?

## Considered Options

* Derive the ID from the endpoint and the bucket. An override variable can replace it.
* Keep the ID `default` from `OPENTAMS_OBJECT_STORE_ID`, and derive a different ID only for `/service/storage-backends`.
* Derive the ID from provider, region, and bucket (the old value of `/service/storage-backends`).
* Keep presigned URLs only, and give SDK clients out-of-band instructions.

## Decision Outcome

Chosen option: "Derive the ID from the endpoint and the bucket, with an override". It gives one ID to the rows, to `get_urls`, to `/service/storage-backends`, and to the GC. The ID depends on the store and not on metadata that an operator can correct.

### Identity

- `serve` and `gc` compute the effective ID with one function, `storagebackend.EffectiveID` (BR-SB-01). If `OPENTAMS_OBJECT_STORE_ID` is set, its value is the ID. Otherwise the ID is `uuid.NewSHA1(ns, []byte(E + "/" + B))`. `ns` is `6ba7b810-9dad-11d1-80b4-00c04fd430c8`, `E` is the normalised `OBJECT_STORE_ENDPOINT` (empty if not set), and `B` is `OBJECT_STORE_BUCKET`.
- The override must match `api/schemas/uuid.json` (BR-SB-02). The request validator applies the same pattern to `storage_id`, so a different form makes each request that sends the ID back fail with 400. The override has no default.
- `OBJECT_STORE_ENDPOINT` must be an absolute `http` or `https` URL with a host, and no path, query, fragment, or user information (BR-SB-03). `config.Load` normalises it: lowercase scheme and host, no default port, no `/` path (BR-SB-04). A value that is not valid stops the process at startup. The error does not contain the value.
- `STORAGE_BACKEND_PROVIDER`, `OBJECT_STORE_REGION`, and `STORAGE_BACKEND_PRODUCT` are not inputs to the ID (BR-SB-05). A correction to a label does not change the ID.
- A `storagebackend.Registry` holds the backends. It holds one backend, and that backend is the default (BR-SB-06). All callers find the backend through it. A later multi-backend change fills the registry in a different way, and the callers stay the same.
- Each process writes one INFO line `storage backend` for each backend, with the fields `storage_id`, `id_source`, `label`, and `default` (BR-SB-07).
- The ID changes only when the override, the normalised endpoint, or the bucket changes (BR-SB-08).
- The endpoint settings of the AWS SDK (`AWS_ENDPOINT_URL`, `AWS_ENDPOINT_URL_S3`, `endpoint_url` in the AWS config file) are not an input to the ID. If `OBJECT_STORE_ENDPOINT` is empty and the S3 client has an endpoint from these settings, `serve` and `gc` write one WARN line at startup, and startup continues (BR-SB-09). A VPC interface endpoint for the same AWS bucket is a correct use, and a startup error breaks it. The line does not contain the endpoint value. `OBJECT_STORE_ENDPOINT` is the only supported way to use a store that is not AWS S3.

### Tags

`/service/storage-backends` has the tags `_opentams_store_name` (the bucket) and `_opentams_endpoint_url` (the normalised endpoint, present only if `OBJECT_STORE_ENDPOINT` is set) (BR-SB-10). The names follow AppNote0003, and each value is a string. An SDK client gets the bucket and the endpoint from the tags, and the key from the rule that follows.

### Unsigned URLs

- The unsigned URL of an object is `base + "/" + httpbinding.EscapePath(objectID, false)` (BR-SB-30). `objectstore.NewS3Store` resolves `base` one time with the endpoint resolver of the SDK, from the region, the endpoint, the addressing style, and the FIPS and dual-stack states of the S3 client. The method `ObjectURL` makes no signature and no network call, and it cannot fail (BR-SB-32).
- The unsigned URL equals the presigned URL with its query string removed (BR-SB-31). Tests cover AWS S3, a bucket name with dots, GCS, and MinIO, and keys with a space, `/`, `+`, `?`, and non-ASCII characters.
- The key of a controlled object is its `object_id`, at the root of the bucket (BR-SB-33). If a later change adds a key prefix, the key is the prefix and the `object_id`, and the same change adds the tag `_opentams_key_prefix`. An absent tag means an empty prefix. No code reads the tag now.
- The server does not force an addressing style (BR-SB-34). With no endpoint, the SDK default applies. With an endpoint, the S3 client uses path-style, as before. Reason: the URL must be correct for the store, and a forced style is wrong for a store that needs the other one. For AWS S3, the SDK default also handles a bucket name that cannot be a host name.
- `POST /flows/{flowId}/storage` takes `storage_id` and `presigned`. `presigned: false` gives an unsigned `put_url`. Presigned URLs stay the default.

### What an unsigned write gives up

Compared with a presigned `put_url`, an unsigned write has these differences:

- A presigned URL writes one key only. An unsigned write can write each key that the IAM policy of the client permits. All keys are at the root of the bucket, so a policy cannot limit a client to one flow.
- A presigned URL expires after `OBJECT_STORE_PRESIGN_EXPIRY`. An unsigned write has no expiry. It is valid while the credentials of the client are valid.

`Content-Type` is not a difference. The SDK signs a presigned `PutObject` with the header `host` only, so a presigned URL does not enforce `Content-Type`.

The allocation lifetime and GC sweep 2 still apply to unsigned writes. The operator gives writers `s3:PutObject` and `s3:AbortMultipartUpload`, and does not give them `s3:DeleteObject`, because only the GC deletes objects ([ADR-0020](0020-gc-owns-object-lifetime.md)).

PR #222 says: "Services SHOULD NOT solely require the use of out-of-band credentials." OpenTAMS obeys this rule, because presigned URLs stay the default.

### Read path

Each controlled `get_urls` entry uses the default backend of the registry (BR-SB-40). The read path does not read `objects.storage_id`, so `ListSegments` keeps its query and has no join. This is correct while the registry has one backend. A later multi-backend change must read `objects.storage_id` for each segment.

Controlled `get_urls` have no `s3://` entry. With no filter, the presigned entry is first and the unsigned entry is second. A client must select an entry by its `presigned` field and not by its position.

### BYOS entries

A BYOS entry is a `get_urls` entry that a client registered with the segment. It always has `controlled: false`, also when `verbose_storage` is false (BR-SB-45).

This diverges from the literal upstream text. Upstream non-verbose output has only `url`, `presigned`, and `label`, and an absent `controlled` means `true`. Together these rules make a BYOS URL look controlled. `docs/conformance.md` records the divergence.

### Re-requests

A re-request of an `object_ids` entry whose allocation row has a different `storage_id` than the requested backend gives 400 `object-wrong-storage` (BR-SB-24). The check comes after `object-deleting` and `object-wrong-flow`. The rejected request changes no row, and a re-request never changes the `storage_id` of a row.

An absent `storage_id` in the request means the default backend (the strict reading). Reason: an old presigned PUT URL stays valid until it expires. Registration copies `storage_id` from the allocation row to the object row. If a re-request changed the row, the object row could name a store that does not hold the bytes, and no `LIST` would find those bytes. Rejected: the backend of the row for an absent `storage_id`, because the ID of the row can be absent from the registry. Rejected: `object-exists`, because it means "registered". This rule adds to re-request rule (a) of [ADR-0041](0041-track-storage-allocations-in-a-table.md).

### Upgrade and identity changes

No migration file changes the rows. The operator rewrites `storage_id` with SQL, before and after the rollout, while the GC is stopped (BR-SB-50). The runbook `docs/runbooks/gc.md` has the procedure (R6, R8). If the override is not set, a later change of the endpoint or the bucket gives a new ID. A change of the override also gives a new ID (BR-SB-52). If the operator does not rewrite the rows, reads continue, the GC skips the rows with the old ID, and their bytes stay in the bucket. The gauge `opentams_gc_backlog{state="unknown_storage"}` counts such rows after they are released or expired.

### Consequences

* Good, because one ID names the backend in the rows, in `get_urls`, in `/service/storage-backends`, and in the GC.
* Good, because an SDK client has the bucket, the endpoint, and the key rule, and does not parse a URL.
* Good, because a client that uses presigned URLs has no change, except for the breaks that follow.
* Good, because the unsigned URL needs no signature, so a signature error cannot remove the unsigned entry.
* Bad, because the `id` of `/service/storage-backends` changes one time. A client that stores it must update it.
* Bad, because the ID is not the same for two host names of one store (for example `minio` and `minio.media.svc.cluster.local`). The operator must give `serve` and `gc` the same value.
* Bad, because the upgrade needs a manual SQL step for existing rows. Runbook R8 gives it. The release notes must name it (BR-SB-50, BR-SB-53).
* Bad, because a move to a new, empty bucket makes old controlled segments unreadable until the operator copies their bytes. The runbook R8 has a CAUTION for this case.
* Bad, because these changes are breaking: no `s3://` entry, the presigned entry first, `storage_id` on `POST /flows/{flowId}/storage` selects a backend (an unknown value gives 400 `unknown-storage-id`), an empty `accept_storage_ids` gives 400, `OPENTAMS_OBJECT_STORE_ID` must be a UUID and has no default, and `OBJECT_STORE_ENDPOINT` must have no path, query, fragment, or user information. The clients that these changes affect are in our control. The release notes must name each change (BR-SB-53).

### Not in this change

* More than one storage backend, and a database table for storage backends.
* ADR-0055 tag filters (`tag.*`, `tag_exists.*`, `storage_backend_tag.*`, `storage_backend_tag_exists.*`). The tags are informational.
* A mandate for `If-None-Match: *` on writes. It depends on the store, and a policy for all principals blocks presigned uploads.
* A key prefix and the tag `_opentams_key_prefix`.
* A public endpoint separate from `OBJECT_STORE_ENDPOINT`.
* Server-minted credentials (STS).
* Orphan cleanup by bucket inventory, and versioned-bucket deletes in the GC.
* A startup check of the stored `storage_id` values. The gauge and the alert show a mismatch.

## More Information

* Design: [`../design/storage-backend-id-and-non-presigned-urls/`](../design/storage-backend-id-and-non-presigned-urls/README.md), rules BR-SB-01 to BR-SB-09, BR-SB-24, BR-SB-30 to BR-SB-34, BR-SB-40, BR-SB-45, BR-SB-50 to BR-SB-53.
* Runbooks: R5 and R8 in [`../runbooks/gc.md`](../runbooks/gc.md).
* Related: [ADR-0041](0041-track-storage-allocations-in-a-table.md), [ADR-0020](0020-gc-owns-object-lifetime.md), [ADR-0026](0026-get-urls-projected-in-the-handler.md).
* Upstream: bbc/tams PR #222 (merge commit `4dee8f8`), bbc/tams ADR-0055, bbc/tams issue #257, AppNote0003.
