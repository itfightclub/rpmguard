package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

// heads counts the package requests.
func heads(tr *testrepo.Repo) (n int) {
	for _, r := range tr.Requests() {
		if r.Method == http.MethodHead && strings.Contains(r.Path, "/Packages/") {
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
	}{{"healthy", healthy, 0}, {"broken", broken, 5}} {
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
	if code, out, _ := rpmguard(t.Context(), "-repo", dir, "-quiet"); code != 5 || out != "Checked 2 packages: 1 ok, 1 missing\n" {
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
		{"-repo", u, "-concurrency", "9000000000000000000", "-allow-high-concurrency"},
		{"-repo", u, "-rate", "0"},
		{"-repo", u, "-rate", "-1"},
		{"-repo", u, "-rate", "inf"},
		{"-repo", u, "-rate", "nan"},
		{"-repo", u, "-rate", "0.001"},
		{"-repo", u, "-rate", "fast"},
		{"-repo", u, "-timeout", "0"},
		{"-repo", u, "-timeout", "-1s"},
		{"-repo", u, "-limit", "-1"},
		{"-repo", u, "-retries", "-1"},
		{"-repo", u, "-retries", "11"},
		{"-repo", u, "-max-redirects", "-1"},
		{"-repo", u, "-max-redirects", "21"},
	} {
		for _, extra := range [][]string{nil, {"-format", "json"}} {
			if extra != nil && len(args) > 2 && args[2] == "-format" {
				continue
			}
			code, out, errOut := rpmguard(t.Context(), append(extra, args...)...)
			if code != 1 || out != "" || errOut == "" {
				t.Errorf("%q: exit %d, stdout %q, stderr %q; want 1 and only stderr", args, code, out, errOut)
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
	for _, f := range []string{"-repo", "-format", "-concurrency", "-allow-high-concurrency", "-rate", "-timeout", "-limit", "-quiet",
		"-max-redirects", "-retries", "-require-checksum", "-strict", "default 30s"} {
		if !strings.Contains(out, f) {
			t.Errorf("help doesn't mention %s", f)
		}
	}
}

// Every way the metadata can be unusable: the exit code, a message on
// stderr, a JSON document with the error, and not one package request.
func TestMetadataProblems(t *testing.T) {
	files := testrepo.Metadata(t, pkg("bash", 1))
	repomd := string(files[testrepo.RepomdPath])
	with := func(old, new string) http.HandlerFunc {
		if !strings.Contains(repomd, old) {
			t.Fatalf("repomd.xml has no %q", old)
		}
		return testrepo.Content([]byte(strings.Replace(repomd, old, new, 1)))
	}
	primary := func(xml string) map[string]http.HandlerFunc {
		return describe(t, []byte(xml))
	}
	for name, tc := range map[string]struct {
		faults   map[string]http.HandlerFunc
		code     int
		checksum string // "" if repomd.xml is unusable: no "metadata" at all
	}{
		"repomd 503":       {one(testrepo.RepomdPath, testrepo.Status(http.StatusServiceUnavailable)), 2, ""},
		"repomd 404":       {one(testrepo.RepomdPath, testrepo.Status(http.StatusNotFound)), 2, ""},
		"repomd is HTML":   {one(testrepo.RepomdPath, testrepo.Content([]byte("<html><body>hi</body></html>"))), 2, ""},
		"no primary":       {one(testrepo.RepomdPath, with(`type="primary"`, `type="x"`)), 2, ""},
		"bad checksum":     {one(testrepo.RepomdPath, with(`"sha256"`, `"crc32"`)), 2, ""},
		"no location":      {one(testrepo.RepomdPath, with(` href="`+testrepo.OtherPath+`"`, "")), 2, ""},
		"negative size":    {one(testrepo.RepomdPath, with(`<size>`, `<size>-`)), 2, ""},
		"primary 404":      {one(testrepo.PrimaryPath, testrepo.Status(http.StatusNotFound)), 3, "not_verified"},
		"primary short":    {one(testrepo.PrimaryPath, testrepo.Content([]byte("x"))), 3, "not_verified"},
		"wrong open-size":  {one(testrepo.RepomdPath, with(`<open-size>`, `<open-size>1`)), 3, "ok"},
		"primary is HTML":  {primary("<html></html>"), 3, "ok"},
		"count is wrong":   {primary(`<metadata xmlns="http://linux.duke.edu/metadata/common" packages="1661"></metadata>`), 3, "ok"},
		"primary 503":      {one(testrepo.PrimaryPath, testrepo.Status(http.StatusServiceUnavailable)), 4, "not_verified"},
		"primary 403":      {one(testrepo.PrimaryPath, testrepo.Status(http.StatusForbidden)), 4, "not_verified"},
		"primary bad base": {one(testrepo.RepomdPath, with(`<location `, `<location xml:base="ftp://example.com/" `)), 4, "not_verified"},
	} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("bash", 1))
		for path, h := range tc.faults {
			tr.Handle(path, h)
		}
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
		checksum := ""
		if doc.Metadata != nil {
			checksum = doc.Metadata.Checksum
		}
		if checksum != tc.checksum {
			t.Errorf("%s: checksum = %q, want %q", name, checksum, tc.checksum)
		}
		if n := heads(tr); n != 0 {
			t.Errorf("%s: %d package requests, want none", name, n)
		}
	}
}

func one(path string, h http.HandlerFunc) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{path: h}
}

// describe serves xml as the primary, with a repomd.xml that matches it.
func describe(t *testing.T, xml []byte) map[string]http.HandlerFunc {
	t.Helper()
	repomd := fmt.Sprintf(`<repomd><data type="primary"><checksum type="sha256">%x</checksum><location href="repodata/p.xml"/><size>%d</size></data></repomd>`,
		sha256.Sum256(xml), len(xml))
	return map[string]http.HandlerFunc{
		testrepo.RepomdPath: testrepo.Content([]byte(repomd)),
		"repodata/p.xml":    testrepo.Content(xml),
	}
}

// Every file repomd.xml lists is checked, and the packages still are, too.
func TestOtherMetadataFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		h    http.HandlerFunc
		code int
		want string
	}{
		"missing":    {testrepo.Status(http.StatusNotFound), 3, "METADATA MISSING (1)\n  " + testrepo.OtherPath},
		"wrong size": {testrepo.File(4), 3, "METADATA WRONG SIZE (1)\n  " + testrepo.OtherPath + ": expected 9 bytes, found 4"},
		"error":      {testrepo.Status(http.StatusForbidden), 4, "METADATA COULD NOT CHECK (1)\n  403 Forbidden (1 file)"},
	} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1), pkg("b", 1))
		tr.Handle(testrepo.OtherPath, tc.h)
		code, out, _ := rpmguard(t.Context(), fast("-repo", tr.URL.String(), "-limit", "1")...)
		if code != tc.code || !strings.Contains(out, tc.want) || heads(tr) != 1 {
			t.Errorf("%s: exit %d, %d package requests, stdout %q; want %d, 1, %q", name, code, heads(tr), out, tc.code, tc.want)
		}
	}

	// An entry that points to the primary but contradicts it, one without a
	// <size>, and one stored elsewhere.
	elsewhere := testrepo.New(t)
	elsewhere.AddFile(testrepo.OtherPath, 9)
	for name, tc := range map[string]struct {
		old, new string
		code     int
		want     string
	}{
		"same as primary": {testrepo.OtherPath, testrepo.PrimaryPath, 3, "METADATA WRONG SIZE (1)"},
		"second primary":  {`type="filelists"`, `type="primary" x=""`, 3, "METADATA MISSING (1)"},
		"no size":         {"<size>9</size>", "", 0, "the metadata gives no size (1 file)"},
		"xml:base":        {`<location href="` + testrepo.OtherPath, `<location xml:base="` + elsewhere.URL.String() + `" href="` + testrepo.OtherPath, 0, "1 ok"},
	} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		repomd := string(testrepo.Metadata(t, pkg("a", 1))[testrepo.RepomdPath])
		if !strings.Contains(repomd, tc.old) {
			t.Fatalf("%s: repomd.xml has no %q", name, tc.old)
		}
		tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(strings.Replace(repomd, tc.old, tc.new, 1))))
		if name == "xml:base" || name == "second primary" {
			tr.Handle(testrepo.OtherPath, testrepo.Status(http.StatusNotFound))
		}
		code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String())...)
		if code != tc.code || !strings.Contains(out, tc.want) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want %d, %q", name, code, out, errOut, tc.code, tc.want)
		}
	}

	// Also when the primary is gone, so one run shows everything.
	dir := testrepo.WriteDir(t, pkg("a", 1))
	for _, p := range []string{testrepo.PrimaryPath, testrepo.OtherPath} {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errOut := rpmguard(t.Context(), "-repo", dir)
	if code != 3 || !strings.Contains(out, "METADATA MISSING (1)") || !strings.Contains(errOut, "primary.xml.gz: not found") {
		t.Errorf("both gone: exit %d, stdout %q, stderr %q; want 3 and both named", code, out, errOut)
	}
}

