---
unit: storage backend ID and non-presigned URLs
stage: Functional Design
status: Draft
---

# Business Logic Model — storage backend ID and non-presigned URLs

This document gives the package layout, the Go types, the algorithms, the schema backport, and each changed file. The names of packages, files, types, functions, and fields in this document are binding. Use them as written, so that the tests in [`test-plan.md`](test-plan.md) and the other documents agree with the code.

Line numbers refer to `main` at commit `bbcedb5`.

## 1. Package layout

| Path | Change |
|---|---|
| `internal/storagebackend/storagebackend.go` | New. `EffectiveID`, `IDSource`, `URLs`, `Backend`, `Registry`, `NewRegistry`, `FromConfig`, and the constants (section 2.2). |
| `internal/storagebackend/storagebackend_test.go` | New. Unit tests (test plan section 2). |
| `internal/config/config.go` | Endpoint normalisation, override format check, no default for `OPENTAMS_OBJECT_STORE_ID` (section 3). |
| `internal/config/endpoint.go` | New. `normalizeEndpoint` (section 3.2). |
| `internal/objectstore/objectstore.go` | New URL methods, base URL at construction, `EndpointFromSDK`. `GenerateUploadURL`, `GenerateDownloadURL`, `BackendInfo`, `DownloadURLOpts`, and `DownloadURLSet` are removed (section 4). |
| `internal/service/storage/storage.go` | `storage_id` and `presigned` (section 5). The mapping of `object-wrong-storage` (section 5.4). |
| `internal/metastore/allocations.go` | The storage check of a re-request (section 5.3). |
| `internal/apperror/apperror.go` | `ErrUnknownStorageID` and `ErrObjectWrongStorage` (section 6). |
| `internal/httpx/handlers/handler.go` | The registry in place of `objects` (section 7.1). |
| `internal/httpx/handlers/storage.go` | Request mapping, response `presigned`, log fields (section 7.2). |
| `internal/httpx/handlers/segments.go` | The projection of BR-SB-40 to BR-SB-48 (section 7.3). |
| `internal/httpx/handlers/root.go` | `GetStorageBackends` from the registry (section 7.4). |
| `internal/httpx/conversion/segment.go` | The mirror struct `getUrlEntry` gets `Tags` (section 8.3). |
| `internal/httpx/conversion/tags.go` | New. `TagsFromStrings`, which builds the tag values for `handlers.New` (section 7.1). |
| `cmd/opentams/setup.go` | `openBackends`, with the WARN of BR-SB-09 (section 9.1). |
| `cmd/opentams/serve.go`, `cmd/opentams/gc.go` | Wiring through the registry (section 9). |
| `internal/tamsctl/client.go`, `cmd/tamsctl/segment.go`, `cmd/tamsctl/storage.go`, `cmd/tamsctl/service.go` (new), `cmd/tamsctl/root.go` | Section 10 |
| `tools/opentamsplay/main.go`, `tools/opentamsassemble/main.go` | Section 11 |
| `api/schemas/*.json`, `api/opentams-api-bundled.yaml`, `gen/api/*` | Section 8 |

Import rules:

- `internal/storagebackend` imports `internal/config` and `github.com/google/uuid`. It does not import `internal/objectstore`. The interface `storagebackend.URLs` decouples them.
- `internal/objectstore` does not import `internal/storagebackend`.
- `internal/httpx/conversion` does not import `internal/storagebackend` (the depguard rule `conversion-is-pure` in `.golangci.yml` keeps conversion a pure leaf, and this change keeps the same intent).
- `internal/objectstore/objectstore_legacy.go` has the build tag `legacy_objectstore` and is kept "for git-history reference only" (line 4). Do not change it. The brainstorm said to change it. That was wrong.

## 2. Package `internal/storagebackend`

### 2.1 Purpose

The package holds the identity and the metadata of each storage backend, and the registry. All callers get a backend from the registry (BR-SB-06).

*Decision: a new package, not `internal/objectstore`. Rationale: `objectstore` is the S3 adapter for one bucket. The registry holds TAMS concepts (ID, label, tags, default) for all backends, and a later backend can use a different adapter. The callers depend on the interface `URLs`, so `objectstore` stays a leaf. Rejected: the registry in `objectstore` (one package less, but the registry moves when a second store type arrives).*

### 2.2 Types and functions

