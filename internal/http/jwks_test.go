package http

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MicahParks/jwkset"
	"github.com/golang-jwt/jwt/v5"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
)

const (
	jwksChild      = "S3P_TEST_JWKS_URI"
	jwksChildToken = "S3P_TEST_JWKS_TOKEN"
)

func TestMain(m *testing.M) {
	if uri, ok := os.LookupEnv(jwksChild); ok {
		config.Config.JwksURI = uri
		config.Config.JwtSecretKey = ""
		config.Config.JwtUserField = "email"
		info := &ReqInfo{user: "-"}
		tok := os.Getenv(jwksChildToken)
		if isValidJwt(jwtReq(tok), info) || info.user != "-" {
			os.Exit(3)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var (
	jwksSetup sync.Once
	jwksURL   string
	jwksErr   error
	rsaKey    *rsa.PrivateKey
	ecKey     *ecdsa.PrivateKey
)

func startJwks() error {
	var err error
	if rsaKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		return err
	}
	if ecKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		return err
	}
	store := jwkset.NewMemoryStorage()
	for kid, pub := range map[string]any{"rsa": &rsaKey.PublicKey,
		"ec": &ecKey.PublicKey} {
		jwk, err := jwkset.NewJWKFromKey(pub, jwkset.JWKOptions{
			Metadata: jwkset.JWKMetadataOptions{KID: kid}})
		if err != nil {
			return err
		}
		if err = store.KeyWrite(context.Background(), jwk); err != nil {
			return err
		}
	}
	raw, err := store.JSONPublic(context.Background())
	if err != nil {
		return err
	}
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
		}))
	jwksURL = srv.URL
	return nil
}

func jwksMode(t *testing.T) {
	t.Helper()
	jwksSetup.Do(func() { jwksErr = startJwks() })
	if jwksErr != nil {
		t.Fatal(jwksErr)
	}
	restoreConfig(t)
	config.Config.JwtSecretKey = ""
	config.Config.JwksURI = jwksURL
	config.Config.JwtUserField = "email"
}

func secretMode(t *testing.T) {
	t.Helper()
	restoreConfig(t)
	config.Config.JwksURI = ""
	config.Config.JwtSecretKey = "secret"
	config.Config.JwtUserField = "email"
}

func token(t *testing.T, m jwt.SigningMethod, kid string, key any,
	claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(m, claims)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func modeToken(t *testing.T, mode string, claims jwt.MapClaims) string {
	t.Helper()
	if mode == "jwks" {
		return token(t, jwt.SigningMethodRS256, "rsa", rsaKey, claims)
	}
	return token(t, jwt.SigningMethodHS256, "", []byte("secret"), claims)
}

func setMode(t *testing.T, mode string) {
	t.Helper()
	if mode == "jwks" {
		jwksMode(t)
		return
	}
	secretMode(t)
}

func swapPayload(a, b string) string {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	return pa[0] + "." + pb[1] + "." + pa[2]
}

func TestJwksTokens(t *testing.T) {
	jwksMode(t)
	claims := jwt.MapClaims{"email": "a@x"}
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY",
		Bytes: der})
	none := jwt.UnsafeAllowNoneSignatureType
	rs := token(t, jwt.SigningMethodRS256, "rsa", rsaKey, claims)
	rsB := token(t, jwt.SigningMethodRS256, "rsa", rsaKey,
		jwt.MapClaims{"email": "b@x"})
	for _, c := range []struct {
		name  string
		tok   string
		valid bool
	}{
		{"rsa", rs, true},
		{"ec", token(t, jwt.SigningMethodES256, "ec", ecKey, claims),
			true},
		{"swapped payload", swapPayload(rs, rsB), false},
		{"other ec key", token(t, jwt.SigningMethodES256, "ec", other,
			claims), false},
		{"unknown kid", token(t, jwt.SigningMethodRS256, "nope",
			rsaKey, claims), false},
		{"hs256 with public key", token(t, jwt.SigningMethodHS256,
			"rsa", pubPEM, claims), false},
		{"hs256 with public key no kid", token(t,
			jwt.SigningMethodHS256, "", pubPEM, claims), false},
		{"alg none", token(t, jwt.SigningMethodNone, "rsa", none,
			claims), false},
		{"alg none no kid", token(t, jwt.SigningMethodNone, "", none,
			claims), false},
	} {
		info := &ReqInfo{user: "-"}
		assert.Equal(t, c.valid, isValidJwt(jwtReq(c.tok), info), c.name)
		want := "-"
		if c.valid {
			want = "a@x"
		}
		assert.Equal(t, want, info.user, c.name)
	}
}