func TestSettle(t *testing.T) {
	broken := fmt.Errorf("x: %w", repo.ErrSizeMismatch)
	other := errors.New("connection reset")
	for _, tc := range []struct {
		err             error
		signal          bool
		wantErr         error
		wantInterrupted bool
	}{
		{nil, false, nil, false},
		{nil, true, nil, false}, // it came after the end
		{other, false, other, false},
		{other, true, nil, true},
		{broken, false, broken, false},
		{broken, true, broken, true}, // a definite problem outlives Ctrl-C
	} {
		var rep report.Report
		settle(&rep, tc.err, tc.signal)
		if !errors.Is(rep.Err, tc.wantErr) || rep.Interrupted != tc.wantInterrupted {
			t.Errorf("settle(%v, %v): Err = %v, Interrupted = %v; want %v, %v",
				tc.err, tc.signal, rep.Err, rep.Interrupted, tc.wantErr, tc.wantInterrupted)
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
	if code != 3 || !strings.Contains(out, "checksum MISMATCH") || !strings.Contains(errOut, "checksum mismatch") || heads(tr) != 0 {
		t.Errorf("exit %d, stdout %q, stderr %q, %d package requests; want 3, the mismatch and none", code, out, errOut, heads(tr))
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
		code, out, errOut := rpmguard(t.Context(), "-repo", "http://u:hunter2@127.0.0.1:1/?t=hunter2", "-format", format)
		if code != 2 || strings.Contains(out+errOut, "hunter2") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want 2 without the password", format, code, out, errOut)
		}
	}
	const u = "http://u:hunter2@127.0.0.1:1/"
	for _, args := range [][]string{
		{u}, {"-limit", u}, {"-timeout", u}, {"-rate", u}, {"-quiet=" + u}, {"-repo:" + u}, {"--repo:" + u}, {"-repo", "x", "-format", u},
	} {
		if code, out, errOut := rpmguard(t.Context(), args...); code != 1 || strings.Contains(out+errOut, "hunter2") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q; want 1 without the password", args, code, out, errOut)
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
		"healthy so far":    {testrepo.File(1), 4, "INTERRUPTED: checked 1 of 3 packages: 1 ok"},
		"already a problem": {testrepo.Status(http.StatusNotFound), 5, "INTERRUPTED: checked 1 of 3 packages: 1 missing"},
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
	if code != 4 || !strings.Contains(out, `"complete": false`) {
		t.Errorf("before the metadata: exit %d, stdout %q; want 4, incomplete", code, out)
	}
}

// -timeout bounds waiting for an answer or for more data, not a whole
// download: a big primary over a slow link takes longer.
func TestTimeout(t *testing.T) {
	tr := testrepo.New(t)
	tr.Publish(t, pkg("a", 1), pkg("slow", 1))
	primary := testrepo.Metadata(t, pkg("a", 1), pkg("slow", 1))[testrepo.PrimaryPath]
	tr.Handle(testrepo.PrimaryPath, func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
		for i := range primary { // about 600 ms in all, but never silent for long
			_, _ = w.Write(primary[i : i+1])
			w.(http.Flusher).Flush()
			if i < 12 {
				time.Sleep(50 * time.Millisecond)
			}
		}
	})
	tr.Handle(pkg("slow", 1).Path, testrepo.Slow(10*time.Second, 1))
	code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String(), "-timeout", "300ms")...)
	if code != 4 || !strings.Contains(out, "timed out (1 package)") || !strings.Contains(out, "1 ok, 1 could not be checked") {
		t.Errorf("exit %d, stdout %q, stderr %q; want 4 with one timeout", code, out, errOut)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// A report nobody got is not a success, but doesn't hide a broken repository.
func TestStdoutFails(t *testing.T) {
	dir := testrepo.WriteDir(t, pkg("a", 1))
	for _, want := range []int{4, 5} {
		for _, format := range []string{"text", "json"} {
			var errOut bytes.Buffer
			code := run(t.Context(), []string{"-repo", dir, "-format", format}, failWriter{}, &errOut)
			if code != want || !strings.Contains(errOut.String(), "disk full") {
				t.Errorf("%s: exit %d, stderr %q; want %d, disk full", format, code, errOut.String(), want)
			}
		}
		_ = os.Remove(filepath.Join(dir, filepath.FromSlash(pkg("a", 1).Path))) // broken in the second round
	}
}

// Errors name things the server chose; they must not control the terminal.
func TestStderrIsClean(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte("<repomd><data type=\"\u009b31m\"><size>-1</size></data><data type=\"primary\"><checksum type=\"sha1\">"+strings.Repeat("0", 40)+"</checksum></data></repomd>")))
	_, _, errOut := rpmguard(t.Context(), "-repo", tr.URL.String())
	if strings.Contains(errOut, "\u009b") || !strings.Contains(errOut, `\u009b31m`) {
		t.Errorf("stderr = %q, want the control character escaped", errOut)
	}
}

