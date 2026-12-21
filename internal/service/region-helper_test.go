package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
)

func TestGuessBucketRegionARNNotSent(t *testing.T) {
	offline(t)
	reqs := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			reqs <- r.URL.Path
			w.Header().Set("X-Amz-Bucket-Region", "eu-west-1")
		}))
	t.Cleanup(srv.Close)
	config.Config.AwsAPIEndpoint = srv.URL
	got, err := GuessBucketRegion("arn:aws:s3:::bucket")
	assert.ErrorContains(t, err,
		"Path-style addressing cannot be used with ARN buckets")
	assert.NotContains(t, err.Error(), "bucket not found")
	assert.Empty(t, got)
	assert.Empty(t, reqs)
}

func badProfile(t *testing.T) {
	t.Helper()
	offline(t)
	t.Setenv("AWS_PROFILE", "no-such-profile")
}

func TestGuessBucketRegionConfigError(t *testing.T) {
	badProfile(t)
	fakeS3(t, http.StatusOK, "eu-west-1")
	got, err := GuessBucketRegion("bucket")
	assert.ErrorContains(t, err, "no-such-profile")
	assert.Empty(t, got)
}

func TestNewClientConfigErrorPanics(t *testing.T) {
	badProfile(t)
	var got any
	func() {
		defer func() { got = recover() }()
		NewClient(context.Background(), aws.String("eu-west-1"))
	}()
	err, ok := got.(error)
	if assert.True(t, ok, "panic value %v", got) {
		assert.ErrorContains(t, err, "no-such-profile")
	}
	_, cached := clients.Load("eu-west-1")
	assert.False(t, cached)
}

func TestBucketRegionMiddlewareRegistered(t *testing.T) {
	stack := middleware.NewStack("test", smithyhttp.NewStackRequest)
	first := middleware.DeserializeMiddlewareFunc(
		"first", func(ctx context.Context,
			in middleware.DeserializeInput,
			next middleware.DeserializeHandler) (
			middleware.DeserializeOutput, middleware.Metadata,
			error) {
			return next.HandleDeserialize(ctx, in)
		})
	assert.NoError(t, stack.Deserialize.Add(first, middleware.After))
	d := &deserializeBucketRegion{}
	assert.NoError(t, d.RegisterMiddleware(stack))
	got, ok := stack.Deserialize.Get("DeserializeBucketRegion")
	if assert.True(t, ok) {
		assert.Same(t, d, got)
	}
	assert.Equal(t, []string{"first", "DeserializeBucketRegion"},
		stack.Deserialize.List())
}

func deserialize(raw any, err error) (*deserializeBucketRegion,
	error) {
	d := &deserializeBucketRegion{}
	next := middleware.DeserializeHandlerFunc(func(
		context.Context, middleware.DeserializeInput) (
		middleware.DeserializeOutput, middleware.Metadata, error) {
		return middleware.DeserializeOutput{RawResponse: raw},
			middleware.Metadata{}, err
	})
	_, _, gotErr := d.HandleDeserialize(context.Background(),
		middleware.DeserializeInput{}, next)
	return d, gotErr
}

func TestBucketRegionFromResponseHeader(t *testing.T) {
	resp := &smithyhttp.Response{Response: &http.Response{
		Header: http.Header{
			"X-Amz-Bucket-Region": {"eu-north-1"},
		},
	}}
	d, err := deserialize(resp, nil)
	assert.NoError(t, err)
	assert.Equal(t, "eu-north-1", d.BucketRegion)
}

func TestBucketRegionNextError(t *testing.T) {
	want := errors.New("read: connection reset")
	resp := &smithyhttp.Response{Response: &http.Response{
		Header: http.Header{
			"X-Amz-Bucket-Region": {"eu-north-1"},
		},
	}}
	d, err := deserialize(resp, want)
	assert.Same(t, want, err)
	assert.Empty(t, d.BucketRegion)
}

func TestBucketRegionUnknownTransport(t *testing.T) {
	d, err := deserialize("not an http response", nil)
	assert.EqualError(t, err, "unknown transport type string")
	assert.Empty(t, d.BucketRegion)
}