```go
package storagebackend

const (
	StoreTypeHTTPObjectStore = "http_object_store"
	TagStoreName             = "_opentams_store_name"
	TagEndpointURL           = "_opentams_endpoint_url"
)

// IDSource says how the effective ID was made (BR-SB-01, BR-SB-07).
type IDSource string

const (
	IDSourceDerived  IDSource = "derived"
	IDSourceOverride IDSource = "OPENTAMS_OBJECT_STORE_ID"
)

// idNamespace is the value of storageBackendNS today
// (internal/httpx/handlers/root.go:17). Do not change it.
var idNamespace = uuid.MustParse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")

// EffectiveID implements BR-SB-01. endpoint is the normalised endpoint
// (BR-SB-04), or "" when OBJECT_STORE_ENDPOINT is not set. override is
// already valid (config.Load checks BR-SB-02).
func EffectiveID(override, endpoint, bucket string) (string, IDSource)

// URLs is the URL surface of one backend. *objectstore.S3Store
// satisfies it.
type URLs interface {
	ObjectURL(objectID string) string
	PresignGetURL(ctx context.Context, objectID string) (string, error)
	PresignPutURL(ctx context.Context, objectID, contentType string) (string, error)
}

// Backend is one storage backend. The values do not change after
// FromConfig returns.
type Backend struct {
	ID           string
	IDSource     IDSource
	Label        string
	Provider     string
	Region       string
	StoreProduct string
	StoreType    string
	Tags         map[string]string
	URLs         URLs
}

// Registry holds the backends by ID and the default ID. It is safe for
// concurrent use, because no method changes it after NewRegistry.
type Registry struct {
	byID      map[string]*Backend
	ordered   []*Backend // sorted by ID
	defaultID string
}

// NewRegistry returns an error if def is nil, if a backend has an empty
// ID or nil URLs, or if two backends have the same ID.
func NewRegistry(def *Backend, others ...*Backend) (*Registry, error)

func (r *Registry) Default() *Backend
func (r *Registry) Lookup(id string) (*Backend, bool)
func (r *Registry) All() []*Backend // sorted by ID; the caller must not change the slice
func (r *Registry) IsDefault(id string) bool

// FromConfig builds the registry of this change: one backend, which is
// the default. cfg must come from config.Load.
func FromConfig(cfg *config.Config, urls URLs) (*Registry, error)
```

### 2.3 `EffectiveID`

```
if override != "":
    return override, IDSourceOverride
return uuid.NewSHA1(idNamespace, []byte(endpoint + "/" + bucket)).String(), IDSourceDerived
```

### 2.4 `FromConfig`

```
id, src := EffectiveID(cfg.ObjectStoreID, cfg.ObjectStoreEndpoint, cfg.ObjectStoreBucket)
tags := map[string]string{TagStoreName: cfg.ObjectStoreBucket}
if cfg.ObjectStoreEndpoint != "":
    tags[TagEndpointURL] = cfg.ObjectStoreEndpoint
b := &Backend{
    ID: id, IDSource: src,
    Label: cfg.StorageBackendProvider + "." + cfg.ObjectStoreRegion + ":" + cfg.StorageBackendProduct + ":opentams",
    Provider: cfg.StorageBackendProvider, Region: cfg.ObjectStoreRegion,
    StoreProduct: cfg.StorageBackendProduct, StoreType: StoreTypeHTTPObjectStore,
    Tags: tags, URLs: urls,
}
return NewRegistry(b)
```

## 3. Configuration (`internal/config`)

### 3.1 Changes in `Load`

| Line | Today | Change |
|---|---|---|
| 106 | `c.ObjectStoreEndpoint = getString("OBJECT_STORE_ENDPOINT", "")` | No change in the read. The validation block replaces the value with the normalised value. |
| 111 | `c.ObjectStoreID = getString("OPENTAMS_OBJECT_STORE_ID", "default")` | Default `""` |
| after 175 (required fields) | — | Add the two checks that follow |

```go
if c.ObjectStoreEndpoint != "" {
	n, err := normalizeEndpoint(c.ObjectStoreEndpoint)
	if err != nil {
		errs = append(errs, err)
	} else {
		c.ObjectStoreEndpoint = n
	}
}
if c.ObjectStoreID != "" && !tamsUUIDPattern.MatchString(c.ObjectStoreID) {
	errs = append(errs, fmt.Errorf(
		"OPENTAMS_OBJECT_STORE_ID: must be a lowercase UUID of version 1 to 5 (the TAMS uuid format), got %q",
		c.ObjectStoreID))
}
```

```go
// tamsUUIDPattern is the pattern of api/schemas/uuid.json.
var tamsUUIDPattern = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
```

The field comment of `ObjectStoreEndpoint` says that `Load` normalises the value (BR-SB-04).

### 3.2 `normalizeEndpoint` (`internal/config/endpoint.go`)

```go
var errEndpoint = errors.New("OBJECT_STORE_ENDPOINT: must be an absolute http or https URL " +
	"with a host and an optional port, and no path, query, fragment, or user information")

func normalizeEndpoint(raw string) (string, error)
```

```
u, err := url.Parse(raw)
if err != nil: return "", errEndpoint          // never wrap err: its text contains raw
scheme := lower(u.Scheme)
if scheme not in {"http", "https"}: return "", errEndpoint
if u.Opaque != "" or u.User != nil or u.Hostname() == "" or
   (u.Path != "" and u.Path != "/") or u.RawQuery != "" or u.ForceQuery or
   u.Fragment != "": return "", errEndpoint
host := lower(u.Hostname())
port := u.Port()
if (scheme == "http" and port == "80") or (scheme == "https" and port == "443"): port = ""
if host contains ":": host = "[" + host + "]"     // IPv6
if port != "": host = host + ":" + port
return scheme + "://" + host, nil
```

`url.Parse` errors contain the input. Do not return them or wrap them (BR-SB-71).

