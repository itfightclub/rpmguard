package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/itfightclub/rpmguard/internal/check"
	"github.com/itfightclub/rpmguard/internal/golden"
	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/report"
	"github.com/itfightclub/rpmguard/internal/testrepo"
)

func pkg(name string, size int64) repo.Package {
	return repo.Package{
		Name: name, Version: "1.0", Release: "1.el9", Arch: "noarch",
		Path: "Packages/" + name + "-1.0-1.el9.noarch.rpm", Size: size,
	}
}

func rpmguard(ctx context.Context, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(ctx, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// fast turns the rate limit off, so tests don't wait for it.
func fast(args ...string) []string { return append([]string{"-rate", "unlimited"}, args...) }

func heads(tr *testrepo.Repo) (n int) {
	for _, r := range tr.Requests() {
		if r.Method == http.MethodHead {
			n++
		}
	}
	return n
}

func TestGoldenHTTP(t *testing.T) {
	healthy, broken := testrepo.New(t), testrepo.New(t)
	pkgs := []repo.Package{pkg("bash", 100), pkg("curl", 200), pkg("glibc", 300), pkg("zlib", 400)}
	healthy.Publish(t, pkgs...)
	broken.Publish(t, pkgs...)
	broken.Handle(pkgs[0].Path, testrepo.Status(http.StatusNotFound))
	broken.Handle(pkgs[1].Path, testrepo.File(7))
	broken.Handle(pkgs[2].Path, testrepo.Status(http.StatusForbidden))
	broken.Handle(pkgs[3].Path, testrepo.Redirect(broken.URL.String()+"moved.rpm"))

	for _, tc := range []struct {
		name string
		tr   *testrepo.Repo
		code int
	}{{"healthy", healthy, 0}, {"broken", broken, 1}} {
		for _, format := range []string{"text", "json"} {
			code, out, errOut := rpmguard(t.Context(), fast("-repo", tc.tr.URL.String(), "-format", format)...)
			if code != tc.code || errOut != "" {
				t.Errorf("%s %s: exit %d, stderr %q; want %d and nothing", tc.name, format, code, errOut, tc.code)
			}
			out = strings.ReplaceAll(out, tc.tr.URL.Host, "mirror.example.com")
			golden.Assert(t, tc.name+"."+format, []byte(out))
		}
	}
}

func TestLocal(t *testing.T) {
	dir := testrepo.WriteDir(t, pkg("bash", 100), pkg("curl", 200))
	for _, arg := range []string{dir, "file://" + filepath.ToSlash(dir)} {
		if code, out, errOut := rpmguard(t.Context(), "-repo", arg); code != 0 || !strings.Contains(out, "Checked 2 packages: 2 ok") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", arg, code, out, errOut)
		}
	}
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(pkg("bash", 0).Path))); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := rpmguard(t.Context(), "-repo", dir, "-quiet"); code != 1 || out != "Checked 2 packages: 1 ok, 1 missing\n" {
		t.Errorf("one removed: exit %d, stdout %q", code, out)
	}
}

// A mistyped command prints only to stderr, in both formats, and sends nothing.
func TestUsageErrors(t *testing.T) {
	tr := testrepo.New(t)
	tr.Publish(t, pkg("bash", 1))
	u := tr.URL.String()
	for _, args := range [][]string{
		{},
		{"-repo", ""},
		{"-repo", u, "-format", "yaml"},
		{"-repo", u, "extra"},
		{"-repo", u, "-nope"},
		{"-repo", u, "-concurrency", "0"},
		{"-repo", u, "-concurrency", "33"},
		{"-repo", u, "-rate", "0"},
		{"-repo", u, "-rate", "-1"},
		{"-repo", u, "-rate", "inf"},
		{"-repo", u, "-rate", "nan"},
		{"-repo", u, "-rate", "0.001"},
		{"-repo", u, "-rate", "fast"},
		{"-repo", u, "-timeout", "0"},
		{"-repo", u, "-timeout", "-1s"},
		{"-repo", u, "-limit", "-1"},
	} {
		for _, extra := range [][]string{nil, {"-format", "json"}} {
			if extra != nil && len(args) > 2 && args[2] == "-format" {
				continue
			}
			code, out, errOut := rpmguard(t.Context(), append(extra, args...)...)
			if code != 2 || out != "" || errOut == "" {
				t.Errorf("%q: exit %d, stdout %q, stderr %q; want 2 and only stderr", args, code, out, errOut)
			}
		}
	}
	if n := len(tr.Requests()); n != 0 {
		t.Errorf("server saw %d requests, want none", n)
	}
	if code, _, errOut := rpmguard(t.Context(), fast("-repo", u, "-concurrency", "33", "-allow-high-concurrency")...); code != 0 {
		t.Errorf("-allow-high-concurrency: exit %d, stderr %q", code, errOut)
	}
}

