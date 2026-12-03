---
unit: storage backend ID and non-presigned URLs
stage: Functional Design
status: Draft
---

# Test Plan — storage backend ID and non-presigned URLs

## 0. Rules for these tests

- Write each test before its code. The test must first fail for the correct reason (AGENTS.md, CONTRIBUTING.md).
- Put the label of the test in a comment above the test function, for example `// TC-SB-030: unsigned URL equals presigned URL without the query`.
- Level "unit" uses no infrastructure. Use hand-made fakes with function fields, as the existing tests do. A fake of `storagebackend.URLs` counts the calls of each method.
- Level "integration" uses the build tag `integration`, PostgreSQL through `internal/dbtest`, and (where the test names MinIO) `internal/objtest`.
- Tests that use a real `s3.Client` and a real presign client make no network call. Use static credentials (`credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", "")`).
- These existing tests encode the old behaviour. Change them to the new behaviour in the first commit, and record that they fail:
  - `Test_SCN_HTTP_15a_Controlled_PresignedAbsent_BothForms`, `Test_SCN_HTTP_15b_…`, `Test_SCN_HTTP_15c_…` (`internal/httpx/handlers/segments_test.go:650-764`) become TC-SB-060, TC-SB-061, and TC-SB-062.
  - `TestGetStorageBackends_returnsBackendFromConfig` (`internal/httpx/handlers/root_test.go:70`) becomes TC-SB-040.
  - `Test_GenerateDownloadURL_*` (`internal/objectstore/objectstore_test.go:338-400`) become TC-SB-031 to TC-SB-035.
  - The tests in `internal/service/storage/storage_test.go` and `allocation_test.go` that call `New` with a storage ID string use a registry.
  - `tools/opentamsassemble/main_test.go:20`: the `s3://` case is in `Test_isFetchableURL`, not in a `pickGetURL` test. Keep it: an `s3://` URL stays not fetchable. TC-SB-110 is a new test.
  - `cmd/opentams/gc_integration_test.go:226`, `:241`, and `:283` insert `storage_id = 'default'` and expect the GC to delete the row. The derived ID of the test environment is not `default`. Set `OPENTAMS_OBJECT_STORE_ID=0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77` in `newGCEnv` (line 71), and insert that value.
  - `cmd/opentams/gc_e2e_integration_test.go:41` calls `newAPIServer(e.cfg, log, reg, pool, obj)`. Add the registry parameter (business logic model, section 9.2).
  - `Test_SCN_HTTP_15d_…`, `Test_SCN_HTTP_15e_…`, `Test_SCN_HTTP_19_…`, and `Test_SCN_HTTP_36_…` (`internal/httpx/handlers/segments_test.go:772`, `:809`, `:854`, `:1226`) read `generateDownloadCnt`. The counter becomes a count of `PresignGetURL` calls. The expected values do not change: one call for each controlled segment, and none for a BYOS segment.
  - The fake `fakeObjectStore` (`internal/httpx/handlers/mock_test.go:19-72`) becomes a fake of `storagebackend.URLs` (method `GenerateDownloadURL` at line 43). The perf test (`segments_perf_test.go:196-197`, build tag `perf`) uses the same fake through `handlers.New`, and gets a registry over it.
  - `internal/config/config_test.go:745-761` expects the default `default` and accepts the override `store-b`. The default becomes `""` (TC-SB-001), and `store-b` becomes a case of TC-SB-006.
  - Each `handlers.New` call in the handler tests passes a registry or `nil` in place of the object store.
- Do not change `internal/objectstore/objectstore_legacy_test.go` (build tag `legacy_objectstore`).

Fixtures:

| Fixture | Value |
|---|---|
| Bucket | `media-prod` |
| Region | `eu-west-1` |
| Provider, product | `minio`, `s3` |
| MinIO endpoint | `http://minio:9000` |
| Derived ID for `http://minio:9000` + `media-prod` | `a6259891-1a49-5ba3-9e0e-4cd9557924ba` |
| Derived ID for no endpoint + `media-prod` | `524d8b42-4ffc-520a-b4b7-ba3a1910dbea` |
| Derived ID for `http://minio:9000` + `media-other` | `b0711402-46af-5066-b0a2-f0188b609931` |
| Derived ID for `https://minio` + `media-prod` | `79927663-50ca-5497-8e96-510749db2138` |
| Label | `minio.eu-west-1:s3:opentams` |
| Valid override | `0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77` |
| Object ID | `1b7f0d3e-4c55-4a8e-9a43-0f6f7e1c2d90` |

