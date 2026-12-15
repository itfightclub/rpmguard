package check

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/itfightclub/rpmguard/internal/source"
	"github.com/itfightclub/rpmguard/internal/testrepo"
)

const testUA = "rpmguard/test (+https://github.com/itfightclub/rpmguard)"

func newHTTPChecker(t *testing.T, base *url.URL) *HTTPChecker {
	t.Helper()
	// Unlimited, so these tests check classification only; limit_test.go
	// covers the rate limit with a fake clock.
	// No backoff either, so a retried 5xx doesn't really wait (backoff_test.go
	// covers retries with a fake clock).
	return &HTTPChecker{
		BaseURL: base, Client: &http.Client{Timeout: 2 * time.Second}, UserAgent: testUA,
		Rate: math.Inf(1), jitter: func() float64 { return 0 },
	}
}

func TestHTTPOK(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile(bashPath, 1_747_423)
	r := check(t, newHTTPChecker(t, tr.URL), pkg(bashPath, 1_747_423))
	if r.Status != OK || r.Size != 1_747_423 {
		t.Errorf("Status = %v, Size = %d (Err %v); want %v, 1747423", r.Status, r.Size, r.Err, OK)
	}
	reqs := tr.Requests()
	if len(reqs) != 1 {
		t.Fatalf("server saw %d requests, want 1", len(reqs))
	}
	got := reqs[0]
	if got.Method != http.MethodHead {
		t.Errorf("Method = %q, want HEAD", got.Method)
	}
	if want := "/repo/" + bashPath; got.Path != want {
		t.Errorf("Path = %q, want %q", got.Path, want)
	}
	if got.UserAgent != testUA {
		t.Errorf("User-Agent = %q, want %q", got.UserAgent, testUA)
	}
	if got.AcceptEncoding != "identity" {
		t.Errorf("Accept-Encoding = %q, want identity", got.AcceptEncoding)
	}
}

func TestHTTPSizeMismatch(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile(bashPath, 99)
	r := check(t, newHTTPChecker(t, tr.URL), pkg(bashPath, 100))
	if r.Status != SizeMismatch || r.Size != 99 {
		t.Errorf("Status = %v, Size = %d; want %v, 99", r.Status, r.Size, SizeMismatch)
	}
}

// addGzip is a transport that asks for gzip whenever the request doesn't
// say, as some middleware and proxies do. (Go's own transport never does for
// HEAD, so without this the test below could not fail.)
type addGzip struct{ next http.RoundTripper }

func (a addGzip) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Accept-Encoding") == "" {
		req = req.Clone(req.Context())
		req.Header.Set("Accept-Encoding", "gzip")
	}
	return a.next.RoundTrip(req)
}

// A server that compresses on the fly reports the compressed length when
// the client accepts gzip. rpmguard must ask for identity, or every package
// would look like a size mismatch.
func TestHTTPNoCompressedLength(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle(bashPath, testrepo.Encoded(1000, 400))
	c := newHTTPChecker(t, tr.URL)
	c.Client.Transport = addGzip{http.DefaultTransport}
	r := check(t, c, pkg(bashPath, 1000))
	if r.Status != OK || r.Size != 1000 {
		t.Errorf("Status = %v, Size = %d; want %v, 1000", r.Status, r.Size, OK)
	}
}

func TestHTTPSizeUnknown(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle(bashPath, testrepo.NoContentLength())
	r := check(t, newHTTPChecker(t, tr.URL), pkg(bashPath, 100))
	if r.Status != SizeUnknown || r.Size != -1 {
		t.Errorf("no Content-Length: Status = %v, Size = %d; want %v, -1", r.Status, r.Size, SizeUnknown)
	}
	// The other way round: the server reports a size, the metadata has none.
	tr.AddFile("Packages/x.rpm", 100)
	r = check(t, newHTTPChecker(t, tr.URL), pkg("Packages/x.rpm", -1))
	if r.Status != SizeUnknown || r.Size != 100 {
		t.Errorf("no <size>: Status = %v, Size = %d; want %v, 100", r.Status, r.Size, SizeUnknown)
	}
}

func TestHTTPMissing(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusGone} {
		tr := testrepo.New(t)
		tr.Handle(bashPath, testrepo.Status(code))
		r := check(t, newHTTPChecker(t, tr.URL), pkg(bashPath, 100))
		if r.Status != Missing {
			t.Errorf("%d: Status = %v, want %v (Err %v)", code, r.Status, Missing, r.Err)
		}
	}
}

// Anything but 200, 404 and 410 is "could not check", and says which status.
func TestHTTPErrorStatus(t *testing.T) {
	for _, code := range []int{
		http.StatusUnauthorized, http.StatusForbidden, http.StatusMethodNotAllowed,
		http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusNotImplemented,
		http.StatusServiceUnavailable, http.StatusNoContent, http.StatusPartialContent,
		http.StatusMultipleChoices, // a 3xx without Location isn't followed
	} {
		tr := testrepo.New(t)
		tr.Handle(bashPath, testrepo.Status(code))
		r := check(t, newHTTPChecker(t, tr.URL), pkg(bashPath, 100))
		if r.Status != Error || r.Err == nil || !strings.Contains(r.Err.Error(), fmt.Sprint(code)) {
			t.Errorf("%d: Status = %v, Err = %v; want %v naming the status", code, r.Status, r.Err, Error)
		}
	}
}

