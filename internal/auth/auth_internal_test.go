package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/amagioss/opentams/internal/apperror"
	"github.com/amagioss/opentams/pkg/jwtauth"
)

type stubValidator struct{ err error }

func (s stubValidator) Validate(context.Context, string) (*jwtauth.ValidatedToken, error) {
	return nil, s.err
}

// TC-MIA-118: an error that is not a ValidationError is invalid.
func Test_TC_MIA_118_UnknownErrorIsInvalid(t *testing.T) {
	p := &JWTProvider{v: stubValidator{err: errors.New("x")}}

	_, err := p.Authenticate(context.Background(), "abc")

	var f *Failure
	require.ErrorAs(t, err, &f)
	assert.Equal(t, OutcomeInvalid, f.Outcome)
	assert.Equal(t, apperror.ErrUnauthorized, f.AppErr.Code)
	assert.Equal(t, 401, f.AppErr.Status)
	assert.Equal(t, "token is not valid", f.AppErr.Detail)
}