The derived IDs are `uuid.NewSHA1(6ba7b810-9dad-11d1-80b4-00c04fd430c8, input)`. A test must compare with these literal values, not with a value that the code under test computes.

Exception: TC-SB-080. The port of the MinIO container is random (`internal/objtest/objtest.go:80`), so no literal value is possible. The test computes the expected ID with `uuid.NewSHA1(ns, []byte(endpoint + "/" + bucket))` directly, from the endpoint string of the container. It does not call `storagebackend.EffectiveID`.

## 1. Configuration (`internal/config`, unit)

### TC-SB-001: no override gives no ID in the configuration
- Given: `OPENTAMS_OBJECT_STORE_ID` not set. The other required variables are set.
- When: `config.Load`.
- Then: no error. `ObjectStoreID` is `""`.
- Rule: BR-SB-01, NFR-SB-S1.

### TC-SB-005: a valid override
- Given: `OPENTAMS_OBJECT_STORE_ID=0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77`.
- Then: no error. `ObjectStoreID` is the same value.
- Rule: BR-SB-02.

### TC-SB-006: an override that is not valid
- Table, one case for each value: `default`, `minio-prod`, `0B6E6C62-8F3A-4C1E-9D2B-6A1F0E3C5D77` (uppercase), `01890a5d-ac96-774b-bcce-b302099a8057` (version 7), `{0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77}`, `0b6e6c628f3a4c1e9d2b6a1f0e3c5d77`.
- Then: `config.Load` returns an error that contains `OPENTAMS_OBJECT_STORE_ID: must be a lowercase UUID of version 1 to 5` and the value.
- Rule: BR-SB-02, BR-SB-71.

### TC-SB-010 to TC-SB-016: an endpoint that is not valid
- Table, one test label for each row:

| Test | `OBJECT_STORE_ENDPOINT` | Reason |
|---|---|---|
| TC-SB-010 | `http://minio:9000/s3` | path |
| TC-SB-011 | `http://minio:9000?a=b` | query |
| TC-SB-012 | `http://minio:9000#x` | fragment |
| TC-SB-013 | `https://AKIA123:s3cr3t@minio:9000` | user information |
| TC-SB-014 | `minio:9000` | no `http` or `https` scheme |
| TC-SB-015 | `ftp://minio:9000` | scheme |
| TC-SB-016 | `http://` | no host |
| TC-SB-016 | `http://:9000` | no host, with a port |
| TC-SB-016 | `https://:443` | no host, with the default port |
| TC-SB-016 | `http://[]:9000` | empty IPv6 literal |
| BR-SB-71 | `http://minio:90 00` | `net/url.Parse` returns an error |

- Then: `config.Load` returns an error that contains `OBJECT_STORE_ENDPOINT: must be an absolute http or https URL`. For each row, the error text does not contain the value. For TC-SB-013, the error text does not contain `s3cr3t`.
- Rule: BR-SB-03, BR-SB-71.

### TC-SB-017: endpoint normalisation
- Table: each row of the second table of BR-SB-04, and `http://minio:9000?` (`ForceQuery`) as an error case.
- Then: `ObjectStoreEndpoint` after `config.Load` equals the normalised value.
- Rule: BR-SB-04.

## 2. `internal/storagebackend` (unit)

### TC-SB-002: derived ID values
- `EffectiveID("", "http://minio:9000", "media-prod")` returns `a6259891-1a49-5ba3-9e0e-4cd9557924ba` and `IDSourceDerived`.
- `EffectiveID("", "", "media-prod")` returns `524d8b42-4ffc-520a-b4b7-ba3a1910dbea`.
- Two calls with the same input return the same value.
- Rule: BR-SB-01, BR-SB-08.

