package main

import (
	"bytes"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/patrickdk77/aws-s3-proxy/internal/logwriter"
	"github.com/stretchr/testify/assert"
)

const (
	mainChild = "S3P_TEST_RUN_MAIN"
	slowLog   = "S3P_TEST_SLOW_ACCESS_LOG"
)

type slowWriter struct {
	w     io.Writer
	delay time.Duration
}

func (s slowWriter) Write(p []byte) (int, error) {
	time.Sleep(s.delay)
	return s.w.Write(p)
}

func TestMain(m *testing.M) {
	if os.Getenv(mainChild) == "1" {
		commit = os.Getenv("S3P_TEST_COMMIT")
		date = os.Getenv("S3P_TEST_DATE")
		if os.Getenv(slowLog) == "1" {
			config.AccessLogWriter = logwriter.New(
				slowWriter{os.Stdout, 300 * time.Millisecond}, 0)
			config.AccessLog = log.New(config.AccessLogWriter, "", 0)
		}
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type child struct {
	cmd    *exec.Cmd
	stderr bytes.Buffer
	stdout chan string
	exited chan struct{}
	url    string
}

var creds = []string{"AWS_ACCESS_KEY_ID=AKIDTEST",
	"AWS_SECRET_ACCESS_KEY=test"}

func childEnv(extra ...string) []string {
	env := []string{
		mainChild + "=1",
		"AWS_CONFIG_FILE=" + os.DevNull,
		"AWS_SHARED_CREDENTIALS_FILE=" + os.DevNull,
		"AWS_EC2_METADATA_DISABLED=true",
		"AWS_MAX_ATTEMPTS=1",
		"HTTP_PROXY=http://127.0.0.1:1",
		"HTTPS_PROXY=http://127.0.0.1:1",
	}
	if f := flag.Lookup("test.gocoverdir"); f != nil &&
		f.Value.String() != "" {
		env = append(env, "GOCOVERDIR="+f.Value.String())
	}
	return append(env, extra...)
}

func launch(t *testing.T, env []string) *child {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	c := &child{
		cmd:    exec.Command(os.Args[0], "-test.run=^$"),
		stdout: make(chan string, 1),
		exited: make(chan struct{}),
	}
	c.cmd.Env = env
	c.cmd.Stdout = w
	c.cmd.Stderr = &c.stderr
	err = c.cmd.Start()
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		t.Fatal(err)
	}
	go func() {
		b, _ := io.ReadAll(r)
		_ = r.Close()
		c.stdout <- string(b)
	}()
	go func() {
		_ = c.cmd.Wait()
		close(c.exited)
	}()
	t.Cleanup(func() {
		_ = c.cmd.Process.Kill()
		<-c.exited
	})
	return c
}

func (c *child) wait(t *testing.T) (int, string, string) {
	t.Helper()
	select {
	case <-c.exited:
	case <-time.After(20 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.exited
		t.Fatalf("main did not exit:\n%s", c.stderr.String())
	}
	return c.cmd.ProcessState.ExitCode(), <-c.stdout,
		c.stderr.String()
}

var client = &http.Client{
	Transport: &http.Transport{},
	Timeout:   5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func (c *child) get(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := client.Get(c.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

func (c *child) serving() bool {
	for deadline := time.Now().Add(10 * time.Second); time.Now().
		Before(deadline); time.Sleep(10 * time.Millisecond) {
		select {
		case <-c.exited:
			return false
		default:
		}
		resp, err := client.Get(c.url + "/version")
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if strings.HasPrefix(string(b), ver) {
			return true
		}
	}
	return false
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

func startServing(t *testing.T, extra ...string) *child {
	t.Helper()
	for try := 0; try < 5; try++ {
		port := freePort(t)
		env := childEnv(append([]string{"APP_HOST=127.0.0.1",
			"APP_PORT=" + port, "VERSION_PATH=/version"},
			extra...)...)
		c := launch(t, env)
		c.url = "http://127.0.0.1:" + port
		if c.serving() {
			return c
		}
		_ = c.cmd.Process.Kill()
		code, _, stderr := c.wait(t)
		if !strings.Contains(stderr, "address already in use") {
			t.Fatalf("main exited %d before serving:\n%s",
				code, stderr)
		}
	}
	t.Fatal("no free port in 5 tries")
	return nil
}

func (c *child) stop(t *testing.T) (int, string, string) {
	t.Helper()
	if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	return c.wait(t)
}

type objectStore struct {
	url  string
	auth chan string
}

func newObjectStore(t *testing.T, region string) *objectStore {
	t.Helper()
	s := &objectStore{auth: make(chan string, 16)}
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodHead &&
				strings.Trim(r.URL.Path, "/") == "bucket":
				w.Header().Set("X-Amz-Bucket-Region", region)
			case r.URL.Path == "/bucket/a/b.txt":
				s.auth <- r.Header.Get("Authorization")
				w.Header().Set("Content-Type", "text/plain")
				_, _ = io.WriteString(w, "object body")
			case r.URL.Path == "/bucket/healthz":
				_, _ = io.WriteString(w, "ok")
			default:
				w.WriteHeader(http.StatusTeapot)
			}
		}))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func TestMainServesAndShutsDown(t *testing.T) {
	store := newObjectStore(t, "eu-west-3")
	c := startServing(t, append(creds, "AWS_S3_BUCKET=bucket",
		"AWS_API_ENDPOINT="+store.url, "HEALTHCHECK_PATH=/healthz",
		"METRICS_PATH=/metrics", "ACCESS_LOG=true",
		"SSL_CERT_PATH=/nonexistent/cert.pem")...)

	code, body := c.get(t, "/version")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "dev\n", body)

	code, body = c.get(t, "//a///b.txt")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "object body", body)
	select {
	case auth := <-store.auth:
		assert.Contains(t, auth, "/eu-west-3/s3/aws4_request")
	case <-time.After(5 * time.Second):
		t.Fatal("object request never reached the store")
	}

	code, body = c.get(t, "/healthz")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"healthy":true`)

	code, body = c.get(t, "/metrics")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `s3_http_requests_total{action=`+
		`"GetObject",responseCode="OK",source="proxy"} 1`)
	assert.Contains(t, body, `s3_http_requests_total{action=`+
		`"GetObject",responseCode="OK",source="healthcheck"} 1`)
	assert.Contains(t, body,
		`healthcheck_http_requests_total{status="200"} 1`)

	code, stdout, stderr := c.stop(t)
	assert.Equal(t, 0, code, stderr)
	assert.Contains(t, stderr, "[service] listening on "+
		strings.TrimPrefix(c.url, "http://"))
	assert.Contains(t, stderr, "[service] shutting down")
	assert.NotContains(t, stderr, "Not defined")
	assert.Regexp(t, `(?m)^127\.0\.0\.1:\d+ 127\.0\.0\.1 - - \[.*\] `+
		`"GET /a/b\.txt HTTP/1\.1" 200 11 "-" "Go-http-client/1\.1" `,
		stdout)
	assert.NotContains(t, stdout, "/version")
}

func TestMainFetchesJwksAtStartup(t *testing.T) {
	hits := make(chan string, 8)
	idp := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			hits <- r.URL.Path
			_, _ = io.WriteString(w, `{"keys":[]}`)
		}))
	t.Cleanup(idp.Close)
	c := startServing(t, append(creds, "AWS_S3_BUCKET=bucket",
		"AWS_REGION=us-east-1", "JWKS_URI="+idp.URL+"/jwks")...)
	select {
	case path := <-hits:
		assert.Equal(t, "/jwks", path)
	case <-time.After(10 * time.Second):
		t.Fatal("no JWKS fetch after startup")
	}
	code, _, stderr := c.stop(t)
	assert.Equal(t, 0, code, stderr)
}

func TestMainFlushesAccessLogBeforeExit(t *testing.T) {
	c := startServing(t, append(creds, "AWS_S3_BUCKET=bucket",
		"AWS_REGION=us-east-1", "ACCESS_LOG=true",
		"WHITELIST_IP_RANGES=192.0.2.0/24", slowLog+"=1",
		"S3P_TEST_COMMIT=abc1234", "S3P_TEST_DATE=2026-01-02")...)
	_, body := c.get(t, "/version")
	assert.Equal(t, "dev-abc1234 (built at 2026-01-02)\n", body)
	const requests = 5
	for i := 0; i < requests; i++ {
		code, _ := c.get(t, "/denied")
		assert.Equal(t, http.StatusUnauthorized, code)
	}
	code, stdout, stderr := c.stop(t)
	assert.Equal(t, 0, code, stderr)
	assert.Equal(t, requests,
		strings.Count(stdout, `"GET /denied HTTP/1.1" 401 `), stdout)
}

func TestMainListenError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	c := launch(t, childEnv(append(creds, "AWS_S3_BUCKET=bucket",
		"AWS_REGION=us-east-1", "APP_HOST=127.0.0.1",
		"APP_PORT="+port)...))
	code, _, stderr := c.wait(t)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "listen tcp 127.0.0.1:"+port+
		": bind: address already in use")
}

func TestMainTLSUsesCertFiles(t *testing.T) {
	dir := t.TempDir()
	c := launch(t, childEnv(append(creds, "AWS_S3_BUCKET=bucket",
		"AWS_REGION=us-east-1", "APP_HOST=127.0.0.1", "APP_PORT=0",
		"SSL_CERT_PATH="+dir+"/cert.pem",
		"SSL_KEY_PATH="+dir+"/key.pem")...))
	code, _, stderr := c.wait(t)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "open "+dir+"/cert.pem: "+
		"no such file or directory")
}

func TestMainMissingBucket(t *testing.T) {
	code, _, stderr := launch(t, childEnv()).wait(t)
	assert.Equal(t, 1, code)
	for _, want := range []string{
		"Not defined environment variable: AWS_ACCESS_KEY_ID",
		"Not defined environment variable: AWS_SECRET_ACCESS_KEY",
		"Missing required environment variable: AWS_S3_BUCKET",
	} {
		assert.Contains(t, stderr, want)
	}
	assert.NotContains(t, stderr, "listening on")
}

func TestMainAWSConfigError(t *testing.T) {
	c := launch(t, childEnv(append(creds, "AWS_S3_BUCKET=bucket",
		"AWS_PROFILE=no-such-profile")...))
	code, _, stderr := c.wait(t)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "[service] loading AWS config: ")
	assert.Contains(t, stderr, "no-such-profile")
	assert.NotContains(t, stderr, "Not defined")
	assert.NotContains(t, stderr, "listening on")
}
