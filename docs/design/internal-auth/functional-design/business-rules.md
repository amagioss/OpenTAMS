---
unit: M6 internal/auth
stage: Functional Design
status: Complete
---

# Business Rules — internal/auth

> **Superseded by the multiple-issuers change.** The `internal` issuer is now a list of named issuers from the file at `AUTH_ISSUERS_FILE`. See `docs/design/multi-issuer-auth/` (BR-MIA-20 to BR-MIA-26). The rules below describe the old single-issuer behaviour.

## BR-AUTH-01: Provider is the application's auth abstraction
`Provider` is the only type API handlers and middleware depend on. No handler ever imports `pkg/jwtauth` or `auth0/go-jwt-middleware` types directly.

## BR-AUTH-02: Principal is the validated identity shape for the application
> Superseded by BR-MIA-20 to BR-MIA-26: `Principal` has one issuer field, `IssuerName`.

`Principal{Subject, IssuerType}` is defined now and is the stable result type for the entire app layer. `Subject` feeds `auth_subject` in structured logs (REQ-SEC-12). `IssuerType` encodes the business meaning of which issuer matched.

## BR-AUTH-03: JWTProvider applies issuer selection policy
> Superseded by BR-MIA-20 to BR-MIA-26: the issuer comes from the `iss` claim, and each internal issuer has an allowlist.

`JWTProvider` calls `jwtauth.Validator.Validate` and maps `ValidatedToken.MatchedIssuer` to `IssuerType`:
- `MatchedIssuer == "external"` → `IssuerType: "external"`
- `MatchedIssuer == "internal"` → `IssuerType: "internal"`

This is the only place in the codebase where issuer names carry business meaning.

The `internal` issuer was **optional**: when no internal issuer was configured, `cmd/opentams/serve.go::buildAuth` constructed the validator with only the external issuer, and no token could produce `IssuerType: "internal"`. Internal issuers now come from the file at `AUTH_ISSUERS_FILE` (BR-MIA-01 to BR-MIA-07).

## BR-AUTH-04: Error translation is JWTProvider's responsibility
> Superseded by BR-MIA-20 to BR-MIA-26. `jwtauth.ErrInvalid` now exists, with `ErrMalformed`, `ErrUnknownKID`, and `ErrKeysUnavailable`. The error reaches the client as a 401, 403, or 503.

`JWTProvider` translates `*jwtauth.ValidationError` to `apperror` types:
- `jwtauth.ErrExpired` → `apperror.New(apperror.ErrTokenExpired, ...)`
- `jwtauth.ErrInvalid`, `jwtauth.ErrNoMatch` → `apperror.New(apperror.ErrUnauthorized, ...)`

No caller above `JWTProvider` sees `jwtauth` error types.

## BR-AUTH-05: DevProvider is the no-op for development
When `APP_ENV=development`, the application constructs a `DevProvider` instead of `JWTProvider`. `DevProvider.Authenticate` always returns `&Principal{Subject: "dev", IssuerType: "dev"}, nil` regardless of the token value (including empty string). DevProvider is never constructed in production.

## BR-AUTH-06: HTTP middleware adapter deferred
`Principal` shape is defined now to give future middleware a stable contract. The actual HTTP middleware that extracts the Bearer token and injects `Principal` into context is implemented in M14 (`internal/httpx/middleware`), not here.

## BR-AUTH-07: FGA extension point
`Provider.Authenticate` returns `(*Principal, error)`. Phase 2 fine-grained authorization (FGA) extends this by adding an `Authorize(ctx, principal, action, resource)` method to a separate interface — `Provider` does not change.
