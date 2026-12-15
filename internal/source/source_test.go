package source

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// unsafeHrefs must be refused by every source before any file or network access.
var unsafeHrefs = []string{
	"",
	"/etc/passwd",
	"../outside",
	"repodata/../../outside",
	"%2e%2e/outside", // percent-encoded ".."
	"https://evil.example.com/repomd.xml",
	"//evil.example.com/repomd.xml",
	`repodata\repomd.xml`,
	"repodata/repomd.xml?x=1",
	"repodata/repomd.xml#frag",
	"C:/Windows/win.ini",
	// ".." that stays inside the root is refused too: os.OpenInRoot resolves
	// it per component (so a missing "a" would read as "not found") while
	// HTTP collapses it, and the two sources must agree (M2 review).
	"a/b/../../repodata/repomd.xml",
	"repodata/../repodata/repomd.xml",
	"a%252e%252e/x", // double-encoded: "%2e%2e" after one decode
	// Any "%": decoding would check a different file than the one named
	// (lit%41.rpm would become litA.rpm), and real metadata never encodes
	// hrefs (M3 review).
	"Packages/lit%41.rpm",
	"Packages/a%20b.rpm",
}

// "bash:1.rpm" parses as scheme "bash"; the message should say so.
func TestParseHrefSchemeMessage(t *testing.T) {
	_, err := ParseHref("bash:1.rpm")
	if err == nil || !strings.Contains(err.Error(), "URL scheme") {
		t.Errorf("error = %v, want one mentioning a URL scheme", err)
	}
}

func readAll(t *testing.T, s Source, href string) (string, error) {
	t.Helper()
	rc, err := s.Open(context.Background(), href)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	return string(b), err
}

// --- DirSource ---

func newDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "repodata"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "repodata", "repomd.xml"), []byte("<repomd/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestDirOpen(t *testing.T) {
	got, err := readAll(t, DirSource{Root: newDir(t)}, "repodata/repomd.xml")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got != "<repomd/>" {
		t.Errorf("content = %q, want %q", got, "<repomd/>")
	}
}

func TestDirNotFound(t *testing.T) {
	_, err := readAll(t, DirSource{Root: newDir(t)}, "repodata/nope.xml.gz")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("error = %v, want ErrNotFound", err)
	}
}

func TestDirUnsafeHref(t *testing.T) {
	s := DirSource{Root: newDir(t)}
	for _, h := range unsafeHrefs {
		_, err := readAll(t, s, h)
		if !errors.Is(err, ErrUnsafePath) {
			t.Errorf("Open(%q) error = %v, want ErrUnsafePath", h, err)
		}
	}
}

// A symlink inside the repo that points outside it must not be followed.
func TestDirSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	root := newDir(t)
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "repodata", "link.xml")); err != nil {
		t.Fatal(err)
	}
	got, err := readAll(t, DirSource{Root: root}, "repodata/link.xml")
	if err == nil {
		t.Fatalf("Open followed a symlink out of the root, read %q", got)
	}
	if errors.Is(err, ErrNotFound) {
		t.Errorf("error = %v; an escape is not a missing file", err)
	}
}

func TestDirDirectory(t *testing.T) {
	_, err := readAll(t, DirSource{Root: newDir(t)}, "repodata")
	if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("error = %v, want a not-a-regular-file error", err)
	}
}

func TestDirCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := DirSource{Root: newDir(t)}.Open(ctx, "repodata/repomd.xml")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

// --- HTTPSource ---

func newHTTP(t *testing.T, h http.HandlerFunc) (*HTTPSource, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	base, err := url.Parse(srv.URL + "/almalinux/9/BaseOS/x86_64/os/")
	if err != nil {
		t.Fatal(err)
	}
	return &HTTPSource{
		Base:      base,
		Client:    &http.Client{Timeout: 2 * time.Second},
		UserAgent: "rpmguard/test",
		MaxBytes:  1 << 20,
	}, &hits
}

func TestHTTPOpen(t *testing.T) {
	var gotPath, gotUA, gotAE, gotMethod string
	s, _ := newHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotUA, gotAE, gotMethod = r.URL.Path, r.UserAgent(), r.Header.Get("Accept-Encoding"), r.Method
		_, _ = io.WriteString(w, "<repomd/>")
	})
	got, err := readAll(t, s, "repodata/repomd.xml")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got != "<repomd/>" {
		t.Errorf("content = %q, want %q", got, "<repomd/>")
	}
	if want := "/almalinux/9/BaseOS/x86_64/os/repodata/repomd.xml"; gotPath != want {
		t.Errorf("path = %q, want %q", gotPath, want)
	}
	if gotMethod != http.MethodGet {
		t.Errorf("method = %q, want GET", gotMethod)
	}
	if gotUA != "rpmguard/test" {
		t.Errorf("User-Agent = %q, want %q", gotUA, "rpmguard/test")
	}
	if gotAE != "identity" {
		t.Errorf("Accept-Encoding = %q, want %q", gotAE, "identity")
	}
}

