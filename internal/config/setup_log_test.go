package config

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestEnvDurationsAndSizes(t *testing.T) {
	setupWith(t, map[string]string{
		"DIRECTORY_LISTINGS_CHECK_INDEX": "true",
		"POST_TIMEOUT":                   "5",
		"CACHE_SIZE":                     "40",
		"CACHE_TTL":                      "7",
		"CACHE_TTL_INDEX":                "9",
		"CACHE_MAX_FILE_SIZE":            "3",
	})
	assert.True(t, Config.DirListingCheckIndex)
	assert.Equal(t, 5*time.Second, Config.TimeoutRead)
	assert.Equal(t, 7*time.Second, Config.CacheTTL)
	assert.Equal(t, 9*time.Second, Config.CacheTTLIndex)
	assert.Equal(t, int64(3<<20), Config.CacheMaxFileSize)
}

func TestBasicAuthUsersSplit(t *testing.T) {
	logs := setupWith(t, map[string]string{
		"BASIC_AUTH_USER": "alice bob",
		"BASIC_AUTH_PASS": "apw bpw",
	})
	assert.Equal(t, []string{"alice", "bob"}, Config.BasicAuthUser)
	assert.Equal(t, []string{"apw", "bpw"}, Config.BasicAuthPass)
	assert.Contains(t, logs,
		"[config] Basic authentication: [alice bob]")
	assert.NotContains(t, logs, "entries")
	assert.NotContains(t, logs, "bpw")
}

func TestBasicAuthExtraSpaces(t *testing.T) {
	for _, env := range []map[string]string{
		{"BASIC_AUTH_USER": "alice bob ", "BASIC_AUTH_PASS": "apw bpw "},
		{"BASIC_AUTH_USER": " alice  bob", "BASIC_AUTH_PASS": "apw\tbpw"},
	} {
		setupWith(t, env)
		assert.Equal(t, []string{"alice", "bob"}, Config.BasicAuthUser,
			env)
		assert.Equal(t, []string{"apw", "bpw"}, Config.BasicAuthPass,
			env)
	}
}

func TestBasicAuthCountMismatchLogged(t *testing.T) {
	logs := setupWith(t, map[string]string{
		"BASIC_AUTH_USER": "alice bob",
		"BASIC_AUTH_PASS": "apw",
	})
	assert.Contains(t, logs, "[config] BASIC_AUTH_USER has 2 "+
		"entries but BASIC_AUTH_PASS has 1")
}

func TestBasicAuthNeedsBoth(t *testing.T) {
	logs := setupWith(t, map[string]string{
		"BASIC_AUTH_USER": "alice",
		"BASIC_AUTH_PASS": "",
	})
	assert.Equal(t, []string{"alice"}, Config.BasicAuthUser)
	assert.Empty(t, Config.BasicAuthPass)
	assert.NotContains(t, logs, "Basic authentication")
}

func TestTLSLoggedOnlyWithBothFiles(t *testing.T) {
	for _, c := range []struct {
		cert, key string
		want      bool
	}{
		{"/c.pem", "/k.pem", true},
		{"/c.pem", "", false},
		{"", "/k.pem", false},
	} {
		logs := setupWith(t, map[string]string{
			"SSL_CERT_PATH": c.cert,
			"SSL_KEY_PATH":  c.key,
		})
		assert.Equal(t, c.cert, Config.SslCert)
		assert.Equal(t, c.key, Config.SslKey)
		assert.Equal(t, c.want,
			strings.Contains(logs, "[config] TLS enabled."), c)
	}
}

func TestCorsLoggedWhenEnabled(t *testing.T) {
	logs := setupWith(t, map[string]string{
		"CORS_ALLOW_ORIGIN": "https://app.example.com",
		"CORS_MAX_AGE":      "600",
	})
	assert.Contains(t, logs,
		"[config] CORS enabled: https://app.example.com")
	logs = setupWith(t, map[string]string{
		"CORS_ALLOW_ORIGIN": "https://app.example.com",
		"CORS_MAX_AGE":      "0",
	})
	assert.NotContains(t, logs, "CORS enabled")
}
