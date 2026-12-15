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
	"path"
	"slices"
	"strings"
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
	// Without this, writing to a closed pipe (rpmguard | head -1) kills the
	// program with its own exit code. Now the write fails and run handles it.
	signal.Ignore(syscall.SIGPIPE)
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
		return report.ExitOK
	case err != nil:
		return report.ExitUsage // parseFlags has printed it
	}

	rep := &report.Report{Repo: source.Display(opt.repo), Limit: opt.limit}
	prog := newProgress(stderr, opt.quiet)
	err = checkRepo(ctx, opt, rep, prog)
	prog.clear()
	if settle(rep, err, ctx.Err() != nil); rep.Err != nil {
		fmt.Fprintln(stderr, "rpmguard:", report.Clean(rep.Err.Error()))
	}

	code := rep.ExitCode()
	switch {
	case opt.format == "json":
		err = rep.JSON(stdout)
	case code == report.ExitNoRepomd:
		return code // nothing to report but the error
	default:
		err = rep.Text(stdout, opt.quiet)
	}
	if err != nil {
		fmt.Fprintln(stderr, "rpmguard: writing the report:", err)
		if code == report.ExitOK {
			code = report.ExitIncomplete // a report nobody got is not a success
		}
	}
	return code
}

// settle records how the run ended. An interrupt explains any error, except
// metadata already found to be broken: that stays in the report.
func settle(rep *report.Report, err error, interrupted bool) {
	rep.Interrupted = err != nil && interrupted
	if !rep.Interrupted || report.BrokenMetadata(err) {
		rep.Err = err
	}
}

// checkRepo reads repomd.xml, checks the files it lists, then the packages,
// and records everything in rep. An error means the run did not finish.
func checkRepo(ctx context.Context, opt options, rep *report.Report, prog *progress) error {
	userAgent := "rpmguard/" + version + " (+https://github.com/itfightclub/rpmguard)"
	transport := newTransport(opt)
	defer transport.CloseIdleConnections()

	src, err := source.New(opt.repo, source.Options{
		Client: &http.Client{
			Transport: transport, Timeout: metadataTimeout,
			CheckRedirect: source.LimitRedirects(opt.maxRedirects),
		},
		UserAgent: userAgent,
		MaxBytes:  maxPrimary,
	})
	if err != nil {
		return err
	}
	repomd, err := readRepomd(ctx, src, opt)
	if err != nil {
		return err
	}
	data, _ := repomd.Primary() // readRepomd has checked that it's there
	rep.Metadata = &report.Metadata{
		Revision: repomd.Revision, Checksum: report.ChecksumNotVerified, ChecksumType: data.Checksum.Type,
	}

	var checker check.Checker
	switch s := src.(type) {
	case *source.HTTPSource:
		h := &check.HTTPChecker{
			BaseURL:   s.Base,
			Client:    &http.Client{Transport: transport, Timeout: opt.timeout},
			UserAgent: userAgent,
			Rate:      opt.rate,

			MaxRedirects: noneIfZero(opt.maxRedirects),
			Retries:      noneIfZero(opt.retries),
		}
		defer func() { rep.Hosts = h.Hosts() }()
		checker = h
	case source.DirSource:
		checker = &check.LocalChecker{Root: s.Root}
	default:
		return fmt.Errorf("no checker for %T (a bug in rpmguard)", src)
	}

	// The other files first: they are few, and worth reporting even if the
	// primary turns out to be unusable.
	if err := checkFiles(ctx, opt, repomd, checker, rep); err != nil {
		return err
	}
	primary, err := loadPrimary(ctx, src, data, opt.strict, rep.Metadata)
	if err != nil {
		return fmt.Errorf("primary metadata: %w", err)
	}
	defer primary.Close()
	return checkPackages(ctx, opt, primary, checker, rep, prog)
}

