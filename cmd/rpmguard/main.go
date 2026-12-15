// Command rpmguard checks that the packages an RPM repository lists exist
// with the expected size, without downloading them. See README.md.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/itfightclub/rpmguard/internal/check"
	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/report"
	"github.com/itfightclub/rpmguard/internal/source"
)

// version is set at build time: go build -ldflags "-X main.version=0.1.0".
var version = "dev"

const (
	repomdHref = "repodata/repomd.xml"

	// Caps on what a server can make us download or unpack. The largest
	// public primaries are a few dozen MB compressed.
	maxRepomd      = 10 << 20 // bytes
	maxPrimary     = 1 << 30  // bytes, compressed
	maxOpenPrimary = 8 << 30  // bytes, decompressed

	// metadataTimeout bounds one whole metadata download. -timeout only
	// bounds waiting for its answer to start.
	metadataTimeout = 10 * time.Minute
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// After the first signal, restore the default handling: a second Ctrl-C
	// ends the program at once.
	context.AfterFunc(ctx, stop)
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// run is main without the process around it: it returns the exit code
// (ADR 0004). Cancelling ctx stops the run and reports what is known.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opt, err := parseFlags(args, stdout, stderr)
	switch {
	case errors.Is(err, errHelp):
		return 0
	case err != nil:
		return 2 // parseFlags has printed it
	}

	rep := &report.Report{Repo: source.Display(opt.repo), Limit: opt.limit}
	prog := newProgress(stderr, opt.quiet)
	err = checkRepo(ctx, opt, rep, prog)
	prog.clear()
	switch {
	case err != nil && ctx.Err() != nil:
		rep.Interrupted = true
	case err != nil:
		rep.Err = err
		fmt.Fprintln(stderr, "rpmguard:", report.Clean(err.Error()))
	}

	code := rep.ExitCode()
	switch {
	case opt.format == "json":
		err = rep.JSON(stdout)
	case code == 2 && rep.Checked() == 0:
		return code // nothing to report but the error
	default:
		err = rep.Text(stdout, opt.quiet)
	}
	if err != nil {
		fmt.Fprintln(stderr, "rpmguard: writing the report:", err)
		if code != 1 { // definite problems keep priority
			code = 2
		}
	}
	return code
}

// checkRepo reads and verifies the metadata, then checks the packages, and
// records everything in rep. An error means the run did not finish.
func checkRepo(ctx context.Context, opt options, rep *report.Report, prog *progress) error {
	userAgent := "rpmguard/" + version + " (+https://github.com/itfightclub/rpmguard)"
	transport := newTransport(opt)
	defer transport.CloseIdleConnections()

	src, err := source.New(opt.repo, source.Options{
		Client:    &http.Client{Transport: transport, Timeout: metadataTimeout},
		UserAgent: userAgent,
		MaxBytes:  maxPrimary,
	})
	if err != nil {
		return err
	}
	primary, err := loadMetadata(ctx, src, rep)
	if err != nil {
		return err
	}
	defer primary.Close()

	var checker check.Checker
	switch s := src.(type) {
	case *source.HTTPSource:
		h := &check.HTTPChecker{
			BaseURL:   s.Base,
			Client:    &http.Client{Transport: transport, Timeout: opt.timeout},
			UserAgent: userAgent,
			Rate:      opt.rate,
		}
		defer func() { rep.Hosts = h.Hosts() }()
		checker = h
	case source.DirSource:
		checker = &check.LocalChecker{Root: s.Root}
	default:
		return fmt.Errorf("no checker for %T (a bug in rpmguard)", src)
	}
	return checkPackages(ctx, opt, primary, checker, rep, prog)
}

// newTransport is Go's default transport (proxy settings from the
// environment, HTTP/2) with -timeout on every wait for the server and no
// more connections to a host than there are workers.
func newTransport(opt options) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: opt.timeout, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = opt.timeout
	t.ResponseHeaderTimeout = opt.timeout
	t.MaxConnsPerHost = opt.concurrency
	t.MaxIdleConnsPerHost = opt.concurrency
	return t
}

// loadMetadata reads repomd.xml and loads the primary metadata it names.
func loadMetadata(ctx context.Context, src source.Source, rep *report.Report) (*repo.PrimaryFile, error) {
	repomd, err := readRepomd(ctx, src)
	if err != nil {
		return nil, err
	}
	rep.Metadata = &report.Metadata{Revision: repomd.Revision, Checksum: report.ChecksumNotVerified}
	data, ok := repomd.Primary()
	if !ok {
		return nil, fmt.Errorf("%s lists no primary metadata", repomdHref)
	}
	rep.Metadata.ChecksumType = data.Checksum.Type

	rc, err := src.Open(ctx, data.Location.Href)
	if err != nil {
		return nil, fmt.Errorf("primary metadata: %w", err)
	}
	defer rc.Close()
	primary, err := repo.LoadPrimary(rc, data, "", maxPrimary, maxOpenPrimary)
	if err != nil {
		if errors.Is(err, repo.ErrChecksumMismatch) {
			rep.Metadata.Checksum = report.ChecksumMismatch
		}
		return nil, fmt.Errorf("primary metadata: %w", err)
	}
	rep.Metadata.Checksum = report.ChecksumOK
	rep.Metadata.Packages = primary.Count()
	return primary, nil
}

func readRepomd(ctx context.Context, src source.Source) (repo.Repomd, error) {
	rc, err := src.Open(ctx, repomdHref)
	if err != nil {
		return repo.Repomd{}, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxRepomd+1))
	if err != nil {
		return repo.Repomd{}, fmt.Errorf("%s: %w", repomdHref, err)
	}
	if len(b) > maxRepomd {
		return repo.Repomd{}, fmt.Errorf("%s is over the %d-byte limit", repomdHref, maxRepomd)
	}
	repomd, err := repo.ReadRepomd(bytes.NewReader(b))
	if err != nil {
		return repo.Repomd{}, fmt.Errorf("%s: %w", repomdHref, err)
	}
	return repomd, nil
}

var errLimit = errors.New("limit reached")

// checkPackages checks the first opt.limit packages of primary, or all.
func checkPackages(ctx context.Context, opt options, primary *repo.PrimaryFile, c check.Checker, rep *report.Report, prog *progress) error {
	total := primary.Count()
	if opt.limit > 0 {
		total = min(total, opt.limit)
	}
	produce := func(visit func(repo.Package) error) error {
		n := 0
		err := primary.Packages(func(p repo.Package) error {
			if n == total {
				return errLimit
			}
			n++
			return visit(p)
		})
		if errors.Is(err, errLimit) {
			return nil // a normal end: an error would cancel the checks in flight
		}
		return err
	}
	err := check.Run(ctx, produce, c, opt.concurrency, func(r check.Result) {
		if errors.Is(r.Err, context.Canceled) {
			return // cut off, so not checked
		}
		rep.Add(r)
		prog.update(rep.Checked(), total, rep.Problems())
	})
	switch {
	case rep.Checked() == total:
		return nil // also when Ctrl-C came just after the last one
	case err != nil:
		return err
	}
	// Never report success for packages that were silently skipped.
	return fmt.Errorf("only %d of %d packages were checked (a bug in rpmguard)", rep.Checked(), total)
}
