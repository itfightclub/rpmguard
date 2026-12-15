package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/testrepo"
)

const filePath = "repodata/x"

// withFile returns the repomd.xml of a repository with package a, plus one
// more file at filePath: 9 bytes, described as content.
func withFile(t *testing.T, typ, content string) string {
	t.Helper()
	s := string(testrepo.Metadata(t, pkg("a", 1))[testrepo.RepomdPath])
	return strings.Replace(s, "</repomd>", fmt.Sprintf(`<data type="%s"><checksum type="sha256">%x</checksum><location href="%s"/><size>9</size></data></repomd>`,
		typ, sha256.Sum256([]byte(content)), filePath), 1)
}

func gets(tr *testrepo.Repo, path string) (n int) {
	for _, r := range tr.Requests() {
		if r.Method == http.MethodGet && strings.HasSuffix(r.Path, path) {
			n++
		}
	}
	return n
}

// A damaged file of the right size stops dnf if dnf downloads that file.
// The others are never downloaded.
func TestDamagedFile(t *testing.T) {
	for typ, code := range map[string]int{
		"updateinfo": 3, "group": 3, "group_gz": 3, "modules": 3, "prestodelta": 3,
		"filelists": 0, "other": 0, "primary_db": 0, "updateinfo_zck": 0,
	} {
		for _, strict := range []string{"-strict=true", "-strict=false"} {
			tr := testrepo.New(t)
			tr.Publish(t, pkg("a", 1))
			tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(withFile(t, typ, "the right"))))
			tr.Handle(filePath, testrepo.Content([]byte("the wrong")))
			got, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String(), strict)...)
			want, n := "1 ok", 0
			if code != 0 {
				want, n = "METADATA WRONG CHECKSUM (1)\n  "+filePath+"\n", 1
			}
			if got != code || !strings.Contains(out, want) || gets(tr, filePath) != n {
				t.Errorf("%s %s: exit %d, %d downloads, stdout %q, stderr %q; want %d, %d, %q", typ, strict, got, gets(tr, filePath), out, errOut, code, n, want)
			}

			tr.Handle(filePath, testrepo.Content([]byte("the right")))
			if got, out, _ := rpmguard(t.Context(), fast("-repo", tr.URL.String(), strict)...); got != 0 {
				t.Errorf("%s %s, undamaged: exit %d, stdout %q; want 0", typ, strict, got, out)
			}
		}
	}
}

func TestDamagedFileLocal(t *testing.T) {
	dir := testrepo.WriteDir(t, pkg("a", 1))
	for path, content := range map[string]string{testrepo.RepomdPath: withFile(t, "updateinfo", "the right"), filePath: "the wrong"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(path)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, out, _ := rpmguard(t.Context(), "-repo", dir, "-format", "json")
	var doc struct {
		Metadata struct {
			Files    map[string]int
			Problems []struct{ Type, Status string }
		}
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	m := doc.Metadata
	if code != 3 || m.Files["checksum_mismatch"] != 1 || len(m.Problems) != 1 || m.Problems[0].Type != "updateinfo" || m.Problems[0].Status != "checksum_mismatch" {
		t.Errorf("exit %d, metadata %+v; want 3 and updateinfo: checksum_mismatch", code, m)
	}
}

// onGet answers HEAD like a healthy 9-byte file and GET with h.
func onGet(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			h(w, req)
			return
		}
		testrepo.File(9)(w, req)
	}
}

// A download that fails says nothing about the file, unless it is gone.
func TestFileDownloadFails(t *testing.T) {
	for name, tc := range map[string]struct {
		h    http.HandlerFunc
		code int
		want string
	}{
		"503":  {onGet(testrepo.Status(http.StatusServiceUnavailable)), 4, "METADATA COULD NOT CHECK (1)"},
		"gone": {onGet(testrepo.Status(http.StatusNotFound)), 3, "METADATA MISSING (1)"},
		"cut off": {onGet(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "9")
			_, _ = w.Write([]byte("the"))
		}), 4, "METADATA COULD NOT CHECK (1)"},
		"other size": {onGet(testrepo.Content([]byte("the"))), 3, "METADATA WRONG SIZE (1)\n  " + filePath + ": expected 9 bytes, found 3"},
		"HEAD 404":   {testrepo.Status(http.StatusNotFound), 3, "METADATA MISSING (1)"},
	} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(withFile(t, "updateinfo", "the right"))))
		tr.Handle(filePath, tc.h)
		code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String())...)
		if code != tc.code || !strings.Contains(out, tc.want) || !strings.Contains(out, "1 package: 1 ok") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want %d, %q", name, code, out, errOut, tc.code, tc.want)
		}
	}
}

