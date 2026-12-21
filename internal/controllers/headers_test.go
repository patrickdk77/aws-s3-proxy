package controllers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/iotest"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestHeaderOverrides(t *testing.T) {
	m := setupMock(t, 0)
	c := config.Config
	c.HTTPCacheControl = "public, max-age=10"
	c.HTTPExpires = "Thu, 01 Jan 2099 00:00:00 GMT"
	c.ContentType = "application/octet-stream"
	c.ContentDisposition = "attachment"
	o := object("body")
	o.CacheControl = aws.String("no-cache")
	o.ExpiresString = aws.String("Thu, 01 Jan 1970 00:00:00 GMT")
	o.ContentDisposition = aws.String("inline")
	m.On("S3get", mock.Anything, "bucket", "/f", noRange).
		Return(o, nil)
	m.On("S3head", mock.Anything, "bucket", "/f", noRange).
		Return(&s3.HeadObjectOutput{
			CacheControl:       aws.String("no-cache"),
			ContentType:        aws.String("text/plain"),
			ContentDisposition: aws.String("inline"),
			ExpiresString:      aws.String("x"),
		}, nil)
	for _, method := range []string{"GET", "HEAD"} {
		h := serve(method, "/f").Header()
		assert.Equal(t, []string{"public, max-age=10"},
			h.Values("Cache-Control"), method)
		assert.Equal(t, []string{"Thu, 01 Jan 2099 00:00:00 GMT"},
			h.Values("Expires"), method)
		assert.Equal(t, []string{"application/octet-stream"},
			h.Values("Content-Type"), method)
		assert.Equal(t, []string{"attachment"},
			h.Values("Content-Disposition"), method)
	}
}

func locationAfter(t *testing.T, loc string) []string {
	t.Helper()
	setupMock(t, 0)
	rr := httptest.NewRecorder()
	rr.Header().Set("Location", loc)
	setHeadersFromAwsResponse(rr, &s3.GetObjectOutput{}, "", "")
	return rr.Header().Values("Location")
}

func TestLocationLeftAloneForOtherHosts(t *testing.T) {
	for _, loc := range []string{"https://cdn.example.com/k",
		"http://[::1", "/relative"} {
		assert.Equal(t, []string{loc}, locationAfter(t, loc), loc)
	}
}

func TestLocationOnBucketHostGetsLocalPath(t *testing.T) {
	got := locationAfter(t,
		"https://bucket.s3.amazonaws.com/key?x=1")
	assert.Contains(t, got, "/key?x=1")
}

func TestLocationOnBucketHostReplaced(t *testing.T) {
	got := locationAfter(t,
		"https://bucket.s3.amazonaws.com/key?x=1")
	assert.Equal(t, []string{"/key?x=1"}, got)
}

func TestMethodNotAllowed(t *testing.T) {
	m := setupMock(t, 0)
	for _, method := range []string{"POST", "PUT", "DELETE",
		"PATCH", "OPTIONS"} {
		rr := serve(method, "/f")
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code, method)
		assert.Equal(t, "Method Not Allowed\n", rr.Body.String())
	}
	m.AssertNotCalled(t, "S3get", mock.Anything, mock.Anything,
		mock.Anything, mock.Anything)
	m.AssertNotCalled(t, "S3head", mock.Anything, mock.Anything,
		mock.Anything, mock.Anything)
}

func TestSymlinkBodyReadError(t *testing.T) {
	logs := captureLog(t)
	m := setupMock(t, 0)
	body := &trackedBody{
		Reader: iotest.ErrReader(errors.New("connection reset")),
	}
	m.On("S3get", mock.Anything, "bucket", "/a/symlink.json",
		noRange).Return(&s3.GetObjectOutput{Body: body}, nil).Once()
	rr := serve("GET", "/a/symlink.json/x")
	assert.Equal(t, http.StatusInternalServerError, rr.Code)
	assert.Equal(t, "Internal Server Error\n", rr.Body.String())
	assert.True(t, body.closed)
	assert.Contains(t, logs.String(), "connection reset")
	m.AssertExpectations(t)
}

func TestSPAHeadIndexAlsoMissing(t *testing.T) {
	m := spaSetup(t)
	m.On("S3head", mock.Anything, "bucket", "/a/x", noRange).
		Return(nil, mockAPIError{code: "NotFound"}).Once()
	m.On("S3head", mock.Anything, "bucket", "/a/index.html",
		noRange).Return(nil, mockAPIError{code: "Forbidden"}).
		Once()
	rr := serve("HEAD", "/a/x")
	assert.Equal(t, http.StatusForbidden, rr.Code)
	m.AssertExpectations(t)
}

func TestToHTTPTypedErrorsWithOtherCode(t *testing.T) {
	for _, err := range []error{
		&types.NoSuchKey{ErrorCodeOverride: aws.String("Gone")},
		&types.NoSuchBucket{ErrorCodeOverride: aws.String("Gone")},
	} {
		code, msg := toHTTPError(err)
		assert.Equal(t, http.StatusNotFound, code, err)
		assert.Equal(t, "Not Found", msg)
	}
	logs := captureLog(t)
	code, _ := toHTTPError(&types.NotFound{
		ErrorCodeOverride: aws.String("Gone")})
	assert.Equal(t, http.StatusInternalServerError, code)
	assert.Contains(t, logs.String(), "[s3] Gone: ")
}