func TestHelp(t *testing.T) {
	code, out, errOut := rpmguard(t.Context(), "-h")
	if code != 0 || errOut != "" {
		t.Errorf("exit %d, stderr %q; want 0 and nothing", code, errOut)
	}
	for _, f := range []string{"-repo", "-format", "-concurrency", "-allow-high-concurrency", "-rate", "-timeout", "-limit", "-quiet"} {
		if !strings.Contains(out, f) {
			t.Errorf("help doesn't mention %s", f)
		}
	}
}

// Every way the metadata can be unusable: the exit code, a message on
// stderr, a JSON document with the error, and not one package request.
func TestMetadataProblems(t *testing.T) {
	for name, tc := range map[string]struct {
		path     string
		h        http.HandlerFunc
		code     int
		checksum string
	}{
		"repomd 503":     {testrepo.RepomdPath, testrepo.Status(http.StatusServiceUnavailable), 2, ""},
		"repomd 404":     {testrepo.RepomdPath, testrepo.Status(http.StatusNotFound), 2, ""},
		"repomd is HTML": {testrepo.RepomdPath, testrepo.Content([]byte("<html><body>hi</body></html>")), 2, ""},
		"no primary":     {testrepo.RepomdPath, testrepo.Content([]byte("<repomd><revision>1</revision></repomd>")), 2, "not_verified"},
		"primary 404":    {testrepo.PrimaryPath, testrepo.Status(http.StatusNotFound), 2, "not_verified"},
		"primary short":  {testrepo.PrimaryPath, testrepo.Content([]byte("x")), 1, "not_verified"},
	} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("bash", 1))
		tr.Handle(tc.path, tc.h)
		code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String(), "-format", "json")...)
		var doc struct {
			Error    string
			Complete bool
			ExitCode int `json:"exit_code"`
			Metadata *struct{ Checksum string }
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Errorf("%s: stdout is not JSON: %v", name, err)
		}
		if code != tc.code || doc.ExitCode != tc.code || doc.Error == "" || doc.Complete || !strings.Contains(errOut, "rpmguard: ") {
			t.Errorf("%s: exit %d, doc %+v, stderr %q; want exit %d", name, code, doc, errOut, tc.code)
		}
		if doc.Metadata != nil && doc.Metadata.Checksum != tc.checksum {
			t.Errorf("%s: checksum = %q, want %q", name, doc.Metadata.Checksum, tc.checksum)
		}
		if n := heads(tr); n != 0 {
			t.Errorf("%s: %d package requests, want none", name, n)
		}
	}
}

func TestChecksumMismatch(t *testing.T) {
	tr := testrepo.New(t)
	tr.Publish(t, pkg("bash", 1))
	bad := testrepo.Metadata(t, pkg("bash", 1))[testrepo.PrimaryPath]
	bad[len(bad)/2] ^= 1 // same size, one bit off
	tr.Handle(testrepo.PrimaryPath, testrepo.Content(bad))
	code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String())...)
	if code != 1 || !strings.Contains(out, "checksum MISMATCH") || !strings.Contains(errOut, "checksum mismatch") || heads(tr) != 0 {
		t.Errorf("exit %d, stdout %q, stderr %q, %d package requests; want 1, the mismatch and none", code, out, errOut, heads(tr))
	}
}

