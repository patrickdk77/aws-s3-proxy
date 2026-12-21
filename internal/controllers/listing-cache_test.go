package controllers

import (
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

const jsonType = "application/json; charset=utf-8"

func listingSetup(t *testing.T, cacheSize int64) *MockAWS {
	t.Helper()
	m := setupMock(t, cacheSize)
	c := config.Config
	c.DirectoryListing = true
	c.DirListingFormat = ""
	c.DirListingCheckIndex = false
	c.IndexDocument = "index.html"
	c.SortFileAsc, c.SortFileDesc = true, false
	c.SortDateAsc, c.SortDateDesc = false, false
	c.SortNumeric = false
	return m
}

func listOf(keys ...string) *s3.ListObjectsV2Output {
	out := &s3.ListObjectsV2Output{}
	for _, k := range keys {
		out.Contents = append(out.Contents, types.Object{
			Key:          aws.String(k),
			Size:         aws.Int64(1),
			LastModified: aws.Time(time.Unix(0, 0)),
		})
	}
	return out
}

func TestListingServedFromCache(t *testing.T) {
	m := listingSetup(t, 10<<20)
	config.Config.CacheTTLIndex = 30 * time.Second
	m.On("S3listObjects", mock.Anything, "bucket", "d/").
		Return(listOf("d/a.txt"), nil).Once()
	for i := 0; i < 2; i++ {
		rr := serve("GET", "/d/")
		assert.Equal(t, http.StatusOK, rr.Code, i)
		assert.JSONEq(t, `["a.txt"]`, rr.Body.String(), i)
		assert.Equal(t, jsonType, rr.Header().Get("Content-Type"))
	}
	m.AssertExpectations(t)
	item := httpCache.Get("IndexCache:=/d/")
	if assert.NotNil(t, item) {
		assert.LessOrEqual(t, item.TTL(), 30*time.Second)
		assert.Greater(t, item.TTL(), 20*time.Second)
	}
}

func TestListingCacheKeyedByPrefix(t *testing.T) {
	m := listingSetup(t, 10<<20)
	m.On("S3listObjects", mock.Anything, "bucket", "d/").
		Return(listOf("d/a.txt"), nil).Once()
	m.On("S3listObjects", mock.Anything, "bucket", "e/").
		Return(listOf("e/b.txt"), nil).Once()
	assert.JSONEq(t, `["a.txt"]`, serve("GET", "/d/").Body.String())
	assert.JSONEq(t, `["b.txt"]`, serve("GET", "/e/").Body.String())
	m.AssertExpectations(t)
}

func TestListingCheckIndexFoundCached(t *testing.T) {
	m := listingSetup(t, 10<<20)
	config.Config.DirListingCheckIndex = true
	m.On("S3exists", mock.Anything, "bucket", "/d/index.html").
		Return(true).Once()
	m.On("S3get", mock.Anything, "bucket", "/d/index.html",
		noRange).Return(object("<index>"), nil).Once()
	for i := 0; i < 2; i++ {
		rr := serve("GET", "/d/")
		assert.Equal(t, http.StatusOK, rr.Code, i)
		assert.Equal(t, "<index>", rr.Body.String(), i)
	}
	m.AssertExpectations(t)
	m.AssertNotCalled(t, "S3listObjects", mock.Anything,
		mock.Anything, mock.Anything)
	item := httpCache.Get("IndexCache:=/d/")
	if assert.NotNil(t, item) {
		assert.True(t, item.Value().Exists)
	}
}

func TestListingCheckIndexFoundUncached(t *testing.T) {
	m := listingSetup(t, 0)
	config.Config.DirListingCheckIndex = true
	m.On("S3exists", mock.Anything, "bucket", "/d/index.html").
		Return(true).Twice()
	m.On("S3get", mock.Anything, "bucket", "/d/index.html",
		noRange).Return(object("<index>"), nil).Once()
	m.On("S3head", mock.Anything, "bucket", "/d/index.html",
		noRange).Return(&s3.HeadObjectOutput{
		ContentLength: aws.Int64(7),
	}, nil).Once()
	assert.Equal(t, "<index>", serve("GET", "/d/").Body.String())
	assert.Equal(t, "7",
		serve("HEAD", "/d/").Header().Get("Content-Length"))
	m.AssertExpectations(t)
}

func TestListingCheckIndexMissingLists(t *testing.T) {
	m := listingSetup(t, 10<<20)
	config.Config.DirListingCheckIndex = true
	m.On("S3exists", mock.Anything, "bucket", "/d/index.html").
		Return(false).Once()
	m.On("S3listObjects", mock.Anything, "bucket", "d/").
		Return(listOf("d/a.txt"), nil).Once()
	rr := serve("GET", "/d/")
	assert.JSONEq(t, `["a.txt"]`, rr.Body.String())
	assert.JSONEq(t, `["a.txt"]`, serve("GET", "/d/").Body.String())
	m.AssertExpectations(t)
}

func TestDirectoryWithoutListingServesIndex(t *testing.T) {
	m := listingSetup(t, 0)
	config.Config.DirectoryListing = false
	config.Config.IndexDocument = "default.htm"
	config.Config.S3KeyPrefix = "site"
	m.On("S3get", mock.Anything, "bucket", "site/default.htm",
		noRange).Return(object("root"), nil).Once()
	m.On("S3get", mock.Anything, "bucket", "site/d/default.htm",
		noRange).Return(object("d"), nil).Once()
	assert.Equal(t, "root", serve("GET", "/").Body.String())
	assert.Equal(t, "d", serve("GET", "/d/").Body.String())
	m.AssertExpectations(t)
}

func TestListingSkipsDirectoryItself(t *testing.T) {
	m := listingSetup(t, 0)
	out := listOf("d/", "d/a.txt")
	out.CommonPrefixes = []types.CommonPrefix{
		{Prefix: aws.String("d/")},
		{Prefix: aws.String("d/sub/")},
	}
	m.On("S3listObjects", mock.Anything, "bucket", "d/").
		Return(out, nil).Once()
	assert.JSONEq(t, `["sub/","a.txt"]`,
		serve("GET", "/d/").Body.String())
}
