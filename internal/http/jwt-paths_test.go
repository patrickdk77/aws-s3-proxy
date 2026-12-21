package http

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
)

func authReq(header, value string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, sample, nil)
	if value != "" {
		req.Header.Set(header, value)
	}
	return req
}

func TestJwtTokenMissingOrMalformedHeader(t *testing.T) {
	restoreConfig(t)
	config.Config.JwtUserField = "email"
	for _, value := range []string{"", "Basic dTpw",
		"Bearer a Bearer b", "Bearer ", "Bearer    "} {
		config.Config.JwtSecretKey = "secret"
		assert.False(t, isValidJwt(authReq("Authorization",
			value), &ReqInfo{}), value)
		config.Config.JwtSecretKey = ""
		assert.True(t, isValidJwt(authReq("Authorization",
			value), &ReqInfo{}), value)
	}
}

func TestJwtCustomHeaderMissing(t *testing.T) {
	restoreConfig(t)
	config.Config.JwtHeader = "Cf-Access-Jwt-Assertion"
	config.Config.JwtUserField = "email"
	tok := signed(t, "secret", jwt.MapClaims{"email": "a@x"})
	req := authReq("Authorization", "Bearer "+tok)
	config.Config.JwtSecretKey = "secret"
	assert.False(t, isValidJwt(req, &ReqInfo{}))
	config.Config.JwtSecretKey = ""
	assert.True(t, isValidJwt(req, &ReqInfo{}))
}

func signed(t *testing.T, key string, claims jwt.MapClaims) string {
	t.Helper()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).
		SignedString([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestJwtUserFieldOnlyTakesUserFromAnyToken(t *testing.T) {
	restoreConfig(t)
	config.Config.JwtSecretKey = ""
	config.Config.JwtUserField = "email"
	info := &ReqInfo{user: "-"}
	tok := signed(t, "someone-elses-key",
		jwt.MapClaims{"email": "a@example.com"})
	assert.True(t, isValidJwt(jwtReq(tok), info))
	assert.Equal(t, "a@example.com", info.user)
}

func TestJwtWrongKeyStillRejectedWithUser(t *testing.T) {
	restoreConfig(t)
	config.Config.JwtSecretKey = "secret"
	config.Config.JwtUserField = "email"
	info := &ReqInfo{user: "-"}
	tok := signed(t, "other", jwt.MapClaims{"email": "a@x"})
	assert.False(t, isValidJwt(jwtReq(tok), info))
}

func TestJwtNonStringUserIgnored(t *testing.T) {
	restoreConfig(t)
	config.Config.JwtSecretKey = "secret"
	config.Config.JwtUserField = "email"
	info := &ReqInfo{user: "-"}
	tok := signed(t, "secret", jwt.MapClaims{"email": 42})
	assert.True(t, isValidJwt(jwtReq(tok), info))
	assert.Equal(t, "-", info.user)
}

func bearerInside(t *testing.T, key string) string {
	t.Helper()
	enc := base64.RawURLEncoding
	head := enc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload := []byte(`{"email":"a@x","p":"`)
	for len(payload)%3 != 0 {
		payload = append(payload, 'x')
	}
	payload = append(payload, "a0^j\xb7\xab\"}"...)
	signing := head + "." + enc.EncodeToString(payload)
	sig, err := jwt.SigningMethodHS256.Sign(signing, []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	tok := signing + "." + enc.EncodeToString(sig)
	if !strings.Contains(tok, "Bearer") {
		t.Fatalf("token %q has no Bearer text", tok)
	}
	return tok
}

func TestJwtBearerScheme(t *testing.T) {
	restoreConfig(t)
	config.Config.JwtSecretKey = "secret"
	config.Config.JwtUserField = "email"
	tok := signed(t, "secret", jwt.MapClaims{"email": "a@x"})
	for value, valid := range map[string]bool{
		"Bearer " + tok:                       true,
		"bearer " + tok:                       true,
		"BEARER " + tok:                       true,
		"Bearer   " + tok:                     true,
		"Bearer " + bearerInside(t, "secret"): true,
		"Bearer" + tok:                        false,
		"Token Bearer " + tok:                 false,
		"xBearer " + tok:                      false,
		"Basic " + tok:                        false,
	} {
		info := &ReqInfo{user: "-"}
		assert.Equal(t, valid, isValidJwt(authReq("Authorization",
			value), info), value)
		want := "-"
		if valid {
			want = "a@x"
		}
		assert.Equal(t, want, info.user, value)
	}
}
