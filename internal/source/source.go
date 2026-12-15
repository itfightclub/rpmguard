// Package source opens repository metadata files (repodata/repomd.xml and the
// files it points to) from a local directory or over HTTP(S).
//
// It returns bytes exactly as stored or served: no decompression and no
// verification. That is internal/repo's job (ADR 0006).
package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var (
	// ErrNotFound means the file definitely does not exist: HTTP 404 or 410,
	// or fs.ErrNotExist. Every other failure means "could not open".
	ErrNotFound = errors.New("not found")

	// ErrUnsafePath means an href was refused because it could point outside
	// the repository. Nothing was opened or requested.
	ErrUnsafePath = errors.New("unsafe path")

	// ErrTooLarge means a response was bigger than Options.MaxBytes.
	ErrTooLarge = errors.New("response exceeds the size limit")
)

// Source opens a file of the repository by its href, a slash-separated
// path relative to the repository root, such as "repodata/repomd.xml".
// The caller must close the result.
type Source interface {
	Open(ctx context.Context, href string) (io.ReadCloser, error)
}

// Options configure the HTTP source. They are ignored for directories.
type Options struct {
	Client    *http.Client // required for http(s); set a Timeout
	UserAgent string       // e.g. "rpmguard/0.1.0 (+https://github.com/itfightclub/rpmguard)"
	MaxBytes  int64        // cap on any one response; must be > 0

	// IdleTimeout ends a download that sends no data for this long. 0 means never.
	IdleTimeout time.Duration
}

// New returns the Source for repo: an *HTTPSource for an http(s) URL, or a
// DirSource for a file:// URL or a plain directory path.
//
// URLs with credentials, a query or a fragment are refused, because the URL
// is printed in reports. Any other scheme is an error.
func New(repo string, opt Options) (Source, error) {
	if repo == "" {
		return nil, errors.New("no repository given")
	}
	u, ok := parseURL(repo)
	switch {
	case !ok:
		// The text is left out: it may hold a password.
		return nil, errors.New("the repository URL is not valid")
	case u != nil:
		return newURL(Display(repo), u, opt)
	}
	return dirSource(repo)
}

// parseURL returns repo as a URL, or nil if it is a plain directory path:
// anything without a scheme. A one-letter "scheme" is a Windows drive letter
// (C:\repo). Something with "://" that doesn't parse is a mistyped URL, not a
// directory: then ok is false.
func parseURL(repo string) (u *url.URL, ok bool) {
	u, err := url.Parse(repo)
	if err != nil {
		return nil, !strings.Contains(repo, "://")
	}
	if u.Scheme == "" || len(u.Scheme) == 1 && runtime.GOOS == "windows" {
		return nil, true
	}
	return u, true
}

