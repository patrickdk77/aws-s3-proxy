package controllers

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	common "github.com/patrickdk77/aws-s3-proxy/internal/http"
	"github.com/patrickdk77/aws-s3-proxy/internal/metrics"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func s3Status(status int, code string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/index.html") {
			s3Object(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `<?xml version="1.0" `+
				`encoding="UTF-8"?><Error><Code>`+code+
				`</Code><Message>m</Message></Error>`)
		}
	}
}

func TestHeadErrorCodesFromStatusText(t *testing.T) {
	logs := captureLog(t)
	for status, code := range map[int]string{
		http.StatusForbidden:                    "AccessDenied",
		http.StatusRequestedRangeNotSatisfiable: "InvalidRange",
		http.StatusNotFound:                     "NoSuchKey",
	} {
		fakeS3(t, s3Status(status, code))
		for _, method := range []string{"GET", "HEAD"} {
			rr := condServe(method, "/f", "Range", "bytes=99-")
			assert.Equal(t, status, rr.Code, "%s %d", method, status)
		}
	}
	assert.Empty(t, logs.String())
}

func TestSPAHeadFallsBackOnForbidden(t *testing.T) {
	ch := fakeS3(t, s3Status(http.StatusForbidden, "AccessDenied"))
	config.Config.SPA = true
	config.Config.IndexDocument = "index.html"
	for _, method := range []string{"GET", "HEAD"} {
		rr := condServe(method, "/app/route")
		assert.Equal(t, http.StatusOK, rr.Code, method)
		assert.Equal(t, "2", rr.Header().Get("Content-Length"), method)
		got := received(ch)
		if assert.Len(t, got, 2, method) {
			assert.Equal(t, "/bucket/app/route", got[0].path)
			assert.Equal(t, "/bucket/app/index.html", got[1].path)
		}
	}
}

func TestToHTTPStatusTextCodes(t *testing.T) {
	for code, want := range map[string]int{
		"Forbidden":                    http.StatusForbidden,
		"RequestedRangeNotSatisfiable": http.StatusRequestedRangeNotSatisfiable,
	} {
		got, msg := toHTTPError(mockAPIError{code: code})
		assert.Equal(t, want, got, code)
		assert.Equal(t, http.StatusText(want), msg, code)
	}
}

func s3Empty(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Content-Length", "0")
}

func TestEmptyObjectContentLength(t *testing.T) {
	for _, method := range []string{"GET", "HEAD"} {
		fakeS3(t, s3Empty)
		rr := condServe(method, "/empty")
		assert.Equal(t, http.StatusOK, rr.Code, method)
		assert.Equal(t, []string{"0"},
			rr.Header().Values("Content-Length"), method)
	}
}

func TestEmptyObjectContentLengthFromCache(t *testing.T) {
	m := setupMock(t, 10<<20)
	m.On("S3get", mock.Anything, "bucket", "/empty", noRange).
		Return(object(""), nil).Once()
	for _, method := range []string{"GET", "GET", "HEAD"} {
		rr := serve(method, "/empty")
		assert.Equal(t, []string{"0"},
			rr.Header().Values("Content-Length"), method)
	}
	m.AssertExpectations(t)
}