// A base without a trailing slash still means the directory, not its parent.
func TestHTTPBaseWithoutSlash(t *testing.T) {
	var gotPath string
	s, _ := newHTTP(t, func(w http.ResponseWriter, r *http.Request) { gotPath = r.URL.Path })
	s.Base.Path = strings.TrimSuffix(s.Base.Path, "/")
	if _, err := readAll(t, s, "repodata/repomd.xml"); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if want := "/almalinux/9/BaseOS/x86_64/os/repodata/repomd.xml"; gotPath != want {
		t.Errorf("path = %q, want %q", gotPath, want)
	}
}

// Content-Encoding: gzip on a .gz file must not be undone: the checksum is
// over the bytes as published.
func TestHTTPNoTransparentDecompression(t *testing.T) {
	raw := "\x1f\x8b\x08\x00not-really-gzip"
	s, _ := newHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = io.WriteString(w, raw)
	})
	got, err := readAll(t, s, "repodata/x-primary.xml.gz")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got != raw {
		t.Errorf("content = %q, want the raw bytes %q", got, raw)
	}
}

func TestHTTPNotFound(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusGone} {
		s, _ := newHTTP(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
		_, err := readAll(t, s, "repodata/repomd.xml")
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("status %d: error = %v, want ErrNotFound", code, err)
		}
	}
}

// Anything else is "could not fetch", never "not found".
func TestHTTPOtherStatus(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusInternalServerError, http.StatusTooManyRequests, http.StatusNoContent} {
		s, _ := newHTTP(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
		_, err := readAll(t, s, "repodata/repomd.xml")
		if err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("status %d: error = %v, want an error that is not ErrNotFound", code, err)
		} else if !strings.Contains(err.Error(), http.StatusText(code)) {
			t.Errorf("status %d: error = %q, want it to name the status", code, err)
		}
	}
}

func TestHTTPUnsafeHref(t *testing.T) {
	s, hits := newHTTP(t, func(w http.ResponseWriter, r *http.Request) {})
	for _, h := range unsafeHrefs {
		_, err := readAll(t, s, h)
		if !errors.Is(err, ErrUnsafePath) {
			t.Errorf("Open(%q) error = %v, want ErrUnsafePath", h, err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("server got %d requests, want 0", n)
	}
}

func TestHTTPTooLarge(t *testing.T) {
	big := strings.Repeat("x", 100)
	// Declared too large: refused before reading.
	s, _ := newHTTP(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, big) })
	s.MaxBytes = 99
	if _, err := readAll(t, s, "repodata/repomd.xml"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Content-Length over limit: error = %v, want ErrTooLarge", err)
	}
	// No Content-Length (streamed): caught while reading.
	s, _ = newHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, big[:50])
		w.(http.Flusher).Flush() // forces chunked encoding, so no Content-Length
		_, _ = io.WriteString(w, big[50:])
	})
	s.MaxBytes = 99
	if _, err := readAll(t, s, "repodata/repomd.xml"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("streamed over limit: error = %v, want ErrTooLarge", err)
	}
	// Exactly at the limit is fine.
	s.MaxBytes = 100
	if got, err := readAll(t, s, "repodata/repomd.xml"); err != nil || got != big {
		t.Errorf("at limit: got %d bytes, %v; want 100, nil", len(got), err)
	}
}

func TestHTTPCanceled(t *testing.T) {
	s, _ := newHTTP(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := s.Open(ctx, "repodata/repomd.xml")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want context.DeadlineExceeded", err)
	}
}

func TestHTTPRequiresClientAndLimit(t *testing.T) {
	s, _ := newHTTP(t, func(w http.ResponseWriter, r *http.Request) {})
	s.Client = nil
	if _, err := readAll(t, s, "repodata/repomd.xml"); err == nil {
		t.Error("nil Client: error = nil, want an error")
	}
	s, _ = newHTTP(t, func(w http.ResponseWriter, r *http.Request) {})
	s.MaxBytes = 0
	if _, err := readAll(t, s, "repodata/repomd.xml"); err == nil {
		t.Error("MaxBytes 0: error = nil, want an error")
	}
}

// --- New ---