// The server sends no Content-Length, or repomd.xml no size: the checksum
// settles it. A file stored elsewhere is downloaded from there.
func TestVerifiedFileIsOK(t *testing.T) {
	repomd := withFile(t, "updateinfo", "the right")
	content := testrepo.Content([]byte("the right"))
	elsewhere := testrepo.New(t)
	elsewhere.Handle(filePath, content)
	for name, tc := range map[string]struct {
		repomd string
		h      http.HandlerFunc
	}{
		"no length": {repomd, func(w http.ResponseWriter, req *http.Request) { w.(http.Flusher).Flush(); content(w, req) }},
		"no size":   {strings.Replace(repomd, "<size>9</size></data></repomd>", "</data></repomd>", 1), content},
		"xml:base":  {strings.Replace(repomd, `<location href="`+filePath, `<location xml:base="`+elsewhere.URL.String()+`" href="`+filePath, 1), testrepo.Status(http.StatusNotFound)},
	} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(tc.repomd)))
		tr.Handle(filePath, tc.h)
		code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String())...)
		if code != 0 || strings.Contains(out, "METADATA") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want 0 and no remarks", name, code, out, errOut)
		}
	}
}

// Like the primary's: dnf can't use a checksum of an unknown type.
func TestFileChecksumUnusable(t *testing.T) {
	for typ, code := range map[string]int{"updateinfo": 2, "other": 0} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		s := withFile(t, typ, "the right")
		i := strings.LastIndex(s, `"sha256"`)
		tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(s[:i]+`"crc32"`+s[i+len(`"sha256"`):])))
		tr.Handle(filePath, testrepo.Content([]byte("the right")))
		if got, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String())...); got != code {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want %d", typ, got, out, errOut, code)
		}
	}
}

// Ctrl-C during such a download is an interrupt, not a problem with the file.
func TestInterruptedFileDownload(t *testing.T) {
	tr := testrepo.New(t)
	tr.Publish(t, pkg("a", 1))
	tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(withFile(t, "updateinfo", "the right"))))
	ctx, cancel := context.WithCancelCause(t.Context())
	tr.Handle(filePath, onGet(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Length", "9")
		_, _ = w.Write([]byte("the"))
		w.(http.Flusher).Flush()
		time.Sleep(50 * time.Millisecond) // let the client start on the body
		cancel(errors.New("interrupt signal received"))
		<-req.Context().Done()
	}))
	code, out, errOut := rpmguard(ctx, fast("-repo", tr.URL.String())...)
	if code != 4 || !strings.Contains(out, "INTERRUPTED") || strings.Contains(out, "METADATA") || errOut != "" {
		t.Errorf("exit %d, stdout %q, stderr %q; want 4, interrupted only", code, out, errOut)
	}
}

// dnf ignores <size> if the checksum is right, so -strict=false does, too.
func TestWrongSizeRightChecksum(t *testing.T) {
	for strict, code := range map[string]int{"-strict=true": 3, "-strict=false": 0} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		repomd := strings.Replace(withFile(t, "updateinfo", "the right"), "<size>9</size></data></repomd>", "<size>8</size></data></repomd>", 1)
		tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(repomd)))
		tr.Handle(filePath, testrepo.Content([]byte("the right")))
		if got, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String(), strict)...); got != code {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want %d", strict, got, out, errOut, code)
		}
	}
}

// addEntry adds a file with this content to repomd, listed under path.
func addEntry(repomd, typ, path, content string) string {
	return strings.Replace(repomd, "</repomd>", fmt.Sprintf(`<data type="%s"><checksum type="sha256">%x</checksum><location href="%s"/><size>%d</size></data></repomd>`,
		typ, sha256.Sum256([]byte(content)), path, len(content)), 1)
}

