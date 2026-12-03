# NFR Requirements — internal/service/storage

## Performance

- **NFR-SVC-STG-P1**: AllocateStorage is synchronous. Latency = 1 GetFlow + N PresignPutURL calls (none with `presigned: false`, which uses ObjectURL: no signature, no network) + 1 AllocateObjects transaction. In limit mode the transaction is one multi-row INSERT. In object_ids mode it is up to three statements for each ID. No goroutines, no retries.
- **NFR-SVC-STG-P2**: AllocateObjects processes the IDs sequentially, in ascending byte order, with fail-first semantics. No parallel DB fan-out.
- **NFR-SVC-STG-P3**: Prometheus observation wraps the full AllocateStorage call duration.

## Reliability / Error Handling

- **NFR-SVC-STG-R1**: All errors propagate immediately — no retries, no fallbacks.
- **NFR-SVC-STG-R2**: No partial allocation. First PresignPutURL failure aborts the entire call before any allocation is written.
- **NFR-SVC-STG-R3**: AllocateObjects fail-first: the first rejected objectID (ErrObjectExists, ErrObjectWrongFlow, ErrObjectWrongStorage, or ErrObjectDeleting) rolls back the transaction, and no ID of the request is allocated.
- **NFR-SVC-STG-R4**: No WARN-log path. Logger excluded from constructor.

## Security

- **NFR-SVC-STG-S1**: read_only check is mandatory in the service layer (the URL methods and AllocateObjects do not run the store-level flowWritable guard).
- **NFR-SVC-STG-S2**: Content-type is server-derived from flow.Codec; callers cannot override it in the response. The presigned PUT URL signs only the host, so the store does not enforce the content type. `put_url.content-type` is the recommended value.

## Observability

- **NFR-SVC-STG-O1**: `opentams_app_service_operation_duration_seconds{app_service="storage",operation="allocate"}` — histogram.
- **NFR-SVC-STG-O2**: `opentams_app_service_errors_total{app_service="storage",operation="allocate",error_code=<code>}` — counter on error. error_code = apperror.Code string or "internal".
- **NFR-SVC-STG-O3**: Metrics instance injected via *service.AppServiceMetrics; not registered inside this package.

## Maintainability / Testability

- **NFR-SVC-STG-M1**: 100% statement coverage (REQ-TEST-02).
- **NFR-SVC-STG-M2**: Hand-rolled mocks for FlowReader and storagebackend.URLs (function-field pattern, same as M8/M9).
- **NFR-SVC-STG-M3**: No real DB or network in unit tests.
- **NFR-SVC-STG-M4**: storageService is unexported; StorageService interface is the only exported handle.
