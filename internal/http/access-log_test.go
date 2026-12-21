package http

import (
	"bytes"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
)

func accessLogged(t *testing.T, req *http.Request,
	h http.HandlerFunc) string {
	t.Helper()
	var buf bytes.Buffer
	old := config.AccessLog
	t.Cleanup(func() { config.AccessLog = old })
	config.AccessLog = log.New(&buf, "", 0)
	config.Config.AccessLog = true
	WrapHandler(h).ServeHTTP(httptest.NewRecorder(), req)
	return buf.String()
}

func created(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusCreated)
	_, _ = io.WriteString(w, "hello")
}

func ok(http.ResponseWriter, *http.Request) {}

const stamp = `\[\d{4}-\d\d-\d\d \d\d:\d\d:\d\d [-+]\d{4}\]`

func TestAccessLogLine(t *testing.T) {
	restoreConfig(t)
	req := httptest.NewRequest(http.MethodGet, "/foo?q=1", nil)
	req.Header.Set("Referer", "https://ref.example/")
	req.Header.Set("User-Agent", "curl/8")
	line := accessLogged(t, req, created)
	assert.Regexp(t, regexp.MustCompile(`^example\.com `+
		`192\.0\.2\.1 - - `+stamp+` "GET /foo\?q=1 HTTP/1\.1" `+
		`201 5 "https://ref\.example/" "curl/8" \d+\.\d{3}\n$`),
		line)
}

func TestAccessLogOnAbortedResponse(t *testing.T) {
	restoreConfig(t)
	var buf bytes.Buffer
	old := config.AccessLog
	t.Cleanup(func() { config.AccessLog = old })
	config.AccessLog = log.New(&buf, "", 0)
	config.Config.AccessLog = true
	req := httptest.NewRequest(http.MethodGet, "/big", nil)
	var rec any
	func() {
		defer func() { rec = recover() }()
		WrapHandler(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "partial")
			panic(http.ErrAbortHandler)
		}).ServeHTTP(httptest.NewRecorder(), req)
	}()
	err, _ := rec.(error)
	assert.ErrorIs(t, err, http.ErrAbortHandler)
	assert.Regexp(t, regexp.MustCompile(`"GET /big HTTP/1\.1" 200 7 `), buf.String())
}

func TestAccessLogDashesForMissingFields(t *testing.T) {
	restoreConfig(t)
	req := httptest.NewRequest(http.MethodHead, "/foo", nil)
	req.Host = ""
	line := accessLogged(t, req, ok)
	assert.Regexp(t, regexp.MustCompile(`^- 192\.0\.2\.1 - - `+
		stamp+` "HEAD /foo HTTP/1\.1" 200 0 "-" "-" `), line)
}

func TestAccessLogSkipsHealthCheckPath(t *testing.T) {
	restoreConfig(t)
	config.Config.HealthCheckPath = "/healthz"
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	assert.Empty(t, accessLogged(t, req, ok))
	req = httptest.NewRequest(http.MethodGet, "/healthz/x", nil)
	assert.Contains(t, accessLogged(t, req, ok), `"GET /healthz/x `)
}

func TestAccessLogDisabled(t *testing.T) {
	restoreConfig(t)
	var buf bytes.Buffer
	old := config.AccessLog
	t.Cleanup(func() { config.AccessLog = old })
	config.AccessLog = log.New(&buf, "", 0)
	config.Config.AccessLog = false
	req := httptest.NewRequest(http.MethodGet, "/foo", nil)
	WrapHandler(created).ServeHTTP(httptest.NewRecorder(), req)
	assert.Empty(t, buf.String())
}

func TestAccessLogUsernameHeader(t *testing.T) {
	restoreConfig(t)
	config.Config.UsernameHeader = "Cf-Access-Authenticated-User-Email"
	req := httptest.NewRequest(http.MethodGet, "/foo", nil)
	req.Header.Set(config.Config.UsernameHeader, "a@example.com")
	assert.Contains(t, accessLogged(t, req, ok),
		" 192.0.2.1 - a@example.com [")
	req = httptest.NewRequest(http.MethodGet, "/foo", nil)
	assert.Contains(t, accessLogged(t, req, ok), " 192.0.2.1 - - [")
}

func TestAccessLogRejectedRequests(t *testing.T) {
	denied := `"GET /foo HTTP/1.1" 401 0 `
	t.Run("basic auth", func(t *testing.T) {
		restoreConfig(t)
		config.Config.BasicAuthUser = []string{"alice"}
		config.Config.BasicAuthPass = []string{"apw"}
		req := httptest.NewRequest(http.MethodGet, "/foo", nil)
		req.SetBasicAuth("alice", "wrong")
		line := accessLogged(t, req, created)
		assert.Contains(t, line, "192.0.2.1 - - [")
		assert.Contains(t, line, denied)
		req.SetBasicAuth("alice", "apw")
		line = accessLogged(t, req, created)
		assert.Contains(t, line, "192.0.2.1 - alice [")
		assert.Contains(t, line, `"GET /foo HTTP/1.1" 201 5 `)
	})
	t.Run("whitelist", func(t *testing.T) {
		restoreConfig(t)
		_, other, _ := net.ParseCIDR("198.51.100.0/24")
		config.Config.WhiteListIPRanges = []*net.IPNet{other}
		req := httptest.NewRequest(http.MethodGet, "/foo", nil)
		assert.Contains(t, accessLogged(t, req, created), denied)
	})
	t.Run("jwt", func(t *testing.T) {
		restoreConfig(t)
		config.Config.JwtSecretKey = "secret"
		req := httptest.NewRequest(http.MethodGet, "/foo", nil)
		assert.Contains(t, accessLogged(t, req, created), denied)
	})
	t.Run("cors preflight", func(t *testing.T) {
		corsSetup(t)
		req := httptest.NewRequest(http.MethodOptions, "/foo", nil)
		req.Header.Set(preflightHeader, "GET")
		assert.Contains(t, accessLogged(t, req, created),
			`"OPTIONS /foo HTTP/1.1" 204 0 `)
	})
}

