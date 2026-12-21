package controllers

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/patrickdk77/aws-s3-proxy/internal/metrics"
	"github.com/patrickdk77/aws-s3-proxy/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

var condHeaders = []string{"If-Match", "If-Modified-Since",
	"If-None-Match", "If-Unmodified-Since"}

const (
	condDate    = "Fri, 02 Jan 2026 03:04:05 GMT"
	condExpires = "Sat, 03 Jan 2026 03:04:05 GMT"
	s3NoSuchKey = `<?xml version="1.0" encoding="UTF-8"?>` +
		`<Error><Code>NoSuchKey</Code><Message>gone</Message></Error>`
	s3Precondition = `<?xml version="1.0" encoding="UTF-8"?>` +
		`<Error><Code>PreconditionFailed</Code><Message>no</Message>` +
		`</Error>`
)

func condValue(name string) string {
	if strings.HasSuffix(name, "Since") {
		return condDate
	}
	return `"etag-1"`
}

type s3req struct {
	method, path string
	header       http.Header
}

var fakeS3Region atomic.Int64

func fakeS3(t *testing.T, h http.HandlerFunc) <-chan s3req {
	t.Helper()
	for k, v := range map[string]string{
		"AWS_REGION":                  "",
		"AWS_DEFAULT_REGION":          "",
		"AWS_PROFILE":                 "",
		"AWS_CONFIG_FILE":             "/dev/null",
		"AWS_SHARED_CREDENTIALS_FILE": "/dev/null",
		"AWS_EC2_METADATA_DISABLED":   "true",
		"AWS_ACCESS_KEY_ID":           "AKIDTEST",
		"AWS_SECRET_ACCESS_KEY":       "test",
		"AWS_MAX_ATTEMPTS":            "1",
		"HTTPS_PROXY":                 "http://127.0.0.1:1",
		"HTTP_PROXY":                  "http://127.0.0.1:1",
		"NO_PROXY":                    "",
	} {
		t.Setenv(k, v)
	}
	setupMock(t, 0)
	ch := make(chan s3req, 16)
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			ch <- s3req{r.Method, r.URL.Path, r.Header.Clone()}
			h(w, r)
		}))
	t.Cleanup(srv.Close)
	config.Config.AwsAPIEndpoint = srv.URL
	config.Config.AwsRegion = fmt.Sprintf("us-test-%d",
		fakeS3Region.Add(1))
	NewClientFunc = service.NewClient
	return ch
}

func received(ch <-chan s3req) []s3req {
	var out []s3req
	for {
		select {
		case r := <-ch:
			out = append(out, r)
		default:
			return out
		}
	}
}

func s3Object(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Content-Length", "2")
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, "ok")
	}
}

func s3Missing(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusNotFound)
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, s3NoSuchKey)
	}
}

func s3NotModified(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("ETag", `"etag-1"`)
	w.Header().Set("Last-Modified", condDate)
	w.Header().Set("Cache-Control", "max-age=60")
	w.Header().Set("Expires", condExpires)
	w.WriteHeader(http.StatusNotModified)
}

func spaRetry(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bucket/missing" {
			s3Missing(w, r)
			return
		}
		next(w, r)
	}
}

func condServe(method, path string,
	headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rr := httptest.NewRecorder()
	AwsS3(rr, req)
	return rr
}

func assertOnlyCondition(t *testing.T, got http.Header, name,
	value string) {
	t.Helper()
	for _, h := range condHeaders {
		want := ""
		if h == name {
			want = value
		}
		assert.Equal(t, want, got.Get(h), h)
	}
}

func TestConditionalHeadersReachS3(t *testing.T) {
	for _, method := range []string{"GET", "HEAD"} {
		for _, name := range condHeaders {
			t.Run(method+" "+name, func(t *testing.T) {
				ch := fakeS3(t, s3Object)
				value := condValue(name)
				rr := condServe(method, "/f", name, value)
				assert.Equal(t, http.StatusOK, rr.Code)
				got := received(ch)
				if assert.Len(t, got, 1) {
					assert.Equal(t, method, got[0].method)
					assert.Equal(t, "/bucket/f", got[0].path)
					assertOnlyCondition(t, got[0].header, name, value)
				}
			})
		}
	}
}

