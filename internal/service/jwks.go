package service

import (
	"context"
	"sync"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
)

var (
	jwksOnce    sync.Once
	jwks        keyfunc.Keyfunc
	jwksErr     error
	jwksCtx     = context.Background()
	jwksRefresh = 5 * time.Minute
)

func JwksKeyfunc() (keyfunc.Keyfunc, error) {
	jwksOnce.Do(func() {
		c := config.Config
		jwks, jwksErr = keyfunc.NewDefaultOverrideCtx(jwksCtx,
			[]string{c.JwksURI},
			keyfunc.Override{RefreshInterval: jwksRefresh})
	})
	return jwks, jwksErr
}
