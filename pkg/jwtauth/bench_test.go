package jwtauth

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/amagioss/opentams/pkg/jwtauth/jwtauthtest"
)

func newBenchValidator(b *testing.B) (validator *MultiIssuerValidator, token string) {
	b.Helper()
	idp := jwtauthtest.NewIDP(b, jwtauthtest.PlainHTTP())
	issuerURL, err := url.Parse(idp.IssuerURL())
	if err != nil {
		b.Fatalf("parse issuer URL: %v", err)
	}
	v, err := New(time.Hour, IssuerConfig{Name: "bench", IssuerURL: issuerURL, Audience: []string{"opentams"}})
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	now := time.Now()
	token = idp.Sign("k1", map[string]any{
		"iss": idp.IssuerURL(),
		"aud": "opentams",
		"sub": "svc-a",
		"exp": now.Add(time.Hour).Unix(),
		"iat": now.Unix(),
	}, nil)
	if _, err := v.Validate(context.Background(), token); err != nil {
		b.Fatalf("warm-up Validate: %v", err)
	}
	return v, token
}

// TC-MIA-194: v3 is not more than 25% slower than v2 (NFR-MIA-P1).
func BenchmarkValidate(b *testing.B) {
	v, token := newBenchValidator(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := v.Validate(ctx, token); err != nil {
			b.Fatalf("Validate: %v", err)
		}
	}
}

// TC-MIA-194: reported with BenchmarkValidate, no limit (NFR-MIA-P6).
func BenchmarkValidateParallel(b *testing.B) {
	v, token := newBenchValidator(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := v.Validate(ctx, token); err != nil {
				b.Errorf("Validate: %v", err)
				return
			}
		}
	})
}