func TestConditionalHeadersReachS3OnSPARetry(t *testing.T) {
	for _, method := range []string{"GET", "HEAD"} {
		for _, name := range condHeaders {
			t.Run(method+" "+name, func(t *testing.T) {
				ch := fakeS3(t, spaRetry(s3Object))
				config.Config.SPA = true
				config.Config.IndexDocument = "index.html"
				value := condValue(name)
				rr := condServe(method, "/missing", name, value)
				assert.Equal(t, http.StatusOK, rr.Code)
				got := received(ch)
				if assert.Len(t, got, 2) {
					assert.Equal(t, "/bucket/missing", got[0].path)
					assert.Equal(t, "/bucket/index.html", got[1].path)
					for _, g := range got {
						assert.Equal(t, method, g.method)
						assertOnlyCondition(t, g.header, name, value)
					}
				}
			})
		}
	}
}

func TestConditionalNotModified(t *testing.T) {
	for _, method := range []string{"GET", "HEAD"} {
		for _, path := range []string{"/f", "/missing"} {
			t.Run(method+" "+path, func(t *testing.T) {
				fakeS3(t, spaRetry(s3NotModified))
				config.Config.SPA = true
				config.Config.IndexDocument = "index.html"
				rr := condServe(method, path, "If-None-Match",
					`"etag-1"`)
				assert.Equal(t, http.StatusNotModified, rr.Code)
				assert.Empty(t, rr.Body.String())
				for h, want := range map[string]string{
					"ETag":          `"etag-1"`,
					"Last-Modified": condDate,
					"Cache-Control": "max-age=60",
					"Expires":       condExpires,
				} {
					assert.Equal(t, want, rr.Header().Get(h), h)
				}
			})
		}
	}
}

func TestConditionalNotModifiedKeepsOverrides(t *testing.T) {
	fakeS3(t, s3NotModified)
	config.Config.HTTPCacheControl = "no-cache"
	config.Config.HTTPExpires = "Thu, 01 Jan 2099 00:00:00 GMT"
	rr := condServe("GET", "/f", "If-None-Match", `"etag-1"`)
	assert.Equal(t, http.StatusNotModified, rr.Code)
	assert.Equal(t, "no-cache", rr.Header().Get("Cache-Control"))
	assert.Equal(t, "Thu, 01 Jan 2099 00:00:00 GMT", rr.Header().Get("Expires"))
	assert.Equal(t, `"etag-1"`, rr.Header().Get("ETag"))
}

func TestConditionalPreconditionFailed(t *testing.T) {
	for _, method := range []string{"GET", "HEAD"} {
		t.Run(method, func(t *testing.T) {
			fakeS3(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusPreconditionFailed)
				if r.Method == http.MethodGet {
					_, _ = io.WriteString(w, s3Precondition)
				}
			})
			rr := condServe(method, "/f", "If-Match", `"etag-2"`)
			assert.Equal(t, http.StatusPreconditionFailed, rr.Code)
			assert.Equal(t, "Precondition Failed\n", rr.Body.String())
		})
	}
}

func TestConditionalBadDatesIgnored(t *testing.T) {
	for _, method := range []string{"GET", "HEAD"} {
		t.Run(method, func(t *testing.T) {
			ch := fakeS3(t, s3Object)
			rr := condServe(method, "/f",
				"If-Modified-Since", "yesterday",
				"If-Unmodified-Since", "2026-01-02T03:04:05Z")
			assert.Equal(t, http.StatusOK, rr.Code)
			got := received(ch)
			if assert.Len(t, got, 1) {
				assertOnlyCondition(t, got[0].header, "", "")
			}
		})
	}
}