// Ctrl-C right after the last result: nothing was cut off.
func TestInterruptedAfterTheLast(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	produce := func(visit func(repo.Package) error) error { return visit(pkg("a", 1)) }
	err := runChecks(ctx, options{concurrency: 1}, "packages", 1, produce, okChecker{}, func(check.Result) { cancel() })
	if err != nil {
		t.Errorf("error = %v, want nil", err)
	}
}

type okChecker struct{}

func (okChecker) Check(_ context.Context, p repo.Package) check.Result {
	return check.Result{Package: p, Status: check.OK, Size: p.Size}
}

// If a checker ever says "canceled" when nobody cancelled, packages would
// drop out of the report. That must be an error, not a smaller success.
func TestLostResultsAreAnError(t *testing.T) {
	produce := func(visit func(repo.Package) error) error { return visit(pkg("a", 1)) }
	err := runChecks(t.Context(), options{concurrency: 1}, "packages", 1, produce, cancelledChecker{}, func(check.Result) {})
	if err == nil || !strings.Contains(err.Error(), "only 0 of 1 packages") {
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

// plainSource ignores its context, like a local file that is being read.
type plainSource struct{ content []byte }

func (s plainSource) Open(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(s.content)), nil
}

func TestCopyingPrimaryCanBeInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	files := testrepo.Metadata(t, pkg("a", 1))
	repomd, err := repo.ReadRepomd(bytes.NewReader(files[testrepo.RepomdPath]))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := repomd.Primary()
	m := &report.Metadata{}
	_, err = loadPrimary(ctx, plainSource{files[testrepo.PrimaryPath]}, data, true, m)
	if !errors.Is(err, context.Canceled) || m.Checksum == report.ChecksumOK {
		t.Errorf("error = %v, checksum %q; want the copy itself cancelled", err, m.Checksum)
	}
}