## 4. Object store (`internal/objectstore/objectstore.go`)

### 4.1 Types

```go
// Store is the full object-store interface.
type Store interface {
	ObjectURL(objectID string) string
	PresignGetURL(ctx context.Context, objectID string) (string, error)
	PresignPutURL(ctx context.Context, objectID, contentType string) (string, error)
	DeleteObjects(ctx context.Context, ids []string) ([]DeleteResult, error)
	HealthCheck(ctx context.Context) error
}

type S3Store struct {
	client  s3API
	presign presignAPI
	bucket  string
	expiry  time.Duration
	baseURL string // BR-SB-30; no trailing "/"
	// sdkEndpoint is true when OBJECT_STORE_ENDPOINT is empty and the
	// AWS SDK settings supplied the endpoint (BR-SB-09).
	sdkEndpoint bool
}

// EndpointFromSDK reports whether the AWS SDK settings supplied the
// endpoint of the client (BR-SB-09).
func (s *S3Store) EndpointFromSDK() bool
```

Remove `BackendInfo` (54-59), `DownloadURLOpts` (65-67), `DownloadURLSet` (73-78), `GenerateUploadURL` (185-200), `GenerateDownloadURL` (202-238), and the field `backend`. Remove `NewWithBackendInfo` (171-183). Add the test constructor:

```go
// NewForTest builds an S3Store over fakes. baseURL is the value that
// NewS3Store resolves in production.
func NewForTest(client s3API, presign presignAPI, bucket, baseURL string, expiry time.Duration) *S3Store
```

`NewWithBackend` (167-169) stays for the `DeleteObjects` tests.

### 4.2 `NewS3Store`

After `client := s3.NewFromConfig(awsCfg, s3Opts...)` (line 145), resolve the base URL:

```go
base, err := resolveBaseURL(context.Background(), client, cfg.ObjectStoreBucket)
if err != nil {
	return nil, fmt.Errorf("objectstore: resolve bucket URL: %w", err)
}
```

```go
func resolveBaseURL(ctx context.Context, client *s3.Client, bucket string) (string, error) {
	o := client.Options()
	ep, err := s3.NewDefaultEndpointResolverV2().ResolveEndpoint(ctx, s3.EndpointParameters{
		Bucket:         aws.String(bucket),
		Region:         aws.String(o.Region),
		Endpoint:       o.BaseEndpoint,
		ForcePathStyle: aws.Bool(o.UsePathStyle),
		UseFIPS:        aws.Bool(o.EndpointOptions.UseFIPSEndpoint == aws.FIPSEndpointStateEnabled),
		UseDualStack:   aws.Bool(o.EndpointOptions.UseDualStackEndpoint == aws.DualStackEndpointStateEnabled),
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(ep.URI.String(), "/"), nil
}
```

`cfg.ObjectStoreEndpoint` is already normalised (section 3), and `NewS3Store` uses it as `BaseEndpoint` with `UsePathStyle = true`, as today (lines 136-142).

After the client is built, set `sdkEndpoint` to `cfg.ObjectStoreEndpoint == "" && client.Options().BaseEndpoint != nil`. The SDK puts an endpoint from `AWS_ENDPOINT_URL`, `AWS_ENDPOINT_URL_S3`, or the AWS config file in `client.Options().BaseEndpoint` (`resolveBaseEndpoint` in `service/s3` v1.99.1, `endpoints.go:214-229`). `NewS3Store` does not log. `NewForTest` sets `sdkEndpoint` to false.

### 4.3 Methods

```go
// ObjectURL implements BR-SB-30 and BR-SB-32.
func (s *S3Store) ObjectURL(objectID string) string {
	return s.baseURL + "/" + httpbinding.EscapePath(objectID, false)
}

// PresignGetURL: the body of GenerateDownloadURL lines 225-236 today.
func (s *S3Store) PresignGetURL(ctx context.Context, objectID string) (string, error)

// PresignPutURL: the body of GenerateUploadURL lines 187-199 today.
func (s *S3Store) PresignPutURL(ctx context.Context, objectID, contentType string) (string, error)
```

Each presign method returns an error that wraps `ErrInvalidInput` if `s.presign` is nil, as today.

## 5. Storage service (`internal/service/storage/storage.go`)

### 5.1 Types

```go
// AllocateRequest: Limit and ObjectIDs as today.
type AllocateRequest struct {
	Limit     *int
	ObjectIDs []string
	StorageID string // "" selects the default backend (BR-SB-20)
	Presigned bool   // false gives unsigned put_urls (BR-SB-21)
}

type MediaObject struct {
	ObjectID    string
	PutURL      string
	ContentType string
	Presigned   bool
}

type AllocateResult struct {
	StorageID string // the selected backend (BR-SB-25)
	Objects   []MediaObject
}

type StorageService interface {
	AllocateStorage(ctx context.Context, flowID uuid.UUID, req AllocateRequest) (AllocateResult, error)
}

func New(store FlowReader, backends *storagebackend.Registry, m *service.AppServiceMetrics, allocTTL time.Duration) StorageService
```

Remove the interface `ObjectStore` (lines 27-31) and the fields `obj` and `storageID`. Add the field `backends *storagebackend.Registry`.

