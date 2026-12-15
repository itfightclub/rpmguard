package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/itfightclub/rpmguard/internal/check"
	"github.com/itfightclub/rpmguard/internal/source"
)

// Defaults and ceilings from ADR 0003 and 0007. Don't make them more aggressive.
const (
	defaultConcurrency = 3 // the same as dnf's max_parallel_downloads
	maxConcurrency     = 32
	hardMaxConcurrency = 1024             // even with -allow-high-concurrency
	defaultTimeout     = 30 * time.Second // the same as dnf's timeout
	maxMaxRedirects    = 20
	maxRetries         = 10   // dnf's default
	minRate            = 0.01 // check.HTTPChecker refuses lower ones
)

type options struct {
	repo        string
	format      string
	concurrency int
	rate        float64 // requests per second per host; +Inf means unlimited
	timeout     time.Duration
	limit       int
	quiet       bool

	maxRedirects    int
	retries         int
	requireChecksum bool
	strict          bool
}

// errDone means the command line asked for something parseFlags has printed:
// the help or the version.
var errDone = errors.New("nothing left to do")

// parseFlags reads the command line. Help goes to stdout and mistakes to
// stderr, so stdout only ever has what was asked for.
func parseFlags(args []string, stdout, stderr io.Writer) (options, error) {
	opt := options{rate: check.DefaultRate}
	var allowHigh, showVersion bool
	var out bytes.Buffer
	fs := flag.NewFlagSet("rpmguard", flag.ContinueOnError)
	fs.SetOutput(&out)
	fs.Usage = func() {
		fmt.Fprint(&out, "Usage: rpmguard -repo <url-or-directory> [flags]\n\n"+
			"Checks that every package an RPM repository lists exists with the expected size,\n"+
			"without downloading packages.\n\n")
		fs.PrintDefaults()
		fmt.Fprint(&out, "\nExit codes:\n"+
			"  0  everything is OK\n"+
			"  1  wrong usage\n"+
			"  2  repomd.xml could not be used: missing, unreachable or not valid\n"+
			"  3  broken metadata: a file repomd.xml lists is missing or damaged\n"+
			"  4  incomplete: something could not be checked, or interrupted\n"+
			"  5  broken packages: missing or wrong size\n"+
			"Definite problems (3, 5) win over 4.\n")
	}
	fs.StringVar(&opt.repo, "repo", "", "repository `URL or directory` (the one that contains repodata/)")
	fs.StringVar(&opt.format, "format", "text", "output `format`: text or json")
	fs.IntVar(&opt.concurrency, "concurrency", defaultConcurrency,
		fmt.Sprintf("checks to run at the same time, at most %d", maxConcurrency))
	fs.BoolVar(&allowHigh, "allow-high-concurrency", false,
		fmt.Sprintf("allow -concurrency above %d; only for servers you run yourself", maxConcurrency))
	fs.Func("rate", "most `requests` per second to any one host, or \"unlimited\" (default 10)", func(s string) (err error) {
		opt.rate, err = parseRate(s)
		return err
	})
	fs.DurationVar(&opt.timeout, "timeout", defaultTimeout, "how long to wait for an answer to one request, or for more data in a download")
	fs.IntVar(&opt.maxRedirects, "max-redirects", check.DefaultMaxRedirects, fmt.Sprintf("redirects to follow for one request, 0 to %d", maxMaxRedirects))
	fs.IntVar(&opt.retries, "retries", check.DefaultRetries,
		fmt.Sprintf("how often to repeat a package or file check after a timeout or server error, 0 to %d", maxRetries))
	fs.BoolVar(&opt.requireChecksum, "require-checksum", false,
		"refuse primary metadata that has no checksum in repomd.xml, or only md5; dnf accepts both")
	fs.BoolVar(&opt.strict, "strict", true,
		"also report metadata that contradicts itself. -strict=false leaves out what dnf ignores:\n"+
			"wrong sizes and package counts in the metadata, and files dnf doesn't download by\n"+
			"default, such as filelists")
	fs.IntVar(&opt.limit, "limit", 0, "check only the first `N` packages; 0 means all")
	fs.BoolVar(&showVersion, "version", false, "print the version and exit")
	fs.BoolVar(&opt.quiet, "quiet", false, "print only the summary line (text format) and no progress")

	err := fs.Parse(args) // prints to out itself
	if errors.Is(err, flag.ErrHelp) {
		_, _ = stdout.Write(out.Bytes())
		return opt, errDone
	}
	if err == nil && showVersion {
		_, _ = fmt.Fprintln(stdout, "rpmguard", currentVersion())
		return opt, errDone
	}
	if err == nil {
		if err = opt.validate(fs.Args(), allowHigh); err != nil {
			fmt.Fprintf(&out, "rpmguard: %v\nRun rpmguard -h for help.\n", err)
		}
	}
	if err != nil {
		_, _ = io.WriteString(stderr, hideURLs(out.String(), args))
	}
	return opt, err
}

// hideURLs replaces URLs among args by their printable form in msg: package
// flag repeats a value it can't parse, and a URL given to the wrong flag may
// hold a password.
func hideURLs(msg string, args []string) string {
	for _, a := range args {
		if name, value, ok := strings.Cut(a, "="); ok && strings.HasPrefix(name, "-") {
			a = value
		}
		if strings.Contains(a, "://") {
			a = strings.TrimLeft(a, "-")
			msg = strings.ReplaceAll(msg, a, source.Display(a))
		}
	}
	return msg
}

func (o options) validate(rest []string, allowHigh bool) error {
	switch {
	case len(rest) > 0:
		return fmt.Errorf("unexpected argument %q", source.Display(rest[0]))
	case o.repo == "":
		return errors.New("-repo is required")
	case o.format != "text" && o.format != "json":
		return fmt.Errorf("-format %q: want text or json", o.format)
	case o.concurrency < 1:
		return fmt.Errorf("-concurrency %d: want at least 1", o.concurrency)
	case o.concurrency > maxConcurrency && !allowHigh:
		return fmt.Errorf("-concurrency %d is over %d, which can overload a server; add -allow-high-concurrency if it is yours",
			o.concurrency, maxConcurrency)
	case o.concurrency > hardMaxConcurrency:
		return fmt.Errorf("-concurrency %d: want at most %d", o.concurrency, hardMaxConcurrency)
	case o.timeout <= 0:
		return fmt.Errorf("-timeout %v: want more than 0", o.timeout)
	case o.maxRedirects < 0 || o.maxRedirects > maxMaxRedirects:
		return fmt.Errorf("-max-redirects %d: want 0 to %d", o.maxRedirects, maxMaxRedirects)
	case o.retries < 0 || o.retries > maxRetries:
		return fmt.Errorf("-retries %d: want 0 to %d", o.retries, maxRetries)
	case o.limit < 0:
		return fmt.Errorf("-limit %d: want 0 (all) or more", o.limit)
	}
	return nil
}

// parseRate accepts a number of at least minRate, or the word "unlimited".
// 0 and "inf" are refused rather than guessed at: turning the limit off must
// be said in so many words (ADR 0003).
func parseRate(s string) (float64, error) {
	if s == "unlimited" {
		return math.Inf(1), nil
	}
	r, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(r) || math.IsInf(r, 0) || r < minRate {
		return 0, fmt.Errorf("want a number of at least %v, or unlimited", minRate)
	}
	return r, nil
}
