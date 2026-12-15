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
		Metadata: &Metadata{Revision: "1765360000", Checksum: ChecksumOK, ChecksumType: "sha256", Packages: packages},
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
	r.problems[len(r.problems)-1].Err = fmt.Errorf("%w: href %q", source.ErrUnsafePath, "x")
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
	interrupted := newReport(26838)
	interrupted.Interrupted = true
	addOK(interrupted, 1199)
	interrupted.Add(result("bash", check.Missing))
	mismatch := newReport(0)
	mismatch.Metadata.Checksum = ChecksumMismatch
	mismatch.Err = fmt.Errorf("primary.xml.gz: %w", repo.ErrChecksumMismatch)

	for name, r := range map[string]*Report{
		"mixed": mixed(), "ok": ok, "limited": limited, "interrupted": interrupted, "mismatch": mismatch,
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
	boom := errors.New("repomd.xml unreachable")
	for name, tc := range map[string]struct {
		statuses    []check.Status
		interrupted bool
		err         error
		want        int
	}{
		"ok":                          {[]check.Status{check.OK}, false, nil, 0},
		"empty repository":            {nil, false, nil, 0},
		"size unknown is a note":      {[]check.Status{check.OK, check.SizeUnknown}, false, nil, 0},
		"missing":                     {[]check.Status{check.OK, check.Missing}, false, nil, 1},
		"size mismatch":               {[]check.Status{check.SizeMismatch}, false, nil, 1},
		"error":                       {[]check.Status{check.OK, check.Error}, false, nil, 3},
		"unchecked is an error":       {[]check.Status{check.OK, check.Unchecked}, false, nil, 3},
		"definite beats error":        {[]check.Status{check.Error, check.Missing}, false, nil, 1},
		"could not start":             {nil, false, boom, 2},
		"stopped with errors":         {[]check.Status{check.Error}, false, boom, 2},
		"definite beats stopped":      {[]check.Status{check.Missing}, false, boom, 1},
		"metadata checksum":           {nil, false, fmt.Errorf("x: %w", repo.ErrChecksumMismatch), 1},
		"metadata size":               {nil, false, fmt.Errorf("x: %w", repo.ErrSizeMismatch), 1},
		"interrupted":                 {[]check.Status{check.OK}, true, nil, 3},
		"interrupted after a problem": {[]check.Status{check.Missing}, true, nil, 1},
		"interrupted at the start":    {nil, true, nil, 3},
	} {
		r := newReport(5)
		for _, s := range tc.statuses {
			r.Add(result("a", s))
		}
		r.Interrupted, r.Err = tc.interrupted, tc.err
		if got := r.ExitCode(); got != tc.want {
			t.Errorf("%s: ExitCode() = %d, want %d", name, got, tc.want)
		}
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
	evil := "\x1b[2J\r\nChecked 1 package: 1 ok\u009b31m\u202e"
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
