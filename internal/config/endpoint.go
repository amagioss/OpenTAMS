package config

import (
	"errors"
	"net/url"
	"strings"
)

var errEndpoint = errors.New("OBJECT_STORE_ENDPOINT: must be an absolute http or https URL " +
	"with a host and an optional port, and no path, query, fragment, or user information")

// normalizeEndpoint returns raw as <scheme>://<host>[:<port>] in lowercase,
// without a default port and without the path "/". The error never contains
// raw, because raw can hold credentials.
func normalizeEndpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", errEndpoint
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errEndpoint
	}
	if u.Opaque != "" || u.User != nil || u.Hostname() == "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" {
		return "", errEndpoint
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host, nil
}