func TestCouldNotStartText(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	code, out, errOut := rpmguard(t.Context(), "-repo", missing)
	if code != 2 || out != "" || !strings.Contains(errOut, "nope") {
		t.Errorf("exit %d, stdout %q, stderr %q; want 2 and only stderr", code, out, errOut)
	}
}

func TestRepoSecretsNotPrinted(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		code, out, errOut := rpmguard(t.Context(), "-repo", "https://u:hunter2@example.com/?t=hunter2", "-format", format)
		if code != 2 || strings.Contains(out+errOut, "hunter2") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want 2 without the password", format, code, out, errOut)
		}
	}
}

func TestLimit(t *testing.T) {
	tr := testrepo.New(t)
	tr.Publish(t, pkg("a", 1), pkg("b", 1), pkg("c", 1), pkg("d", 1))
	for limit, want := range map[string]string{
		"2": "Checked the first 2 packages only (-limit): 2 ok\n",
		"4": "Checked 4 packages: 4 ok\n",
		"9": "Checked 4 packages: 4 ok\n",
	} {
		before := heads(tr)
		code, out, _ := rpmguard(t.Context(), fast("-repo", tr.URL.String(), "-limit", limit, "-quiet")...)
		if code != 0 || out != want {
			t.Errorf("-limit %s: exit %d, %q; want 0, %q", limit, code, out, want)
		}
		if n := heads(tr) - before; n != min(int(limit[0]-'0'), 4) {
			t.Errorf("-limit %s: %d package requests", limit, n)
		}
	}
}

// With no flags at all the tool must be gentle (ADR 0003): at most 3 requests
// at once, 10 per second after a burst of 3, and it says who it is.
func TestDefaultsAreGentle(t *testing.T) {
	tr := testrepo.New(t)
	var pkgs []repo.Package
	for _, n := range strings.Split("abcdefghij", "") {
		pkgs = append(pkgs, pkg(n, 1))
	}
	tr.Publish(t, pkgs...)
	var mu sync.Mutex
	now, most := 0, 0
	for _, p := range pkgs {
		tr.Handle(p.Path, func(w http.ResponseWriter, req *http.Request) {
			mu.Lock()
			now++
			most = max(most, now)
			mu.Unlock()
			time.Sleep(400 * time.Millisecond) // long enough to fill more workers than 3
			mu.Lock()
			now--
			mu.Unlock()
			testrepo.File(1)(w, req)
		})
	}
	if code, out, errOut := rpmguard(t.Context(), "-repo", tr.URL.String()); code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	if most != 3 {
		t.Errorf("at most %d requests at once, want 3", most)
	}
	for _, r := range tr.Requests() {
		if !strings.HasPrefix(r.UserAgent, "rpmguard/") || !strings.Contains(r.UserAgent, "https://github.com/itfightclub/rpmguard") {
			t.Errorf("%s %s: User-Agent = %q", r.Method, r.Path, r.UserAgent)
		}
	}

	quick := testrepo.New(t)
	quick.Publish(t, pkgs...)
	start := time.Now()
	rpmguard(t.Context(), "-repo", quick.URL.String())
	if d := time.Since(start); d < 600*time.Millisecond { // 7 waits of 100 ms
		t.Errorf("10 packages took %v, want about 700ms: the default rate limit is not applied", d)
	}
}