### TC-SB-003: equivalent and different inputs
- `config.Load` with `HTTP://MINIO:9000/` and then with `http://minio:9000`, then `EffectiveID` with the bucket `media-prod`: both give `a6259891-…`.
- `https://minio:443` and `https://minio` both give `79927663-50ca-5497-8e96-510749db2138`.
- Bucket `media-other` gives `b0711402-…`. A different endpoint gives a different value.
- Rule: BR-SB-01, BR-SB-04.

### TC-SB-004: metadata is not an input
- `FromConfig` with two configurations that differ only in provider, region, and product: the IDs are equal. The labels differ.
- Rule: BR-SB-05.

### TC-SB-020: override
- `EffectiveID("0b6e6c62-…", "http://minio:9000", "media-prod")` returns the override and `IDSourceOverride`.
- Rule: BR-SB-01.

### TC-SB-021: `FromConfig`
- With the MinIO endpoint: one backend. `Default()` is that backend. `Label` is `minio.eu-west-1:s3:opentams`. `StoreType` is `http_object_store`. `Tags` is `{"_opentams_store_name": "media-prod", "_opentams_endpoint_url": "http://minio:9000"}`.
- With no endpoint: `Tags` has only `_opentams_store_name`.
- Rule: BR-SB-06, BR-SB-10, BR-SB-11.

### TC-SB-022: `NewRegistry` errors
- A nil default, an empty ID, nil `URLs`, and two backends with the same ID each give an error.
- Rule: BR-SB-06.

### TC-SB-023: registry lookups
- `Lookup` of the default ID returns the backend and `true`. `Lookup` of an unknown ID returns `false`. `All()` is sorted by ID. `IsDefault` is true only for the default.
- Rule: BR-SB-06.

## 3. Object store (`internal/objectstore`, unit)

### TC-SB-030: unsigned URL equals presigned URL without its query
- Use `NewS3Store` with each configuration, then `ObjectURL` and `PresignGetURL` for each key.
- Configurations: no endpoint (AWS), bucket `media-prod`; no endpoint, bucket `media.prod`; endpoint `https://storage.googleapis.com`; endpoint `http://minio:9000`.
- Keys: the fixture object ID, `a b`, `a/b`, `a+b`, `a?b`, `é`.
- Then: for each pair, `ObjectURL` equals the presigned URL with `RawQuery` removed.
- Rule: BR-SB-31.

### TC-SB-031: unsigned URL values
- Then, for the fixture object ID `k`:

| Configuration | `ObjectURL(k)` |
|---|---|
| AWS, `media-prod` | `https://media-prod.s3.eu-west-1.amazonaws.com/k` |
| AWS, `media.prod` | `https://s3.eu-west-1.amazonaws.com/media.prod/k` |
| GCS | `https://storage.googleapis.com/media-prod/k` |
| MinIO | `http://minio:9000/media-prod/k` |

- Rule: BR-SB-30, BR-SB-34.

### TC-SB-032: resolution error stops construction
- Given: `OBJECT_STORE_ENDPOINT=http://minio:9000` and `t.Setenv("AWS_USE_FIPS_ENDPOINT", "true")`.
- When: `NewS3Store`.
- Then: an error that contains `objectstore: resolve bucket URL`. The SDK text is "A custom endpoint cannot be combined with FIPS".
- Rule: BR-SB-30, NFR-SB-R2.

### TC-SB-033: `ObjectURL` makes no signature
- `NewForTest` with a presign fake that fails the test if it is called. `ObjectURL` returns the base URL, `/`, and the escaped key.
- Rule: BR-SB-32.

### TC-SB-034: `PresignPutURL` passes the content type to the signer
- `NewForTest` with a presign fake. The `PutObjectInput` that the fake receives has the bucket, the key, and the content type of the call. (The real presigner signs only `host`: `X-Amz-SignedHeaders=host`, measured with SDK v1.99.1. The content type is not in the signature.)
- Rule: BR-SB-21 (existing behaviour, new name).

### TC-SB-035: a nil presign client
- `PresignGetURL` and `PresignPutURL` return an error that wraps `ErrInvalidInput`.
- Rule: section 4.3 of the business logic model.

## 4. Storage service (`internal/service/storage`, unit)

### TC-SB-050: no `storage_id` uses the default backend
- Given: a registry with the backend `a6259891-…`. A fake `FlowReader`.
- When: `AllocateStorage` with `Limit = 2`, `StorageID = ""`, `Presigned = true`.
- Then: `AllocateParams.StorageID` is `a6259891-…`. `AllocateResult.StorageID` is the same.
- Rule: BR-SB-20, BR-SB-22.