func TestHTTPRedirect(t *testing.T) {
	tr := testrepo.New(t)
	other := testrepo.New(t) // a second server: another host:port, like a mirror
	other.AddFile(bashPath, 100)
	tr.Handle(bashPath, testrepo.Redirect(other.URL.String()+bashPath))
	r := check(t, newHTTPChecker(t, tr.URL), pkg(bashPath, 100))
	if r.Status != OK {
		t.Errorf("redirect to another host: Status = %v, want %v (Err %v)", r.Status, OK, r.Err)
	}
	if n := len(other.Requests()); n != 1 || other.Requests()[0].Method != http.MethodHead ||
		other.Requests()[0].UserAgent != testUA || other.Requests()[0].AcceptEncoding != "identity" {
		t.Errorf("redirect target saw %+v, want one HEAD with our User-Agent and Accept-Encoding", other.Requests())
	}
}

// As many redirects as dnf (6); one more is Error, never Missing.
func TestHTTPRedirectLimit(t *testing.T) {
	for _, tc := range []struct {
		setting, hops int
		want          Status
	}{{0, 6, OK}, {0, 7, Error}, {2, 2, OK}, {2, 3, Error}, {-1, 0, OK}, {-1, 1, Error}} {
		hops, want := tc.hops, tc.want
		tr := testrepo.New(t)
		for i := range hops {
			tr.Handle(fmt.Sprintf("hop%d", i), testrepo.Redirect(fmt.Sprintf("hop%d", i+1)))
		}
		tr.AddFile(fmt.Sprintf("hop%d", hops), 100)
		c := newHTTPChecker(t, tr.URL)
		c.MaxRedirects = tc.setting
		r := check(t, c, pkg("hop0", 100))
		if r.Status != want {
			t.Errorf("MaxRedirects %d, %d hops: Status = %v, want %v (Err %v)", tc.setting, hops, r.Status, want, r.Err)
		}
	}
}

func TestHTTPTimeout(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle(bashPath, testrepo.Slow(5*time.Second, 100))
	c := newHTTPChecker(t, tr.URL)
	c.Client.Timeout = 50 * time.Millisecond
	r := check(t, c, pkg(bashPath, 100))
	if r.Status != Error {
		t.Errorf("Status = %v, want %v (Err %v)", r.Status, Error, r.Err)
	}
}

func TestHTTPCanceled(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile(bashPath, 100)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := newHTTPChecker(t, tr.URL).Check(ctx, pkg(bashPath, 100))
	if r.Status != Error || !errors.Is(r.Err, context.Canceled) {
		t.Errorf("Status = %v, Err = %v; want %v wrapping context.Canceled", r.Status, r.Err, Error)
	}
}

func TestHTTPUnsafeHref(t *testing.T) {
	tr := testrepo.New(t)
	c := newHTTPChecker(t, tr.URL)
	for _, href := range []string{"../x.rpm", "/etc/passwd", "//evil.example.com/x.rpm", "https://evil.example.com/x.rpm", "a%2e.rpm", ""} {
		r := check(t, c, pkg(href, 100))
		if r.Status != Error || !errors.Is(r.Err, source.ErrUnsafePath) {
			t.Errorf("href %q: Status = %v, Err = %v; want %v wrapping ErrUnsafePath", href, r.Status, r.Err, Error)
		}
	}
	if n := len(tr.Requests()); n != 0 {
		t.Errorf("server saw %d requests, want 0", n)
	}
}

// xml:base replaces the repository root for that package (plan D4), with or
// without a trailing slash.
func TestHTTPXMLBase(t *testing.T) {
	tr := testrepo.New(t)
	mirror := testrepo.New(t)
	mirror.AddFile(bashPath, 100)
	for _, base := range []string{mirror.URL.String(), strings.TrimSuffix(mirror.URL.String(), "/")} {
		p := pkg(bashPath, 100)
		p.Base = base
		r := check(t, newHTTPChecker(t, tr.URL), p)
		if r.Status != OK {
			t.Errorf("xml:base %q: Status = %v, want %v (Err %v)", base, r.Status, OK, r.Err)
		}
	}
	if n := len(tr.Requests()); n != 0 {
		t.Errorf("repository root saw %d requests, want 0: xml:base should have replaced it", n)
	}
}

func TestHTTPBadXMLBase(t *testing.T) {
	tr := testrepo.New(t)
	for _, base := range []string{
		"ftp://ftp.example.com/pub/",
		"mirror/relative/",
		"https:///no-host/",
		"https://user:pass@mirror.example.com/",
		"://broken",
	} {
		p := pkg(bashPath, 100)
		p.Base = base
		r := check(t, newHTTPChecker(t, tr.URL), p)
		if r.Status != Error || r.Err == nil || !strings.Contains(r.Err.Error(), "xml:base") {
			t.Errorf("xml:base %q: Status = %v, Err = %v; want %v naming xml:base", base, r.Status, r.Err, Error)
		}
	}
	if n := len(tr.Requests()); n != 0 {
		t.Errorf("server saw %d requests, want 0", n)
	}
}

func TestHTTPMisconfigured(t *testing.T) {
	tr := testrepo.New(t)
	for name, c := range map[string]*HTTPChecker{
		"no client": {BaseURL: tr.URL},
		"no base":   {Client: http.DefaultClient},
	} {
		if r := check(t, c, pkg(bashPath, 100)); r.Status != Error {
			t.Errorf("%s: Status = %v, want %v", name, r.Status, Error)
		}
	}
}
