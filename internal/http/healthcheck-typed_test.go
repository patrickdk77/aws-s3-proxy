package http

import (
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/assert"
)

func TestHealthcheckTypedNoSuchKeyHealthy(t *testing.T) {
	err := &types.NoSuchKey{ErrorCodeOverride: aws.String("Gone")}
	code, res := health(t, &fakeAWS{err: err})
	assert.Equal(t, http.StatusOK, code)
	assert.True(t, res.S3Bucket.Healthy)
	assert.Empty(t, res.S3Bucket.Error)
}

func TestHealthcheckOtherTypedErrorUnhealthy(t *testing.T) {
	err := &types.NoSuchBucket{}
	code, res := health(t, &fakeAWS{err: err})
	assert.Equal(t, http.StatusInternalServerError, code)
	assert.False(t, res.S3Bucket.Healthy)
	assert.Equal(t, "NoSuchBucket", res.S3Bucket.Error)
}
