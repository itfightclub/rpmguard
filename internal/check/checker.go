// Package check finds out whether each package file listed in a
// repository's metadata exists with the expected size.
//
// The core rule: "missing" is never confused with "could not check". Only a
// definite absence is Missing; anything that stops a check from being
// completed is Error, with the reason in Result.Err.
package check

import (
	"context"
	"fmt"

	"github.com/itfightclub/rpmguard/internal/repo"
)

// Status is the outcome of checking one package (ADR 0004).
type Status int

const (
	// Unchecked is the zero value: no checker set a status. It must never
	// count as OK, so an unfinished or buggy checker can't make a broken
	// repository look healthy. Reports treat it as Error.
	Unchecked Status = iota
	// OK: the file exists and its size matches.
	OK
	// SizeUnknown: the file exists, but a size to compare is missing (no
	// Content-Length, or no <size> in the metadata). Counted as OK, with a note.
	SizeUnknown
	// SizeMismatch: the file exists with a different size. A definite problem.
	SizeMismatch
	// ChecksumMismatch: the file exists, but its content is damaged. Only for
	// metadata files: packages are not downloaded. A definite problem.
	ChecksumMismatch
	// Missing: the file definitely does not exist (404/410, fs.ErrNotExist).
	Missing
	// Error: the check could not be completed; Result.Err says why.
	Error
)

var statusNames = [...]string{"unchecked", "ok", "size_unknown", "size_mismatch", "checksum_mismatch", "missing", "error"}

func (s Status) String() string {
	if s >= 0 && int(s) < len(statusNames) {
		return statusNames[s]
	}
	return fmt.Sprintf("Status(%d)", int(s))
}

// MarshalText gives the string used in JSON reports, which is an interface
// (ADR 0005). Unchecked is reported as Error.
func (s Status) MarshalText() ([]byte, error) {
	if s < Unchecked || s > Error {
		return nil, fmt.Errorf("invalid status %d", int(s))
	}
	if s == Unchecked {
		s = Error
	}
	return []byte(s.String()), nil
}

// Result is the outcome for one package.
//
// Invariant: Err != nil exactly when Status is Error or ChecksumMismatch.
type Result struct {
	Package repo.Package // what was checked; Package.Size is the expected size (-1 if unknown)
	Status  Status
	// Size is the size found, or -1 if none was: Missing, Error, and an HTTP
	// SizeUnknown (no Content-Length). A local SizeUnknown has the real size,
	// since there only the metadata's <size> is missing.
	// For a SizeMismatch, -1 means more than expected: reading stopped there.
	Size int64
	Err  error

	// URL is the one checked last: after redirects, without any password.
	// Empty for local checks and for a location that can't be requested.
	URL        string
	Redirected bool // URL is not the one the metadata gives
}

// Exists reports whether the file was found, whatever its size or content.
func (r Result) Exists() bool {
	return r.Status == OK || r.Status == SizeUnknown || r.Status == SizeMismatch || r.Status == ChecksumMismatch
}

// Checker checks one package. Implementations must be safe for concurrent
// use and must honour ctx.
type Checker interface {
	Check(ctx context.Context, pkg repo.Package) Result
}
