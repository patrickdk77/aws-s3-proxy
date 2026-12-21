package service

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MicahParks/jwkset"
	"github.com/golang-jwt/jwt/v5"
	"github.com/patrickdk77/aws-s3-proxy/internal/config"
	"github.com/stretchr/testify/assert"
)

func resetJwks(t *testing.T) {
	t.Helper()
	old := *config.Config
	oldCtx, oldRefresh := jwksCtx, jwksRefresh
	ctx, cancel := context.WithCancel(context.Background())
	reset := func() {
		jwksOnce = sync.Once{}
		jwks = nil
		jwksErr = nil
	}
	reset()
	jwksCtx = ctx
	t.Cleanup(func() {
		cancel()
		*config.Config = old
		jwksCtx, jwksRefresh = oldCtx, oldRefresh
		reset()
	})
}

func TestJwksKeyfuncFetchesOnce(t *testing.T) {
	resetJwks(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			_, _ = io.WriteString(w, `{"keys":[]}`)
		}))
	t.Cleanup(srv.Close)
	config.Config.JwksURI = srv.URL
	for i := 0; i < 2; i++ {
		k, err := JwksKeyfunc()
		assert.NoError(t, err, i)
		assert.NotNil(t, k, i)
		config.Config.JwksURI = "not a uri"
	}
	assert.Equal(t, int32(1), hits.Load())
}

func TestJwksKeyfuncBadURI(t *testing.T) {
	resetJwks(t)
	config.Config.JwksURI = "not a uri"
	k, err := JwksKeyfunc()
	assert.Error(t, err)
	assert.Nil(t, k)
}

func TestJwksRefreshAtMostFiveMinutes(t *testing.T) {
	assert.LessOrEqual(t, jwksRefresh, 5*time.Minute)
	assert.Greater(t, jwksRefresh, time.Duration(0))
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestJwksRetriesAfterFailedFirstFetch(t *testing.T) {
	ctx := context.Background()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	store := jwkset.NewMemoryStorage()
	jwk, err := jwkset.NewJWKFromKey(&key.PublicKey, jwkset.JWKOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.KeyWrite(ctx, jwk); err != nil {
		t.Fatal(err)
	}
	raw, err := store.JSONPublic(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	var failing atomic.Bool
	failing.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			if failing.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write(raw)
		}))
	t.Cleanup(srv.Close)
	logs := &lockedBuffer{}
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	resetJwks(t)
	jwksRefresh = 20 * time.Millisecond
	config.Config.JwksURI = srv.URL

	k, err := JwksKeyfunc()
	if !assert.NoError(t, err) {
		return
	}
	assert.Contains(t, logs.String(), "Failed to refresh HTTP JWK Set")
	assert.Contains(t, logs.String(), "503")
	tok, err := jwt.NewWithClaims(jwt.SigningMethodES256,
		jwt.MapClaims{"sub": "a"}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	_, err = jwt.Parse(tok, k.Keyfunc)
	assert.Error(t, err, "key set loaded while the IdP was failing")
	failing.Store(false)
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err = jwt.Parse(tok, k.Keyfunc)
		if err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	assert.NoError(t, err)
	assert.GreaterOrEqual(t, hits.Load(), int32(2))
}
