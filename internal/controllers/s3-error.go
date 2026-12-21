package controllers

import (
	"errors"
	"log"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
)

func toHTTPError(err error) (int, string) {
	code := http.StatusInternalServerError
	var ae smithy.APIError
	if errors.As(err, &ae) {
		switch ae.ErrorCode() {
		case "NoSuchKey", "NoSuchBucket", "NotFound":
			code = http.StatusNotFound
		case "AccessDenied", "Forbidden":
			code = http.StatusForbidden
		case "InvalidRange", "RequestedRangeNotSatisfiable":
			code = http.StatusRequestedRangeNotSatisfiable
		case "NotModified":
			code = http.StatusNotModified
		case "PreconditionFailed":
			code = http.StatusPreconditionFailed
		}
	}
	// Check for typed errors as fallback or specific handling
	var nsk *types.NoSuchKey
	if errors.As(err, &nsk) {
		code = http.StatusNotFound
	}
	var nsb *types.NoSuchBucket
	if errors.As(err, &nsb) {
		code = http.StatusNotFound
	}
	var re *smithyhttp.ResponseError
	if code == http.StatusInternalServerError && errors.As(err, &re) {
		if s := re.HTTPStatusCode(); (s >= 400 && s < 500) || s == http.StatusServiceUnavailable {
			code = s
		}
	}
	if code == http.StatusInternalServerError {
		log.Printf("[s3] %v", err)
	}
	return code, http.StatusText(code)
}

func writeS3Error(w http.ResponseWriter, err error, code int, message string) {
	if code != http.StatusNotModified {
		http.Error(w, message, code)
		return
	}
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) {
		for _, h := range []string{"ETag", "Last-Modified", "Cache-Control", "Expires"} {
			if v := re.Response.Header.Get(h); v != "" {
				w.Header().Set(h, v)
			}
		}
	}
	if c := config.Config.HTTPCacheControl; c != "" {
		w.Header().Set("Cache-Control", c)
	}
	if e := config.Config.HTTPExpires; e != "" {
		w.Header().Set("Expires", e)
	}
	w.WriteHeader(code)
}
