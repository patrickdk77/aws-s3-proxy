package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
)

func TestJwtFailureSendsBearerChallenge(t *testing.T) {
	restoreConfig(t)
	config.Config.JwtSecretKey = "secret"
	req := httptest.NewRequest(http.MethodGet, "/f", nil)
	req.Header.Set("Authorization", "Bearer not.a.token")
	rr := httptest.NewRecorder()
	WrapHandler(func(http.ResponseWriter, *http.Request) {}).ServeHTTP(rr, req)
	assert.Equal(t, http.StatusUnauthorized, rr.Code)
	assert.Equal(t, `Bearer realm="REALM"`, rr.Header().Get("WWW-Authenticate"))
}
