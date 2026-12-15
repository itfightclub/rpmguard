package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/itfightclub/rpmguard/internal/check"
	"github.com/itfightclub/rpmguard/internal/golden"
	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/source"
)

const base = "https://mirror.example.com/almalinux/9/BaseOS/x86_64/os/"

func newReport(packages int) *Report {
	return &Report{
		Repo:     base,
		Metadata: &Metadata{Revision: "1765360000", Checksum: ChecksumOK, ChecksumType: "sha256", Loaded: true, Packages: packages},
	}
}

func result(name string, s check.Status) check.Result {
	r := check.Result{
		Package: repo.Package{
			Name: name, Version: "1.0", Release: "1.el9", Arch: "noarch",
			Path: "Packages/" + name + "-1.0-1.el9.noarch.rpm", Size: 1000,
		},
		Status: s, Size: -1,
	}
	r.URL = base + r.Package.Path
	switch s {
	case check.OK:
		r.Size = 1000
	case check.SizeMismatch:
		r.Size = 7
	case check.Error:
		r.Err = errors.New("403 Forbidden")
	}
	return r
}

// file is the result for a metadata file.
func file(typ string, s check.Status) check.Result {
	r := result(typ, s)
	r.Package = repo.Package{Name: typ, Path: "repodata/" + typ + ".xml.gz", Size: 1000}
	r.URL = base + r.Package.Path
	return r
}

func addOK(r *Report, n int) {
	for i := range n {
		r.Add(result(fmt.Sprintf("ok%d", i), check.OK))
	}
}

// mixed has every status, added in an order that is not the sorted one.
func mixed() *Report {
	r := newReport(1661)
	for _, n := range []string{"c", "a", "d", "b"} {
		r.Add(result(n, check.Error))
	}
	r.Add(result("unsafe", check.Error))
	r.packages.problems[len(r.packages.problems)-1].Err = fmt.Errorf("%w: href %q", source.ErrUnsafePath, "x")
	addOK(r, 1650)

	zlib := result("zlib", check.Missing)
	zlib.URL, zlib.Redirected = "https://mirror2.example.com/9/zlib.rpm", true
	elsewhere := result("elsewhere", check.Missing)
	elsewhere.Package.Base = "https://other.example.com/"
	elsewhere.URL = "https://other.example.com/" + elsewhere.Package.Path
	r.Add(zlib)
	r.Add(elsewhere)
	r.Add(result("bash", check.Missing))
	r.Add(result("curl", check.SizeMismatch))
	r.Add(result("nolength", check.SizeUnknown))
	nosize := result("nosize", check.SizeUnknown)
	nosize.Package.Size, nosize.Size = -1, 55
	r.Add(nosize)
	r.Hosts = []string{"mirror.example.com:443", "mirror2.example.com:443", "other.example.com:443"}
	return r
}

func text(t *testing.T, r *Report, quiet bool) string {
	t.Helper()
	var b bytes.Buffer
	if err := r.Text(&b, quiet); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestGolden(t *testing.T) {
	ok := newReport(3)
	addOK(ok, 3)
	limited := newReport(1661)
	limited.Limit = 25
	addOK(limited, 25)
	files := newReport(1)
	addOK(files, 1)
	for name, s := range map[string]check.Status{
		"other": check.OK, "filelists": check.Missing, "group": check.SizeMismatch, "updateinfo": check.Error, "modules": check.SizeUnknown, "prestodelta": check.ChecksumMismatch,
	} {
		files.AddFile(file(name, s))
	}
	interrupted := newReport(26838)
	interrupted.Interrupted = true
	addOK(interrupted, 1199)
	interrupted.Add(result("bash", check.Missing))
	mismatch := newReport(0)
	mismatch.Metadata.Checksum, mismatch.Metadata.Loaded = ChecksumMismatch, false
	mismatch.AddFile(file("other", check.OK))
	mismatch.Err = fmt.Errorf("primary.xml.gz: %w", repo.ErrChecksumMismatch)

	for name, r := range map[string]*Report{
		"mixed": mixed(), "ok": ok, "limited": limited, "interrupted": interrupted, "mismatch": mismatch, "files": files,
	} {
		t.Run(name, func(t *testing.T) {
			golden.Assert(t, name+".txt", []byte(text(t, r, false)))
			var b bytes.Buffer
			if err := r.JSON(&b); err != nil {
				t.Fatal(err)
			}
			golden.Assert(t, name+".json", b.Bytes())
		})
	}
}

// Workers finish in any order; the report must not depend on it.
func TestOrderIndependent(t *testing.T) {
	a, b := newReport(9), newReport(9)
	var rs []check.Result
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		rs = append(rs, result(n, check.Missing), result(n+"x", check.Error))
	}
	for i := range rs {
		a.Add(rs[i])
		b.Add(rs[len(rs)-1-i])
	}
	if text(t, a, false) != text(t, b, false) || text(t, a, false) == "" {
		t.Errorf("text depends on the order of results:\n%s\n%s", text(t, a, false), text(t, b, false))
	}
}

func TestQuiet(t *testing.T) {
	r := mixed()
	full := strings.TrimSpace(text(t, r, false))
	last := full[strings.LastIndex(full, "\n")+1:]
	if got := text(t, r, true); got != last+"\n" {
		t.Errorf("quiet = %q, want the last line %q", got, last)
	}
}

