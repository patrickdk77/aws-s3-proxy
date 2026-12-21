package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
)

type seen struct {
	method, path, rng string
	query             url.Values
}

func fakeBucket(t *testing.T,
	h func(http.ResponseWriter, *http.Request)) (AWS, <-chan seen) {
	t.Helper()
	offline(t)
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	ch := make(chan seen, 16)
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			ch <- seen{r.Method, r.URL.EscapedPath(),
				r.Header.Get("Range"), r.URL.Query()}
			h(w, r)
		}))
	t.Cleanup(srv.Close)
	config.Config.AwsAPIEndpoint = srv.URL
	return NewClient(context.Background(), aws.String("us-east-1")), ch
}

func requests(ch <-chan seen) []seen {
	var out []seen
	for {
		select {
		case s := <-ch:
			out = append(out, s)
		default:
			return out
		}
	}
}

func TestS3getRequest(t *testing.T) {
	c, ch := fakeBucket(t, func(w http.ResponseWriter,
		r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-1/5")
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "he")
	})
	out, err := c.S3get(context.Background(), "bucket",
		"/dir/a b.txt", S3ObjectOptions{Range: aws.String("bytes=0-1")})
	if !assert.NoError(t, err) {
		return
	}
	body, _ := io.ReadAll(out.Body)
	_ = out.Body.Close()
	assert.Equal(t, "he", string(body))
	assert.Equal(t, "bytes 0-1/5", aws.ToString(out.ContentRange))
	assert.Equal(t, "text/plain", aws.ToString(out.ContentType))
	got := requests(ch)
	if assert.Len(t, got, 1) {
		assert.Equal(t, "GET", got[0].method)
		assert.Equal(t, "/bucket/dir/a%20b.txt", got[0].path)
		assert.Equal(t, "bytes=0-1", got[0].rng)
	}
}

const noSuchKey = `<?xml version="1.0" encoding="UTF-8"?>` +
	`<Error><Code>NoSuchKey</Code><Message>gone</Message></Error>`

func TestS3getNoSuchKey(t *testing.T) {
	c, _ := fakeBucket(t, func(w http.ResponseWriter,
		r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, noSuchKey)
	})
	_, err := c.S3get(context.Background(), "bucket", "/x", S3ObjectOptions{})
	var nsk *types.NoSuchKey
	assert.True(t, errors.As(err, &nsk), "%v", err)
}

func TestS3headRequest(t *testing.T) {
	c, ch := fakeBucket(t, func(w http.ResponseWriter,
		r *http.Request) {
		w.Header().Set("Content-Length", "120")
		w.Header().Set("ETag", `"abc"`)
	})
	out, err := c.S3head(context.Background(), "bucket",
		"//dir/a.txt", S3ObjectOptions{Range: aws.String("bytes=5-")})
	if !assert.NoError(t, err) {
		return
	}
	assert.Equal(t, int64(120), aws.ToInt64(out.ContentLength))
	assert.Equal(t, `"abc"`, aws.ToString(out.ETag))
	got := requests(ch)
	if assert.Len(t, got, 1) {
		assert.Equal(t, "HEAD", got[0].method)
		assert.Equal(t, "/bucket/dir/a.txt", got[0].path)
		assert.Equal(t, "bytes=5-", got[0].rng)
	}
}

func listPage(truncated bool, next, key, prefix string) string {
	token := ""
	if next != "" {
		token = "<NextContinuationToken>" + next +
			"</NextContinuationToken>"
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>`+
		`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/`+
		`2006-03-01/"><Name>bucket</Name><Prefix>dir/</Prefix>`+
		`<Delimiter>/</Delimiter><IsTruncated>%t</IsTruncated>%s`+
		`<Contents><Key>%s</Key><Size>3</Size></Contents>`+
		`<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>`+
		`</ListBucketResult>`, truncated, token, key, prefix)
}

func pages(fail bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Query().Get("continuation-token") == "" {
			_, _ = io.WriteString(w, listPage(true, "tok2",
				"dir/a.txt", "dir/sub/"))
			return
		}
		if fail {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `<Error><Code>AccessDenied`+
				`</Code><Message>no</Message></Error>`)
			return
		}
		_, _ = io.WriteString(w, listPage(false, "",
			"dir/b.txt", "dir/sub2/"))
	}
}

func keys(out *s3.ListObjectsV2Output) ([]string, []string) {
	var k, p []string
	for _, o := range out.Contents {
		k = append(k, aws.ToString(o.Key))
	}
	for _, o := range out.CommonPrefixes {
		p = append(p, aws.ToString(o.Prefix))
	}
	return k, p
}

func TestS3listObjectsFirstPageOnly(t *testing.T) {
	c, ch := fakeBucket(t, pages(false))
	config.Config.AllPagesInDir = false
	out, err := c.S3listObjects(context.Background(), "bucket",
		"/dir/")
	if !assert.NoError(t, err) {
		return
	}
	k, p := keys(out)
	assert.Equal(t, []string{"dir/a.txt"}, k)
	assert.Equal(t, []string{"dir/sub/"}, p)
	got := requests(ch)
	if assert.Len(t, got, 1) {
		q := got[0].query
		assert.Equal(t, "/bucket", strings.TrimSuffix(got[0].path, "/"))
		assert.Equal(t, "2", q.Get("list-type"))
		assert.Equal(t, "dir/", q.Get("prefix"))
		assert.Equal(t, "/", q.Get("delimiter"))
	}
}

func TestS3listObjectsAllPages(t *testing.T) {
	c, ch := fakeBucket(t, pages(false))
	config.Config.AllPagesInDir = true
	out, err := c.S3listObjects(context.Background(), "bucket",
		"/dir/")
	if !assert.NoError(t, err) {
		return
	}
	k, p := keys(out)
	assert.Equal(t, []string{"dir/a.txt", "dir/b.txt"}, k)
	assert.Equal(t, []string{"dir/sub/", "dir/sub2/"}, p)
	assert.Equal(t, "dir/", aws.ToString(out.Prefix))
	got := requests(ch)
	if assert.Len(t, got, 2) {
		assert.Equal(t, "dir/", got[0].query.Get("prefix"))
		assert.Equal(t, "/", got[1].query.Get("delimiter"))
		assert.Equal(t, "tok2",
			got[1].query.Get("continuation-token"))
	}
}

func TestS3listObjectsPageError(t *testing.T) {
	c, _ := fakeBucket(t, pages(true))
	config.Config.AllPagesInDir = true
	out, err := c.S3listObjects(context.Background(), "bucket",
		"dir/")
	var ae smithy.APIError
	if assert.True(t, errors.As(err, &ae), "%v", err) {
		assert.Equal(t, "AccessDenied", ae.ErrorCode())
	}
	k, _ := keys(out)
	assert.Equal(t, []string{"dir/a.txt"}, k)
}
