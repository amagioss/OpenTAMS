package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// InternalIssuer is one entry of the issuers file (AUTH_ISSUERS_FILE).
type InternalIssuer struct {
	Name            string   `yaml:"name"`
	IssuerURL       string   `yaml:"issuerURL"`
	Audience        string   `yaml:"audience"`
	AllowedSubjects []string `yaml:"allowedSubjects"`
}

type issuersFile struct {
	Internal []InternalIssuer `yaml:"internal"`
}

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

const issuersFilePrefix = "AUTH_ISSUERS_FILE: "

// loadIssuersFile reads, decodes strictly, and examines the issuers file
// (BR-MIA-02 to BR-MIA-05). The caller ignores the slice when err is not nil.
func loadIssuersFile(path, extURL, extAud string) ([]InternalIssuer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s%w", issuersFilePrefix, err)
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var f issuersFile
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s%w", issuersFilePrefix, err)
	}
	var next yaml.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		return nil, errors.New(issuersFilePrefix + "the file must contain exactly one YAML document")
	}

	if err := validateIssuers(f.Internal, extURL, extAud); err != nil {
		return nil, err
	}
	return f.Internal, nil
}

func validateIssuers(entries []InternalIssuer, extURL, extAud string) error {
	if len(entries) == 0 {
		return errors.New(issuersFilePrefix + "internal: at least one issuer is required")
	}
	var errs []error
	firstName := make(map[string]int, len(entries))
	firstURL := make(map[string]int, len(entries))
	for i, e := range entries {
		where := fmt.Sprintf("internal[%d]", i)
		if e.Name != "" {
			where += fmt.Sprintf(" (%s)", e.Name)
		}
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("%s%s: %s", issuersFilePrefix, where, fmt.Sprintf(format, args...)))
		}

		switch {
		case e.Name == "":
			fail("name: is required")
		case !dnsLabel.MatchString(e.Name):
			fail(`name: must be a DNS label (1-63 characters from a-z, 0-9 and "-", starting and ending with a letter or digit)`)
		default:
			if j, dup := firstName[e.Name]; dup {
				fail("name: duplicates internal[%d]", j)
			} else {
				firstName[e.Name] = i
			}
		}

		switch {
		case e.IssuerURL == "":
			fail("issuerURL: is required")
		case !isCanonicalHTTPURL(e.IssuerURL):
			fail(`issuerURL: must be an absolute http or https URL with no query or fragment, got %q`, e.IssuerURL)
		default:
			if j, dup := firstURL[e.IssuerURL]; dup {
				fail("issuerURL: duplicates internal[%d]", j)
			} else {
				firstURL[e.IssuerURL] = i
			}
		}

		if e.Audience == "" {
			fail("audience: is required")
		}

		if len(e.AllowedSubjects) == 0 {
			fail("allowedSubjects: at least one subject is required")
		}
		for k, s := range e.AllowedSubjects {
			if s == "" {
				fail("allowedSubjects[%d]: must not be empty", k)
			}
		}

		if extURL != "" && e.IssuerURL == extURL && e.Audience == extAud {
			fail("issuerURL and audience: must not equal AUTH_EXTERNAL_ISSUER_URL and AUTH_EXTERNAL_AUDIENCE")
		}
	}
	return errors.Join(errs...)
}

// isCanonicalHTTPURL reports whether s is an absolute http(s) URL that has no
// query or fragment and that url.Parse renders back to the same text, because
// routing compares URL.String() with the "iss" claim (BR-MIA-04 rule 4).
func isCanonicalHTTPURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") &&
		u.Host != "" &&
		!strings.ContainsAny(s, "?#") &&
		u.String() == s
}