func loggedIP(t *testing.T, forwarded string) string {
	t.Helper()
	restoreConfig(t)
	config.Config.ForwardedFor = "X-Forwarded-For"
	req := httptest.NewRequest(http.MethodGet, "/foo", nil)
	req.RemoteAddr = "192.0.2.10:4321"
	req.Header.Set("X-Forwarded-For", forwarded)
	fields := strings.Fields(accessLogged(t, req, ok))
	if len(fields) < 2 {
		t.Fatalf("no access log line for %q", forwarded)
	}
	return fields[1]
}

func TestClientIPFromForwardedValue(t *testing.T) {
	for forwarded, want := range map[string]string{
		"203.0.113.9":           "203.0.113.9",
		"203.0.113.9:5555":      "203.0.113.9",
		"10.0.0.1, 2001:db8::7": "2001:db8::7",
		"[2001:db8::8]:443":     "2001:db8::8",
		"bad]addr":              "192.0.2.10",
		"10.0.0.1, x[y":         "192.0.2.10",
	} {
		assert.Equal(t, want, loggedIP(t, forwarded), forwarded)
	}
}

func TestClientIPFallbackStillWhitelisted(t *testing.T) {
	restoreConfig(t)
	_, peer, _ := net.ParseCIDR("192.0.2.0/24")
	config.Config.WhiteListIPRanges = []*net.IPNet{peer}
	config.Config.ForwardedFor = "X-Forwarded-For"
	req := httptest.NewRequest(http.MethodGet, "/foo", nil)
	req.RemoteAddr = "192.0.2.10:4321"
	req.Header.Set("X-Forwarded-For", "bad]addr")
	called := false
	WrapHandler(func(http.ResponseWriter, *http.Request) {
		called = true
	}).ServeHTTP(httptest.NewRecorder(), req)
	assert.True(t, called)
}

func TestAccessLogTimestampZone(t *testing.T) {
	restoreConfig(t)
	local := time.Local
	t.Cleanup(func() { time.Local = local })
	time.Local = time.FixedZone("UTC+5", 5*3600)
	req := httptest.NewRequest(http.MethodGet, "/foo", nil)
	line := accessLogged(t, req, ok)
	m := regexp.MustCompile(`\[(.*?)\]`).FindStringSubmatch(line)
	if !assert.Len(t, m, 2) {
		return
	}
	logged, err := time.Parse("2006-01-02 15:04:05 -0700", m[1])
	if assert.NoError(t, err) {
		assert.WithinDuration(t, time.Now(), logged, time.Minute)
	}
}

func TestAccessLogEscapesClientFields(t *testing.T) {
	restoreConfig(t)
	config.Config.JwtUserField = "email"
	config.Config.ForwardedFor = "X-Forwarded-For"
	forged := "x\n203.0.113.9 - admin [2026-01-01 00:00:00 +0000] " +
		"\"GET /secret HTTP/1.1\" 200 1 \"-\" \"-\" 0.001"
	tok := signed(t, "any", jwt.MapClaims{"email": forged})
	req := jwtReq(tok)
	req.Method = "G\x01T"
	req.Host = "h\rx"
	req.Proto = "HTTP/1.1\x00"
	req.URL.RawQuery = "q=\"\x7f"
	req.Header.Set("X-Forwarded-For", "192.0.2.5\tx")
	req.Header.Set("Referer", "r\nx")
	req.Header.Set("User-Agent", "a\tb\x1b\"c")
	line := accessLogged(t, req, ok)
	assert.Equal(t, 1, strings.Count(line, "\n"), line)
	assert.True(t, strings.HasSuffix(line, "\n"), line)
	for _, want := range []string{`h\rx `, `192.0.2.5\tx - `,
		` - x\n203.0.113.9 - admin `, `\"GET /secret HTTP/1.1\"`,
		`"G\x01T `, `/foo?q=\"\x7f HTTP/1.1\x00"`, ` "r\nx" `,
		` "a\tb\x1b\"c" `} {
		assert.Contains(t, line, want)
	}
}

func TestAccessLogEscapesUsernameHeader(t *testing.T) {
	restoreConfig(t)
	config.Config.UsernameHeader = "X-User"
	req := httptest.NewRequest(http.MethodGet, "/foo", nil)
	req.Header.Set("X-User", "a\nb")
	line := accessLogged(t, req, ok)
	assert.Equal(t, 1, strings.Count(line, "\n"), line)
	assert.Contains(t, line, ` - a\nb [`)
}