func s3Reads(t *testing.T, code string) float64 {
	t.Helper()
	return s3ReadsFor(t, metrics.GetObjectAction, code)
}

func TestNotModifiedNotCountedAsError(t *testing.T) {
	fakeS3(t, s3NotModified)
	okBefore := s3Reads(t, metrics.DefaultResponseCode)
	nmBefore := s3Reads(t, "NotModified")
	rr := condServe("GET", "/f", "If-None-Match", `"etag-1"`)
	assert.Equal(t, http.StatusNotModified, rr.Code)
	assert.Equal(t, okBefore+1, s3Reads(t, metrics.DefaultResponseCode))
	assert.Equal(t, nmBefore, s3Reads(t, "NotModified"))
}

var unconditional = mock.MatchedBy(func(o service.S3ObjectOptions) bool {
	return o.IfMatch == nil && o.IfModifiedSince == nil &&
		o.IfNoneMatch == nil && o.IfUnmodifiedSince == nil &&
		o.Range == nil
})

func conditionOnly(name string) interface{} {
	return mock.MatchedBy(func(o service.S3ObjectOptions) bool {
		set := map[string]bool{
			"If-Match":            o.IfMatch != nil,
			"If-Modified-Since":   o.IfModifiedSince != nil,
			"If-None-Match":       o.IfNoneMatch != nil,
			"If-Unmodified-Since": o.IfUnmodifiedSince != nil,
		}
		for h, isSet := range set {
			if isSet != (h == name) {
				return false
			}
		}
		return o.Range == nil
	})
}

func TestConditionalSkipsObjectCache(t *testing.T) {
	for _, name := range condHeaders {
		t.Run(name, func(t *testing.T) {
			m := setupMock(t, 10<<20)
			value := condValue(name)
			m.On("S3get", mock.Anything, "bucket", "/new",
				conditionOnly(name)).Return(object("fresh"), nil).Once()
			rr := condServe("GET", "/new", name, value)
			assert.Equal(t, "fresh", rr.Body.String())
			assert.Nil(t, httpCache.Get("/new"))

			m.On("S3get", mock.Anything, "bucket", "/f",
				unconditional).Return(object("cached"), nil).Once()
			assert.Equal(t, "cached", condServe("GET", "/f").Body.String())
			m.On("S3get", mock.Anything, "bucket", "/f",
				conditionOnly(name)).Return(object("fresh"), nil).Once()
			assert.Equal(t, "fresh",
				condServe("GET", "/f", name, value).Body.String())
			m.On("S3head", mock.Anything, "bucket", "/f",
				conditionOnly(name)).Return(&s3.HeadObjectOutput{
				ContentLength: aws.Int64(9),
			}, nil).Once()
			rr = condServe("HEAD", "/f", name, value)
			assert.Equal(t, "9", rr.Header().Get("Content-Length"))
			assert.Equal(t, "cached", condServe("GET", "/f").Body.String())
			m.AssertExpectations(t)
		})
	}
}

func TestConditionalUsesListingCache(t *testing.T) {
	m := listingSetup(t, 10<<20)
	m.On("S3listObjects", mock.Anything, "bucket", "d/").
		Return(listOf("d/a.txt"), nil).Once()
	rr := condServe("GET", "/d/", "If-None-Match", `"x"`)
	assert.JSONEq(t, `["a.txt"]`, rr.Body.String())
	assert.NotNil(t, httpCache.Get("IndexCache:=/d/"))
	for _, name := range condHeaders {
		rr = condServe("GET", "/d/", name, condValue(name))
		assert.Equal(t, http.StatusOK, rr.Code, name)
		assert.JSONEq(t, `["a.txt"]`, rr.Body.String(), name)
	}
	m.AssertExpectations(t)
}

