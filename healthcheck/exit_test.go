package main

import (
	"errors"
	"flag"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
)

const probeChild = "S3P_TEST_PROBE_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(probeChild) == "1" {
		main()
	}
	os.Exit(m.Run())
}

func exitCode(t *testing.T, env ...string) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append([]string{probeChild + "=1"}, env...)
	if f := flag.Lookup("test.gocoverdir"); f != nil &&
		f.Value.String() != "" {
		cmd.Env = append(cmd.Env, "GOCOVERDIR="+f.Value.String())
	}
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode()
}

func target(srv *httptest.Server) []string {
	u, _ := url.Parse(srv.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	return []string{"APP_HOST=" + host, "APP_PORT=" + port,
		"HEALTHCHECK_PATH=/healthz"}
}

func TestMainExitCodeIsProbeResult(t *testing.T) {
	up := httptest.NewServer(status(http.StatusOK))
	defer up.Close()
	failing := httptest.NewServer(status(http.StatusBadGateway))
	defer failing.Close()
	down := httptest.NewServer(status(http.StatusOK))
	down.Close()
	assert.Equal(t, 0, exitCode(t, target(up)...))
	assert.Equal(t, 2, exitCode(t, target(failing)...))
	assert.Equal(t, 1, exitCode(t, target(down)...))
	assert.Equal(t, 0, exitCode(t, "APP_PORT=1"))
}
