package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/assert"
)

func TestS3ConditionalHeadersSent(t *testing.T) {
	hdrs := make(chan http.Header, 4)
	c, _ := fakeBucket(t, func(w http.ResponseWriter, r *http.Request) {
		hdrs <- r.Header.Clone()
		w.Header().Set("Content-Length", "0")
	})
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	until := since.Add(time.Hour)
	opts := S3ObjectOptions{
		IfMatch:           aws.String(`"m"`),
		IfModifiedSince:   &since,
		IfNoneMatch:       aws.String(`"n"`),
		IfUnmodifiedSince: &until,
	}
	out, err := c.S3get(context.Background(), "bucket", "/k", opts)
	if assert.NoError(t, err) {
		_ = out.Body.Close()
	}
	_, err = c.S3head(context.Background(), "bucket", "/k", opts)
	assert.NoError(t, err)
	close(hdrs)
	n := 0
	for h := range hdrs {
		n++
		assert.Equal(t, `"m"`, h.Get("If-Match"))
		assert.Equal(t, `"n"`, h.Get("If-None-Match"))
		assert.Equal(t, "Fri, 02 Jan 2026 03:04:05 GMT",
			h.Get("If-Modified-Since"))
		assert.Equal(t, "Fri, 02 Jan 2026 04:04:05 GMT",
			h.Get("If-Unmodified-Since"))
		assert.Empty(t, h.Get("Range"))
	}
	assert.Equal(t, 2, n)
}