### 5.2 `AllocateStorage`

Steps 1 to 4 are the existing steps (lines 98-121): get the flow, the read-only check, the size check, the content type. Then:

```
b := backends.Default()
if req.StorageID != "":
    b, ok = backends.Lookup(req.StorageID)
    if !ok: return AppError(ErrUnknownStorageID, detail of BR-SB-70)
ids := the existing ID list (lines 123-129)
for each id:
    if req.Presigned: u, err = b.URLs.PresignPutURL(ctx, id, contentType)
    else:             u = b.URLs.ObjectURL(id)
    append MediaObject{id, u, contentType, req.Presigned}
AllocateObjects(... StorageID: b.ID ...)          // BR-SB-22
return AllocateResult{StorageID: b.ID, Objects: ...}
```

`AllocateObjects` gets `b.ID`, also in `object_ids` mode. Thus an absent `storage_id` gives the ID of the default backend to the storage check of section 5.3 (the strict reading of BR-SB-24).

The metrics (`observe`) do not change. The new errors have the codes `unknown-storage-id` and `object-wrong-storage` in the error counter label.

### 5.3 The storage check of a re-request (`internal/metastore/allocations.go`)

Add `ErrObjectWrongStorage = errors.New("metastore: object is allocated to a different storage backend")` next to `ErrObjectWrongFlow` (line 27).

In `allocateRequested` (lines 74-111), add one condition to the `WHERE` of the upsert (lines 88-93):

```sql
INSERT INTO allocations (id, flow_id, storage_id, expires_at)
VALUES ($1, $2, $3, now() + make_interval(secs => $4))
ON CONFLICT (id) DO UPDATE
    SET expires_at = EXCLUDED.expires_at
    WHERE allocations.flow_id = EXCLUDED.flow_id
      AND allocations.storage_id = EXCLUDED.storage_id
      AND allocations.deleting = false
RETURNING id
```

The `SET` does not change: a re-request never writes `storage_id`. If the upsert returns no row, replace the read of `deleting` (lines 103-110) with a read of the three columns, and apply the sequence of BR-SB-24:

```
SELECT flow_id, storage_id, deleting FROM allocations WHERE id = $1
if deleting:                 return &ObjectError{ID: id, Err: ErrObjectDeleting}
if flow_id != p.FlowID:      return &ObjectError{ID: id, Err: ErrObjectWrongFlow}
                             return &ObjectError{ID: id, Err: ErrObjectWrongStorage}
```

PostgreSQL locks the conflicting row also when the `WHERE` of `ON CONFLICT DO UPDATE` is false. Thus the `SELECT` in the same transaction reads the state that made the upsert fail. `allocations.storage_id` is `NOT NULL` (`migrations/000006_allocations_and_deleting.up.sql:14`), so the comparison never gives NULL.

### 5.4 Error mapping (`internal/service/storage/storage.go`)

In `mapAllocateError` (lines 160-175), add a case after `ErrObjectWrongFlow` (lines 168-169):

```go
case errors.Is(oe.Err, metastore.ErrObjectWrongStorage):
	return apperror.New(apperror.ErrObjectWrongStorage, fmt.Sprintf("object_id %q is allocated to a different storage backend; use a new object_id", oe.ID))
```

## 6. Errors (`internal/apperror/apperror.go`)

Add `ErrUnknownStorageID ErrorCode = "unknown-storage-id"` and `ErrObjectWrongStorage ErrorCode = "object-wrong-storage"` after `ErrObjectDeleting` (line 30). Add `ErrUnknownStorageID: {400, "Unknown Storage ID"}` and `ErrObjectWrongStorage: {400, "Object Allocated to Another Storage Backend"}` to the table of status and title (after line 64). The type URI comes from `typeURIBase` (line 7). Update the tables of `internal/apperror/apperror_test.go`.

## 7. Handlers (`internal/httpx/handlers`)

### 7.1 `Handler` and `New` (`handler.go`)

Replace the field `objects objectstore.Store` (line 37) and the parameter `objects objectstore.Store` (line 49) with `backends *storagebackend.Registry`. `New` also makes these values one time (BR-SB-12):

```go
// backendView holds the shared field values of controlled get_urls
// entries for one backend.
type backendView struct {
	label        *string
	storageID    *api.Uuid
	provider     *string
	region       *string
	storeProduct *string
	storeType    *api.FlowSegmentGetUrlsStoreType
	tags         *api.Tags // conversion.TagsFromStrings(Backend.Tags)
}

// fields of Handler
views              map[string]backendView // by backend ID
storageBackendList api.StorageBackendsList
```

Entries share the pointers of a `backendView`. No code changes the values after `New`.

`New` builds the tags of each backend with `conversion.TagsFromStrings(b.Tags)` (`internal/httpx/conversion/tags.go`). The invariant test `Test_SCN_HTTP_41_HandlerDoesNotCallApiUnion` (INV-HTTP-11, `internal/httpx/handlers/depguard_test.go`) forbids union helpers such as `FromTags0` in handler code. Thus the union call is in `internal/httpx/conversion`. `TagsFromStrings` builds each tag value with `FromTags0`. `Backend.Tags` holds plain strings. Do not use `api.NewTagsAdditionalProperties`: it takes JSON that is already encoded (`gen/api/helpers.go:18`), and a plain string is not valid JSON.

