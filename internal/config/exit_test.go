package config

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	whitelistChild = "S3P_TEST_WHITELIST"
	jwksChild      = "S3P_TEST_JWKS_URI"
)

func TestMain(m *testing.M) {
	if v, ok := os.LookupEnv(whitelistChild); ok {
		_ = os.Setenv("WHITELIST_IP_RANGES", v)
		_ = os.Setenv("JWKS_URI", os.Getenv(jwksChild))
		Setup()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func setupInChild(t *testing.T, whitelist string,
	env ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append([]string{whitelistChild + "=" + whitelist}, env...)
	if f := flag.Lookup("test.gocoverdir"); f != nil &&
		f.Value.String() != "" {
		cmd.Env = append(cmd.Env, "GOCOVERDIR="+f.Value.String())
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), stderr.String()
}

func TestSetupInvalidWhitelistExits(t *testing.T) {
	code, logs := setupInChild(t, "10.0.0.0/8,nope")
	assert.Equal(t, 1, code)
	assert.Contains(t, logs, "[config] invalid IP range "+
		"'nope/32' in WHITELIST_IP_RANGES")
}

func TestSetupValidWhitelistInChild(t *testing.T) {
	code, logs := setupInChild(t, "10.0.0.0/8,192.0.2.7")
	assert.Equal(t, 0, code)
	assert.Contains(t, logs,
		"WhiteListIPRanges enabled: [10.0.0.0/8 192.0.2.7/32]")
}

func TestSetupInvalidJwksURIExits(t *testing.T) {
	for _, uri := range []string{"idp.example.com/jwks", "not a uri",
		"idp.example.com:8443/jwks", "localhost:8080/jwks", "/jwks.json",
		"https://", "ftp://idp.example.com/jwks"} {
		code, logs := setupInChild(t, "", jwksChild+"="+uri)
		assert.Equal(t, 1, code, uri)
		assert.Contains(t, logs, "[config] invalid JWKS_URI: ", uri)
		assert.Equal(t, 1, strings.Count(logs, "Proxy to"), uri)
	}
}

func TestSetupValidJwksURIInChild(t *testing.T) {
	code, logs := setupInChild(t, "",
		jwksChild+"=https://idp.example.com/jwks")
	assert.Equal(t, 0, code)
	assert.NotContains(t, logs, "JWKS_URI")
}
