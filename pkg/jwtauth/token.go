package jwtauth

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type tokenInfo struct {
	alg, kid string
	hasKID   bool
	iss      string
	exp      time.Time
	hasExp   bool
}

var errMalformedToken = errors.New("jwtauth: malformed token")

// parseUnverified reads the header and the payload of a compact JWS without
// signature verification.
func parseUnverified(raw string) (tokenInfo, error) {
	var ti tokenInfo
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return ti, errMalformedToken
	}
	header, err := decodeObject(parts[0])
	if err != nil {
		return ti, err
	}
	payload, err := decodeObject(parts[1])
	if err != nil {
		return ti, err
	}
	if _, err := stringMember(header, "alg", &ti.alg); err != nil {
		return ti, err
	}
	if ti.hasKID, err = stringMember(header, "kid", &ti.kid); err != nil {
		return ti, err
	}
	if _, err := stringMember(payload, "iss", &ti.iss); err != nil {
		return ti, err
	}
	if rawExp, ok := payload["exp"]; ok && !isNull(rawExp) {
		var v float64
		if json.Unmarshal(rawExp, &v) == nil {
			ti.exp = time.Unix(int64(v), 0)
			ti.hasExp = true
		}
	}
	return ti, nil
}

func decodeObject(part string) (map[string]json.RawMessage, error) {
	b, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return nil, errMalformedToken
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		return nil, errMalformedToken
	}
	return m, nil
}

func stringMember(m map[string]json.RawMessage, key string, dst *string) (bool, error) {
	raw, ok := m[key]
	if !ok {
		return false, nil
	}
	if isNull(raw) {
		return true, errMalformedToken
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return true, errMalformedToken
	}
	return true, nil
}

// isNull reports whether raw is the JSON literal null, which json.Unmarshal
// accepts for a string or a number without a change to the target.
func isNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}
