// Package report collects check results and prints them as text for people or
// JSON for scripts (ADR 0005), and decides the exit code (ADR 0004).
package report

import (
	"cmp"
	"errors"
	"slices"

	"github.com/itfightclub/rpmguard/internal/check"
	"github.com/itfightclub/rpmguard/internal/repo"
)

// Values of Metadata.Checksum. They are part of the JSON format.
const (
	ChecksumOK          = "ok"
	ChecksumMismatch    = "mismatch"
	ChecksumNotVerified = "not_verified" // not read, or rejected before its checksum was known
)

// Metadata describes the repository metadata the run is based on.
type Metadata struct {
	Revision     string
	Checksum     string // ChecksumOK, ...
	ChecksumType string // e.g. "sha256"
	Packages     int    // listed in the primary metadata; only known with ChecksumOK
}

// Report is the outcome of a run. Set the fields, Add every result, then
// print it. It is not safe for concurrent use.
type Report struct {
	Repo     string    // for display: no credentials or query
	Metadata *Metadata // nil if repomd.xml could not be read
	Limit    int       // -limit; 0 means all packages
	Hosts    []string  // hosts contacted for packages; empty for a directory

	Interrupted bool  // stopped by a signal
	Err         error // why the run could not start or finish

	checked  int
	counts   [check.Error + 1]int
	problems []check.Result // everything but OK; small unless the repository is broken
}

// Add records one result. OK results are only counted. Unchecked, or any
// status this package doesn't know, means a bug in a checker and counts as
// Error, so it can never make a repository look healthy.
func (r *Report) Add(res check.Result) {
	if res.Status <= check.Unchecked || res.Status > check.Error {
		res.Status = check.Error
	}
	r.checked++
	r.counts[res.Status]++
	if res.Status != check.OK {
		r.problems = append(r.problems, res)
	}
}

// Checked is the number of results added.
func (r *Report) Checked() int { return r.checked }

// Problems is how many results are neither OK nor SizeUnknown.
func (r *Report) Problems() int {
	return r.counts[check.Missing] + r.counts[check.SizeMismatch] + r.counts[check.Error]
}

// ExitCode is the process exit code (ADR 0004). Definite problems win over
// everything else, also when the run was stopped early.
func (r *Report) ExitCode() int {
	switch {
	case r.counts[check.Missing]+r.counts[check.SizeMismatch] > 0,
		errors.Is(r.Err, repo.ErrChecksumMismatch), errors.Is(r.Err, repo.ErrSizeMismatch):
		return 1
	case r.Err != nil:
		return 2
	case r.Interrupted, r.counts[check.Error] > 0:
		return 3
	}
	return 0
}

// total is how many packages the run was meant to check, or -1 if unknown.
func (r *Report) total() int {
	if r.Metadata == nil || r.Metadata.Checksum != ChecksumOK {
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
func (r *Report) sorted(statuses ...check.Status) []check.Result {
	var out []check.Result
	for _, p := range r.problems {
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