### TC-SB-051: a known `storage_id`
- When: `StorageID = "a6259891-…"`.
- Then: as TC-SB-050.
- Rule: BR-SB-20.

### TC-SB-052: an unknown `storage_id`
- When: `StorageID = "0b6e6c62-…"`.
- Then: an `AppError` with code `unknown-storage-id`, status 400, and the detail of BR-SB-70. `AllocateObjects` is not called. No URL method is called.
- Rule: BR-SB-20, BR-SB-70.

### TC-SB-053: presigned allocation
- When: `Presigned = true`, 3 objects.
- Then: `PresignPutURL` is called 3 times with the content type of the flow. Each `MediaObject.Presigned` is true.
- Rule: BR-SB-21.

### TC-SB-054: unsigned allocation
- When: `Presigned = false`, 3 objects.
- Then: `ObjectURL` is called 3 times. `PresignPutURL` is not called. Each `MediaObject.Presigned` is false. `ContentType` is set.
- Rule: BR-SB-21, BR-SB-23.

### TC-SB-056: order of the checks
- A read-only flow with an unknown `storage_id` gives 403 `read-only`. A request over the size bound with an unknown `storage_id` gives the size error.
- Rule: BR-SB-20.

### TC-SB-058: `object-wrong-storage` mapping
- Given: a fake `AllocateObjects` that returns `&metastore.ObjectError{ID: "obj-1", Err: metastore.ErrObjectWrongStorage}`.
- Then: an `AppError` with code `object-wrong-storage`, status 400, and the detail `object_id "obj-1" is allocated to a different storage backend; use a new object_id`.
- Rule: BR-SB-72.

### TC-SB-059: an absent `storage_id` in `object_ids` mode
- Given: a registry with the backend `a6259891-…`.
- When: `AllocateStorage` with `ObjectIDs = ["obj-1"]` and `StorageID = ""`.
- Then: `AllocateParams.StorageID` is `a6259891-…`, and `Requested` is true.
- Rule: BR-SB-24 (the strict reading).

## 4a. Metastore (`internal/metastore`, integration)

### TC-SB-085: a re-request for a different backend
- Given: an allocation row for flow F and object `obj-1` with `storage_id = 'S1'`. Record its `expires_at`.
- When: `AllocateObjects` with `Requested = true`, flow F, `StorageID = 'S2'`, and `IDs = ["obj-1"]`.
- Then: an `*ObjectError` with `ErrObjectWrongStorage`. The row has `storage_id = 'S1'` and the recorded `expires_at`.
- When: the same call with `StorageID = 'S1'`.
- Then: no error. `expires_at` is later. `storage_id` is `'S1'`.
- Rule: BR-SB-24, NFR-SB-R7.

### TC-SB-086: the sequence of the checks
- A row for a different flow and a different storage ID gives `ErrObjectWrongFlow`.
- A row with `deleting = true`, the same flow, and a different storage ID gives `ErrObjectDeleting`.
- In each case the row does not change.
- Rule: BR-SB-24.

## 5. Handlers (`internal/httpx/handlers`, unit)

### TC-SB-040: `/service/storage-backends` body
- Given: the registry of TC-SB-021 with the MinIO endpoint.
- Then: 200 and a list with one item: `id` `a6259891-…`, `default_storage` `true`, `label`, `provider`, `region`, `store_product`, `store_type` `http_object_store`, and both tags. No `availability_zone`.
- Read the tag values from the response encoded with `json.Marshal`, or with `AsTags0()` and `require.NoError`. Each value is a JSON string.
- Rule: BR-SB-10.

### TC-SB-041: no endpoint tag for AWS
- Given: no endpoint. Then: `tags` has only `_opentams_store_name`.
- Rule: BR-SB-10.

### TC-SB-042: `default_storage` only on the default
- Given: `NewRegistry(def, other)`, where `other` has a different ID.
- Then: the item of `def` has `"default_storage": true`. The item of `other` has no `default_storage` key (examine the raw JSON). The items are sorted by `id`.
- Rule: BR-SB-10.

