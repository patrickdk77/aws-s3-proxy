package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWriteHeaderFirstCallWins(t *testing.T) {
	w := httptest.NewRecorder()
	c := &custom{Writer: w, ResponseWriter: w}
	c.WriteHeader(http.StatusNotFound)
	c.WriteHeader(http.StatusInternalServerError)
	assert.Equal(t, http.StatusNotFound, c.status)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

var errBroken = errors.New("broken pipe")

type brokenWriter struct {
	header http.Header
	code   int
}

func (b *brokenWriter) Header() http.Header { return b.header }

func (b *brokenWriter) WriteHeader(code int) { b.code = code }

func (b *brokenWriter) Write([]byte) (int, error) {
	return 0, errBroken
}

func TestCloseReportsSampleWriteError(t *testing.T) {
	for body, enc := range map[string]string{
		"ok": "",
		page: "gzip",
	} {
		b := &brokenWriter{header: http.Header{}}
		c := &custom{Writer: b, ResponseWriter: b,
			encoding: "gzip"}
		c.Header().Set("Content-Type", "text/plain")
		n, err := c.Write([]byte(body))
		assert.NoError(t, err)
		assert.Equal(t, len(body), n)
		assert.ErrorIs(t, c.Close(), errBroken, enc)
		assert.Equal(t, http.StatusOK, b.code, enc)
		assert.Equal(t, enc, b.header.Get(ce))
	}
}

func TestHeaderNilMap(t *testing.T) {
	v, found := header(&http.Request{}, "Accept-Encoding")
	assert.False(t, found)
	assert.Empty(t, v)
}
