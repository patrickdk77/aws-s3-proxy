package config

import (
	"net"
	"testing"
	"time"

	"github.com/patrickdk77/aws-s3-proxy/internal/logwriter"
	"github.com/stretchr/testify/assert"
)

func defaultConfig() *config {
	return &config{
		AwsRegion:            "",
		AwsAPIEndpoint:       "",
		S3Bucket:             "",
		S3KeyPrefix:          "",
		IndexDocument:        "index.html",
		DirectoryListing:     false,
		DirListingCheckIndex: false,
		DirListingFormat:     "",
		HTTPCacheControl:     "",
		HTTPExpires:          "",
		BasicAuthUser:        []string{},
		BasicAuthPass:        []string{},
		Port:                 "80",
		Host:                 "",
		AccessLog:            false,
		SslCert:              "",
		SslKey:               "",
		StripPath:            "",
		ContentEncoding:      true,
		CorsAllowOrigin:      "",
		CorsAllowMethods:     "",
		CorsAllowHeaders:     "",
		CorsMaxAge:           int64(600),
		HealthCheckPath:      "",
		MetricsPath:          "",
		VersionPath:          "",
		AllPagesInDir:        false,
		MaxIdleConns:         150,
		IdleConnTimeout:      time.Duration(10) * time.Second,
		DisableCompression:   true,
		InsecureTLS:          false,
		JwksURI:              "",
		JwtSecretKey:         "",
		JwtIssuer:            "",
		JwtAudience:          "",
		SPA:                  false,
		WhiteListIPRanges:    make([]*net.IPNet, 0),
		ContentType:          "",
		ContentDisposition:   "",
		SortFileAsc:          true,
		TimeoutRead:          time.Duration(60) * time.Second,
		TimeoutWrite:         time.Duration(600) * time.Second,
		CacheTTL:             time.Duration(60) * time.Second,
		CacheTTLIndex:        time.Duration(60) * time.Second,
	}
}

func TestConfigDefaults(t *testing.T) {
	expected := defaultConfig()
	assert.Equal(t, expected, Config)
}

func TestChangeDefaults(t *testing.T) {
	oldLog, oldWriter := AccessLog, AccessLogWriter
	var lw *logwriter.Writer
	t.Run("setup", func(t *testing.T) {
		old := Config
		t.Cleanup(func() { Config = old })
		keepAccessLog(t)
		t.Setenv("DIRECTORY_LISTINGS", "1")
		t.Setenv("ACCESS_LOG", "True")
		t.Setenv("CONTENT_ENCODING", "f")
		t.Setenv("CORS_MAX_AGE", "0")
		t.Setenv("GET_ALL_PAGES_IN_DIR", "TRUE")
		t.Setenv("MAX_IDLE_CONNECTIONS", "0")
		t.Setenv("IDLE_CONNECTION_TIMEOUT", "60")
		t.Setenv("DISABLE_COMPRESSION", "FALSE")
		t.Setenv("HEALTHCHECK_PATH", "/healthz")
		t.Setenv("METRICS_PATH", "/metrics")
		t.Setenv("VERSION_PATH", "/version")
		t.Setenv("INSECURE_TLS", "t")
		t.Setenv("JWKS_URI", "https://example.com/jwks")
		t.Setenv("JWT_ISSUER", "test-iss")
		t.Setenv("JWT_AUDIENCE", "test-aud")
		t.Setenv("SPA", "TRUE")
		t.Setenv("WHITELIST_IP_RANGES", "10.0.0.0/24,198.5.5.3")
		t.Setenv("CONTENT_TYPE", "application/octet-stream")
		t.Setenv("CONTENT_DISPOSITION", "attachment")

		Setup()
		lw = AccessLogWriter

		expected := defaultConfig()
		expected.DirectoryListing = true
		expected.AccessLog = true
		expected.ContentEncoding = false
		expected.CorsMaxAge = 0
		expected.AllPagesInDir = true
		expected.MaxIdleConns = 0
		expected.HealthCheckPath = "/healthz"
		expected.MetricsPath = "/metrics"
		expected.VersionPath = "/version"
		expected.IdleConnTimeout = time.Duration(60) * time.Second
		expected.DisableCompression = false
		expected.InsecureTLS = true
		expected.JwksURI = "https://example.com/jwks"
		expected.JwtIssuer = "test-iss"
		expected.JwtAudience = "test-aud"
		expected.SPA = true
		expected.WhiteListIPRanges = make([]*net.IPNet, 0, 2)
		for _, subStr := range []string{"10.0.0.0/24", "198.5.5.3/32"} {
			_, subnet, _ := net.ParseCIDR(subStr)
			expected.WhiteListIPRanges = append(expected.WhiteListIPRanges, subnet)
		}
		expected.ContentType = "application/octet-stream"
		expected.ContentDisposition = "attachment"

		assert.Equal(t, expected, Config)
	})
	assert.Same(t, oldLog, AccessLog)
	assert.Same(t, oldWriter, AccessLogWriter)
	if assert.NotNil(t, lw) {
		_, _ = lw.Write([]byte("late\n"))
		assert.Equal(t, uint64(1), lw.Dropped())
	}
}
