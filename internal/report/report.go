// Package report collects check results and prints them as text for people or
// JSON for scripts (ADR 0005), and decides the exit code (ADR 0004).
package report

import (
	"cmp"
	"errors"
	"slices"

	"github.com/itfightclub/rpmguard/internal/check"
	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/source"
)

// Values of Metadata.Checksum. They are part of the JSON format.
const (
	ChecksumOK          = "ok"
	ChecksumMismatch    = "mismatch"
	ChecksumNotVerified = "not_verified" // not fetched, not the right size, or no checksum given
)

// Metadata describes the repository metadata the run is based on.
type Metadata struct {
	Revision     string
	Checksum     string // ChecksumOK, ...
	ChecksumType string // e.g. "sha256"
	Loaded       bool   // the package list could be read, so Packages is known
	Packages     int
}

// Process exit codes (ADR 0004). Higher means the run got further, except
// that definite problems (3 and 5) win over an incomplete run (4).
const (
	ExitOK          = 0
	ExitUsage       = 1 // the command line is wrong
	ExitNoRepomd    = 2 // repomd.xml is missing, unreachable or not valid
	ExitBadMetadata = 3 // a file repomd.xml lists is missing or damaged
	ExitIncomplete  = 4 // something could not be checked, or the run was interrupted
	ExitBadPackages = 5 // a package is missing or has the wrong size
)

// Report is the outcome of a run. Set the fields, Add every result, then
// print it. It is not safe for concurrent use.
type Report struct {
	Repo     string    // for display: no credentials or query
	Metadata *Metadata // nil if repomd.xml could not be used
	Limit    int       // -limit; 0 means all packages
	Hosts    []string  // hosts contacted, except only for repomd.xml; empty for a directory

	Interrupted bool  // stopped by a signal
	Err         error // why the run could not start or finish

	packages tally
	files    tally // the other files repomd.xml lists
}

// tally counts results and keeps the problems.
type tally struct {
	checked  int
	counts   [check.Error + 1]int
	problems []check.Result // everything but OK; small unless the repository is broken
}

// Add records the result for one package.
func (r *Report) Add(res check.Result) { r.packages.add(res) }

// AddFile records the result for a metadata file other than the primary,
// with its type ("filelists", ...) as the package name.
func (r *Report) AddFile(res check.Result) { r.files.add(res) }

// add records one result. OK results are only counted. Unchecked, or any
// status this package doesn't know, means a bug in a checker and counts as
// Error, so it can never make a repository look healthy.
func (t *tally) add(res check.Result) {
	if res.Status <= check.Unchecked || res.Status > check.Error {
		res.Status = check.Error
	}
	t.checked++
	t.counts[res.Status]++
	if res.Status != check.OK {
		t.problems = append(t.problems, res)
	}
}

// broken is how many files definitely are not as the metadata says.
func (t *tally) broken() int {
	return t.counts[check.Missing] + t.counts[check.SizeMismatch] + t.counts[check.ChecksumMismatch]
}

// Checked is the number of packages added.
func (r *Report) Checked() int { return r.packages.checked }

// CheckedFiles is the number of metadata files added.
func (r *Report) CheckedFiles() int { return r.files.checked }

// Problems is how many of all results are neither OK nor SizeUnknown.
func (r *Report) Problems() int {
	return r.packages.broken() + r.packages.counts[check.Error] + r.files.broken() + r.files.counts[check.Error]
}

// BrokenMetadata reports whether err, from loading the primary metadata,
// means the repository is definitely broken, not that reading it failed.
func BrokenMetadata(err error) bool {
	for _, e := range []error{repo.ErrChecksumMismatch, repo.ErrSizeMismatch, repo.ErrMalformed, source.ErrNotFound} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// ExitCode is the process exit code. Definite problems win over everything
// else, also when the run was stopped early.
func (r *Report) ExitCode() int {
	switch {
	case r.packages.broken() > 0:
		return ExitBadPackages
	case r.files.broken() > 0, r.Metadata != nil && BrokenMetadata(r.Err):
		return ExitBadMetadata
	case r.Metadata == nil && r.Err != nil:
		return ExitNoRepomd
	case r.Interrupted, r.Err != nil, r.packages.counts[check.Error]+r.files.counts[check.Error] > 0:
		return ExitIncomplete
	}
	return ExitOK
}

// total is how many packages the run was meant to check, or -1 if unknown.
func (r *Report) total() int {
	if r.Metadata == nil || !r.Metadata.Loaded {
		return -1
	}
	if r.limited() {
		return r.Limit
	}
	return r.Metadata.Packages
}

// limited reports whether -limit left packages out.
func (r *Report) limited() bool {
	return r.Limit > 0 && r.Metadata != nil && r.Limit < r.Metadata.Packages
}

// sorted returns the problems with one of the statuses (all of them if none
// are given) by path, so the output doesn't depend on which worker was first.
func (t *tally) sorted(statuses ...check.Status) []check.Result {
	var out []check.Result
	for _, p := range t.problems {
		if len(statuses) == 0 || slices.Contains(statuses, p.Status) {
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b check.Result) int {
		return cmp.Or(
			cmp.Compare(a.Package.Path, b.Package.Path),
			cmp.Compare(a.Package.Base, b.Package.Base),
			cmp.Compare(a.Package.NEVRA(), b.Package.NEVRA()),
			cmp.Compare(a.Status, b.Status),
		)
	})
	return out
}