// dirSource checks that root is an existing directory, so a mistyped -repo is
// reported up front, not later as a missing repomd.xml.
func dirSource(root string) (Source, error) {
	fi, err := os.Stat(root) //nolint:gosec // root is the user's own -repo argument, not metadata
	if err != nil {
		// Only the reason: the full error repeats root, which may be a
		// mistyped URL with a password in it.
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, fmt.Errorf("repository directory %s: %w", Display(root), err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("repository %s is not a directory", Display(root))
	}
	return DirSource{Root: root}, nil
}

// newURL uses repo only in messages.
func newURL(repo string, u *url.URL, opt Options) (Source, error) {
	switch u.Scheme {
	case "file":
		switch {
		case u.Opaque != "":
			return nil, fmt.Errorf("file URL %q: want file:///absolute/path", repo)
		case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
			return nil, fmt.Errorf("file URL %q: a query or fragment is not supported", repo)
		}
		if u.Host != "" && u.Host != "localhost" {
			return nil, fmt.Errorf("file URL %q: remote host %q is not supported", repo, u.Host)
		}
		p := u.Path
		if runtime.GOOS == "windows" {
			p = strings.TrimPrefix(p, "/") // file:///C:/repo -> C:/repo
		}
		return dirSource(filepath.FromSlash(p))
	case "http", "https":
		switch {
		case u.Host == "":
			return nil, fmt.Errorf("repository URL %q has no host", repo)
		case u.User != nil:
			return nil, fmt.Errorf("repository URL %q: credentials in the URL are not supported", repo)
		case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
			return nil, fmt.Errorf("repository URL %q: a query or fragment is not supported", repo)
		}
		return &HTTPSource{Base: u, Client: opt.Client, UserAgent: opt.UserAgent, MaxBytes: opt.MaxBytes, IdleTimeout: opt.IdleTimeout}, nil
	default:
		return nil, fmt.Errorf("repository %q: unsupported scheme %q (want http, https, file or a directory path)", repo, u.Scheme)
	}
}

// ParseHref checks that href is a plain relative path inside the repository
// and returns it parsed. It refuses absolute URLs, "//host" references,
// absolute paths, any ".." segment, any "%", backslashes, queries and
// fragments.
//
// Every href taken from metadata goes through it before it reaches the disk
// or the network: in the sources here and in the package checkers
// (internal/check), so they can't disagree about which paths are valid.
func ParseHref(href string) (*url.URL, error) {
	bad := func(why string) error { return fmt.Errorf("%w: href %q %s", ErrUnsafePath, href, why) }
	if href == "" {
		return nil, bad("is empty")
	}
	if strings.Contains(href, `\`) {
		return nil, bad("contains a backslash")
	}
	// No "%" at all. Metadata hrefs are plain paths (createrepo_c doesn't
	// percent-encode them; 55,000+ real AlmaLinux and EPEL hrefs contain
	// none), so decoding would check a different file than the one named:
	// "lit%41.rpm" would become "litA.rpm" and a present package could read
	// as missing. Refusing it also rules out encoded ".." and double
	// encoding. With no "%", url.Parse decodes nothing: Path == the href.
	if strings.Contains(href, "%") {
		return nil, bad(`contains "%" (percent-encoding is not supported in metadata paths)`)
	}
	u, err := url.Parse(href)
	if err != nil {
		return nil, bad("is not a valid URL path")
	}
	switch {
	case u.Scheme != "":
		return nil, bad(fmt.Sprintf("starts with %q, which reads as a URL scheme", u.Scheme+":"))
	case u.Host != "" || u.User != nil || u.Opaque != "":
		return nil, bad("points to another host")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return nil, bad("has a query or fragment")
	case strings.HasPrefix(u.Path, "/"):
		return nil, bad("is an absolute path")
	}
	// Any ".." segment, even one that stays inside the root: os.OpenInRoot
	// resolves "a/../x" per component while HTTP collapses it, so the two
	// sources would disagree on whether the file exists.
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." {
			return nil, bad(`contains a ".." segment`)
		}
	}
	// IsLocal also rejects, on Windows, drive letters and reserved names
	// such as NUL.
	if !filepath.IsLocal(filepath.FromSlash(u.Path)) {
		return nil, bad("is not a path inside the repository")
	}
	return u, nil
}

// ResolveHref checks href with ParseHref and resolves it against base, the
// repository root. A base without a trailing slash still means that
// directory, not its parent. base is not modified.
//
// Used for every metadata and package URL, so all HTTP requests resolve
// paths the same way.
func ResolveHref(base *url.URL, href string) (*url.URL, error) {
	u, err := ParseHref(href)
	if err != nil {
		return nil, err
	}
	b := *base // copy: don't change the caller's URL
	if !strings.HasSuffix(b.Path, "/") {
		b.Path += "/"
		if b.RawPath != "" {
			b.RawPath += "/"
		}
	}
	return b.ResolveReference(u), nil
}

// limitedBody returns ErrTooLarge once more than remaining bytes are read.
// It reads one byte past the limit, so data of exactly the limit is fine.
type limitedBody struct {
	rc        io.ReadCloser
	remaining int64
	what      string
}

func (l *limitedBody) Read(p []byte) (int, error) {
	if l.remaining < int64(len(p)) {
		p = p[:l.remaining+1] // remaining < len(p), so this can't overflow
	}
	n, err := l.rc.Read(p)
	l.remaining -= int64(n)
	if l.remaining < 0 {
		return n + int(l.remaining), fmt.Errorf("%s: %w", l.what, ErrTooLarge)
	}
	return n, err
}

func (l *limitedBody) Close() error { return l.rc.Close() }

// Display returns repo, as given to New, in a form that is safe to print:
// without credentials, query or fragment. Those are refused by New, but the
// refusal and the report still name the repository. A mistyped URL can end
// up read as a directory path, so anything that looks like one is covered
// too; a normal path is returned as it is.
func Display(repo string) string {
	const invalid = "(invalid URL)"
	u, ok := parseURL(repo)
	switch {
	case !ok:
		return invalid
	case u != nil && u.Opaque != "": // "user:password@host", a URL without its scheme
		return u.Scheme + ":" + invalid
	case u != nil && u.Host != "", u != nil && u.Scheme == "file":
		return DisplayURL(u)
	case httpLike.MatchString(repo): // "https//host", "https:/host"
		return invalid
	}
	if p, err := url.Parse(repo); err == nil && p.User != nil { // "//user@host/"
		return DisplayURL(p)
	}
	repo = userinfo.ReplaceAllString(repo, "(hidden)@")
	return query.ReplaceAllString(repo, "?(hidden)")
}

var (
	httpLike = regexp.MustCompile(`(?i)^https?(:|//)`)
	// userinfo is "user:password@" at the start of a path segment. The colon
	// is required: "repo@2026-12-01" is a normal directory name.
	userinfo = regexp.MustCompile(`[^/:]*:[^/]*@`)
	// query is "?key=value" to the end.
	query = regexp.MustCompile(`\?[^/=]*=.*`)
)

// DisplayURL returns u without credentials, query and fragment. Servers
// choose where redirects go, and signed URLs carry secrets in the query.
func DisplayURL(u *url.URL) string {
	shown := *u
	shown.User, shown.RawQuery, shown.ForceQuery, shown.Fragment, shown.RawFragment = nil, "", false, "", ""
	return shown.String()
}

// CleanError makes an error from http.Client safe to print: the URL it names
// goes through DisplayURL.
func CleanError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	clean := *ue
	if u, perr := url.Parse(ue.URL); perr == nil {
		clean.URL = DisplayURL(u)
	} else {
		clean.URL = "(invalid URL)"
	}
	// net/http quotes a Location header it can't parse, and has no error
	// type for it.
	if strings.HasPrefix(ue.Err.Error(), "failed to parse Location header") {
		clean.Err = errors.New("redirected to an invalid URL")
	}
	return &clean
}

// ParseBase reads an xml:base attribute: an absolute http or https URL that
// replaces the repository root for one file.
func ParseBase(base string) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("location has xml:base %q: want an absolute http or https URL without credentials", Display(base))
	}
	return u, nil
}
