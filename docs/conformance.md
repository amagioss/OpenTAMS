# OpenTAMS Conformance to TAMS v8.0

This document tracks OpenTAMS's conformance to the [BBC TAMS v8.0 specification](https://bbc.github.io/tams/main/index.html), surface by surface. It is the authoritative answer to "is feature X usable today, and if not, when?" for evaluators and operators considering OpenTAMS for production.

The columns:

| Column | Meaning |
|---|---|
| **Status** | One of: `Implemented` (works as the spec defines), `Not implemented` (spec'd but not yet built; tracked for a future release), `Out of scope` (intentionally not in plan) |
| **Notes** | Where it differs from a naive reading of the spec, or where a known limitation lives |

Last reviewed against TAMS v8.0 on 2026-06-09, against OpenTAMS HEAD `38570fc`.

> **HEAD note.** HEAD is supported on every GET-able resource *and* subresource, returning the same headers as GET with no body. For brevity the tables below list HEAD only on collection/item endpoints; every item subresource (`tags`, `tags/{name}`, `description`, `label`, `read_only`, `flow_collection`, `max_bit_rate`, `avg_bit_rate`, and the `/` root, `/service`, `/service/storage-backends`) also answers HEAD.

---

## Service surface

| Endpoint | Status | Notes |
|---|---|---|
| `GET /tams/v1/` | Implemented | Returns service metadata (name, API version, supported formats, link header for paginatable resources). |
| `GET /tams/v1/service` | Implemented | Service info for capability discovery. Advertises `min_object_timeout` and `min_presigned_url_timeout`, both with the value of `OBJECT_STORE_PRESIGN_EXPIRY` (300 s or more). Both fields are TAMS 8.1 additions carried into the vendored 8.0 schemas (see [`api/schemas/README.md`](../api/schemas/README.md)). |
| `POST /tams/v1/service` | Not implemented | Spec allows updating service metadata. OpenTAMS serves service metadata as read-only today. |
| `GET /tams/v1/service/storage-backends` | Implemented | Lists configured storage backends; OpenTAMS exposes one (the configured S3-compatible bucket) per deployment. Multi-backend tenancy is Out of scope for v0.1.0. The item includes `id` (the effective storage ID: `OPENTAMS_OBJECT_STORE_ID`, or a UUID derived from `OBJECT_STORE_ENDPOINT` and `OBJECT_STORE_BUCKET`), `default_storage: true`, `label`, and `tags`. The tags are `_opentams_store_name` (the bucket) and `_opentams_endpoint_url` (only when `OBJECT_STORE_ENDPOINT` is set). See [ADR-0042](adr/0042-non-presigned-storage-urls-and-storage-backend-identity.md). |
| `GET /tams/v1/service/webhooks` | Not implemented | Webhook registration list/create. See [Real-time / streaming](#real-time--streaming). |
| `HEAD /tams/v1/service/webhooks` | Not implemented | As above. |
| `POST /tams/v1/service/webhooks` | Not implemented | Register a webhook. As above. |
| `GET /tams/v1/service/webhooks/{webhookId}` | Not implemented | Per-webhook read. As above. |
| `HEAD /tams/v1/service/webhooks/{webhookId}` | Not implemented | As above. |
| `PUT /tams/v1/service/webhooks/{webhookId}` | Not implemented | Replace a webhook registration. As above. |
| `DELETE /tams/v1/service/webhooks/{webhookId}` | Not implemented | Delete a webhook registration. As above. |

## Sources

| Endpoint | Status | Notes |
|---|---|---|
| `GET /tams/v1/sources` | Implemented | Filtering by `format`, `label`, `tag.{name}`, `tag_exists.{name}` query params; cursor pagination via `page` + `limit` query params + `X-Paging-NextKey` response header (mirrored as a non-canonical RFC 8288 `Link: <>; rel="next"; key="<cursor>"` for clients that prefer the standard header — see [pagination cursor format](#pagination-cursor-format) below). |
| `HEAD /tams/v1/sources` | Implemented | Returns the same `Link` header as `GET` for cursor-only callers. |
| `GET /tams/v1/sources/{sourceId}` | Implemented | |
| `HEAD /tams/v1/sources/{sourceId}` | Implemented | |
| `GET /tams/v1/sources/{sourceId}/tags` | Implemented | |
| `GET /tams/v1/sources/{sourceId}/tags/{name}` | Implemented | |
| `PUT /tams/v1/sources/{sourceId}/tags/{name}` | Implemented | |
| `DELETE /tams/v1/sources/{sourceId}/tags/{name}` | Implemented | |
| `GET /tams/v1/sources/{sourceId}/description` | Implemented | |
| `PUT /tams/v1/sources/{sourceId}/description` | Implemented | |
| `DELETE /tams/v1/sources/{sourceId}/description` | Implemented | |
| `GET /tams/v1/sources/{sourceId}/label` | Implemented | |
| `PUT /tams/v1/sources/{sourceId}/label` | Implemented | |
| `DELETE /tams/v1/sources/{sourceId}/label` | Implemented | |

> **Source lifecycle.** Per spec, Sources have no explicit create/delete endpoints. A Source is created implicitly by `PUT /flows/{flowId}` referencing it, and deleted implicitly when the last Flow referencing it is removed. OpenTAMS follows this model — there is intentionally no `POST /sources` or `DELETE /sources/{sourceId}`.

## Flows

| Endpoint | Status | Notes |
|---|---|---|
| `GET /tams/v1/flows` | Implemented | Filterable by `source_id`, `timerange`, `format`, `codec`, `label`, `tag.{name}`, `tag_exists.{name}`, `frame_width`, `frame_height`. Pagination as Sources. (No `mime_type` filter — the spec uses `codec`.) **`timerange` matches a flow if one of its segments overlaps the range, so a range inside a gap between segments does not match.** TAMS does not define "Flows that overlap". An empty `timerange` returns only flows with no segments, as TAMS says for this parameter ("An empty timerange returns Flows with no content"). A `timerange` that does not parse, or has a bound outside the `int64` nanosecond range, returns 400 `invalid-timerange`. |
| `HEAD /tams/v1/flows` | Implemented | Same filters as `GET`, including the empty-`timerange` rule. The upstream text for `HEAD /flows` omits that rule. OpenTAMS applies it, because HEAD returns the headers of GET. |
| `GET /tams/v1/flows/{flowId}` | Implemented, with a divergence | Supports `include_timerange` and `timerange` query params. **A `timerange` that does not parse returns 400 `invalid-timerange`. The upstream spec declares no 400 for this endpoint** (BR-CONV-09). Before this change, the server ignored the parameter and returned the flow unfiltered. |
| `HEAD /tams/v1/flows/{flowId}` | Implemented | |
| `PUT /tams/v1/flows/{flowId}` | Implemented | Create or replace. The Flow's `id` in the body must match the path. |
| `DELETE /tams/v1/flows/{flowId}` | Implemented | Synchronous. One transaction deletes the flow and its segments, and decreases `objects.ref_count` once for each deleted segment. On a read-only flow it returns 403 `read-only` and deletes nothing. The server creates no `flow-delete-request`. The request does not delete media bytes. The garbage collector (`opentams gc`) deletes them later ([design](design/internal-gc/README.md)). |
| `GET /tams/v1/flows/{flowId}/tags` | Implemented | |
| `GET /tams/v1/flows/{flowId}/tags/{name}` | Implemented | |
| `PUT /tams/v1/flows/{flowId}/tags/{name}` | Implemented | |
| `DELETE /tams/v1/flows/{flowId}/tags/{name}` | Implemented | |
| `GET /tams/v1/flows/{flowId}/description` | Implemented | |
| `PUT /tams/v1/flows/{flowId}/description` | Implemented | |
| `DELETE /tams/v1/flows/{flowId}/description` | Implemented | |
| `GET /tams/v1/flows/{flowId}/label` | Implemented | |
| `PUT /tams/v1/flows/{flowId}/label` | Implemented | |
| `DELETE /tams/v1/flows/{flowId}/label` | Implemented | |
| `GET /tams/v1/flows/{flowId}/read_only` | Implemented | |
| `PUT /tams/v1/flows/{flowId}/read_only` | Implemented | Setting `true` makes the Flow's segment list immutable; further `POST /segments` returns 409. |
| `GET /tams/v1/flows/{flowId}/flow_collection` | Implemented | |
| `PUT /tams/v1/flows/{flowId}/flow_collection` | Implemented | |
| `DELETE /tams/v1/flows/{flowId}/flow_collection` | Implemented | |
| `GET /tams/v1/flows/{flowId}/max_bit_rate` | Implemented | |
| `PUT /tams/v1/flows/{flowId}/max_bit_rate` | Implemented | |
| `DELETE /tams/v1/flows/{flowId}/max_bit_rate` | Implemented | |
| `GET /tams/v1/flows/{flowId}/avg_bit_rate` | Implemented | |
| `PUT /tams/v1/flows/{flowId}/avg_bit_rate` | Implemented | |
| `DELETE /tams/v1/flows/{flowId}/avg_bit_rate` | Implemented | |

## Segments

| Endpoint | Status | Notes |
|---|---|---|
| `GET /tams/v1/flows/{flowId}/segments` | Implemented, with a divergence | Query params: `timerange` (intersection filter), `object_id`, `reverse_order`, `verbose_storage`, `accept_get_urls`, `accept_storage_ids`, `presigned`, `include_object_timerange`, plus `page`/`limit` pagination. OpenTAMS applies `presigned`, `accept_get_urls`, `accept_storage_ids`, and `verbose_storage` to `get_urls`. A controlled segment gets a presigned URL and an unsigned URL of the default storage backend, presigned first. OpenTAMS signs a URL only if the response keeps it. **On an unknown flow OpenTAMS returns 404, where the spec asks for an empty list** (REQ-BEH-16) — see below. **A BYOS `get_urls` entry has `controlled: false` also in non-verbose output, and an empty `accept_storage_ids` gives 400** — see below. `Accept: text/event-stream` for streamed reads is **Not implemented**. |
| `HEAD /tams/v1/flows/{flowId}/segments` | Implemented | |
| `POST /tams/v1/flows/{flowId}/segments` | Implemented, with a divergence | Requires `X-Idempotency-Key` (REQ-IDEM-01). Body is a single segment or a JSON array of up to 1000. Per-segment failures come back as `flow-segment-bulk-failure`. **Overlapping timeranges reject the whole batch with 422 and no `failed_segments`, rather than the spec's first-wins ordering** (REQ-BEH-15). See [Deliberate divergences on this path](#deliberate-divergences-on-this-path). **A segment timerange must be bounded, non-empty, and start-inclusive, or the segment is a per-segment `invalid-timerange` failure** (ADR-0040). **A controlled segment (no `get_urls`) must use an object ID that `POST …/storage` allocated for the same flow, or one that is already registered, or the segment is a per-segment `object-not-allocated`, `object-wrong-flow`, or `object-deleting` failure** ([ADR-0041](adr/0041-track-storage-allocations-in-a-table.md)). See [Deliberate divergences on this path](#deliberate-divergences-on-this-path). |
| `DELETE /tams/v1/flows/{flowId}/segments` | Implemented | Bulk delete by query params (`timerange`, `object_id`). Synchronous: returns 204, and creates no `flow-delete-request`. Deletes only the segments that `timerange` covers completely, as the spec says. An empty `timerange` deletes nothing. |

### Deliberate divergences on this path

**Overlapping segments reject the whole batch.** TAMS asks an implementation to accept
the segments it can and report the rest per entry. OpenTAMS refuses the entire request
with a 422 `segment-overlap` ProblemDetails and persists nothing — within-batch and
against-existing overlaps alike. An overlap is a caller bug, and first-wins ordering
hides it behind a partially-applied write whose outcome depends on array order. The
rationale and the rejected alternatives are in
[ADR-0024](adr/0024-whole-batch-reject-on-segment-overlap.md).

*What breaks for a conformant client:* one that posts an overlapping batch and expects
`failed_segments` gets a 422 with none, and none of its segments land. Retry with a
corrected batch.

**`GET` on an unknown flow returns 404.** The spec asks for an empty list. OpenTAMS
distinguishes "this flow has no segments" from "this flow does not exist", because
silently returning `[]` for a mistyped flow id turns a client bug into a plausible
empty result.

*What breaks for a conformant client:* one that treats 404 as fatal must instead read it
as "no such flow". A client that polls for segments on a flow it created will never see
this.

**Per-segment failure entries carry an RFC 9457 subset, not the TAMS `error` object.**
Each `failed_segments[].error` is `type`/`title`/`detail` — the same vocabulary as every
other error in the API — rather than the upstream `type`/`summary`/`time`. Recorded in
[ADR-0023](adr/0023-rfc9457-problem-details-for-per-segment-failures.md).

*What breaks for a conformant client:* one written against the upstream TAMS schema looks
for `error.summary` and finds nothing. Because the field is required, that surfaces as a
missing-key error rather than an empty string. `error.time` and the optional
`error.traceback` are also gone; OpenTAMS never populated either meaningfully.

**Segment timeranges must be bounded, non-empty, and start-inclusive** ([ADR-0040](adr/0040-segment-timerange-invariants.md)). The segment schema accepts any
`TimeRange`. TAMS App Note 0012 describes a segment timerange as starting, inclusively, at
the first sample and ending at the last sample, and says that "samples don't generally
exist into infinity". OpenTAMS makes that description a rule. A segment timerange can be empty, have no start
or no end, or have an exclusive start. OpenTAMS reports such a segment in
`failed_segments` with type `invalid-timerange`, and processes the other segments in the
batch. OpenTAMS accepts an inclusive end, so `[0:0]` is valid.

*What breaks for a conformant client:* a client can register an open-ended segment such
as `[5:0_`, or a segment with an exclusive start such as `(0:0_10:0)`. That client gets
the segment back in `failed_segments`. Send a bounded range with an inclusive start.

**A controlled segment must use an allocated object ID** ([ADR-0041](adr/0041-track-storage-allocations-in-a-table.md)).
Upstream TAMS defines no allocation enforcement. OpenTAMS records each object ID that
`POST /flows/{flowId}/storage` issues. A segment with no `get_urls` must use an object ID
that has an allocation for the same flow, or an object ID that is already registered and
that the garbage collector did not claim. Else OpenTAMS reports the segment in
`failed_segments` with type `object-not-allocated`, `object-wrong-flow`, or
`object-deleting`, and processes the other segments in the batch. If all segments fail,
OpenTAMS changes nothing. A segment with `get_urls` (BYOS) needs no allocation.

*What breaks for a conformant client:* a client that registers a controlled segment with
an object ID that it did not get from `POST …/storage` on the same flow, or whose
allocation expired and was deleted, gets the segment back in `failed_segments`. Allocate
the ID on the flow, upload, then register. For `object-deleting`, use a new object ID.

**A BYOS `get_urls` entry has `controlled: false` in non-verbose output**
([ADR-0042](adr/0042-non-presigned-storage-urls-and-storage-backend-identity.md)).
Upstream non-verbose output has only `url`, `presigned`, and `label`, and an absent
`controlled` means `true`. Together these rules make a URL that a client registered
look controlled. OpenTAMS adds `controlled: false` to each BYOS entry, with or without
`verbose_storage`.

*What breaks for a conformant client:* nothing that reads `controlled` as the spec
defines it. A client that expects only `url`, `presigned`, and `label` in non-verbose
output finds one more field.

**An empty `accept_storage_ids` gives 400.** The parameter description says "Omit or
supply empty for no filtering". The parameter schema (`uuid-list.json`) rejects an
empty value, and the request validator applies the schema. OpenTAMS follows the
schema.

*What breaks for a conformant client:* a client that sends `accept_storage_ids=` to
mean "no filter" gets 400. Omit the parameter.

**Objects are not reclaimed on the delete request.** `DELETE /segments` removes metadata
and decrements the object ref-count inside its transaction. The garbage collector
(`opentams gc`) deletes the bytes later. See the note on garbage collection below.

## Storage allocation

| Endpoint | Status | Notes |
|---|---|---|
| `POST /tams/v1/flows/{flowId}/storage` | Implemented | Two modes: `{"limit": N}` (server picks `object_id`s) and `{"object_ids": [...]}` (client picks; idempotent across retries). The two are mutually exclusive — supplying both is 400. Both modes are capped at 100 objects per request; above that the request is rejected with 400 rather than truncated, so ask again for the rest. `limit` below 1 is also 400. `storage_id` selects the storage backend. An unknown `storage_id` is 400 `unknown-storage-id`, and an absent `storage_id` means the default backend. `presigned` (a backport, see below) selects a signed or an unsigned `put_url`. If `presigned` is absent, the `put_url` is signed. Presigned URL TTL is `OBJECT_STORE_PRESIGN_EXPIRY` (default 1h). OpenTAMS records each issued object ID as an allocation, with a lifetime of `OBJECT_STORE_PRESIGN_EXPIRY`. An unsigned `put_url` does not expire, but its allocation does. In `object_ids` mode, an ID that is registered is 400 `object-exists`, an ID allocated to a different flow is 400 `object-wrong-flow`, an ID that the garbage collector claimed is 400 `object-deleting`, and an ID allocated on the same flow to a different storage backend is 400 `object-wrong-storage`. One such ID fails the whole request. A second request for the same ID on the same flow and the same storage backend returns a new URL and a new expiry. After the expiry plus `GC_ALLOCATION_GRACE`, the garbage collector deletes the bytes of an allocation that no segment registered. Upstream TAMS defines no allocation record. |

**`presigned` on `POST /flows/{flowId}/storage` is a backport.** bbc/tams PR #222
(commit `4dee8f8`) added it after TAMS 8.0. The PR says: "Services SHOULD NOT
solely require the use of out-of-band credentials." OpenTAMS obeys this rule, because
presigned URLs stay the default. A `put_url` from `presigned: false` has no signature,
so the client must have its own credentials for the store. See
[ADR-0042](adr/0042-non-presigned-storage-urls-and-storage-backend-identity.md).

## Media objects

| Endpoint | Status | Notes |
|---|---|---|
| `GET /tams/v1/objects/{objectId}` | Not implemented | Media Object resource. GET returns the Flows that reference the object (`referenced_by_flows` reverse lookup), filterable via `flow_tag.{name}` / `flow_tag_exists.{name}` query params. Object metadata is currently reachable only via segments; the object-centric reverse lookup is not yet built. |
| `HEAD /tams/v1/objects/{objectId}` | Not implemented | As above. |
| `POST /tams/v1/objects/{objectId}/instances` | Not implemented | Register a Media Object instance (controlled instance, or add an uncontrolled URL). |
| `DELETE /tams/v1/objects/{objectId}/instances` | Not implemented | Delete a Media Object instance (by `storage_id` or `label`). |

## Flow delete requests

| Endpoint | Status | Notes |
|---|---|---|
| `GET /tams/v1/flow-delete-requests` | Not implemented | The endpoint is routed and returns 200 with an empty list. The server creates no flow delete request, because both delete endpoints are synchronous. An asynchronous delete is later work. It is separate from the garbage collector ([design](design/internal-gc/README.md), out of scope). |
| `HEAD /tams/v1/flow-delete-requests` | Not implemented | As above. |
| `GET /tams/v1/flow-delete-requests/{requestId}` | Not implemented | Returns 404 because no records are ever created. The endpoint shape is correct so client code that handles 404 will work unchanged once the asynchronous delete lands. |
| `HEAD /tams/v1/flow-delete-requests/{requestId}` | Not implemented | As above. |

## Health and operations

| Endpoint | Status | Notes |
|---|---|---|
| `GET /healthz` | Implemented | Liveness probe; never reaches storage, returns 200 if the process is up. |
| `GET /readyz` | Implemented | Readiness probe; checks DB connectivity, S3 reachability, and JWKS warm state. Returns a bare 200 or 503 with **no body** — use `/health/details` when you need to know which dependency is failing. |
| `GET /health/details` | Implemented | Verbose readiness response with per-dependency latency and status. Surface for operator dashboards; not for automated pollers. |
| `GET /metrics` | Implemented | Prometheus exposition. See [`docs/configuration.md`](configuration.md) for the metric naming conventions (community-portable `http_*` names; OpenTAMS-prefixed `opentams_*` for service-internal metrics). |

## Authentication

| Concern | Status | Notes |
|---|---|---|
| Bearer JWT, external OIDC issuer | Implemented | Configured via `AUTH_EXTERNAL_ISSUER_URL` + `AUTH_EXTERNAL_AUDIENCE`. JWKS rotation handled automatically by `pkg/jwtauth`. |
| Bearer JWT, optional internal OIDC issuer | Implemented | Configured via `AUTH_INTERNAL_*`. Useful for service-to-service traffic from the same trust domain (e.g. Kubernetes ServiceAccount tokens). |
| URL token auth (`url_token_auth`, `access_token` in query string) | Not implemented | Spec `securityScheme` for presigned-style URL access. OpenTAMS does not accept query-string tokens today. |
| HTTP Basic auth (`basic_auth`) | Not implemented | Spec `securityScheme`. OpenTAMS does not accept HTTP Basic credentials today. |
| Dev-mode auth (any token accepted) | Implemented | OpenTAMS-specific, not a TAMS `securityScheme`. Auto-selected when `APP_ENV=development` and external issuer is unconfigured. **Never** reaches production code paths — the production config-load path errors out without external auth configured. |
| Authorization (RBAC, scope mapping) | Out of scope | TAMS v8.0 does not specify authorisation; OpenTAMS authenticates only. Layer your own policy via a sidecar / mesh / API-gateway. |

## Real-time / streaming

| Concern | Status | Notes |
|---|---|---|
| Webhook registration (`/service/webhooks`, `/service/webhooks/{webhookId}`) | Not implemented | Spec nests webhooks under `/service/`. Registration config schema is `api/schemas/webhook.json` (`event_type` enum + delivery filters such as `accept_get_urls`, `accept_storage_ids`, `presigned`, `verbose_storage`). JSON schemas exist under `api/schemas/webhook-*.json` for forward compatibility, but the v1 OpenAPI spec (`api/opentams-api-v1.yaml`) deliberately excludes webhook paths — its header reads "This file covers Phase 1 scope only. Phase 2 features (webhooks, …)". No webhook routes are registered on the server. Clients that need notifications should poll segments by `timerange` until this lands. |
| Webhook event delivery (outbound payloads) | Not implemented | Spec defines 8 outbound event types in the OpenAPI top-level `webhooks:` section: `flows/created`, `flows/updated`, `flows/deleted`, `flows/segments_added`, `flows/segments_deleted`, `sources/created`, `sources/updated`, `sources/deleted`. `flows/segments_added` payloads additionally carry `get_urls`, gated by the registration's `accept_get_urls` / `accept_storage_ids` / `presigned` / `verbose_storage` options. None are emitted today. |
| `text/event-stream` for streamed segment reads | Not implemented | The OpenAPI spec calls it out; OpenTAMS supports the polling JSON path only today. |
| Live ingest hints (segment chunking, ts_offset semantics) | Implemented | The data shape is honoured; OpenTAMS does not enforce live-vs-archive distinctions, treats both uniformly. |

## Time-range format

> The rules in this section follow [ADR-0038](adr/0038-tams-timestamp-and-timerange-format.md)
> and [ADR-0039](adr/0039-timerange-stored-as-client-string-with-half-open-bounds.md).

OpenTAMS accepts the TAMS timestamp and time-range format from `timestamp.json`,
`timerange.json`, and App Note 0008:

- Timestamps are `{sign?}{seconds}:{nanoseconds}`. The sign applies to the whole value:
  `-1:500000000` is −1.5 s, and `-0:500000000` is −0.5 s.
- The parser accepts `[start_end)`, `[start_end]`, `(start_end)`, and `(start_end]`.
- The parser accepts one-sided ranges. `(5:0_` has no end, and `_10:0)` has no start.
  The parser ignores a marker next to an omitted timestamp.
- A missing marker next to a timestamp means inclusive: `0:0_10:0` is `[0:0_10:0]`. App
  Note 0008 does not say this. OpenTAMS follows the BBC `mediatimestamp` library.
- The parser accepts instantaneous ranges: `[10:0]` and `10:0`.
- `_` is eternity. `()` is empty. A range whose end is before its start, or whose equal
  ends have an exclusive marker, is also empty.
- An instant is a whole nanosecond. A range that contains no whole nanosecond, such as
  `(0:0_0:1)`, is empty. The BBC `mediatimestamp` library treats time as continuous and
  calls that range non-empty. The difference applies only to exclusive ranges narrower
  than two nanoseconds.

In a query, an empty range matches nothing: `GET` segments returns an empty list,
`DELETE` deletes nothing, and `GET /flows?timerange=` returns only flows with no segments.
The `GET /flows` rule comes from the `timerange` query parameter of that endpoint in the
upstream `TimeAddressableMediaStore.yaml`: "An empty timerange returns Flows with no
content".
For a segment timerange, see the rule under [Segments](#segments).

OpenTAMS returns every time string that a client sends (`timerange`, `ts_offset`,
`object_timerange`, `last_duration`) exactly as sent. Values the server derives, such as a flow's
`timerange` and `X-Paging-Timerange`, use a canonical form with `[ts]` for an
instantaneous range. OpenTAMS compares timeranges at nanosecond resolution on the TAI
timeline from 1677-09-21T00:12:43.145224192 to 2262-04-11T23:47:16.854775807, which is
the `int64` nanosecond range (`-9223372036:854775808` to `9223372036:854775807`).
OpenTAMS rejects a bound outside that span with
`invalid-timerange`.

See `internal/timerange/timerange.go` for the parser, and
`internal/timerange/*_test.go` for the accepted and rejected shapes.

## Tag names

Tag names are free-form strings and travel in the path: `/flows/{flowId}/tags/{name}`.
Percent-encode any character that is not safe in a path segment.

One known defect: **a tag name containing a literal `%` cannot be addressed**. The router
percent-decodes the path segment and the parameter binder then decodes it a second time,
so `%25` arrives as `%`, fails to parse as an escape, and the request is rejected with
`400`. By the same double decode, a name containing a literal `%20` is folded to a space.
Names are otherwise unrestricted, and a literal `+` is preserved.

## Pagination cursor format

OpenTAMS surfaces pagination through two parallel response headers:

- **`X-Paging-NextKey`** — opaque cursor string. Pass it back as the `page` query parameter on the next request (the spec's canonical cursor param name).
- **`Link`** — a non-canonical RFC 8288 form: `<>; rel="next"; key="<cursor>"`. The URI slot is empty (`<>`) and the cursor lives in the `key=` parameter. Real RFC 8288 puts the next URL inside the angle brackets; OpenTAMS uses the non-canonical shape so the same pagination model works for cursor-based callers without rebuilding the full URL on the server.

Both headers carry the same cursor. Use whichever your client library prefers. Companion headers `X-Paging-Limit`, `X-Paging-Count`, and `X-Paging-ReverseOrder` describe the page itself.

`X-Paging-NextKey` and `Link` are **absent** on the last page — their presence is the signal that another page exists. Test for presence, not for an empty value. The companion headers behave the other way: `X-Paging-Limit`, `X-Paging-Count`, `X-Paging-Timerange`, and `X-Paging-Reverse-Order` are always sent, including at zero values, so a client never has to distinguish "absent" from "zero".

## JSON response encoding

Response bodies are encoded with Go's `encoding/json` defaults, which **HTML-escape** the characters `&`, `<`, and `>` as the unicode escapes `\u0026`, `\u003c`, and `\u003e`. This is most visible in presigned object-store URLs, whose signed query strings are full of `&` — they come back as `...X-Amz-Date=...\u0026X-Amz-Expires=...`.

This is **valid JSON**. Every conforming parser decodes the escapes back to `&`/`<`/`>` transparently — browsers, `jq`, Postman's *Pretty* view, any SDK, and `tamsctl -o yaml`/`-o table`. It only surprises consumers that read the **raw bytes**: `curl` output piped to a file, or copy-pasting from a *Raw* response view, where a literal `\u0026` is not directly usable in a shell.

To get a usable URL from raw output, pipe through a JSON parser rather than copying the escaped string:

```bash
curl -s -H "Authorization: Bearer <token>" "<endpoint>/flows/<id>/segments?...presigned=true" \
  | jq -r '.[0].get_urls[0].url'
```

`tamsctl -o json` decodes the escapes for you, so its output is copy-paste ready.

The escaping originates in the oapi-codegen strict-server response encoders. It is intentionally left as-is — see the maintainer note in [`docs/development/codebase.md`](development/codebase.md) for why we don't change the server.

## Metadata schemas

| Schema (under `api/schemas/`) | Status | Notes |
|---|---|---|
| `flow-core.json` (common Flow fields) | Implemented | |
| `flow-{video,audio,data,image,multi}.json` (per-format specialisations) | Implemented | All five format variants validated by oapi-codegen-generated request types. |
| `flow-collection.json` | Implemented | Multi-flow grouping for synchronised playback. |
| `flow-segment.json`, `flow-segment-post-body.json`, `flow-segment-post.json` | Implemented | |
| `flow-segment-bulk-failure.json` | Implemented | Returned by `POST /segments` when partial failure occurs. |
| `flow-storage-post.json`, `flow-storage.json` | Implemented | Storage-allocation request and response shapes. |
| `source.json`, `object-core.json`, `object.json` | Implemented | |
| `tags.json`, `timerange.json`, `timestamp.json` | Implemented | |
| `error.json` | Implemented, partially populated | Every 4xx/5xx response carries the correct status and `Content-Type: application/problem+json`. The body is filled in on the segments paths only; other handlers return a bare `{}` — see [Error bodies](#error-bodies) below. Note this is the OpenTAMS `ProblemDetails` mapping; the upstream TAMS `error` object itself is used by no response OpenTAMS serves. |
| `webhook-*.json` | Not implemented | Schemas present in spec; handlers stubbed (see Real-time / streaming above). |
| `mime-type.json`, `content-format.json`, `container-mapping.json` | Implemented | Validation only; OpenTAMS does not interpret or transcode based on these. MXF container-mapping pass-through — the field is stored and returned, but no MXF-specific business rules are enforced today (Phase 2). |
| `service.json`, `service-post.json`, `storage-backend.json`, `storage-backends-list.json` | Implemented | `storage-backend.json` carries `tags`, a backport from bbc/tams commit `c56e3dd` (see [`api/schemas/README.md`](../api/schemas/README.md)). The ADR-0055 tag filters are not implemented: the contract does not declare `tag.*` or `tag_exists.*` on `/service/storage-backends`, or `storage_backend_tag.*` or `storage_backend_tag_exists.*` on segments, and the server ignores them. |
| `event-stream-common.json` | Not implemented | Used only by `text/event-stream` paths, none of which are built yet. |
| `http-request.json` | Implemented | The HTTP-action descriptor type used by `flow-storage.json` for the `put_url` field (and by Phase 2 webhook delivery records once that surface lands). Carries the URL, method, and any required headers/body for a client-side HTTP action. |
| `deletion-request.json` | Not implemented | Schema exists; the asynchronous delete lifecycle that uses it is not built. |

## Error bodies

**Most error responses are an empty problem document.** OpenTAMS returns the correct HTTP
status and `Content-Type: application/problem+json` on every error, but only the segments
handlers populate the body. The other 123 error sites — `internal/httpx/handlers/flows.go`
(77), `sources.go` (38), `storage.go` (4), `unimplemented.go` (2) — serialise as `{}`,
with no `type`, `title`, `status`, `detail`, `instance`, or `request_id`.

*What breaks for a conformant client:* status-code handling works everywhere. Anything
that reads the body — matching on the `type` URI, showing `detail` to a user, correlating
by `request_id` — works on `/flows/{flowId}/segments` and gets nothing elsewhere. A client
should treat the problem document as best-effort and fall back to the status code.

This is a gap, not a deliberate divergence: the `ProblemDetails` schema, the type
catalogue in `internal/apperror`, and the middleware that renders them all exist and are
used by the segments path. The remaining handlers were written against the generated
empty-response types and never updated.

**A malformed path UUID is answered three different ways.** There is no single rule:

| Path | Verb | Response |
|---|---|---|
| `/sources/{sourceId}` | all | 404, empty body |
| `/flows/{flowId}` | GET, HEAD, DELETE | 404, empty body |
| `/flows/{flowId}` | PUT | 400, empty body |
| `/flows/{flowId}/segments` | GET | 400 `invalid-uuid`, populated body |
| `/flows/{flowId}/segments` | HEAD | 400, empty body |
| `/flows/{flowId}/segments` | POST, DELETE | 404, populated body |

*What breaks for a conformant client:* a client that sends a mistyped id cannot infer
from the status whether the id was malformed or the resource was absent, and the answer
changes per endpoint. Treat 400 and 404 on these paths as equally likely for a bad id,
and validate ids client-side rather than relying on the distinction.

Five catalogued type URIs are likewise never emitted by any handler:
`storage-mode-conflict`, `not-acceptable`, `request-too-large`, `rate-limited`, and
`dependency-unavailable`. The conditions they describe either cannot arise (no rate
limiter, no content negotiation) or surface as a generic 500.

## Scope and what is not yet built

OpenTAMS targets the full TAMS v8.0 surface. Two distinct kinds of "not done" appear above:

- **`Not implemented`** — spec features we intend to build but haven't yet. Today this covers media objects (`/objects/{objectId}`, `/objects/{objectId}/instances`), webhook registration and event delivery (`/service/webhooks*`), `POST /service`, `text/event-stream` streamed reads, the flow-delete-request lifecycle (asynchronous delete), and the `url_token_auth` / `basic_auth` security schemes.
- **`Out of scope`** — spec features we believe are genuinely outside what TAMS asks of an implementer, not "we didn't get to it" (e.g. authorisation/RBAC, multi-backend tenancy).

Two operational capabilities are not TAMS surfaces, so neither appears in the tables
above:

- **Garbage collection.** `opentams gc` deletes the bytes of released objects and of
  expired allocations ([configuration](configuration.md#garbage-collection-internalgc),
  [runbooks](runbooks/gc.md)). It does not find bytes that have no row and no allocation,
  for example bytes uploaded before the GC release. Such bytes stay until deleted by hand.
  Do not substitute an S3 lifecycle policy — it cannot see cross-flow references and will
  delete live data.
- **Rate limiting and request body-size limits are absent.** OpenTAMS has no rate limiter, returns
  no 429, and sets no `Retry-After`. Put a limiter in front of the service (ingress
  controller or API gateway) if you need one.

If you find a row marked `Out of scope` that you think OpenTAMS should support, please open an issue: the dialogue is the contribution.

## Reporting a deviation

If OpenTAMS misbehaves against the TAMS v8.0 specification — wrong status code, wrong field shape, missing header, etc. — file it as a bug with the **TAMS v8.0 spec section number** and the request/response shape that demonstrates the deviation. The bug template ([`.github/ISSUE_TEMPLATE/bug_report.yml`](../.github/ISSUE_TEMPLATE/bug_report.yml)) prompts for both. Spec deviations are the highest-priority class of bug we accept.