func TestNew(t *testing.T) {
	opt := Options{Client: &http.Client{}, UserAgent: "rpmguard/test", MaxBytes: 1 << 20}

	s, err := New("https://repo.almalinux.org/almalinux/9/BaseOS/x86_64/os/", opt)
	if err != nil {
		t.Fatalf("https: %v", err)
	}
	if h, ok := s.(*HTTPSource); !ok || h.Base.Host != "repo.almalinux.org" || h.UserAgent != "rpmguard/test" {
		t.Errorf("https: got %#v, want *HTTPSource for repo.almalinux.org", s)
	}

	dir := t.TempDir()
	for _, repo := range []string{dir, "file://" + filepath.ToSlash(dir), "file://localhost" + filepath.ToSlash(dir)} {
		s, err := New(repo, opt)
		if err != nil {
			t.Errorf("New(%q): %v", repo, err)
			continue
		}
		if d, ok := s.(DirSource); !ok || filepath.Clean(d.Root) != filepath.Clean(dir) {
			t.Errorf("New(%q) = %#v, want DirSource{Root: %q}", repo, s, dir)
		}
	}

	for _, repo := range []string{
		"",
		"ftp://ftp.example.com/pub/",
		"file://otherhost/srv/repo",
		"https:///no-host",
		"https://user:pass@example.com/repo/",
		"https://example.com/repo/?token=x",
	} {
		if _, err := New(repo, opt); err == nil {
			t.Errorf("New(%q) error = nil, want an error", repo)
		}
	}
}

// A missing repository directory is a usage problem, not a missing file.
func TestDirRootMissing(t *testing.T) {
	_, err := readAll(t, DirSource{Root: filepath.Join(t.TempDir(), "rpeo")}, "repodata/repomd.xml")
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("error = %v, want an error that is not ErrNotFound", err)
	}
}

func TestNewChecksDirectory(t *testing.T) {
	opt := Options{Client: &http.Client{}, MaxBytes: 1}
	dir := t.TempDir()
	file := filepath.Join(dir, "repomd.xml")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{
		filepath.Join(dir, "rpeo"), // typo
		"file://" + filepath.ToSlash(dir) + "/rpeo",
		file,        // a file, not a directory
		"file:repo", // opaque file URL: no path
		"file://" + filepath.ToSlash(dir) + "?x=1",
		"file://" + filepath.ToSlash(dir) + "#frag",
	} {
		_, err := New(repo, opt)
		if err == nil {
			t.Errorf("New(%q) error = nil, want an error", repo)
		} else if errors.Is(err, ErrNotFound) {
			t.Errorf("New(%q) error = %v; must not read as a missing file", repo, err)
		}
	}
}

func TestHTTPStringNilBase(t *testing.T) {
	if got := (&HTTPSource{}).String(); got == "" {
		t.Errorf("String() = %q, want a placeholder", got)
	}
}

// The repository is printed in reports and errors, so nothing secret in it
// may show, also when the URL is refused or doesn't even parse.
func TestDisplayHidesSecrets(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.com/repo/":                       "https://example.com/repo/",
		"https://user:hunter2@example.com/r/?t=hunter2#x": "https://example.com/r/",
		"https://example.com/r/?token=hunter2":            "https://example.com/r/",
		"file:///srv/repo?t=hunter2":                      "file:///srv/repo",
		"https://user:hunter2%zz@example.com/":            "(invalid URL)",
		"user:hunter2@example.com/repo":                   "user:(invalid URL)",
		"ftp://user:hunter2@example.com/r":                "ftp://example.com/r",
		"https//user:hunter2@example.com/":                "(invalid URL)",
		"//user:hunter2@example.com/r":                    "//example.com/r",
		"//hunter2@example.com/r":                         "//example.com/r",
		"https:/user:hunter2@example.com/r":               "(invalid URL)",
		"user:hunter2@example.com":                        "user:(invalid URL)",
		"https//example.com/r?token=hunter2":              "(invalid URL)",
		"https:/hunter2@example.com/r":                    "(invalid URL)",
		"https:///hunter2@example.com/":                   "(invalid URL)",
		"https//user:pa/hunter2@example.com":              "(invalid URL)",
		"example.com/r?token=hunter2":                     "example.com/r?(hidden)",
		"/srv/https/repo":                                 "/srv/https/repo",
		"https-mirror/repo":                               "https-mirror/repo",
		"/srv/repo@2026-12-01":                            "/srv/repo@2026-12-01",
		"/srv/repos/my repo":                              "/srv/repos/my repo",
		"./what?":                                         "./what?",
	} {
		if got := Display(in); got != want {
			t.Errorf("Display(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(in, "hunter2") {
			_, err := New(in, Options{})
			if err == nil || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("New(%q): error = %v, want one without the secret", in, err)
			}
		}
	}
}

// The transport's own errors name the URL that failed, which after a
// redirect is one the server chose (M5 review).
func TestHTTPRedirectSecretHidden(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for _, location := range []string{closed.URL + "/x?sig=hunter2", "http://exa mple.com/?sig=hunter2"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		}))
		src, err := New(srv.URL, Options{Client: srv.Client(), MaxBytes: 10})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = src.Open(t.Context(), "x"); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("redirect to %s: error = %v, want one without the secret", location, err)
		}
		srv.Close()
	}
}