func TestExitCode(t *testing.T) {
	boom := errors.New("connection refused")
	type statuses []check.Status
	for name, tc := range map[string]struct {
		packages, files statuses
		interrupted     bool
		err             error
		want            int
	}{
		"ok":                        {packages: statuses{check.OK}, files: statuses{check.OK}, want: 0},
		"empty repository":          {want: 0},
		"size unknown is a note":    {packages: statuses{check.SizeUnknown}, files: statuses{check.SizeUnknown}, want: 0},
		"file missing":              {packages: statuses{check.OK}, files: statuses{check.Missing}, want: 3},
		"file wrong size":           {files: statuses{check.SizeMismatch}, want: 3},
		"file wrong checksum":       {files: statuses{check.ChecksumMismatch}, want: 3},
		"primary checksum":          {err: fmt.Errorf("x: %w", repo.ErrChecksumMismatch), want: 3},
		"primary size":              {err: fmt.Errorf("x: %w", repo.ErrSizeMismatch), want: 3},
		"primary malformed":         {err: fmt.Errorf("x: %w", repo.ErrMalformed), want: 3},
		"primary missing":           {err: fmt.Errorf("x: %w", source.ErrNotFound), want: 3},
		"file error":                {packages: statuses{check.OK}, files: statuses{check.Error}, want: 4},
		"package error":             {packages: statuses{check.OK, check.Error}, want: 4},
		"unchecked is an error":     {packages: statuses{check.Unchecked}, want: 4},
		"primary unreachable":       {err: boom, want: 4},
		"primary not supported":     {err: repo.ErrUnsupported, want: 4},
		"interrupted":               {packages: statuses{check.OK}, interrupted: true, want: 4},
		"package missing":           {packages: statuses{check.OK, check.Missing}, want: 5},
		"package wrong size":        {packages: statuses{check.SizeMismatch}, want: 5},
		"bad file beats incomplete": {packages: statuses{check.Error}, files: statuses{check.Missing}, interrupted: true, want: 3},
		"bad package beats all":     {packages: statuses{check.Error, check.Missing}, files: statuses{check.Missing}, interrupted: true, err: boom, want: 5},
	} {
		r := newReport(5)
		for _, s := range tc.packages {
			r.Add(result("a", s))
		}
		for _, s := range tc.files {
			r.AddFile(file("a", s))
		}
		r.Interrupted, r.Err = tc.interrupted, tc.err
		if got := r.ExitCode(); got != tc.want {
			t.Errorf("%s: ExitCode() = %d, want %d", name, got, tc.want)
		}
	}
	// Without repomd.xml there is nothing to judge, whatever the reason.
	for _, err := range []error{boom, source.ErrNotFound} {
		if got := (&Report{Err: err}).ExitCode(); got != 2 {
			t.Errorf("no repomd.xml (%v): ExitCode() = %d, want 2", err, got)
		}
	}
	if got := (&Report{Interrupted: true}).ExitCode(); got != 4 {
		t.Errorf("interrupted before repomd.xml: ExitCode() = %d, want 4", got)
	}
}

// The run can fail before anything is known. The JSON must still be valid and
// "problems" a list, so scripts need no special case.
func TestJSONCouldNotStart(t *testing.T) {
	r := &Report{Repo: base, Err: errors.New("GET x: unexpected status 503")}
	var b bytes.Buffer
	if err := r.JSON(&b); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["error"] != r.Err.Error() || got["complete"] != false || got["exit_code"] != 2.0 {
		t.Errorf("error, complete, exit_code = %v, %v, %v", got["error"], got["complete"], got["exit_code"])
	}
	if p, ok := got["problems"].([]any); !ok || len(p) != 0 {
		t.Errorf("problems = %v, want []", got["problems"])
	}
}

// Names and errors come from the repository, so they must not be able to
// move the cursor, recolour the terminal or fake a line of the report.
func TestTextControlCharacters(t *testing.T) {
	r := newReport(1)
	evil := "\x7f\x1b[2J\r\nChecked 1 package: 1 ok\u009b31m\u202e\U000e0001"
	for _, s := range []check.Status{check.Missing, check.SizeMismatch, check.Error, check.SizeUnknown} {
		res := result(evil, s)
		res.Redirected, res.URL = true, evil
		if s == check.Error {
			res.Err = errors.New(evil)
		}
		r.Add(res)
	}
	r.Metadata.Revision, r.Metadata.ChecksumType, r.Repo = evil, evil, evil
	r.Hosts = []string{evil, evil}
	var doc bytes.Buffer
	if err := r.JSON(&doc); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(doc.String(), "\x7f\x1b\r\u009b\u202e") {
		t.Errorf("control characters reached the JSON: %q", doc.String())
	}
	var back struct{ Repo string }
	if err := json.Unmarshal(doc.Bytes(), &back); err != nil || back.Repo != evil {
		t.Errorf("JSON repo = %q, %v; want the original text back", back.Repo, err)
	}

	got := text(t, r, false)
	if strings.ContainsAny(got, "\x1b\r\u009b\u202e") || strings.Contains(got, "\nChecked 1 package: 1 ok") {
		t.Errorf("control characters reached the output: %q", got)
	}
	if !strings.Contains(got, `\x1b[2J`) {
		t.Errorf("escaped form not shown: %q", got)
	}
}

func TestWriteErrors(t *testing.T) {
	if err := mixed().Text(failWriter{}, false); err == nil {
		t.Error("Text: error = nil, want the write error")
	}
	if err := mixed().JSON(failWriter{}); err == nil {
		t.Error("JSON: error = nil, want the write error")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }
