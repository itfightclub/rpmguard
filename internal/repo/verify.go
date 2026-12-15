package repo

import (
	"crypto/md5"  //nolint:gosec // see checksumTypes
	"crypto/sha1" //nolint:gosec // integrity check against the repo's own metadata, not a security boundary choice
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"
)

// ErrChecksumMismatch means the data read does not match the checksum the
// repository published for it: the metadata is corrupt, truncated or stale.
// That is a definite problem (exit 3), unlike a read error, which means the
// data could not be checked.
var ErrChecksumMismatch = errors.New("metadata checksum mismatch")

// ChecksumMismatchError gives the details of a mismatch. It matches
// ErrChecksumMismatch with errors.Is.
type ChecksumMismatchError struct {
	Type string // normalized algorithm name, e.g. "sha256"
	Want string // as published, trimmed and lower-cased
	Got  string // lower-case hex of what was read
}

func (e *ChecksumMismatchError) Error() string {
	return fmt.Sprintf("%s: %s is %s, want %s", ErrChecksumMismatch, e.Type, e.Got, e.Want)
}

func (e *ChecksumMismatchError) Is(target error) bool { return target == ErrChecksumMismatch }

// checksumTypes are the algorithms accepted in repomd <checksum type="...">.
// "sha" is the name older createrepo versions used for sha1. md5
// is accepted because dnf does; it finds damage, not tampering, and the
// -require-checksum flag refuses it (ADR 0007).
var checksumTypes = map[string]struct {
	name string
	new  func() hash.Hash
}{
	"md5":    {"md5", md5.New},
	"sha":    {"sha1", sha1.New},
	"sha1":   {"sha1", sha1.New},
	"sha224": {"sha224", sha256.New224},
	"sha256": {"sha256", sha256.New},
	"sha384": {"sha384", sha512.New384},
	"sha512": {"sha512", sha512.New},
}

// NewVerifyingReader returns a reader that passes r through unchanged while
// hashing it. When r reaches io.EOF the hash is compared with sum, and on a
// mismatch the reader returns a *ChecksumMismatchError instead of io.EOF, on
// that read and every later one. Read errors from r are returned unchanged.
//
// Consumers must read to EOF for the check to happen: data seen before EOF
// is not yet verified.
//
// The comparison is of the exact text, as in librepo: upper-case hex or
// whitespace around it never matches, because dnf would refuse it (ADR 0007).
//
// It returns an error straight away if sum is not usable: an unknown or
// refused type, or a value that isn't hex of the right length.
func NewVerifyingReader(r io.Reader, sum Checksum) (io.Reader, error) {
	t, ok := checksumTypes[strings.ToLower(sum.Type)]
	if !ok {
		return nil, fmt.Errorf("unsupported checksum type %q (want sha256, sha512, sha384, sha224, sha1 or md5)", sum.Type)
	}
	want := strings.ToLower(strings.TrimSpace(sum.Value))
	h := t.new()
	if _, err := hex.DecodeString(want); err != nil || len(want) != 2*h.Size() {
		return nil, fmt.Errorf("invalid %s checksum %q: want %d hex digits", t.name, sum.Value, 2*h.Size())
	}
	return &verifyingReader{r: r, h: h, typ: t.name, want: sum.Value}, nil
}

// Verify reads r to the end, keeping nothing, and returns how many bytes it
// had. The error is a *ChecksumMismatchError if they don't match c, and
// ErrTooLarge if there are more than maxBytes.
func (c Checksum) Verify(r io.Reader, maxBytes int64) (int64, error) {
	vr, err := NewVerifyingReader(r, c)
	if err != nil {
		return 0, err
	}
	// One byte more than allowed, to see whether there is more.
	n, err := io.Copy(io.Discard, io.LimitReader(vr, maxBytes+1))
	if n > maxBytes {
		return n, fmt.Errorf("more than %d bytes: %w", maxBytes, ErrTooLarge)
	}
	return n, err
}

type verifyingReader struct {
	r    io.Reader
	h    hash.Hash
	typ  string
	want string
	err  error // sticky result once r has hit EOF
}

func (v *verifyingReader) Read(p []byte) (int, error) {
	if v.err != nil {
		return 0, v.err
	}
	n, err := v.r.Read(p)
	v.h.Write(p[:n]) // hash.Hash.Write never returns an error
	if errors.Is(err, io.EOF) {
		if got := hex.EncodeToString(v.h.Sum(nil)); got != v.want {
			v.err = &ChecksumMismatchError{Type: v.typ, Want: v.want, Got: got}
		} else {
			v.err = io.EOF
		}
		return n, v.err
	}
	return n, err
}