func TestConditionalUsesIndexExistsCache(t *testing.T) {
	m := listingSetup(t, 10<<20)
	config.Config.DirListingCheckIndex = true
	m.On("S3exists", mock.Anything, "bucket", "/d/index.html").
		Return(true).Once()
	for i := 0; i < 2; i++ {
		m.On("S3get", mock.Anything, "bucket", "/d/index.html",
			conditionOnly("If-None-Match")).Return(object("idx"), nil).
			Once()
	}
	rr := condServe("GET", "/d/", "If-None-Match", `"x"`)
	assert.Equal(t, "idx", rr.Body.String())
	item := httpCache.Get("IndexCache:=/d/")
	if assert.NotNil(t, item) {
		assert.True(t, item.Value().Exists)
	}
	rr = condServe("GET", "/d/", "If-None-Match", `"x"`)
	assert.Equal(t, "idx", rr.Body.String())
	assert.Nil(t, httpCache.Get("/d/index.html"))
	m.AssertExpectations(t)
}

func TestRepeatedConditionLinesJoined(t *testing.T) {
	for _, method := range []string{"GET", "HEAD"} {
		for _, name := range []string{"If-Match", "If-None-Match"} {
			t.Run(method+" "+name, func(t *testing.T) {
				ch := fakeS3(t, s3Object)
				req := httptest.NewRequest(method, "/f", nil)
				req.Header.Add(name, `"a"`)
				req.Header.Add(name, `"b", "c"`)
				AwsS3(httptest.NewRecorder(), req)
				got := received(ch)
				if assert.Len(t, got, 1) {
					assertOnlyCondition(t, got[0].header, name,
						`"a", "b", "c"`)
				}
			})
		}
	}
}

func TestEmptyConditionLinesSkipped(t *testing.T) {
	for _, name := range []string{"If-Match", "If-None-Match"} {
		t.Run(name, func(t *testing.T) {
			ch := fakeS3(t, s3Object)
			req := httptest.NewRequest("GET", "/f", nil)
			req.Header[name] = []string{"", `"a"`, " "}
			AwsS3(httptest.NewRecorder(), req)
			got := received(ch)
			if assert.Len(t, got, 1) {
				assertOnlyCondition(t, got[0].header, name, `"a"`)
			}
		})
	}
}

func TestRepeatedConditionLinesSkipObjectCache(t *testing.T) {
	m := setupMock(t, 10<<20)
	m.On("S3get", mock.Anything, "bucket", "/f", unconditional).
		Return(object("cached"), nil).Once()
	assert.Equal(t, "cached", condServe("GET", "/f").Body.String())
	m.On("S3get", mock.Anything, "bucket", "/f",
		conditionOnly("If-Match")).Return(object("fresh"), nil).Once()
	req := httptest.NewRequest("GET", "/f", nil)
	req.Header["If-Match"] = []string{"", `"a"`}
	rr := httptest.NewRecorder()
	AwsS3(rr, req)
	assert.Equal(t, "fresh", rr.Body.String())
	m.AssertExpectations(t)
}

func TestSymlinkFetchCarriesNoConditions(t *testing.T) {
	m := setupMock(t, 0)
	body, _ := link("/target")
	m.On("S3get", mock.Anything, "bucket", "/a/symlink.json",
		service.S3ObjectOptions{}).Return(body, nil).Once()
	m.On("S3get", mock.Anything, "bucket", "/target/x",
		mock.MatchedBy(func(o service.S3ObjectOptions) bool {
			return o.IfMatch != nil && o.IfNoneMatch != nil &&
				o.IfModifiedSince != nil &&
				o.IfUnmodifiedSince != nil && o.Range != nil
		})).Return(object("t"), nil).Once()
	headers := []string{"Range", "bytes=0-0"}
	for _, name := range condHeaders {
		headers = append(headers, name, condValue(name))
	}
	rr := condServe("GET", "/a/symlink.json/x", headers...)
	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "t", rr.Body.String())
	m.AssertExpectations(t)
}