// TestMain lets the test binary act as rpmguard, to test main itself.
func TestMain(m *testing.M) {
	if os.Getenv("RPMGUARD_TEST_MAIN") == "1" {
		main()
	}
	os.Exit(m.Run())
}

// rpmguard | head -1 must not replace our exit code with a signal's.
func TestClosedPipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGPIPE on Windows")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	defer w.Close()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-repo", testrepo.WriteDir(t, pkg("a", 1)))
	cmd.Env = append(os.Environ(), "RPMGUARD_TEST_MAIN=1")
	cmd.Stdout = w
	if err := cmd.Run(); cmd.ProcessState.ExitCode() != 4 {
		t.Errorf("exit %d (%v), want 4", cmd.ProcessState.ExitCode(), err)
	}
}

// What dnf accepts by default is accepted here, and the flags that differ
// from it do what they say (ADR 0007).
func TestLikeDnf(t *testing.T) {
	const ns = `xmlns="http://linux.duke.edu/metadata/common"`
	wrongCount := describe(t, []byte(`<metadata `+ns+` packages="1661"></metadata>`))
	sum := func(t *testing.T) string { // the primary's checksum element
		s := string(testrepo.Metadata(t, pkg("a", 1))[testrepo.RepomdPath])
		return s[strings.Index(s, "<checksum") : strings.Index(s, "</checksum>")+len("</checksum>")]
	}(t)
	md5sum := fmt.Sprintf(`<checksum type="md5">%x</checksum>`, md5.Sum(testrepo.Metadata(t, pkg("a", 1))[testrepo.PrimaryPath]))
	with := func(old, new string) map[string]http.HandlerFunc {
		s := string(testrepo.Metadata(t, pkg("a", 1))[testrepo.RepomdPath])
		if !strings.Contains(s, old) {
			t.Fatalf("repomd.xml has no %q", old)
		}
		return one(testrepo.RepomdPath, testrepo.Content([]byte(strings.Replace(s, old, new, 1))))
	}
	noFilelists := one(testrepo.OtherPath, testrepo.Status(http.StatusNotFound))

	for _, tc := range []struct {
		name   string
		faults map[string]http.HandlerFunc
		args   []string
		code   int
		want   string // in stdout or stderr
	}{
		{"no checksum", with(sum, ""), nil, 0, "checksum not verified"},
		{"no checksum, required", with(sum, ""), []string{"-require-checksum"}, 2, "no checksum"},
		{"md5", with(sum, md5sum), nil, 0, "checksum OK (md5)"},
		{"md5, required", with(sum, md5sum), []string{"-require-checksum"}, 2, "md5"},
		{"sha256, required", nil, []string{"-require-checksum"}, 0, "checksum OK (sha256)"},
		{"wrong count", wrongCount, nil, 3, "wrong package count"},
		{"wrong count, lenient", wrongCount, []string{"-strict=false"}, 0, "Checked 0 packages"},
		{"wrong size", with("<size>", "<size>1"), nil, 3, "size mismatch"},
		{"wrong size, lenient", with("<size>", "<size>1"), []string{"-strict=false"}, 0, "Checked 1 package: 1 ok"},
		{"wrong open-size, lenient", with("<open-size>", "<open-size>1"), []string{"-strict=false"}, 0, "Checked 1 package: 1 ok"},
		{"filelists outside repodata", with(testrepo.OtherPath, "other/filelists"), nil, 3, "METADATA MISSING (1)"}, // dnf may never look
		{"size not a number", with("<size>9<", "<size>big<"), nil, 2, "size"},
		{"no filelists size, lenient", with("<size>9</size>", ""), []string{"-strict=false"}, 0, "Checked 1 package: 1 ok"},
		{"size not a number, lenient", with("<size>9<", "<size>big<"), []string{"-strict=false"}, 0, "Checked 1 package: 1 ok"},
		{"filelists without location, lenient", with(` href="`+testrepo.OtherPath+`"`, ""), []string{"-strict=false"}, 0, "Checked 1 package: 1 ok"},
		{"primary outside repodata", with(`href="repodata/primary`, `href="meta/primary`), nil, 2, "repodata/"},
		{"primary outside repodata, lenient", with(`href="repodata/primary`, `href="repodata/x/primary`), []string{"-strict=false"}, 2, "repodata/"},
		{"no filelists", noFilelists, nil, 3, "METADATA MISSING (1)"},
		{"no filelists, lenient", noFilelists, []string{"-strict=false"}, 0, "Checked 1 package: 1 ok"},
	} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		for path, h := range tc.faults {
			tr.Handle(path, h)
		}
		code, out, errOut := rpmguard(t.Context(), fast(append([]string{"-repo", tr.URL.String()}, tc.args...)...)...)
		if code != tc.code || !strings.Contains(out+errOut, tc.want) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want %d, %q", tc.name, code, out, errOut, tc.code, tc.want)
		}
	}
}