```go
// internal/httpx/conversion/tags.go
func TagsFromStrings(m map[string]string) api.Tags {
	tags := make(api.Tags, len(m))
	for k, v := range m {
		var p api.Tags_AdditionalProperties
		checkGeneratedInvariant(p.FromTags0(v))
		tags[k] = p
	}
	return tags
}
```

Rule A: `handlers.New` accepts `nil` for each dependency. A handler method uses a dependency only on the code path that needs it. It never uses one in shared setup that runs for every request. Today `New` stores each dependency and uses none (`handler.go:40-65`). Only a nil `log` gets `zap.NewNop()`. Many handler tests pass `nil` for `objects` (for example `internal/httpx/handlers/flows_test.go:22`).

`New` builds `views` and `storageBackendList` only when the registry is not nil. With a nil registry, `views` is empty and `GetStorageBackends` returns an empty list. The methods of `Registry` get no nil-receiver handling. A test that calls `GetStorageBackends` or reads controlled `get_urls` gives a registry.

### 7.2 `PostFlowStorage` (`storage.go`)

- Map the request (lines 38-41): `StorageID` from `req.Body.StorageId` (empty if nil). `Presigned` is `req.Body.Presigned == nil || *req.Body.Presigned`.
- Response items: the mirror struct at lines 57-60 gets `Presigned *bool` (section 8.3). Set it to a pointer to `true` when `o.Presigned` is true. Else leave it nil.
- Log line (line 70): `log.Info("storage allocated", zap.Int("count", n), zap.String("storage_id", res.StorageID), zap.Bool("presigned", allocReq.Presigned))`.

### 7.3 `get_urls` projection (`segments.go`)

`GetFlowSegments` (line 88) passes `params` (a `domain.ListParams`) to `projectSegmentURLs` in place of `params.Presigned`.

```go
// urlFilter holds the get_urls filters of one request (BR-SB-41).
type urlFilter struct {
	presigned  *bool
	labels     []string // nil: no label filter
	storageIDs []string // empty: no storage ID filter
	verbose    bool
}

func newURLFilter(p domain.ListParams) urlFilter

// controlled returns which controlled entries survive for backend b.
func (f urlFilter) controlled(b *storagebackend.Backend) (keepPresigned, keepUnsigned bool)

// keepBYOS reports whether a BYOS entry with this label survives (BR-SB-45).
func (f urlFilter) keepBYOS(label string) bool
```

Algorithm of `projectSegmentURLs`:

```
f := newURLFilter(params)
var b *storagebackend.Backend                   // set at the first controlled segment
var v backendView
var keepP, keepU bool
failed, firstID, firstErr := 0, "", nil
for each segment i:
    if len(seg.GetURLs) == 0:                    // controlled
        // Lazy: a nil registry is valid when the page has no controlled segment (Rule A).
        if b == nil:
            b = h.backends.Default()
            v = h.views[b.ID]
            keepP, keepU = f.controlled(b)       // one time for each request
        entries := []
        if keepP:
            u, err := b.URLs.PresignGetURL(ctx, seg.ObjectID)
            if err != nil:                       // BR-SB-48
                failed++; if failed == 1: firstID, firstErr = seg.ObjectID, err
            else:
                entries.append(controlledEntry(u, presigned=true, v, f.verbose))
        if keepU:
            entries.append(controlledEntry(b.URLs.ObjectURL(seg.ObjectID), presigned=false, v, f.verbose))
    else:                                        // BYOS
        entries := byosGetURLs(seg.GetURLs, f)
    out[i].GetUrls = nil if len(entries) == 0 else &entries
if failed > 0:
    WARN "URL projection: presign failed" (failed_segments=failed, object_id=firstID, error=firstErr)
```

`controlledEntry` sets `Url`, `Label = v.label`, and `Presigned` (pointer to `true`, or nil). If `verbose` is true, it also sets `StorageId`, `Provider`, `Region`, `StoreType`, `StoreProduct`, and `Tags` from `v`. It never sets `Controlled` or `AvailabilityZone` (BR-SB-44).

`byosGetURLs` keeps its role (lines 730-753). It takes the `urlFilter`, applies BR-SB-45, and always sets `Controlled` to a pointer to `false`.

Remove `backendLabel` (lines 776-778) and the `s3://` branch. Replace the comment block at lines 636-657 with a short reference to BR-SB-40 to BR-SB-48. Replace each reference to `REQ-HTTP-22` and `INV-HTTP-04c` with `BR-SB-42`.

The mirror struct `segGetURL` (lines 761-772) gets `Tags *api.Tags` (section 8.3).

### 7.4 `GetStorageBackends` (`root.go`)

Return `api.GetStorageBackends200JSONResponse(h.storageBackendList)`. `New` builds the list from `backends.All()` with BR-SB-10. `DefaultStorage` is a pointer to `true` only for the backend for which `IsDefault` is true. For each other backend it is nil. Remove `storageBackendNS` (line 17) and the import of `github.com/google/uuid` if no other code in the file uses it.

