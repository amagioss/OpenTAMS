// Package jwtauth validates JWTs from one or more OIDC issuers. It does
// mechanical validation only: no application policy.
//
// Validate parses a token with jwx and sends it only to the issuers whose
// IssuerURL equals its "iss" claim. Each issuer verifies the signature with its
// own key cache and algorithm, and examines the claims with its own audience.
//
// The token string is not canonical: jwx also decodes padded and standard
// base64, and the signature covers the decoded header and payload. Do not use
// the raw token string as a key.
//
// The key cache of an issuer fetches the keys through OIDC discovery and the
// JWKS. It holds one immutable snapshot, starts at most one fetch at a time,
// and keeps a cooldown of 30 s after each fetch. Keys are fresh until 0.8 x TTL,
// then refreshed in the background, and refreshed with a wait of at most 2 s
// after TTL. After a failed fetch the old keys stay usable until 4 x TTL.
//
// Each failure is a *ValidationError whose Code is one of ErrMalformed,
// ErrNoMatch, ErrInvalid, ErrExpired, ErrUnknownKID, and ErrKeysUnavailable.
package jwtauth