// -strict=false checks exactly the files dnf downloads. One with another
// size can't match its checksum, which dnf would notice.
func TestLenientChecksDnfFiles(t *testing.T) {
	type entry struct {
		typ string
		h   http.HandlerFunc
	}
	ok, gone, short := testrepo.File(9), testrepo.Status(http.StatusNotFound), testrepo.File(4)
	sum := fmt.Sprintf(`<checksum type="sha256">%x</checksum>`, sha256.Sum256(make([]byte, 9)))
	for _, tc := range []struct {
		name    string
		entries []entry
		code    int
	}{
		{"all fine", []entry{{"updateinfo", ok}}, 0},
		{"updateinfo", []entry{{"updateinfo", gone}}, 3},
		{"modules", []entry{{"modules", gone}}, 3},
		{"prestodelta", []entry{{"prestodelta", gone}}, 3},
		{"group_gz", []entry{{"group_gz", gone}}, 3},
		{"group alone", []entry{{"group", gone}}, 3},
		{"group is replaced by group_gz", []entry{{"group", gone}, {"group_gz", ok}}, 0},
		{"zchunk", []entry{{"updateinfo", ok}, {"updateinfo_zck", gone}}, 3},
		{"zchunk group is not used", []entry{{"group_zck", gone}}, 0},
		{"zchunk without size", []entry{{"updateinfo_zck", testrepo.NoContentLength()}}, 0},
		{"zchunk primary", []entry{{"primary_zck", gone}}, 3},
		{"second primary", []entry{{"primary", gone}}, 3},
		{"not used by dnf", []entry{{"filelists", gone}, {"other", gone}, {"primary_db", gone}}, 0},
		{"other size", []entry{{"updateinfo", short}}, 3},
		{"other size, not downloaded", []entry{{"updateinfo_zck", short}}, 4},
		{"other size, no checksum", []entry{{"modules", short}}, 0},
	} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		s := string(testrepo.Metadata(t, pkg("a", 1))[testrepo.RepomdPath])
		extra := ""
		for i, e := range tc.entries {
			path := fmt.Sprintf("repodata/x%d", i)
			tr.Handle(path, e.h)
			extra += fmt.Sprintf(`<data type="%s">%s<location href="%s"/><size>9</size></data>`, e.typ, sum, path)
		}
		if strings.HasSuffix(tc.name, "no checksum") {
			extra = strings.Replace(extra, sum, "", 1)
		}
		tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(strings.Replace(s, "</repomd>", extra+"</repomd>", 1))))
		if code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String(), "-strict=false")...); code != tc.code {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want %d", tc.name, code, out, errOut, tc.code)
		}
	}
}