## 8. Schema backport and regeneration

### 8.1 Schema changes

Take each text from upstream bbc/tams. Do not reformat the files: add the properties by hand, with the indent of each file (`flow-storage.json` uses 2 spaces, `flow-storage-post.json` and `storage-backend.json` use 4).

| File | Change | Upstream source |
|---|---|---|
| `api/schemas/flow-storage-post.json` | Add the property `presigned` (`"type": "boolean"`), with the upstream description | PR #222, merge commit `4dee8f8` |
| `api/schemas/flow-storage.json` | Add `presigned` (`"type": "boolean"`) to the properties of each `media_objects` item, after `put_url`, with the upstream description | PR #222, merge commit `4dee8f8` |
| `api/schemas/storage-backend.json` | Add `"tags": {"description": "Key value is a freeform string.", "$ref": "tags.json"}` after `store_product` | commit `c56e3dd` (ADR-0055) |

The upstream texts, from merge commit `4dee8f8` (PR #222) and commit `c56e3dd`:

`api/schemas/flow-storage-post.json`, property `presigned`, after `storage_id` (the last property today). Upstream also has `content_type` before `presigned`. This change does not backport `content_type`.

```json
"presigned": {
    "description": "If set to `true`, the `put_url`s in the response will be presigned. If set to `false`, the `put_url`s in the response will not be presigned. If `presigned` is set to `false`, the response from the service could be substantially faster if it is not required to generate a large number of pre-signed URLs. Services may choose their own default. If Clients only support one mode of operation, they SHOULD specify this parameter.",
    "type": "boolean"
}
```

`api/schemas/flow-storage.json`, property `presigned` of each `media_objects` item, after `put_url`:

```json
"presigned": {
  "description": "If `true`, this URL is pre-signed. If this parameter is unset, the URL is NOT pre-signed. The presigned URL SHALL remain valid for the timeframe advertised in [`min_presigned_url_timeout` at the `/service`](#/operations/GET_service) endpoint, which is subject to a specified minimum (see service endpoint schema).",
  "type": "boolean"
}
```

`api/schemas/storage-backend.json`, after `store_product`:

```json
"tags": {"description": "Key value is a freeform string.", "$ref": "tags.json"}
```

`api/opentams-api-v1.yaml` does not change: it refers to these files.

### 8.2 Regeneration

```bash
make api-bundle
make api-gen
make api-check
```

A trial on `main` with these three changes gave `Presigned *bool` on the `PostFlowStorage` body and on each `media_objects` item. It also gave `Tags *Tags` on the `StorageBackend` type, on each item of `StorageBackendsList`, and on each `get_urls` item. The build then fails in the four mirror structs of section 8.3, and nowhere else.

### 8.3 Mirror structs

These hand-written structs mirror anonymous structs of `gen/api`. Each one must equal the generated struct field for field, in the same order. Go treats two struct types as identical only if their fields have the same names, types, tags, and order. oapi-codegen writes the fields in the alphabetical order of their JSON names (for example `StorageBackend`, `gen/api/opentams.gen.go:1737`). Put each new field at its alphabetical position.

| File | Lines | Add | Position |
|---|---|---|---|
| `internal/httpx/conversion/segment.go` | 17-28 | `Tags *api.Tags `json:"tags,omitempty"`` | After `StoreType`, before `Url` |
| `internal/httpx/handlers/segments.go` | 761-772 | `Tags *api.Tags `json:"tags,omitempty"`` | After `StoreType`, before `Url` |
| `internal/httpx/handlers/root.go` | 44-53 | `Tags *api.Tags `json:"tags,omitempty"``. Better: remove this struct and use the element type of `api.StorageBackendsList`. | After `StoreType` (the last field) |
| `internal/httpx/handlers/storage.go` | 57-60 | `Presigned *bool `json:"presigned,omitempty"`` | After `ObjectId`, before `PutUrl` |

## 9. Process wiring (`cmd/opentams`)

### 9.1 `openBackends` (`setup.go`)

```go
// openBackends builds the registry and writes the line of BR-SB-07.
func openBackends(cfg *config.Config, obj *objectstore.S3Store, log *zap.Logger) (*storagebackend.Registry, error)
```

On error, it logs `failed to initialize storage backends` at ERROR with `retry_safe: false` and `check: "OBJECT_STORE_* variables"`, as `openObjectStore` does (lines 74-83).

If `obj.EndpointFromSDK()` is true, it logs the WARN of BR-SB-09 one time. The WARN has the field `check` and no endpoint value. `serve` and `gc` both call `openBackends`, so both write it. `migrate` opens no object store and does not write it.

### 9.2 `serve`

In `newAPIServer` (`serve.go:144-183`):

| Today | Change |
|---|---|
| `segment.Deps{ControlledStorageID: cfg.ObjectStoreID}` (line 163) | `backends.Default().ID` |
| `storage.New(ms, obj, svcMetrics, cfg.ObjectStoreID, cfg.ObjectStorePresignExpiry)` (line 165) | `storage.New(ms, backends, svcMetrics, cfg.ObjectStorePresignExpiry)` |
| `handlers.New(..., checker, obj)` (line 183) | `handlers.New(..., checker, backends)` |

Name the variable of the backend registry `backends`. The name `reg` is the `*metrics.Registry` (`serve.go:144`, `gc.go:116`). `newAPIServer` gets the new parameter `backends *storagebackend.Registry`, after `obj`. It keeps `obj` for the health checker (line 167). Each caller changes, `cmd/opentams/gc_e2e_integration_test.go:41` included. `serve` calls `openBackends` after `openObjectStore`. Update the comment at lines 157-158.

### 9.3 `gc`

In `runGC` (`gc.go:115-190`): call `openBackends` after `openObjectStore`. Set `gc.Config.StorageID` (line 147) to `backends.Default().ID`. The `gc` help text (lines 59-60) becomes:

```
  OPENTAMS_OBJECT_STORE_ID  optional storage ID: a lowercase UUID. If it is not
                            set, the ID is derived from OBJECT_STORE_ENDPOINT and
                            OBJECT_STORE_BUCKET. 'opentams serve' must get the
                            same values.
```

## 10. `tamsctl`

### 10.1 Client (`internal/tamsctl/client.go`)

```go
type AllocateOptions struct {
	StorageID string // "" sends no storage_id
	Presigned *bool  // nil sends no presigned
}

func (c *Client) AllocateStorage(ctx context.Context, flowID string, limit int, objectIDs []string, opts AllocateOptions) (json.RawMessage, error)

func (c *Client) ListStorageBackends(ctx context.Context) (json.RawMessage, error) // GET /service/storage-backends
```

`SegmentGetParams` (lines 117-130): `Presigned` becomes `*bool`. `AcceptGetURLs` and `AcceptStorageIDs` become `*string`. `ListSegments` sends each one when it is not nil, also when the value is `false` or empty. Add the helpers `setStrPtr` and `setBoolPtr` next to `setIf` and `setBool` (lines 391-401).

### 10.2 Commands

| File | Change |
|---|---|
| `cmd/tamsctl/storage.go` | Flags `--storage-id` (string; `validateUUID` when given) and `--presigned` (bool; sent only when `cmd.Flags().Changed("presigned")`) |
| `cmd/tamsctl/segment.go` (`get`, lines 99-108) | Keep the flag types. In `RunE`, set the pointers of `SegmentGetParams` only for flags that `Changed` reports. Help text of `--presigned`: `filter get_urls: true = presigned only, false = unsigned only (sent only when given)`. |
| `cmd/tamsctl/service.go` | New. `newServiceCmd()` with the subcommand `storage-backends`. It calls `ListStorageBackends` and prints with `emit`. |
| `cmd/tamsctl/root.go` (lines 40-47) | Add `newServiceCmd()` |

With `-o table`, `emit` uses the existing table renderer (`cmd/tamsctl/output.go:100-150`). The column order comes from `orderedColumns`: `id`, `label`, then the other keys in alphabetical order.

## 11. Tools

`pickGetURL` in `tools/opentamsplay/main.go:227` and `tools/opentamsassemble/main.go:209`:

```
for each entry: if entry.Presigned != nil && *entry.Presigned: return entry.Url
for each entry: if the URL scheme is http or https: return entry.Url
return ""
```

In `tools/opentamsassemble`, each of the two loops also skips an entry that `isFetchableURL` rejects (lines 231-239), as line 220 does today. `streamSegment` keeps its own check (line 168).

Remove the `s3://` case and its comments.

## 12. Changes outside the code

Make each change in the same pull request as the code.

| File | Line | Change | Rule |
|---|---|---|---|
| `docs/adr/0042-non-presigned-storage-urls-and-storage-backend-identity.md` | new | MADR 4.0.0, status `accepted` when the code merges. It records: the ID rule (BR-SB-01 to BR-SB-05), the read path without a join (BR-SB-40), the URL construction (BR-SB-30 to BR-SB-34) and why path-style is not mandated, the tag names, the key rule and the later prefix rule (BR-SB-33), what an unsigned write gives up (interface spec section 2.5), the BYOS `controlled` divergence, the storage check of a re-request and the strict reading of an absent `storage_id` (BR-SB-24), the WARN for the SDK endpoint settings (BR-SB-09), and the non-goals of NFR section 9. It quotes PR #222: "Services SHOULD NOT solely require the use of out-of-band credentials." OpenTAMS obeys this rule, because presigned URLs stay the default. | — |
| `docs/adr/README.md` | index | Add ADR-0042 | — |
| `AGENTS.md` | 78-86 | Replace "It currently fails, and the failure is known" and the text after it: `make api-check` passes on `main`. Keep the instruction to run `make api-bundle && make api-gen` together. | — |
| `api/schemas/README.md` | §5 (67-75) | Rename the section to "Backports from newer TAMS versions". Add `presigned` (PR #222, `4dee8f8`) and `tags` (`c56e3dd`). Remove the sentence that says OpenTAMS does not set `min_presigned_url_timeout`. | Section 8 |
| `docs/conformance.md` | 25 | `/service/storage-backends`: `id`, `default_storage`, `label`, `tags` | BR-SB-10 |
| `docs/conformance.md` | new note on `presigned` | Quote PR #222: "Services SHOULD NOT solely require the use of out-of-band credentials." OpenTAMS obeys this rule, because presigned URLs stay the default (BR-SB-21). | BR-SB-21 |
| `docs/conformance.md` | 91 | The filters are applied. Divergences: BYOS `controlled: false` in non-verbose output; an empty `accept_storage_ids` gives 400 (schema over prose). | BR-SB-41, BR-SB-45, BR-SB-47 |
| `docs/conformance.md` | 163 | `storage_id` selects the backend (unknown → 400 `unknown-storage-id`). `presigned` (backport). A re-request for an allocation of a different backend is 400 `object-wrong-storage`. An absent `storage_id` means the default backend. | BR-SB-20, BR-SB-21, BR-SB-24 |
| `docs/conformance.md` | 308 | The backport of `tags` in `storage-backend.json` | Section 8 |
| `docs/requirements.md` | 93, 268 (REQ-BEH-24) | `storage_id` selects the backend. `presigned` selects signed or unsigned `put_url`s. | BR-SB-20, BR-SB-21 |
| `docs/requirements.md` | 272 (REQ-BEH-25a) | Add: an `object_id` allocated on the same flow to a different storage backend returns 400 `object-wrong-storage`. An absent `storage_id` means the default backend. | BR-SB-24 |
| `docs/requirements.md` | 456-459 (problem types table) | Add a row for `https://github.com/amagioss/opentams/problems/object-wrong-storage`, 400, `POST /flows/{flowId}/storage` (whole request). | BR-SB-72 |
| `docs/design/internal-gc/functional-design/business-rules.md` | 33-46 (BR-GC-03), 409-427 (errors) | Add row 4a of BR-SB-24 to the table. Add `object-wrong-storage` to the errors section, with a link to BR-SB-72. | BR-SB-24, BR-SB-72 |
| `docs/requirements.md` | 822, 839 | The endpoint format. `OPENTAMS_OBJECT_STORE_ID`: no default, UUID format, derived when not set. | BR-SB-02 to BR-SB-04 |
| `docs/configuration.md` | 54, 58, 114 | Same as `requirements.md`. A note on each of `OBJECT_STORE_ENDPOINT` and `OBJECT_STORE_BUCKET`: "If `OPENTAMS_OBJECT_STORE_ID` is not set, a change gives a new storage ID. See runbook R8." On `OPENTAMS_OBJECT_STORE_ID`: "A change gives a new storage ID. See runbook R8." On `OBJECT_STORE_ENDPOINT` (line 54): it is the only supported way to use a store that is not AWS S3. An AWS SDK endpoint setting gives a WARN, and the ID and the tags ignore it. | BR-SB-09, BR-SB-52 |
| `docs/configuration.md` | after 52 | The lifecycle rule for incomplete multipart uploads (interface spec section 2.6) | NFR-SB-S5 |
| `docs/runbooks/gc.md` | 78-97 (R5) | Step 2: compare with the effective ID from the startup line or `tamsctl service storage-backends`. Step 3: link to R8. | NFR-SB-S3 |
| `docs/runbooks/gc.md` | new R8 | "Change the storage backend identity", procedure format of R6 and R7: BR-SB-50 (with the second SQL run after the rollout and the count of old rows) and BR-SB-52 (with its CAUTION for a new, empty bucket), the reverse SQL, the checks after the change | NFR-SB-S4 |
| `deployments/helm/opentams/README.md` | 59, 66-68 | Default "(derived from the endpoint and the bucket)". The override must be a lowercase UUID. | BR-SB-01, BR-SB-02 |
| `docs/tamsctl-design-spec.md` | 88-90, 97, 108, API mapping table | The new flags, `service storage-backends`, and the example `--presigned=true` in place of `--presigned --accept-get-urls https` | BR-SB-60 to BR-SB-62 |
| `docs/design/internal-httpx-handlers/functional-design/functional-design.md` | 134-152 (BR-HTTP-05) | A short text that links to BR-SB-40 to BR-SB-48. Remove the storage-URI entry. | BR-SB-40 |
| `docs/design/internal-service-storage/functional-design/functional-design.md` | 10, 21, 58, 94 | The registry in place of `ObjectStore`, `storage_id`, `presigned` | Section 5 |
| `docs/design/internal-objectstore/functional-design/business-rules.md` | 47 | `PresignPutURL` in place of `GenerateUploadURL`. Add `ObjectURL` and `EndpointFromSDK`. | Section 4 |
| `docs/design/internal-objectstore/functional-design/business-logic-model.md` | 44-52 | Same | Section 4 |
| `docs/design/internal-service-segment/functional-design/functional-design.md` | 34 | `serve` passes `backends.Default().ID` | Section 9.2 |
| Release notes | — | BR-SB-50 (with the note on re-requests during the upgrade), BR-SB-53 (with `object-wrong-storage` and the stop at the migrate hook), the override format, and the WARN of BR-SB-09 | NFR-SB-S6 |
