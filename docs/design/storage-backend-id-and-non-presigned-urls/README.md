---
unit: storage backend ID and non-presigned URLs (crosses config, objectstore, service/storage, httpx/handlers, gc, tamsctl, tools)
stage: Design index
status: Complete
---

# Storage backend ID and non-presigned URLs — design index

This folder is the complete design for two related changes:

1. A stable storage backend identity: one `storage_id`, a UUID, in the database rows, in `get_urls`, in `/service/storage-backends`, and in the GC.
2. Non-presigned storage URLs: a Client can ask for an unsigned `put_url`, and controlled `get_urls` carry an unsigned URL in place of the `s3://` entry.

A reader with no other project context must be able to write the code and the tests from this folder. The folder links the other documents that the reader needs.

Status: implemented. `internal/storagebackend`, `internal/config`, `internal/objectstore`, `internal/service/storage`, `internal/httpx/handlers`, `internal/metastore`, `cmd/opentams`, `cmd/tamsctl`, and the tools do the behaviour that this folder gives. [ADR-0042](../../adr/0042-non-presigned-storage-urls-and-storage-backend-identity.md) records the decisions. All of the change is in one pull request.

The text follows ASD-STE100 Simplified Technical English. Code, SQL, identifiers, commands, and quoted text keep their original form.

## Read the documents in this sequence

| Step | Document | What it gives you |
|---|---|---|
| 1 | [`nfr-requirements/nfr-requirements.md`](nfr-requirements/nfr-requirements.md) | The problem, the scope, the personas, and the FURPS requirements with acceptance criteria |
| 2 | [`functional-design/business-rules.md`](functional-design/business-rules.md) | Each rule `BR-SB-*` that the code must obey |
| 3 | [`functional-design/business-logic-model.md`](functional-design/business-logic-model.md) | The package layout, the Go types, the algorithms, the schema backport, and the list of changed files |
| 4 | [`functional-design/interface-spec.md`](functional-design/interface-spec.md) | The external contract: HTTP API, object-store access, configuration, CLI, and logs |
| 5 | [`functional-design/test-plan.md`](functional-design/test-plan.md) | Each test `TC-SB-*` with its input and its expected result |
| 6 | [`nfr-requirements/tech-stack-decisions.md`](nfr-requirements/tech-stack-decisions.md) | The libraries. The change adds no new module dependency. |

Related decision records:

- ADR-0042, "Non-presigned storage URLs and storage backend identity". The pull request adds it with the code (business logic model, section 12).
- [ADR-0041](../../adr/0041-track-storage-allocations-in-a-table.md): track `/storage` allocations in a table. The allocation row carries `storage_id`.
- [ADR-0037](../../adr/0037-object-garbage-collection.md): the GC deletes only rows of its own storage ID.
- [ADR-0020](../../adr/0020-gc-owns-object-lifetime.md): only the GC deletes media bytes.

Upstream references:

- bbc/tams PR #222 (merged as `4dee8f8`): the `presigned` flag for `put_url`s.
- bbc/tams ADR-0055: `tags` on Storage Backends.
- bbc/tams issue #257 (open): how Clients use non-presigned URLs with their own credentials.
- bbc/tams AppNote0003: implementation-specific tag names `_<service_name>_<tag_name>`.

Operator procedures: [`../../runbooks/gc.md`](../../runbooks/gc.md), runbooks R5 and R8 (R8 is new in this change).

## Scope in one table

| In scope (this change) | Out of scope (later work) |
|---|---|
| Effective storage ID: derived from endpoint and bucket, or set by `OPENTAMS_OBJECT_STORE_ID` | More than one storage backend |
| Validation and normalisation of `OBJECT_STORE_ENDPOINT` | A database table for storage backends |
| A backend registry with one entry | `POST/DELETE /objects/{objectId}/instances` |
| `/service/storage-backends` with `id`, `default_storage`, `label`, and `tags` | ADR-0055 tag filters (`tag.*` on `/service/storage-backends`, `storage_backend_tag.*` on segments) |
| `storage_id` and `presigned` on `POST /flows/{flowId}/storage` | A public endpoint separate from `OBJECT_STORE_ENDPOINT` |
| Unsigned URLs built with the SDK endpoint resolver, with no signing | A key prefix (`_opentams_key_prefix`) |
| `get_urls`: unsigned entry in place of `s3://`, presigned entry first | Server-minted credentials (STS) |
| `verbose_storage`, `accept_get_urls`, and `accept_storage_ids` on `GET /flows/{flowId}/segments` | A mandate for `If-None-Match` on writes |
| `tamsctl`: `--storage-id`, `--presigned`, `service storage-backends` | Orphan cleanup by bucket inventory |
| `tools/opentamsplay` and `tools/opentamsassemble`: no `s3://` case | Azure Blob, the GCS JSON API |
| Schema backports (`presigned`, `tags`), regeneration of `gen/api` | Versioned-bucket deletes in the GC (a separate issue) |
| Documentation corrections that this design found | A startup check of stored `storage_id` values |

## Documents that this change corrects

The analysis for this design found these documents out of date. The business logic model, section 12, gives each correction.

- `AGENTS.md` says that `make api-check` fails. It passes on `main`.
- `api/schemas/README.md` section 5 says that OpenTAMS does not set `min_presigned_url_timeout`. `GetService` sets it (`internal/httpx/handlers/root.go:33`).
- `docs/conformance.md` and `docs/requirements.md` say that `verbose_storage`, `accept_get_urls`, and `accept_storage_ids` are implemented. The handler did not apply them.
- The code cites `REQ-HTTP-22` and `INV-HTTP-04c`. No document defines them. BR-SB-42 replaces them.
- `docs/tamsctl-design-spec.md:108` gives the example `--accept-get-urls https`. No label is `https`.