### TC-SB-055: `POST /flows/{flowId}/storage` mapping
- Body `{"limit": 1}`: the service gets `Presigned = true`. The response item has `"presigned": true`.
- Body `{"limit": 1, "presigned": false}`: the service gets `Presigned = false`. The response item has no `presigned` key (examine the raw JSON).
- Body `{"limit": 1, "storage_id": "0b6e6c62-…"}` with a service that returns the error of TC-SB-052: 400 with type `…/unknown-storage-id`.
- Rule: BR-SB-20, BR-SB-21, BR-SB-70.

### TC-SB-057: allocation log line
- With a `zaptest/observer` logger, the line `storage allocated` has `count`, `storage_id`, and `presigned`.
- Rule: BR-SB-25.

### TC-SB-060: no filter
- One controlled segment. No query parameter.
- Then: two entries. Entry 0 has `presigned: true` and a URL with a query. Entry 1 has no `presigned` key and the URL `ObjectURL(objectID)`. No entry starts with `s3://`. One presign call.
- Rule: BR-SB-41, BR-SB-43.

### TC-SB-061 to TC-SB-069: the filter table
- One test label for each row of the example table in BR-SB-41, in the sequence of the table, from `presigned=true` (TC-SB-061) to `accept_storage_ids=3f2a…&presigned=false` (TC-SB-068). Use the label and the ID of the test registry in place of `aws.eu-west-1:s3:opentams` and `3f2a…`.
- Then: the entries and the number of presign calls for each controlled segment that the row gives. A page of 3 controlled segments gives 3 times that number.
- TC-SB-069: a page with 2 controlled segments and `presigned=false`: 0 presign calls in total.
- Rule: BR-SB-41, BR-SB-42.

### TC-SB-070: filters combined on a mixed page
- A page with one controlled segment and one BYOS segment (label `my-cdn`). Query `accept_get_urls=my-cdn`.
- Then: the controlled segment has no `get_urls`. The BYOS segment has its entry. 0 presign calls.
- Rule: BR-SB-41, BR-SB-45, BR-SB-46.

### TC-SB-071: verbose fields
- `verbose_storage=true`: each controlled entry has `storage_id`, `provider`, `region`, `store_type`, `store_product`, and `tags` with the values of the backend. No `controlled` key. No `availability_zone` key.
- Read the tag values as in TC-SB-040.
- Rule: BR-SB-44.

### TC-SB-072: non-verbose fields
- No `verbose_storage`: each controlled entry has only the keys `url`, `label`, and (on the presigned entry) `presigned`. Examine the raw JSON keys.
- Rule: BR-SB-44.

### TC-SB-073: BYOS entries
- A BYOS segment with two stored entries: one with label `my-cdn`, one with no label.
- No filter: both entries, each with `controlled: false`, also without `verbose_storage`.
- `presigned=true`: no `get_urls`.
- `accept_get_urls=my-cdn`: only the labelled entry.
- `accept_storage_ids=<registry ID>`: no `get_urls`.
- `verbose_storage=true`: no new keys.
- Rule: BR-SB-45.

### TC-SB-075: signature error
- A URL fake whose `PresignGetURL` fails for one object ID. A page of 2 controlled segments.
- No filter: the failed segment has only the unsigned entry. The other segment has 2 entries. One WARN line `URL projection: presign failed` with `failed_segments` 1 and that `object_id`.
- `presigned=true`: the failed segment has no `get_urls`. The other segment has the presigned entry.
- A fake that fails for each object ID, and a page of 3 controlled segments: exactly one WARN line, with `failed_segments` 3 and the `object_id` of the first segment.
- Rule: BR-SB-48, BR-SB-46.

### TC-SB-076: `object-wrong-storage` response
- Body `{"object_ids": ["obj-1"]}` with a service that returns the error of TC-SB-058.
- Then: 400, `Content-Type: application/problem+json`, type `https://github.com/amagioss/opentams/problems/object-wrong-storage`, and title `Object Allocated to Another Storage Backend`. One WARN line `AllocateStorage rejected`.
- Rule: BR-SB-72.

