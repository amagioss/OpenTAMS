package middleware

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/amagioss/opentams/internal/apperror"
	"github.com/amagioss/opentams/internal/auth"
	"github.com/amagioss/opentams/pkg/httplog"
	"github.com/amagioss/opentams/pkg/httprecovery"
	"github.com/amagioss/opentams/pkg/requestid/ginadapter"
)

const authSubjectKey = "github.com/amagioss/opentams/internal/httpx/middleware:subject"

// Auth returns a gin middleware that requires a Bearer token on every
// request. The token is verified via the supplied auth.Provider and the
// resulting principal's Subject is stored on the gin context (retrievable
// via AuthSubject). On failure the middleware puts the AppError of the
// provider's *auth.Failure on the gin context for ErrorHandler to format
// and aborts the chain. m may be nil. Each request is counted once in m and
// adds the auth_* fields to the request log.
func Auth(provider auth.Provider, m *auth.Metrics) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		token, ok := strings.CutPrefix(header, "Bearer ")
		if !ok || token == "" {
			reject(c, m, &auth.Failure{
				Outcome: auth.OutcomeMissingToken,
				AppErr:  apperror.New(apperror.ErrUnauthorized, "missing or malformed Authorization header"),
			})
			return
		}
		principal, err := provider.Authenticate(c.Request.Context(), token)
		if err != nil {
			var f *auth.Failure
			if !errors.As(err, &f) || f.AppErr == nil {
				f = &auth.Failure{
					Outcome: auth.OutcomeInvalid,
					AppErr:  apperror.New(apperror.ErrUnauthorized, "token is not valid"),
				}
			}
			reject(c, m, f)
			return
		}
		m.Observe(principal.IssuerName, auth.OutcomeOK)
		httplog.AddFields(c.Request.Context(),
			zap.String("auth_subject", principal.Subject),
			zap.String("auth_issuer", principal.IssuerName),
		)
		c.Set(authSubjectKey, principal.Subject)
		c.Next()
	}
}

func reject(c *gin.Context, m *auth.Metrics, f *auth.Failure) {
	m.Observe(f.Issuer, f.Outcome)
	fields := []zap.Field{zap.String("auth_failure", string(f.Outcome))}
	if f.Outcome == auth.OutcomeNotAllowed {
		fields = append(fields, zap.String("auth_subject", f.Subject), zap.String("auth_issuer", f.Issuer))
	}
	httplog.AddFields(c.Request.Context(), fields...)
	if f.Outcome == auth.OutcomeKeysUnavailable {
		c.Header("Retry-After", strconv.Itoa(int(f.RetryAfter.Seconds())))
	}
	_ = c.Error(f.AppErr)
	c.Abort()
}

// AuthSubject returns the authenticated subject ID stored on the gin
// context by Auth. Returns the empty string when no Auth middleware
// ran or no Bearer token was attached.
func AuthSubject(c *gin.Context) string {
	v, _ := c.Get(authSubjectKey)
	s, _ := v.(string)
	return s
}

// ErrorHandler returns a gin middleware that converts trailing
// errors on the gin context into RFC 9457 problem+json responses.
// AppError values are mapped to their catalogued status and Problem
// Details URI; any other error is mapped to a generic
// 500 Internal Server Error.
func ErrorHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if c.Writer.Written() || len(c.Errors) == 0 {
			return
		}
		err := c.Errors.Last().Err
		var ae *apperror.AppError
		if errors.As(err, &ae) {
			pd := ae.ToProblemDetails(c.Request.RequestURI, ginadapter.FromContext(c))
			c.Header("Content-Type", "application/problem+json")
			c.JSON(ae.Status, pd)
			return
		}
		pd := apperror.ProblemDetails{
			Title:     "Internal Server Error",
			Status:    http.StatusInternalServerError,
			Instance:  c.Request.RequestURI,
			RequestID: ginadapter.FromContext(c),
		}
		c.Header("Content-Type", "application/problem+json")
		c.JSON(http.StatusInternalServerError, pd)
	}
}

// PanicWriter returns a httprecovery.ResponseWriter that emits a
// generic 500 problem+json body. It is consumed by the
// `pkg/httprecovery/ginadapter` middleware so panics surface as
// well-formed TAMS errors rather than the gin default plaintext.
func PanicWriter() httprecovery.ResponseWriter {
	return func(w http.ResponseWriter, _ any, _ []byte) {
		pd := apperror.ProblemDetails{
			Title:  "Internal Server Error",
			Status: http.StatusInternalServerError,
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(pd)
	}
}