// noneIfZero translates a flag, where 0 means none, for HTTPChecker, where
// 0 means the default.
func noneIfZero(n int) int {
	if n == 0 {
		return -1
	}
	return n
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

// loadPrimary downloads, verifies and parses the primary metadata, and
// records in m how far it got.
func loadPrimary(ctx context.Context, src source.Source, data repo.Data, strict bool, m *report.Metadata) (*repo.PrimaryFile, error) {
	if data.Location.Base != "" {
		h, ok := src.(*source.HTTPSource)
		if !ok {
			return nil, errors.New("a primary stored elsewhere (xml:base) can't be checked in a local repository")
		}
		base, err := source.ParseBase(data.Location.Base)
		if err != nil {
			return nil, err
		}
		elsewhere := *h
		elsewhere.Base = base
		src = &elsewhere
	}
	rc, err := src.Open(ctx, data.Location.Href)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	spool, err := repo.Spool(repo.WithContext(ctx, rc), data, "", maxPrimary)
	if err != nil {
		if errors.Is(err, repo.ErrChecksumMismatch) {
			m.Checksum = report.ChecksumMismatch
		}
		return nil, err
	}
	if data.Checksum.Given() {
		m.Checksum = report.ChecksumOK
	}
	primary, err := repo.LoadPrimary(ctx, spool, data, maxOpenPrimary, !strict)
	if err != nil {
		return nil, err
	}
	m.Loaded, m.Packages = true, primary.Count()
	return primary, nil
}

// readRepomd returns repomd.xml if it makes sense: the primary is listed,
// its checksum (if any) is one we can check, every file has a location, and no
// size is negative.
func readRepomd(ctx context.Context, src source.Source, opt options) (repo.Repomd, error) {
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
	data, ok := repomd.Primary()
	if !ok {
		return repo.Repomd{}, fmt.Errorf("%s lists no primary metadata", repomdHref)
	}
	if data.Checksum.Given() {
		if _, err := repo.NewVerifyingReader(nil, data.Checksum); err != nil {
			return repo.Repomd{}, fmt.Errorf("%s: primary: %w", repomdHref, err)
		}
	}
	switch {
	case !opt.requireChecksum:
	case !data.Checksum.Given():
		return repo.Repomd{}, fmt.Errorf("%s gives no checksum for the primary metadata (-require-checksum)", repomdHref)
	case strings.EqualFold(data.Checksum.Type, "md5"):
		return repo.Repomd{}, fmt.Errorf("%s gives only an md5 checksum for the primary metadata (-require-checksum)", repomdHref)
	}
	for i := range repomd.Data {
		d := &repomd.Data[i]
		byDnf := usedByDnf(repomd, d.Type)
		if !opt.strict {
			if !byDnf {
				continue
			}
			if d.Type == "primary" || d.Size < 0 {
				d.Size, d.OpenSize = 0, 0 // dnf doesn't compare them
			}
		}
		dir := path.Dir(d.Location.Href)
		switch {
		case d.Location.Href == "":
			return repo.Repomd{}, fmt.Errorf("%s: %s: no location", repomdHref, d.Type)
		case byDnf && dir != "repodata" && dir != ".":
			// librepo refuses the repository: "Invalid path".
			return repo.Repomd{}, fmt.Errorf("%s: %s: location %q is not directly in repodata/", repomdHref, d.Type, d.Location.Href)
		case d.Size < 0 || d.OpenSize < 0:
			return repo.Repomd{}, fmt.Errorf("%s: %s: invalid size", repomdHref, d.Type)
		}
	}
	return repomd, nil
}

// dnfTypes are the files dnf 4 downloads by default (lrHandleInitBase in
// libdnf). Without one of them, dnf fails.
var dnfTypes = []string{"primary", "group_gz", "modules", "prestodelta", "updateinfo"}

// usedByDnf reports whether dnf downloads the files of this type in repomd.
// "group" only counts if there is no "group_gz". A "_zck" file replaces the
// plain one if dnf is built with zchunk, so both are needed.
func usedByDnf(repomd repo.Repomd, typ string) bool {
	if typ == "group" {
		return !slices.ContainsFunc(repomd.Data, func(d repo.Data) bool { return d.Type == "group_gz" })
	}
	return slices.Contains(dnfTypes, strings.TrimSuffix(typ, "_zck"))
}

var errOtherSize = errors.New("not the size in repomd.xml, so the checksum dnf compares can't be right either")

// checkFiles checks that the files repomd.xml lists exist with the right
// size, except the primary, which is downloaded anyway. -limit is only about
// packages. Without opt.strict, only the files dnf downloads are checked,
// and a wrong size only says that dnf may refuse the file.
func checkFiles(ctx context.Context, opt options, repomd repo.Repomd, c check.Checker, rep *report.Report) error {
	var files []repo.Package
	primarySeen := false
	for _, d := range repomd.Data {
		if d.Type == "primary" && !primarySeen {
			primarySeen = true // the one Primary returned; a second one is checked
			continue
		}
		if !opt.strict && !usedByDnf(repomd, d.Type) {
			continue
		}
		f := repo.Package{Name: d.Type, Path: d.Location.Href, Base: d.Location.Base, Size: d.Size, Checksum: d.Checksum.Value}
		if f.Size == 0 {
			f.Size = -1 // repomd gives none
		}
		files = append(files, f)
	}
	produce := func(visit func(repo.Package) error) error {
		for _, f := range files {
			if err := visit(f); err != nil {
				return err
			}
		}
		return nil
	}
	return runChecks(ctx, opt, "metadata files", len(files), produce, c, func(r check.Result) {
		if !opt.strict {
			switch {
			case r.Status == check.SizeMismatch && r.Package.Checksum != "":
				// Either the size or the file is wrong. dnf only fails for
				// the second, and telling them apart needs a download.
				r.Status, r.Err = check.Error, errOtherSize
			case r.Exists():
				r.Status = check.OK
			}
		}
		rep.AddFile(r)
	})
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
	return runChecks(ctx, opt, "packages", total, produce, c, func(r check.Result) {
		rep.Add(r)
		prog.update(rep.Checked(), total, rep.Problems())
	})
}

// runChecks checks the total files that produce lists and hands every result
// to add. It is an error if any are left out.
func runChecks(ctx context.Context, opt options, what string, total int, produce func(func(repo.Package) error) error, c check.Checker, add func(check.Result)) error {
	done := 0
	err := check.Run(ctx, produce, c, opt.concurrency, func(r check.Result) {
		if errors.Is(r.Err, context.Canceled) {
			return // cut off, so not checked
		}
		done++
		add(r)
	})
	switch {
	case done == total:
		return nil // also when Ctrl-C came just after the last one
	case err != nil:
		return err
	}
	// Never report success for files that were silently skipped.
	return fmt.Errorf("only %d of %d %s were checked (a bug in rpmguard)", done, total, what)
}