### TC-SB-077: a nil registry and a BYOS page
- Given: `handlers.New` with a nil registry. A page with one BYOS segment (one stored entry, label `my-cdn`).
- Then: 200, no panic. The entry has `controlled: false`.
- `Test_SCN_HTTP_13_…` already covers the empty page. It does not change.
- Rule: business logic model section 7.1 (Rule A), section 7.3.

## 6. Request validation (`internal/server`, unit with the real OpenAPI validator)

### TC-SB-074: values that the validator rejects
- `GET /tams/v1/flows/{id}/segments?accept_storage_ids=` gives 400.
- `accept_storage_ids=6F1C3A52-9B0E-5D7A-8C41-2E9F0B7D1A33` gives 400.
- `accept_storage_ids=01890a5d-ac96-774b-bcce-b302099a8057` (version 7) gives 400.
- `accept_storage_ids=6f1c3a52-9b0e-5d7a-8c41-2e9f0b7d1a33` passes the validator.
- `accept_get_urls=` passes the validator.
- `POST /tams/v1/flows/{id}/storage` with `{"limit": 1, "storage_id": "not-a-uuid"}` gives 400.
- Rule: BR-SB-47, BR-SB-20.

## 7. Process tests (`cmd/opentams`, integration)

### TC-SB-080: `serve` and `gc` log the same ID
- Given: the environment of `newGCEnv`, with `OPENTAMS_OBJECT_STORE_ID` set to `""` (the test needs the derived ID). The endpoint is the MinIO endpoint of the test container.
- When: for `gc`, `runGC` with `once = true` and a `zaptest/observer` logger. For `serve`, `openBackends` with the configuration and the object store that `serve` uses, and an observer logger. `serve` builds its process logger itself (`cmd/opentams/serve.go:62`), so a test cannot read the line of `serve` directly.
- Then: each startup line `storage backend` has the same `storage_id` and `id_source: derived`. The `storage_id` equals the ID that the test computes (the exception in section 0).
- Rule: BR-SB-01, BR-SB-07.

### TC-SB-081: the GC uses the effective ID
- Given: the environment of `newGCEnv` (with the override `0b6e6c62-…`). A released object row with `storage_id = '0b6e6c62-8f3a-4c1e-9d2b-6a1f0e3c5d77'`, and a released object row with `storage_id = 'default'`. Both keys exist in the bucket.
- When: the GC runs in loop mode (`startGC`, and a scrape of `/metrics` as `Test_TC_GC_125_…` does at `cmd/opentams/gc_integration_test.go:311-320`). `gc --once` opens no admin listener (`cmd/opentams/gc.go:154-156`), so its gauge cannot be read.
- Then: eventually, the first row and its key are deleted. The second row and its key stay. A scrape of `/metrics` contains `opentams_gc_backlog{state="unknown_storage",sweep="released"} 1` (the exposition format sorts the labels by name).
- Rule: BR-SB-06, BR-SB-51.

### TC-SB-082: a configuration that is not valid stops the process
- Level: unit. `config.Load` fails before the process opens the database or the store.
- Run each case through `newRootCmd()` with `SetArgs` for `serve`, for `gc --once`, and for `migrate version`. `loadConfig` logs with a logger that a test cannot inject (`cmd/opentams/setup.go:20-32`). Thus the test examines the error that `root.Execute()` returns, and the bytes written to `os.Stderr`. Replace `os.Stderr` with an `os.Pipe` while `Execute` runs. `zap.NewProduction()` opens `stderr` when `loadConfig` builds it, so it writes to the pipe.
- `OPENTAMS_OBJECT_STORE_ID=default`: `Execute` returns an error that contains the error text of BR-SB-71, for each command.
- `OBJECT_STORE_ENDPOINT=https://AKIA123:s3cr3t@minio:9000`: `Execute` returns an error for each command. Neither the error nor the stderr bytes contain `s3cr3t`.
- Rule: BR-SB-02, BR-SB-03, BR-SB-71, NFR-SB-R1.

