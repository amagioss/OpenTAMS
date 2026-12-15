---
unit: M6 internal/auth
stage: Functional Design
status: Complete
---

# Business Logic Model — internal/auth

> **Superseded by the multiple-issuers change.** The types and the flow below describe one internal issuer and `IssuerType`. The current behaviour is in [`docs/design/multi-issuer-auth/functional-design/business-logic-model.md`](../../multi-issuer-auth/functional-design/business-logic-model.md) (BR-MIA-20 to BR-MIA-26).

## Types

```go
type Principal struct {
    Subject    string // JWT sub claim — used as auth_subject in logs
    IssuerType string // "external" | "internal" | "dev"
}

type Provider interface {
    Authenticate(ctx context.Context, rawToken string) (*Principal, error)
}
```

## JWTProvider Construction

```
NewJWTProvider(cfg *config.Config) (*JWTProvider, error)

jwtauth.New(cfg.AuthJWKSTTL,
    jwtauth.IssuerConfig{Name: "external", IssuerURL: parse(cfg.AuthExternalIssuerURL), Audience: []string{cfg.AuthExternalAudience}},
    jwtauth.IssuerConfig{Name: "internal", IssuerURL: parse(cfg.AuthInternalIssuerURL), Audience: []string{cfg.AuthInternalAudience}},
)
→ store validator + issuer name constants
```

## JWTProvider.Authenticate

```
tok, err := p.validator.Validate(ctx, rawToken)
if err != nil:
    var ve *jwtauth.ValidationError
    errors.As(err, &ve):
        ve.Code == jwtauth.ErrExpired → apperror.New(ErrTokenExpired, "token has expired")
        otherwise              → apperror.New(ErrUnauthorized, "invalid token")
    unknown error              → apperror.New(ErrUnauthorized, "invalid token")

issuerType := tok.MatchedIssuer  // "external" or "internal" — names set at construction
return &Principal{Subject: tok.Subject, IssuerType: issuerType}, nil
```

## DevProvider

```go
type DevProvider struct{}

func (DevProvider) Authenticate(_ context.Context, _ string) (*Principal, error) {
    return &Principal{Subject: "dev", IssuerType: "dev"}, nil
}
```

Always succeeds. Constructed only when `cfg.AppEnv == "development"`.

## Compile-time assertions

```go
var _ Provider = (*JWTProvider)(nil)
var _ Provider = (DevProvider)(nil)
```
