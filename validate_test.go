package main

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
)

func offlineAWS(t *testing.T) *bytes.Buffer {
	t.Helper()
	for k, v := range map[string]string{
		"AWS_S3_BUCKET":               "bucket",
		"AWS_ACCESS_KEY_ID":           "AKIDTEST",
		"AWS_SECRET_ACCESS_KEY":       "test",
		"AWS_REGION":                  "",
		"AWS_DEFAULT_REGION":          "",
		"AWS_PROFILE":                 "",
		"AWS_CONFIG_FILE":             os.DevNull,
		"AWS_SHARED_CREDENTIALS_FILE": os.DevNull,
		"AWS_EC2_METADATA_DISABLED":   "true",
		"AWS_MAX_ATTEMPTS":            "1",
		"HTTPS_PROXY":                 "http://127.0.0.1:1",
		"HTTP_PROXY":                  "http://127.0.0.1:1",
		"NO_PROXY":                    "",
	} {
		t.Setenv(k, v)
	}
	old := *config.Config
	t.Cleanup(func() { *config.Config = old })
	config.Config.S3Bucket = "bucket"
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func bucketAt(t *testing.T, status int, region string) chan string {
	t.Helper()
	reqs := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			reqs <- r.Method + " " + r.URL.Path
			if region != "" {
				w.Header().Set("X-Amz-Bucket-Region", region)
			}
			w.WriteHeader(status)
		}))
	t.Cleanup(srv.Close)
	config.Config.AwsAPIEndpoint = srv.URL
	return reqs
}

func TestValidateGuessesBucketRegion(t *testing.T) {
	offlineAWS(t)
	reqs := bucketAt(t, http.StatusOK, "eu-west-3")
	config.Config.AwsRegion = ""
	validateAwsConfigurations()
	assert.Equal(t, "eu-west-3", config.Config.AwsRegion)
	select {
	case req := <-reqs:
		assert.Equal(t, "HEAD /bucket", strings.TrimSuffix(req, "/"))
	case <-time.After(5 * time.Second):
		t.Fatal("the region guess sent no request")
	}
}

func TestValidateRegionFallsBackToUSEast1(t *testing.T) {
	offlineAWS(t)
	reqs := bucketAt(t, http.StatusNotFound, "")
	config.Config.AwsRegion = ""
	validateAwsConfigurations()
	assert.Equal(t, "us-east-1", config.Config.AwsRegion)
	assert.Len(t, reqs, 1)
}

func TestValidateKeepsConfiguredRegion(t *testing.T) {
	offlineAWS(t)
	reqs := bucketAt(t, http.StatusOK, "eu-west-3")
	config.Config.AwsRegion = "ap-south-1"
	validateAwsConfigurations()
	assert.Equal(t, "ap-south-1", config.Config.AwsRegion)
	assert.Empty(t, reqs)
}

func TestValidateLogsMissingKeys(t *testing.T) {
	logs := offlineAWS(t)
	config.Config.AwsRegion = "us-east-1"
	validateAwsConfigurations()
	assert.NotContains(t, logs.String(), "Not defined")
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	validateAwsConfigurations()
	assert.Contains(t, logs.String(), "Not defined environment "+
		"variable: AWS_ACCESS_KEY_ID\n")
	assert.Contains(t, logs.String(), "Not defined environment "+
		"variable: AWS_SECRET_ACCESS_KEY\n")
}