### TC-SB-083: an SDK endpoint setting gives one WARN
- Level: unit. `NewS3Store` makes no network call.
- Given: `OBJECT_STORE_BUCKET=media-prod`, `OBJECT_STORE_ENDPOINT` empty, `AWS_ENDPOINT_URL_S3=http://sdk-endpoint.invalid:9000`, and `AWS_CONFIG_FILE` set to an empty temporary file. Static credentials. Remove each other SDK endpoint variable from the environment: call `t.Setenv(name, "")` (for the restore), then `os.Unsetenv(name)`. The SDK tests if a variable is present (`os.LookupEnv`), so an empty value is not the same as no variable.
- When: `NewS3Store`, then `openBackends` with a `zaptest/observer` logger.
- Then: `EndpointFromSDK()` is true. Exactly one WARN line with the message `object store endpoint set by AWS SDK settings: storage_id and tags assume AWS S3. Set OBJECT_STORE_ENDPOINT if the store is not AWS S3` and the field `check` of BR-SB-09. No field of any line contains `sdk-endpoint.invalid`. The startup line `storage backend` has the ID of no endpoint for the bucket (fixture `524d8b42-…` for `media-prod`).
- Repeat with `AWS_ENDPOINT_URL` in place of `AWS_ENDPOINT_URL_S3`. The result is the same.
- Rule: BR-SB-09, NFR-SB-S7.

### TC-SB-084: no WARN when `OBJECT_STORE_ENDPOINT` is set
- Given: `OBJECT_STORE_BUCKET=media-prod`, `OBJECT_STORE_ENDPOINT=http://minio:9000`, and `AWS_ENDPOINT_URL_S3=http://sdk-endpoint.invalid:9000`. The rest as TC-SB-083.
- Then: `EndpointFromSDK()` is false. No WARN line. The startup line has the fixture ID `a6259891-…`.
- Rule: BR-SB-09.

## 8. End-to-end tests (integration, PostgreSQL and MinIO, real handlers)

### TC-SB-090: SDK write, then read through `get_urls`
- Given: `serve` with the MinIO container.
- Steps:
  1. `GET /service/storage-backends`. Get the bucket and the endpoint from the tags.
  2. `POST /flows/{id}/storage` with `{"limit": 1, "presigned": false}`.
  3. Write 1 MiB with the S3 SDK (MinIO credentials, path-style, bucket from the tag, key `object_id`).
  4. Register the segment.
  5. `GET /flows/{id}/segments?verbose_storage=true`.
- Then: entry 1 is the unsigned URL. A GET of it with SigV4 and the MinIO credentials returns the same bytes. A GET of entry 0 (presigned) with no credentials returns the same bytes. Each entry has `storage_id` equal to the `id` of step 1.
- Rule: AC-SB-12.

### TC-SB-091: unsigned `put_url` with plain HTTP and SigV4
- Steps: allocate with `presigned: false`. Sign a `PUT` to `put_url.url` with `v4.Signer` and the MinIO credentials. Register.
- Then: the `PUT` returns 200. The registration succeeds.
- Rule: BR-SB-21, interface spec section 2.3.

### TC-SB-093: a re-request for an allocation with an old ID
- Given: `serve` with the MinIO container. An allocation row for flow F and object `obj-1` with `storage_id = 'default'` (an old pod wrote it). Record its `expires_at`.
- When: `POST /flows/F/storage` with `{"object_ids": ["obj-1"]}` (no `storage_id`).
- Then: 400 with type `…/object-wrong-storage`. The row has `storage_id = 'default'` and the recorded `expires_at`.
- When: the forward SQL of BR-SB-50 runs for `'default'`, and the client sends the same request again.
- Then: 201. The row has the effective ID and a later `expires_at`.
- Rule: BR-SB-24, BR-SB-50.

### TC-SB-094: a re-request with a different `presigned` value
- Steps: `POST /flows/F/storage` with `{"object_ids": ["obj-2"]}` (presigned). Record `expires_at`. Then `POST` with `{"object_ids": ["obj-2"], "presigned": false}`.
- Then: the first response has `"presigned": true` and a URL with a query. The second response has no `presigned` key, the unsigned URL, and the same `object_id`. `expires_at` is later. `storage_id` of the row does not change.
- Rule: BR-SB-21, BR-SB-24.

### TC-SB-092: presigned flow does not change
- Steps: allocate with no `presigned`. `PUT` to `put_url.url` with `put_url.content-type`. Register. Read entry 0.
- Then: the bytes are equal.
- Rule: BR-SB-21.

## 9. `tamsctl` (unit, `httptest.Server`)