func TestJwksUnusableURIRejects(t *testing.T) {
	tok := token(t, jwt.SigningMethodHS256, "", []byte(""),
		jwt.MapClaims{"email": "a@x"})
	_, err := jwt.Parse(tok, func(*jwt.Token) (any, error) {
		return []byte(""), nil
	})
	if !assert.NoError(t, err) {
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = []string{jwksChild + "=not a uri", jwksChildToken + "=" + tok}
	if f := flag.Lookup("test.gocoverdir"); f != nil &&
		f.Value.String() != "" {
		cmd.Env = append(cmd.Env, "GOCOVERDIR="+f.Value.String())
	}
	out, err := cmd.CombinedOutput()
	assert.NoError(t, err, string(out))
}

func TestJwtIssuerAudience(t *testing.T) {
	for _, mode := range []string{"secret", "jwks"} {
		setMode(t, mode)
		config.Config.JwtIssuer = "iss-1"
		config.Config.JwtAudience = "aud-1"
		for _, c := range []struct {
			claims jwt.MapClaims
			valid  bool
		}{
			{jwt.MapClaims{"iss": "iss-1", "aud": "aud-1"}, true},
			{jwt.MapClaims{"iss": "iss-1",
				"aud": []string{"x", "aud-1"}}, true},
			{jwt.MapClaims{"iss": "iss-2", "aud": "aud-1"}, false},
			{jwt.MapClaims{"iss": "iss-1", "aud": "aud-2"}, false},
			{jwt.MapClaims{"aud": "aud-1"}, false},
			{jwt.MapClaims{"iss": "iss-1"}, false},
		} {
			c.claims["email"] = "a@x"
			info := &ReqInfo{user: "-"}
			assert.Equal(t, c.valid, isValidJwt(jwtReq(modeToken(t,
				mode, c.claims)), info), "%s %v", mode, c.claims)
		}
	}
}

func TestJwtTimeClaims(t *testing.T) {
	now := time.Now()
	hour := time.Hour
	for _, mode := range []string{"secret", "jwks"} {
		setMode(t, mode)
		for _, c := range []struct {
			claims jwt.MapClaims
			valid  bool
		}{
			{jwt.MapClaims{"exp": now.Add(hour).Unix(),
				"nbf": now.Add(-hour).Unix()}, true},
			{jwt.MapClaims{"exp": now.Add(-hour).Unix()}, false},
			{jwt.MapClaims{"nbf": now.Add(hour).Unix()}, false},
		} {
			info := &ReqInfo{user: "-"}
			assert.Equal(t, c.valid, isValidJwt(jwtReq(modeToken(t,
				mode, c.claims)), info), "%s %v", mode, c.claims)
		}
	}
}

func TestJwtIssuedAtInFuture(t *testing.T) {
	now := time.Now()
	for _, mode := range []string{"secret", "jwks"} {
		setMode(t, mode)
		for _, c := range []struct {
			iat   time.Time
			valid bool
		}{
			{now.Add(-time.Hour), true},
			{now.Add(time.Hour), false},
		} {
			info := &ReqInfo{user: "-"}
			tok := modeToken(t, mode, jwt.MapClaims{"email": "a@x",
				"iat": c.iat.Unix()})
			assert.Equal(t, c.valid, isValidJwt(jwtReq(tok), info),
				"%s %v", mode, c.iat)
		}
	}
}

func userInLog(t *testing.T, tok string) (string, string) {
	t.Helper()
	line := accessLogged(t, jwtReq(tok), ok)
	m := regexp.MustCompile(`^\S+ \S+ - (\S+) \[[^]]*\] "[^"]*" (\d+) `).
		FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("access log line not matched: %q", line)
	}
	return m[1], m[2]
}

func TestJwtUserOnlyFromValidatedToken(t *testing.T) {
	past := time.Now().Add(-time.Hour).Unix()
	for _, mode := range []string{"secret", "jwks"} {
		setMode(t, mode)
		config.Config.JwtIssuer = "iss-1"
		good := jwt.MapClaims{"email": "a@x", "iss": "iss-1"}
		forged := []string{
			modeToken(t, mode, jwt.MapClaims{"email": "evil@x",
				"iss": "iss-1", "exp": past}),
			modeToken(t, mode, jwt.MapClaims{"email": "evil@x",
				"iss": "iss-2"}),
		}
		if mode == "jwks" {
			forged = append(forged,
				swapPayload(modeToken(t, mode, good),
					modeToken(t, mode, jwt.MapClaims{
						"email": "evil@x", "iss": "iss-1"})),
				token(t, jwt.SigningMethodHS256, "rsa",
					[]byte("guess"), good))
		} else {
			forged = append(forged, token(t, jwt.SigningMethodHS256,
				"", []byte("other"), jwt.MapClaims{
					"email": "evil@x", "iss": "iss-1"}))
		}
		for i, tok := range forged {
			user, status := userInLog(t, tok)
			assert.Equal(t, "-", user, "%s forged %d", mode, i)
			assert.Equal(t, "401", status, "%s forged %d", mode, i)
		}
		user, status := userInLog(t, modeToken(t, mode, good))
		assert.Equal(t, "a@x", user, mode)
		assert.Equal(t, "200", status, mode)
	}
}

func TestJwtUserUnverifiedWithoutKey(t *testing.T) {
	restoreConfig(t)
	config.Config.JwtSecretKey = ""
	config.Config.JwksURI = ""
	config.Config.JwtUserField = "email"
	tok := token(t, jwt.SigningMethodHS256, "", []byte("anyone"),
		jwt.MapClaims{"email": "a@x"})
	user, status := userInLog(t, tok)
	assert.Equal(t, "a@x", user)
	assert.Equal(t, "200", status)
}
