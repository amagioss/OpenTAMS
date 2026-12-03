---
unit: storage backend ID and non-presigned URLs
stage: NFR Requirements
status: Draft
---

# Tech Stack Decisions — storage backend ID and non-presigned URLs

The change adds no new module dependency. Each item uses a library that the repository already uses.

| Need | Library | Where it is used today |
|---|---|---|
| UUIDv5 for the derived ID | `github.com/google/uuid` (`uuid.NewSHA1`) | `internal/httpx/handlers/root.go:42` |
| Base URL of the bucket | `github.com/aws/aws-sdk-go-v2/service/s3` v1.99.1: `s3.NewDefaultEndpointResolverV2`, `(*s3.Client).Options` | `internal/objectstore` |
| Key escape in the URL path | `github.com/aws/smithy-go/encoding/httpbinding` v1.25.0: `EscapePath(key, false)` | Indirectly, through the S3 serializer. `github.com/aws/smithy-go` is a direct dependency (`internal/objectstore/objectstore.go:25`). |
| Presigned URLs | `s3.PresignClient` | `internal/objectstore` |
| Endpoint parse | `net/url` (standard library) | — |
| Override format check | `regexp` (standard library) | — |
| CLI | `github.com/spf13/cobra` | `cmd/tamsctl` |

## Decision: build the unsigned URL with the SDK parts

*Decision: resolve the base URL with `s3.NewDefaultEndpointResolverV2().ResolveEndpoint`, with the inputs from `(*s3.Client).Options()`. Add `/` and `httpbinding.EscapePath(objectID, false)`. Rationale: the presign client uses the same resolver and the same escape function. Thus the unsigned URL and the presigned URL differ only in the query string. The SDK also selects path-style for a bucket name with dots on AWS. Measured with SDK v1.99.1 for AWS, a bucket with dots, GCS, and MinIO: equal in each case. Rejected: a URL template for each provider (it differs from the SDK). Rejected: presign and remove the query string (it signs when no signature is wanted).*

## Decision: keep the UUIDv5 namespace value

*Decision: the derived ID uses the namespace `6ba7b810-9dad-11d1-80b4-00c04fd430c8`, the value of `storageBackendNS` today (`internal/httpx/handlers/root.go:17`). Rationale: the constant moves to `internal/storagebackend`, and its value does not change. The value is the RFC 9562 DNS namespace. The input is not a DNS name, but a collision with a DNS-derived ID has no effect here. Rejected: a new namespace (no gain).*