// dnf keeps one path per type and compares it with every entry's checksum, so
// two different files of a type can't both match.
func TestDuplicateEntries(t *testing.T) {
	plain := string(testrepo.Metadata(t, pkg("a", 1))[testrepo.RepomdPath])
	for name, tc := range map[string]struct {
		typ, second string
		code        int
	}{
		"same content":   {"updateinfo", "one", 0},
		"different":      {"updateinfo", "two", 3},
		"not downloaded": {"other", "two", 0},
	} {
		for _, strict := range []string{"-strict=true", "-strict=false"} {
			tr := testrepo.New(t)
			tr.Publish(t, pkg("a", 1))
			tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(addEntry(addEntry(plain, tc.typ, "repodata/1", "one"), tc.typ, "repodata/2", tc.second))))
			tr.Handle("repodata/1", testrepo.Content([]byte("one")))
			tr.Handle("repodata/2", testrepo.Content([]byte(tc.second)))
			code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String(), strict)...)
			if code != tc.code || code != 0 && !strings.Contains(out, "METADATA WRONG CHECKSUM (1)\n  repodata/2\n    two updateinfo entries") {
				t.Errorf("%s %s: exit %d, stdout %q, stderr %q; want %d", name, strict, code, out, errOut, tc.code)
			}
		}
	}

	for _, strict := range []string{"-strict=true", "-strict=false"} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(addEntry(plain, "primary", "repodata/2", "two"))))
		tr.Handle("repodata/2", testrepo.Content([]byte("two")))
		if code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String(), strict)...); code != 3 || !strings.Contains(out, "two primary entries") {
			t.Errorf("second primary %s: exit %d, stdout %q, stderr %q; want 3", strict, code, out, errOut)
		}
	}
}

// A file that keeps going is definitely not the listed size: stop there.
func TestEndlessFile(t *testing.T) {
	tr := testrepo.New(t)
	tr.Publish(t, pkg("a", 1))
	tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(withFile(t, "updateinfo", "the right"))))
	sent := make(chan int, 1)
	tr.Handle(filePath, onGet(func(w http.ResponseWriter, _ *http.Request) {
		n, block := 0, make([]byte, 64<<10)
		for n < 64<<20 {
			m, err := w.Write(block)
			if n += m; err != nil {
				break
			}
		}
		sent <- n
	}))
	code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String())...)
	if code != 3 || !strings.Contains(out, "METADATA WRONG SIZE (1)\n  "+filePath+": expected 9 bytes, found more\n") {
		t.Errorf("exit %d, stdout %q, stderr %q; want 3, wrong size", code, out, errOut)
	}
	if n := <-sent; n >= 64<<20 {
		t.Errorf("read all %d bytes the server had", n)
	}
}

// "Slow down" as the answer to a download holds back the next request, too.
func TestDownloadIsThrottled(t *testing.T) {
	tr := testrepo.New(t)
	tr.Publish(t, pkg("a", 1))
	tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(withFile(t, "updateinfo", "the right"))))
	var refused, next time.Time
	tr.Handle(filePath, onGet(func(w http.ResponseWriter, req *http.Request) {
		refused = time.Now()
		testrepo.StatusHeader(http.StatusTooManyRequests, "Retry-After", "1")(w, req)
	}))
	primary := testrepo.Metadata(t, pkg("a", 1))[testrepo.PrimaryPath]
	tr.Handle(testrepo.PrimaryPath, func(w http.ResponseWriter, _ *http.Request) {
		next = time.Now()
		_, _ = w.Write(primary)
	})
	code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String())...)
	if d := next.Sub(refused); code != 4 || d < 900*time.Millisecond {
		t.Errorf("exit %d, next request after %v, stdout %q, stderr %q; want 4, 1s", code, d, out, errOut)
	}
}

// Downloads count against -rate like every other request.
func TestDownloadsAreRateLimited(t *testing.T) {
	tr := testrepo.New(t)
	tr.Publish(t, pkg("a", 1))
	repomd := string(testrepo.Metadata(t, pkg("a", 1))[testrepo.RepomdPath])
	for range 15 {
		repomd = addEntry(repomd, "updateinfo", filePath, "the right")
	}
	tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(repomd)))
	tr.Handle(filePath, testrepo.Content([]byte("the right")))
	start := time.Now()
	code, out, errOut := rpmguard(t.Context(), "-repo", tr.URL.String(), "-rate", "50")
	took, n := time.Since(start), len(tr.Requests())
	// All but repomd.xml and the first three (the burst) wait for their turn.
	if want := time.Duration(n-4) * time.Second / 50; code != 0 || n < 30 || took < want*9/10 {
		t.Errorf("exit %d, %d requests in %v, stdout %q, stderr %q; want 0 and at least %v", code, n, took, out, errOut, want)
	}
}

