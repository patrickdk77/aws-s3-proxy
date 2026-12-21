package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSlashFixCollapsesRepeatedSlashes(t *testing.T) {
	for in, want := range map[string]string{
		"//a///b.txt": "/a/b.txt",
		"/a//b//":     "/a/b/",
		"///":         "/",
		"/a/b":        "/a/b",
		"/":           "/",
		"":            "",
	} {
		var got string
		h := &slashFix{http.HandlerFunc(
			func(_ http.ResponseWriter, r *http.Request) {
				got = r.URL.Path
			})}
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = in
		h.ServeHTTP(httptest.NewRecorder(), req)
		assert.Equal(t, want, got, in)
	}
}

func TestSlashFixAvoidsMuxRedirect(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/a/b.txt", func(w http.ResponseWriter,
		_ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.URL.Path = "//a//b.txt"
	rr := httptest.NewRecorder()
	(&slashFix{mux}).ServeHTTP(rr, req)
	assert.Equal(t, http.StatusTeapot, rr.Code)
}