// Ctrl-C prints what is known. A check cut off by it is not a result.
func TestInterrupted(t *testing.T) {
	for name, tc := range map[string]struct {
		first http.HandlerFunc
		code  int
		want  string
	}{
		"healthy so far":    {testrepo.File(1), 3, "INTERRUPTED: checked 1 of 3 packages: 1 ok"},
		"already a problem": {testrepo.Status(http.StatusNotFound), 1, "INTERRUPTED: checked 1 of 3 packages: 1 missing"},
	} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1), pkg("b", 1), pkg("c", 1))
		tr.Handle(pkg("a", 1).Path, tc.first)
		ctx, cancel := context.WithCancelCause(t.Context())
		tr.Handle(pkg("b", 1).Path, func(_ http.ResponseWriter, req *http.Request) {
			cancel(errors.New("interrupt signal received"))
			<-req.Context().Done()
		})
		code, out, errOut := rpmguard(ctx, fast("-repo", tr.URL.String(), "-concurrency", "1")...)
		if code != tc.code || !strings.Contains(out, tc.want+"\n") || errOut != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want %d, %q", name, code, out, errOut, tc.code, tc.want)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	tr := testrepo.New(t)
	tr.Publish(t, pkg("a", 1))
	code, out, _ := rpmguard(ctx, "-repo", tr.URL.String(), "-format", "json")
	if code != 3 || !strings.Contains(out, `"complete": false`) {
		t.Errorf("before the metadata: exit %d, stdout %q; want 3, incomplete", code, out)
	}
}

// -timeout bounds waiting for an answer, not downloading the metadata: a big
// primary over a slow link takes longer than any one answer should.
func TestTimeout(t *testing.T) {
	tr := testrepo.New(t)
	tr.Publish(t, pkg("a", 1), pkg("slow", 1))
	primary := testrepo.Metadata(t, pkg("a", 1), pkg("slow", 1))[testrepo.PrimaryPath]
	tr.Handle(testrepo.PrimaryPath, func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
		time.Sleep(600 * time.Millisecond)
		_, _ = w.Write(primary)
	})
	tr.Handle(pkg("slow", 1).Path, testrepo.Slow(10*time.Second, 1))
	code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String(), "-timeout", "300ms")...)
	if code != 3 || !strings.Contains(out, "timed out (1 package)") || !strings.Contains(out, "1 ok, 1 could not be checked") {
		t.Errorf("exit %d, stdout %q, stderr %q; want 3 with one timeout", code, out, errOut)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// A report nobody got is not a success.
func TestStdoutFails(t *testing.T) {
	dir := testrepo.WriteDir(t, pkg("a", 1))
	for _, format := range []string{"text", "json"} {
		var errOut bytes.Buffer
		if code := run(t.Context(), []string{"-repo", dir, "-format", format}, failWriter{}, &errOut); code != 2 || !strings.Contains(errOut.String(), "disk full") {
			t.Errorf("%s: exit %d, stderr %q; want 2, disk full", format, code, errOut.String())
		}
	}
}

// If a checker ever says "canceled" when nobody cancelled, packages would
// drop out of the report. That must be an error, not a smaller success.
func TestLostResultsAreAnError(t *testing.T) {
	files := testrepo.Metadata(t, pkg("a", 1), pkg("b", 1))
	repomd, err := repo.ReadRepomd(bytes.NewReader(files[testrepo.RepomdPath]))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := repomd.Primary()
	primary, err := repo.LoadPrimary(bytes.NewReader(files[testrepo.PrimaryPath]), data, t.TempDir(), maxPrimary, maxOpenPrimary)
	if err != nil {
		t.Fatal(err)
	}
	defer primary.Close()
	err = checkPackages(t.Context(), options{concurrency: 1}, primary, cancelledChecker{}, &report.Report{}, newProgress(nil, true))
	if err == nil || !strings.Contains(err.Error(), "only 0 of 2") {
		t.Errorf("error = %v, want one saying packages were not checked", err)
	}
}

type cancelledChecker struct{}

func (cancelledChecker) Check(_ context.Context, p repo.Package) check.Result {
	return check.Result{Package: p, Status: check.Error, Err: context.Canceled}
}

func TestRepomdLimit(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle(testrepo.RepomdPath, testrepo.Content(bytes.Repeat([]byte(" "), maxRepomd+1)))
	code, _, errOut := rpmguard(t.Context(), "-repo", tr.URL.String())
	if code != 2 || !strings.Contains(errOut, "over the 10485760-byte limit") {
		t.Errorf("exit %d, stderr %q; want 2 and the limit", code, errOut)
	}
}