// dnf follows xml:base for the primary, too.
func TestPrimaryElsewhere(t *testing.T) {
	tr, other := testrepo.New(t), testrepo.New(t)
	tr.Publish(t, pkg("a", 1))
	files := testrepo.Metadata(t, pkg("a", 1))
	tr.Handle(testrepo.PrimaryPath, testrepo.Status(http.StatusNotFound))
	tr.Handle(testrepo.RepomdPath, testrepo.Content([]byte(strings.Replace(string(files[testrepo.RepomdPath]),
		"<location ", `<location xml:base="`+other.URL.String()+`" `, 1))))
	other.Handle(testrepo.PrimaryPath, testrepo.Content(files[testrepo.PrimaryPath]))
	if code, out, errOut := rpmguard(t.Context(), fast("-repo", tr.URL.String())...); code != 0 || !strings.Contains(out, "1 package: 1 ok") {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0", code, out, errOut)
	}
}

func TestMaxRedirects(t *testing.T) {
	for _, tc := range []struct {
		hops int
		args []string
		code int
	}{{6, nil, 0}, {7, nil, 2}, {1, []string{"-max-redirects", "0"}, 2}, {7, []string{"-max-redirects", "7"}, 0}} {
		tr := testrepo.New(t)
		tr.Publish(t, pkg("a", 1))
		files := testrepo.Metadata(t, pkg("a", 1))
		for i := range tc.hops { // repomd.xml -> hop1 -> ... -> the file
			tr.Handle(hop(i, testrepo.RepomdPath), testrepo.Redirect(tr.URL.String()+hop(i+1, "")))
		}
		tr.Handle(hop(tc.hops, testrepo.RepomdPath), testrepo.Content(files[testrepo.RepomdPath]))
		code, _, errOut := rpmguard(t.Context(), fast(append([]string{"-repo", tr.URL.String()}, tc.args...)...)...)
		if code != tc.code {
			t.Errorf("metadata, %d hops, %v: exit %d, stderr %q; want %d", tc.hops, tc.args, code, errOut, tc.code)
		}
	}
	// And for packages, with the retry flag alongside.
	tr := testrepo.New(t)
	tr.Publish(t, pkg("a", 1), pkg("b", 1))
	tr.Handle(pkg("a", 1).Path, testrepo.Redirect(tr.URL.String()+pkg("b", 1).Path))
	tr.Handle(pkg("b", 1).Path, testrepo.Status(http.StatusInternalServerError))
	code, out, _ := rpmguard(t.Context(), fast("-repo", tr.URL.String(), "-max-redirects", "0", "-retries", "0")...)
	if code != 4 || !strings.Contains(out, "bad redirect") || heads(tr) != 2 {
		t.Errorf("packages: exit %d, %d requests, stdout %q; want 4, 2, a refused redirect", code, heads(tr), out)
	}
}

func hop(i int, first string) string {
	if i == 0 {
		return first
	}
	return fmt.Sprintf("hop%d", i)
}
