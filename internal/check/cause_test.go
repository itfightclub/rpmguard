package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/itfightclub/rpmguard/internal/testrepo"
)

// The JSON strings are an interface (schema_version 1): spelled out here, so
// renaming one is a visible decision.
func TestStatusJSON(t *testing.T) {
	for s, want := range map[Status]string{
		OK: `"ok"`, SizeUnknown: `"size_unknown"`, SizeMismatch: `"size_mismatch"`, ChecksumMismatch: `"checksum_mismatch"`,
		Missing: `"missing"`, Error: `"error"`,
		Unchecked: `"error"`, // a checker bug: never shown as anything better
	} {
		got, err := json.Marshal(s)
		if err != nil || string(got) != want {
			t.Errorf("Marshal(%d) = %s, %v; want %s", int(s), got, err, want)
		}
	}
	if _, err := json.Marshal(Status(99)); err == nil {
		t.Error("Marshal(99): error = nil, want an error")
	}
}

// Cause is the same text for every package that failed the same way, so
// reports can group them: no package path, URL or local port in it.
func TestCauseHTTP(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL, err := url.Parse(closed.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()

	causes := func(setup func(*testrepo.Repo, *HTTPChecker)) []string {
		tr := testrepo.New(t)
		c, _ := politeChecker(t, tr)
		setup(tr, c)
		var got []string
		for _, p := range []string{"one.rpm", "two.rpm"} {
			r := check(t, c, pkg(p, 1))
			if r.Status != Error {
				t.Fatalf("Status = %v, want %v", r.Status, Error)
			}
			got = append(got, Cause(r.Err))
		}
		return got
	}
	both := func(h http.HandlerFunc) func(*testrepo.Repo, *HTTPChecker) {
		return func(tr *testrepo.Repo, _ *HTTPChecker) { tr.Handle("one.rpm", h); tr.Handle("two.rpm", h) }
	}
	for name, tc := range map[string]struct {
		setup func(*testrepo.Repo, *HTTPChecker)
		want  string
	}{
		"403":     {both(testrepo.Status(http.StatusForbidden)), "403 Forbidden"},
		"503":     {both(testrepo.Status(http.StatusServiceUnavailable)), "503 Service Unavailable"},
		"unnamed": {both(testrepo.Status(599)), "599"},
		"ftp":     {both(testrepo.Redirect("ftp://ftp.example.com/x")), "bad redirect"},
		"timeout": {func(tr *testrepo.Repo, c *HTTPChecker) {
			both(testrepo.Slow(5*time.Second, 1))(tr, c)
			c.Client.Timeout = 20 * time.Millisecond
		}, "timed out"},
		"refused": {func(_ *testrepo.Repo, c *HTTPChecker) { c.BaseURL = closedURL }, "connection refused"},
	} {
		got := causes(tc.setup)
		if got[0] != got[1] || !strings.Contains(got[0], tc.want) {
			t.Errorf("%s: causes = %q, want the same text twice, containing %q", name, got, tc.want)
		}
	}
}

func TestCauseHostStopped(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle("bad.rpm", testrepo.Status(http.StatusInternalServerError))
	c, _ := politeChecker(t, tr)
	for range 10 {
		check(t, c, pkg("bad.rpm", 1))
	}
	r := check(t, c, pkg("other.rpm", 1))
	if want := "host " + tr.URL.Host + " stopped responding"; Cause(r.Err) != want {
		t.Errorf("Cause = %q, want %q", Cause(r.Err), want)
	}
}

func TestCauseLocal(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"a.rpm", "b.rpm"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := &LocalChecker{Root: root}
	a, b := Cause(check(t, c, pkg("a.rpm", 1)).Err), Cause(check(t, c, pkg("b.rpm", 1)).Err)
	if a != b || a != "not a regular file" {
		t.Errorf("causes = %q, %q; want both %q", a, b, "not a regular file")
	}
	if got := Cause(check(t, c, pkg("../x.rpm", 1)).Err); got != "unsafe path in the metadata" {
		t.Errorf("unsafe path: Cause = %q", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := Cause(c.Check(ctx, pkg("a.rpm", 1)).Err); got != "interrupted" {
		t.Errorf("canceled: Cause = %q, want interrupted", got)
	}
	if got := Cause(nil); got != "unknown" {
		t.Errorf("nil: Cause = %q, want unknown", got)
	}
	if got := Cause(errors.New("odd")); got != "odd" {
		t.Errorf("other: Cause = %q, want the error text", got)
	}
}

// Results say where the answer came from, and the checker which hosts it
// contacted, including a redirector that only passed the request on.
func TestResultURLAndHosts(t *testing.T) {
	a, b := testrepo.New(t), testrepo.New(t)
	a.AddFile("direct.rpm", 1)
	a.Handle("gone.rpm", testrepo.Redirect(b.URL.String()+"gone.rpm")) // 404 on b
	c := newHTTPChecker(t, a.URL)

	r := check(t, c, pkg("direct.rpm", 1))
	if want := a.URL.String() + "direct.rpm"; r.URL != want || r.Redirected {
		t.Errorf("direct: URL = %q, Redirected = %v; want %q, false", r.URL, r.Redirected, want)
	}
	if got, want := c.Hosts(), []string{a.URL.Host}; !reflect.DeepEqual(got, want) {
		t.Errorf("Hosts() = %v, want %v", got, want)
	}
	r = check(t, c, pkg("gone.rpm", 1))
	if want := b.URL.String() + "gone.rpm"; r.Status != Missing || r.URL != want || !r.Redirected {
		t.Errorf("redirected: Status = %v, URL = %q, Redirected = %v; want %v, %q, true", r.Status, r.URL, r.Redirected, Missing, want)
	}
	if got := c.Hosts(); len(got) != 2 || got[0] > got[1] {
		t.Errorf("Hosts() = %v, want both hosts, sorted", got)
	}
	// The password in a redirect target must not end up in a report.
	a.Handle("secret.rpm", testrepo.Redirect("http://user:hunter2@"+b.URL.Host+"/x.rpm"))
	b.Handle("/x.rpm", testrepo.Status(http.StatusForbidden))
	r = check(t, c, pkg("secret.rpm", 1))
	if strings.Contains(r.URL+r.Err.Error(), "hunter2") {
		t.Errorf("password leaked: URL = %q, Err = %v", r.URL, r.Err)
	}
}

func TestCauseGroupsLowLevelErrors(t *testing.T) {
	dns := func(port string) error {
		return &url.Error{Op: "Head", URL: "http://m.example.com/" + port, Err: &net.OpError{Op: "dial", Net: "tcp",
			Err: &net.DNSError{Err: "read udp 127.0.0.1:" + port + ": connection refused", Name: "m.example.com"}}}
	}
	if a, b := Cause(dns("40001")), Cause(dns("40002")); a != b || a != "cannot resolve host m.example.com" {
		t.Errorf("DNS: causes = %q, %q; want the same, without the port", a, b)
	}
	io := func(path string) error { return &fs.PathError{Op: "statat", Path: path, Err: syscall.EIO} }
	if a, b := Cause(io("a.rpm")), Cause(io("b.rpm")); a != b || a != syscall.EIO.Error() {
		t.Errorf("I/O: causes = %q, %q; want both %q", a, b, syscall.EIO.Error())
	}
}

// signal.NotifyContext sets its own cancel cause; the result must still say
// "canceled", or an interrupted check would be reported as a failed one.
func TestInterruptedWithCause(t *testing.T) {
	tr := testrepo.New(t)
	c := newHTTPChecker(t, tr.URL)
	ctx, cancel := context.WithCancelCause(context.Background())
	tr.Handle("slow.rpm", func(_ http.ResponseWriter, req *http.Request) {
		cancel(errors.New("interrupt signal received"))
		<-req.Context().Done()
	})
	r := c.Check(ctx, pkg("slow.rpm", 1))
	if !errors.Is(r.Err, context.Canceled) || Cause(r.Err) != "interrupted" {
		t.Errorf("Err = %v (cause %q), want context.Canceled, interrupted", r.Err, Cause(r.Err))
	}
}

func TestBadBaseHidesPassword(t *testing.T) {
	tr := testrepo.New(t)
	for name, c := range map[string]Checker{"http": newHTTPChecker(t, tr.URL), "local": &LocalChecker{Root: t.TempDir()}} {
		for _, base := range []string{
			"http://user:hunter2@example.com/", "http:u:hunter2@example.com/", "ftp://hunter2@example.com/?k=hunter2",
		} {
			p := pkg("a.rpm", 1)
			p.Base = base
			r := check(t, c, p)
			if r.Status != Error || strings.Contains(r.Err.Error()+Cause(r.Err), "hunter2") {
				t.Errorf("%s: Status = %v, Err = %v; want %v without the password", name, r.Status, r.Err, Error)
			}
		}
	}
}

// A redirect can lead to a signed URL or one with a token as user name.
// Neither may reach a report, whatever the outcome (M5 review).
func TestRedirectSecretsHidden(t *testing.T) {
	tr := testrepo.New(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for name, location := range map[string]string{
		"missing":      "/gone?X-Amz-Signature=hunter2",
		"user name":    strings.Replace(tr.URL.String(), "http://", "http://hunter2@", 1) + "gone",
		"refused":      closed.URL + "/x?sig=hunter2#hunter2",
		"other scheme": "ftp://hunter2@example.com/x?sig=hunter2",
		"unparsable":   "http://exa mple.com/?sig=hunter2",
		"error":        "/forbidden?sig=hunter2",
	} {
		tr.Handle("/forbidden", testrepo.Status(http.StatusForbidden))
		tr.Handle("a.rpm", testrepo.StatusHeader(http.StatusFound, "Location", location))
		r := check(t, newHTTPChecker(t, tr.URL), pkg("a.rpm", 1))
		if shown := r.URL + " " + fmt.Sprint(r.Err) + " " + Cause(r.Err); strings.Contains(shown, "hunter2") {
			t.Errorf("%s: secret shown: %s", name, shown)
		}
	}
}
