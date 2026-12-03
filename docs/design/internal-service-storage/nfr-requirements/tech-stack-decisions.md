# Tech Stack Decisions — internal/service/storage

## Metrics

| Decision | Choice | Rationale |
|---|---|---|
| Metrics instance | Inject *service.AppServiceMetrics | Shared across M8/M9/M10; registered once at app startup |
| app_service label | "storage" | Distinguishes storage allocation from flow/segment operations |
| Operation label | "allocate" | Single operation in this service |

## Dependencies

| Dependency | Decision | Rationale |
|---|---|---|
| Logger | None | No WARN-log path exists; all errors propagate. Excluding logger keeps constructor minimal (D-SVC-STG-07) |
| UUID generation | github.com/google/uuid.New() | Already a project dependency; used in M4/M6 |
| FlowReader interface | Local (2 methods: GetFlow, AllocateObjects) | Interface segregation — same principle as M8/M9 |
| URL interface | `storagebackend.URLs` through `*storagebackend.Registry` (PresignPutURL, ObjectURL) | One backend lookup for `storage_id`; replaces the local ObjectStore interface (GenerateUploadURL) |

## Testing

| Decision | Choice | Rationale |
|---|---|---|
| Mocking strategy | Hand-rolled with function fields | Consistent with M8/M9; no gomock/testify dependency |
| Mock: FlowReader | mockFlowReader with one func field for each method (GetFlow, AllocateObjects) | Covers all call paths |
| Fake: storagebackend.URLs | `fakeURLs` (`objectURLFn`, `presignPutFn` func fields, call counters) in a test `storagebackend.Registry` (`internal/service/storage/storage_test.go`) | Covers success + error paths, presigned and unsigned |
| DB/network | None required | All dependencies injected via interfaces |

## Error Handling

| Decision | Choice | Rationale |
|---|---|---|
| Error propagation | Return as-is (no wrapping) | Callers (M12 handlers) inspect apperror.Code directly |
| error_code for metrics | apperror.Code string or "internal" | Consistent with M8/M9 observe() pattern |