func s3ReadsFor(t *testing.T, action, code string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != "s3_http_requests_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			got := map[string]string{}
			for _, l := range m.GetLabel() {
				got[l.GetName()] = l.GetValue()
			}
			if maps.Equal(got, map[string]string{"action": action,
				"responseCode": code, "source": metrics.ProxySource}) {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func TestSPARetryAndHeadCounted(t *testing.T) {
	m := spaSetup(t)
	m.On("S3get", mock.Anything, "bucket", "/a/x", noRange).
		Return(nil, notFound).Once()
	m.On("S3get", mock.Anything, "bucket", "/a/index.html", noRange).
		Return(object("<app>"), nil).Once()
	m.On("S3head", mock.Anything, "bucket", "/a/y", noRange).
		Return(nil, mockAPIError{code: "NotFound"}).Once()
	m.On("S3head", mock.Anything, "bucket", "/a/index.html", noRange).
		Return(&s3.HeadObjectOutput{ContentLength: aws.Int64(5)}, nil).
		Once()
	get := metrics.GetObjectAction
	headA := metrics.HeadObjectAction
	getOK := s3ReadsFor(t, get, metrics.DefaultResponseCode)
	getMissing := s3ReadsFor(t, get, "NoSuchKey")
	headOK := s3ReadsFor(t, headA, metrics.DefaultResponseCode)
	headMissing := s3ReadsFor(t, headA, "NotFound")
	assert.Equal(t, http.StatusOK, serve("GET", "/a/x").Code)
	assert.Equal(t, http.StatusOK, serve("HEAD", "/a/y").Code)
	assert.Equal(t, getOK+1, s3ReadsFor(t, get, metrics.DefaultResponseCode))
	assert.Equal(t, getMissing+1, s3ReadsFor(t, get, "NoSuchKey"))
	assert.Equal(t, headOK+1, s3ReadsFor(t, headA, metrics.DefaultResponseCode))
	assert.Equal(t, headMissing+1, s3ReadsFor(t, headA, "NotFound"))
	m.AssertExpectations(t)
}

func TestIfRangeServesWholeObject(t *testing.T) {
	m := setupMock(t, 0)
	m.On("S3get", mock.Anything, "bucket", "/f", noRange).
		Return(object("whole"), nil).Once()
	m.On("S3head", mock.Anything, "bucket", "/f", noRange).
		Return(&s3.HeadObjectOutput{ContentLength: aws.Int64(5)}, nil).
		Once()
	for _, method := range []string{"GET", "HEAD"} {
		rr := condServe(method, "/f", "Range", "bytes=1-",
			"If-Range", `"etag-1"`)
		assert.Equal(t, http.StatusOK, rr.Code, method)
		assert.Empty(t, rr.Header().Get("Content-Range"), method)
		assert.Equal(t, "5", rr.Header().Get("Content-Length"), method)
	}
	m.AssertExpectations(t)
}

func TestIfRangeNeverReachesS3AsRange(t *testing.T) {
	ch := fakeS3(t, s3Object)
	rr := condServe("GET", "/f", "Range", "bytes=1-",
		"If-Range", condDate)
	assert.Equal(t, "ok", rr.Body.String())
	got := received(ch)
	if assert.Len(t, got, 1) {
		assert.Empty(t, got[0].header.Get("Range"))
		assert.Empty(t, got[0].header.Get("If-Range"))
	}
}

func TestRangeRequestInitializesCache(t *testing.T) {
	m := listingSetup(t, 10<<20)
	m.On("S3listObjects", mock.Anything, "bucket", "d/").
		Return(listOf("d/a.txt"), nil).Once()
	for _, rng := range []string{"bytes=0-1", ""} {
		rr := condServe("GET", "/d/", "Range", rng)
		assert.JSONEq(t, `["a.txt"]`, rr.Body.String(), rng)
	}
	m.AssertExpectations(t)
}

func TestRangeAndPlainRequestsConcurrent(t *testing.T) {
	m := setupMock(t, 10<<20)
	for i := 0; i < 4; i++ {
		m.On("S3get", mock.Anything, "bucket", "/f", anyRange).
			Return(partial("o", "bytes 0-0/2"), nil).Once()
		m.On("S3get", mock.Anything, "bucket", "/f", noRange).
			Return(object("ok"), nil).Once()
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		rng := ""
		if i%2 == 0 {
			rng = "bytes=0-0"
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			get("/f", rng)
		}()
	}
	close(start)
	wg.Wait()
	assert.NotNil(t, httpCache)
}

func TestListingMethodNotAllowed(t *testing.T) {
	m := listingSetup(t, 0)
	for _, method := range []string{"POST", "PUT", "DELETE",
		"PATCH", "OPTIONS"} {
		rr := serve(method, "/d/")
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code, method)
		assert.Equal(t, "Method Not Allowed\n", rr.Body.String())
	}
	m.AssertNotCalled(t, "S3listObjects", mock.Anything,
		mock.Anything, mock.Anything)
	m.AssertNotCalled(t, "S3exists", mock.Anything, mock.Anything,
		mock.Anything)
}

func TestListingMissingSizeAndTime(t *testing.T) {
	for _, format := range []string{"", "html", "apache", "shtml"} {
		m := listingSetup(t, 0)
		config.Config.DirListingFormat = format
		m.On("S3listObjects", mock.Anything, "bucket", "d/").
			Return(&s3.ListObjectsV2Output{Contents: []types.Object{
				{Key: aws.String("d/a.txt")}}}, nil).Once()
		var rr *httptest.ResponseRecorder
		assert.NotPanics(t, func() { rr = serve("GET", "/d/") }, format)
		assert.Equal(t, http.StatusOK, rr.Code, format)
		assert.Contains(t, rr.Body.String(), "a.txt", format)
	}
}

func brokenBody() io.ReadCloser {
	r := rand.New(rand.NewPCG(1, 2))
	b := make([]byte, 300<<10)
	for i := range b {
		b[i] = "0123456789abcdef"[r.IntN(16)]
	}
	return io.NopCloser(io.MultiReader(bytes.NewReader(b),
		iotest.ErrReader(errors.New("connection reset"))))
}

func TestBodyCopyErrorAbortsHandler(t *testing.T) {
	m := setupMock(t, 0)
	o := object("")
	o.ContentLength = aws.Int64(1 << 20)
	o.Body = brokenBody()
	m.On("S3get", mock.Anything, "bucket", "/f", noRange).
		Return(o, nil).Once()
	assert.PanicsWithValue(t, http.ErrAbortHandler, func() {
		get("/f", "")
	})
}

func TestBodyCopyErrorBreaksConnection(t *testing.T) {
	for _, encode := range []bool{false, true} {
		m := setupMock(t, 0)
		config.Config.ContentEncoding = encode
		o := object("")
		o.ContentLength = nil
		o.Body = brokenBody()
		m.On("S3get", mock.Anything, "bucket", "/f", noRange).
			Return(o, nil).Once()
		srv := httptest.NewServer(common.WrapHandler(AwsS3))
		resp, err := srv.Client().Get(srv.URL + "/f")
		if assert.NoError(t, err, encode) {
			assert.Equal(t, encode, resp.Uncompressed, encode)
			_, err = io.ReadAll(resp.Body)
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF, encode)
			_ = resp.Body.Close()
		}
		srv.Close()
	}
}
