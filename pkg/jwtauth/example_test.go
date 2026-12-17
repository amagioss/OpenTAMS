package jwtauth_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/amagioss/opentams/pkg/jwtauth"
)

// TC-MIA-104: the example compiles and runs.
func ExampleNewWithOptions() {
	issuerURL, err := url.Parse("https://idp.example.com/realms/m2m")
	if err != nil {
		fmt.Println(err)
		return
	}
	v, err := jwtauth.NewWithOptions([]jwtauth.IssuerConfig{{
		Name:      "m2m",
		IssuerURL: issuerURL,
		Audience:  []string{"opentams"},
	}}, jwtauth.WithCacheTTL(15*time.Minute))
	if err != nil {
		fmt.Println(err)
		return
	}

	_, err = v.Validate(context.Background(), "not-a-jwt")
	var ve *jwtauth.ValidationError
	if errors.As(err, &ve) {
		fmt.Println(ve.Code)
	}
	// Output: malformed
}
