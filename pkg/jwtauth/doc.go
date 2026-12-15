// Package jwtauth validates JWTs from one or more OIDC issuers. It does
// mechanical validation only: no application policy.
//
// Validate reads the "iss" claim of a token without verification and sends
// the token only to the issuers whose IssuerURL equals that claim. Each issuer
// has its own validator (audience and algorithm) and its own key cache.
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