// A download that stops half-way ends after -timeout, not after ten minutes.
func TestStalledDownload(t *testing.T) {
	for _, path := range []string{testrepo.RepomdPath, testrepo.PrimaryPath, filePath} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(withFile(t, "updateinfo", "the right"))))
		tr.Handle(filePath, testrepo.Content([]byte("the right")))
		tr.Handle(path, onGet(func(w http.ResponseWriter, req *http.Request) {
			_, _ = w.Write([]byte("<"))
			w.(http.Flusher).Flush()
			select {
			case <-req.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}))
		want := 4
		if path == testrepo.RepomdPath {
			want = 2
		}
		start := time.Now()
		code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String(), "-timeout", "200ms")...)
		if d := time.Since(start); code != want || d > 3*time.Second || !strings.Contains(out+errOut, "no data for 200ms") && !strings.Contains(out, "timed out") {
			t.Errorf("%s: exit %d after %v, stdout %q, stderr %q; want %d and a timeout", path, code, d, out, errOut, want)
		}
	}
}

func TestChecksumDetails(t *testing.T) {
	tr := testrepo.New(t)
	tr.Publish(t, pkg("a", 1))
	tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(withFile(t, "updateinfo", "the right"))))
	tr.Handle(filePath, testrepo.Content([]byte("the wrong")))
	for _, format := range []string{"text", "json"} {
		_, out, _ := rpmguard(t.Context(), fast("-repo", tr.URL.String(), "-format", format)...)
		if want := fmt.Sprintf("sha256 is %x, want %x", sha256.Sum256([]byte("the wrong")), sha256.Sum256([]byte("the right"))); !strings.Contains(out, want) {
			t.Errorf("%s: %q doesn't contain %q", format, out, want)
		}
	}
}

func TestVersionFlag(t *testing.T) {
	code, out, errOut := rpmguard(t.Context(), "-version")
	if code != 0 || !strings.HasPrefix(out, "rpmguard ") || strings.Count(out, "\n") != 1 || errOut != "" {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0 and one line", code, out, errOut)
	}
}

func TestChooseVersion(t *testing.T) {
	for _, tc := range []struct{ set, recorded, want string }{
		{"", "v0.1.0", "0.1.0"}, {"0.2.0", "v0.1.0", "0.2.0"}, {"", "(devel)", "dev"}, {"", "", "dev"},
	} {
		if got := chooseVersion(tc.set, tc.recorded); got != tc.want {
			t.Errorf("chooseVersion(%q, %q) = %q, want %q", tc.set, tc.recorded, got, tc.want)
		}
	}
}

// endless is a file that never ends, and cancels ctx once it is being read.
type endless struct {
	cancel context.CancelFunc
	closed *bool
}

func (e endless) Open(context.Context, string) (io.ReadCloser, error) { return e, nil }
func (e endless) Read(p []byte) (int, error)                          { e.cancel(); return len(p), nil }
func (e endless) Close() error                                        { *e.closed = true; return nil }

// Local files ignore the context, so Ctrl-C has to work between reads. And
// every download is closed.
func TestLocalFileCanBeInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var closed bool
	sum := repo.Checksum{Type: "sha256", Value: strings.Repeat("0", 64)}
	n, err := fileChecker{src: endless{cancel, &closed}}.download(ctx, repo.Package{Path: "x", Size: -1}, sum)
	if !errors.Is(err, context.Canceled) || n > 1<<20 || !closed {
		t.Errorf("read %d bytes, error %v, closed %v; want an early stop and a close", n, err, closed)
	}
}

// With -strict=false sizes don't matter, so an unknown one isn't worth a note.
func TestUnknownSizeNote(t *testing.T) {
	for strict, note := range map[string]bool{"-strict=true": true, "-strict=false": false} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(withFile(t, "updateinfo_zck", "the right"))))
		tr.Handle(filePath, testrepo.NoContentLength())
		code, out, _ := rpmguard(t.Context(), fast("-repo", tr.URL.String(), strict)...)
		if code != 0 || strings.Contains(out, "METADATA SIZE UNKNOWN") != note {
			t.Errorf("%s: exit %d, stdout %q; want 0, note: %v", strict, code, out, note)
		}
	}
}