### TC-SB-100: `storage create` flags
- `--limit 1 --storage-id 0b6e6c62-… --presigned=false`: body `{"limit":1,"storage_id":"0b6e6c62-…","presigned":false}`.
- `--limit 1`: body has no `storage_id` and no `presigned`.
- `--storage-id not-a-uuid`: error before a request.
- Rule: BR-SB-60.

### TC-SB-101: `segment get --presigned=false`
- Query has `presigned=false`.
- Rule: BR-SB-61.

### TC-SB-102: `segment get --accept-get-urls ""`
- Query has `accept_get_urls=` (the key is present, the value is empty).
- Rule: BR-SB-61.

### TC-SB-103: flags not given
- `segment get --flow-id <id>`: the query has no `presigned`, no `accept_get_urls`, and no `accept_storage_ids`.
- Rule: BR-SB-61.

### TC-SB-104: `service storage-backends`
- The server gets `GET /service/storage-backends`. With `-o table`, the output has one row and the column `id` first.
- Rule: BR-SB-62.

### TC-SB-105: help texts
- For each row of the help text table in interface spec section 4: the `Usage` of the flag (`cmd.Flags().Lookup(name).Usage`), or the `Short` of the command, equals the text of the table.
- Rule: NFR-SB-U5.

## 10. Tools (unit)

### TC-SB-110: `pickGetURL`
- A new test for each tool. `Test_isFetchableURL` does not change.
- For each tool: entries `[unsigned http, presigned https]` give the presigned URL. Entries `[unsigned https]` give that URL. Entries `[s3://…]` give `""`.
- `opentamsassemble` only: entries `[presigned "file:///etc/passwd", unsigned https]` give the unsigned URL. Entries `[presigned "http:///seg/1.ts"]` (no host) give `""`.
- Rule: BR-SB-63.

## 11. API contract

### TC-SB-120: the bundle and the generated code agree
- `make api-check` passes in CI after the change.
- Rule: section 8 of the business logic model, AC-SB-15.

## 12. Performance

### TC-SB-130: SCN-HTTP-PERF-05
- File: `internal/httpx/handlers/segments_perf_test.go`, build tag `perf`, harness of PERF-01. Use a real presign client with static credentials.
- Case (a): a 1000-segment page, no filter. Case (b): the same page with `presigned=false`.
- First run: record p99 of each case on the CI runner class. Set each budget to 2 × that value. Write the values in the test header and in NFR-SB-P5.
- Rule: NFR-SB-P5.

### TC-SB-131: PERF-01 still passes
- `SCN-HTTP-PERF-01` with its fake object store changed to the new `URLs` interface: GET p99 ≤ 50 ms for a 100-segment page.
- Rule: NFR-SB-P1.

## 13. Traceability: acceptance criteria to tests

| Criterion | Tests |
|---|---|
| AC-SB-01 | TC-SB-001, TC-SB-002, TC-SB-003, TC-SB-004 |
| AC-SB-02 | TC-SB-005, TC-SB-006, TC-SB-020 |
| AC-SB-03 | TC-SB-010 to TC-SB-017 |
| AC-SB-04 | TC-SB-040, TC-SB-041, TC-SB-042 |
| AC-SB-05 | TC-SB-050, TC-SB-051, TC-SB-052, TC-SB-055 |
| AC-SB-06 | TC-SB-053, TC-SB-054, TC-SB-055 |
| AC-SB-07 | TC-SB-030, TC-SB-031 |
| AC-SB-08 | TC-SB-060 |
| AC-SB-09 | TC-SB-061 to TC-SB-070 |
| AC-SB-10 | TC-SB-071, TC-SB-072, TC-SB-073 |
| AC-SB-11 | TC-SB-074 |
| AC-SB-12 | TC-SB-090 |
| AC-SB-13 | TC-SB-080, TC-SB-081 |
| AC-SB-14 | TC-SB-100 to TC-SB-105 |
| AC-SB-15 | TC-SB-120 |
| AC-SB-16 | TC-SB-058, TC-SB-059, TC-SB-076, TC-SB-085, TC-SB-086, TC-SB-093, TC-SB-094 |
| AC-SB-17 | TC-SB-083, TC-SB-084 |
