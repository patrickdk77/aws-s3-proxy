package service

import (
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
)

func TestInsecureTLSSkipsVerification(t *testing.T) {
	offline(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "ok")
		}))
	t.Cleanup(srv.Close)

	config.Config.InsecureTLS = true
	resp, err := configureClient().Get(srv.URL)
	if assert.NoError(t, err) {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, "ok", string(body))
	}

	config.Config.InsecureTLS = false
	_, err = configureClient().Get(srv.URL)
	var verr *tls.CertificateVerificationError
	assert.True(t, errors.As(err, &verr), "%v", err)
}

func TestTransportFollowsConfig(t *testing.T) {
	offline(t)
	config.Config.MaxIdleConns = 7
	config.Config.IdleConnTimeout = 42 * time.Second
	for _, off := range []bool{true, false} {
		config.Config.DisableCompression = off
		tr := configureClient().Transport.(*http.Transport)
		assert.Equal(t, off, tr.DisableCompression)
		assert.Equal(t, 7, tr.MaxIdleConns)
		assert.Equal(t, 7, tr.MaxIdleConnsPerHost)
		assert.Equal(t, 42*time.Second, tr.IdleConnTimeout)
		assert.Equal(t, uint16(tls.VersionTLS12),
			tr.TLSClientConfig.MinVersion)
		assert.False(t, tr.TLSClientConfig.InsecureSkipVerify)
		assert.False(t, tr.ForceAttemptHTTP2)
	}
}
