// Package testrepo serves a fake package repository from an httptest.Server
// for unit tests, with per-path faults and a log of every request. Tests
// never touch the network: everything goes to 127.0.0.1.
//
// AddFile serves single files; Publish serves a whole repository with
// metadata, and WriteDir writes one to disk.
package testrepo

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Request is what the server saw, for assertions.
type Request struct {
	Method, Path   string
	UserAgent      string
	AcceptEncoding string
}

// Repo is a running fake repository. Its methods are safe for concurrent use.
type Repo struct {
	Server *httptest.Server
	URL    *url.URL // repository root, always ending in "/"

	mu       sync.Mutex
	prefix   string
	files    map[string]int64
	handlers map[string]http.HandlerFunc
	requests []Request
}

// New starts a repository served under /repo/ and stops it when the test ends.
func New(t testing.TB) *Repo {
	t.Helper()
	r := &Repo{prefix: "/repo/", files: map[string]int64{}, handlers: map[string]http.HandlerFunc{}}
	r.Server = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.Server.Close)
	u, err := url.Parse(r.Server.URL + r.prefix)
	if err != nil {
		t.Fatal(err)
	}
	r.URL = u
	return r
}

// AddFile serves path (relative to the root) as a file of size bytes.
func (r *Repo) AddFile(path string, size int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[path] = size
}

// Handle overrides path with h, e.g. one of the faults below. The path is
// relative to the root, or absolute ("/other/x") for paths outside it.
func (r *Repo) Handle(path string, h http.HandlerFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[r.abs(path)] = h
}

// Requests returns a copy of the requests seen so far.
func (r *Repo) Requests() []Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Request(nil), r.requests...)
}

func (r *Repo) abs(path string) string {
	if strings.HasPrefix(path, "/") {
		return path
	}
	return r.prefix + path
}

func (r *Repo) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.requests = append(r.requests, Request{
		Method: req.Method, Path: req.URL.Path,
		UserAgent: req.UserAgent(), AcceptEncoding: req.Header.Get("Accept-Encoding"),
	})
	h, ok := r.handlers[req.URL.Path]
	size, found := r.files[strings.TrimPrefix(req.URL.Path, r.prefix)]
	r.mu.Unlock()

	switch {
	case ok:
		h(w, req)
	case found && strings.HasPrefix(req.URL.Path, r.prefix):
		File(size)(w, req)
	default:
		http.NotFound(w, req)
	}
}

// File answers like a static file server: 200 with Content-Length; GET
// also sends that many zero bytes.
func File(size int64) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
		if req.Method == http.MethodGet {
			_, _ = w.Write(make([]byte, size))
		}
	}
}

// Status answers with code and no body.
func Status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}

// NoContentLength answers 200 without a Content-Length header (chunked).
func NoContentLength() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush() // headers go out chunked, with no length
	}
}

// Redirect answers with a 302 to location (absolute, or relative to the request).
func Redirect(location string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, location, http.StatusFound)
	}
}

// Slow waits d (or until the client gives up), then answers like File(size).
func Slow(d time.Duration, size int64) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-time.After(d):
			File(size)(w, req)
		case <-req.Context().Done():
		}
	}
}

// Encoded answers like a server that compresses on the fly when the client
// allows it: with "Accept-Encoding: gzip" the Content-Length is the
// (smaller) compressed size, otherwise the real size.
func Encoded(size, gzipSize int64) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if strings.Contains(req.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Length", strconv.FormatInt(gzipSize, 10))
			w.WriteHeader(http.StatusOK)
			return
		}
		File(size)(w, req)
	}
}

// StatusHeader answers with code and one extra header, e.g. Retry-After.
func StatusHeader(code int, key, value string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(key, value)
		w.WriteHeader(code)
	}
}

// Sequence answers the n-th request with hs[n]; once they run out, the last
// one answers every further request.
func Sequence(hs ...http.HandlerFunc) http.HandlerFunc {
	var mu sync.Mutex
	n := 0
	return func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		h := hs[min(n, len(hs)-1)]
		n++
		mu.Unlock()
		h(w, req)
	}
}
