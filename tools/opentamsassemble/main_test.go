package main

import (
	"encoding/json"
	"testing"

	api "github.com/amagioss/opentams/gen/api"
)

// isFetchableURL is the only thing standing between a hostile service
// instance and an outbound request from the operator's machine, so it gets a
// test even though the sibling demo tools carry none.
func Test_isFetchableURL(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{"https", "https://media.example.com/seg/1.ts", true},
		{"http", "http://media.example.com/seg/1.ts", true},
		{"http with port", "http://media.example.com:8080/seg/1.ts", true},
		{"file", "file:///etc/passwd", false},
		{"gopher", "gopher://example.com/1", false},
		{"data", "data:text/plain;base64,aGk=", false},
		{"s3", "s3://bucket/key", false},
		{"scheme relative", "//example.com/seg/1.ts", false},
		{"relative", "/seg/1.ts", false},
		{"no host", "http:///seg/1.ts", false},
		{"empty", "", false},
		// RFC 3986 §3.1: schemes are case-insensitive, and url.Parse
		// normalises them, so this is accepted by design.
		{"uppercase scheme", "HTTP://example.com/x", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isFetchableURL(tc.raw); got != tc.want {
				t.Errorf("isFetchableURL(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func segmentWithGetURLs(t *testing.T, raw string) api.FlowSegment {
	t.Helper()
	var s api.FlowSegment
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("unmarshal segment: %v", err)
	}
	return s
}

// TC-SB-110: pickGetURL prefers a fetchable presigned entry, else the first fetchable http(s) entry
func TestPickGetURL_PrefersPresignedThenHTTP(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"presigned after unsigned", `{"get_urls":[{"url":"http://minio:9000/b/k"},{"url":"https://minio/b/k?sig=1","presigned":true}]}`, "https://minio/b/k?sig=1"},
		{"unsigned https only", `{"get_urls":[{"url":"https://minio/b/k"}]}`, "https://minio/b/k"},
		{"s3 only", `{"get_urls":[{"url":"s3://b/k"}]}`, ""},
		{"unfetchable presigned skipped", `{"get_urls":[{"url":"file:///etc/passwd","presigned":true},{"url":"https://minio/b/k"}]}`, "https://minio/b/k"},
		{"presigned without host", `{"get_urls":[{"url":"http:///seg/1.ts","presigned":true}]}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := pickGetURL(segmentWithGetURLs(t, c.raw)); got != c.want {
				t.Fatalf("pickGetURL = %q, want %q", got, c.want)
			}
		})
	}
}
