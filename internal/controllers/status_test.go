package controllers

import (
	"errors"
	"net/http"
	"testing"

	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/stretchr/testify/assert"
)

func s3StatusErr(status int, code string) error {
	return &smithyhttp.ResponseError{
		Response: &smithyhttp.Response{Response: &http.Response{StatusCode: status}},
		Err:      &smithy.GenericAPIError{Code: code},
	}
}

func TestToHTTPErrorPassesS3ClientStatus(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		want   int
	}{
		{http.StatusServiceUnavailable, "SlowDown", http.StatusServiceUnavailable},
		{http.StatusForbidden, "InvalidObjectState", http.StatusForbidden},
		{http.StatusBadRequest, "KeyTooLongError", http.StatusBadRequest},
		{http.StatusBadRequest, "InvalidArgument", http.StatusBadRequest},
		{http.StatusMethodNotAllowed, "MethodNotAllowed", http.StatusMethodNotAllowed},
		{http.StatusInternalServerError, "InternalError", http.StatusInternalServerError},
		{http.StatusBadGateway, "BadGateway", http.StatusInternalServerError},
	} {
		got, msg := toHTTPError(s3StatusErr(tc.status, tc.code))
		assert.Equal(t, tc.want, got, tc.code)
		assert.Equal(t, http.StatusText(tc.want), msg, tc.code)
	}
	got, _ := toHTTPError(errors.New("no response"))
	assert.Equal(t, http.StatusInternalServerError, got)
}
