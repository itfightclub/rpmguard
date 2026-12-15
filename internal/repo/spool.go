package repo

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
)

// ErrSizeMismatch means the data is not the size repomd.xml says it is.
// Like ErrChecksumMismatch, it is a definite problem (exit 3).
var ErrSizeMismatch = errors.New("metadata size mismatch")

// SpooledFile is verified metadata held in a temporary file. Read it, then
// Close it: Close removes the file. Nothing else can be done with it, so a
// caller cannot write to it after it was verified.
type SpooledFile struct {
	f        *os.File
	size     int64
	unlinked bool // the name is already gone from the directory
}

// Read reads the verified bytes.
func (s *SpooledFile) Read(p []byte) (int, error) { return s.f.Read(p) }

// rewind goes back to the start, to read the file again.
func (s *SpooledFile) rewind() error {
	_, err := s.f.Seek(0, io.SeekStart)
	return err
}

// Size is the number of bytes in the file.
func (s *SpooledFile) Size() int64 { return s.size }

// Close closes and removes the temporary file. It is safe to call twice.
func (s *SpooledFile) Close() error {
	err := s.f.Close()
	if errors.Is(err, os.ErrClosed) {
		err = nil
	}
	if !s.unlinked {
		if rerr := os.Remove(s.f.Name()); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			err = errors.Join(err, rerr)
		}
		s.unlinked = true
	}
	return err
}

// Spool copies r, the metadata file described by d, into a temporary file in
// dir (os.TempDir() if dir is ""), and checks it against d before returning
// it: exactly d.Size bytes, and matching d.Checksum, as far as repomd gives
// them (ADR 0006). Without a checksum the content is accepted as it is, as
// dnf does; see Checksum.Given.
//
// maxBytes caps what is read. It must be > 0; d.Size above it is refused up
// front, and if repomd gave no size (d.Size == 0) more than maxBytes is
// ErrTooLarge.
//
// Errors wrap ErrSizeMismatch or ErrChecksumMismatch for bad data. Errors
// from r or from the disk are returned as they are: those mean the metadata
// could not be checked, not that it is wrong. On any error the temporary
// file is already removed.
func Spool(r io.Reader, d Data, dir string, maxBytes int64) (*SpooledFile, error) {
	href := d.Location.Href
	switch {
	case maxBytes <= 0:
		return nil, fmt.Errorf("spool %s: size limit must be > 0, got %d", href, maxBytes)
	case d.Size < 0:
		return nil, fmt.Errorf("spool %s: repomd size %d is negative", href, d.Size)
	case d.Size > maxBytes:
		return nil, fmt.Errorf("spool %s: repomd says %d bytes, over the %d-byte limit: %w", href, d.Size, maxBytes, ErrTooLarge)
	}
	vr := r
	if d.Checksum.Given() {
		var err error
		if vr, err = NewVerifyingReader(r, d.Checksum); err != nil {
			return nil, fmt.Errorf("spool %s: %w", href, err)
		}
	}

	f, err := os.CreateTemp(dir, "rpmguard-metadata-*")
	if err != nil {
		return nil, fmt.Errorf("spool %s: %w", href, err)
	}
	// On Linux and macOS an open file stays readable after its name is
	// removed, and the space is freed when it is closed, so even a killed
	// process leaves nothing behind. Windows refuses to remove an open file;
	// there Close removes it instead.
	s := &SpooledFile{f: f, unlinked: os.Remove(f.Name()) == nil}
	// Clean up on every path except success, including a panic in r (where
	// err would still be nil).
	ok := false
	defer func() {
		if !ok {
			_ = s.Close() // the error that matters is the one being returned
		}
	}()

	limit := maxBytes
	if d.Size > 0 {
		limit = d.Size
	}
	probe := limit
	if probe < math.MaxInt64 {
		probe++ // read one byte past the limit to see whether there is more
	}
	n, err := io.Copy(f, io.LimitReader(vr, probe))
	var mismatch *ChecksumMismatchError
	if err != nil && !errors.As(err, &mismatch) {
		return nil, fmt.Errorf("spool %s: %w", href, err) // read or write failure
	}
	switch {
	case n > limit && d.Size > 0:
		return nil, fmt.Errorf("%s: %w: more than the %d bytes repomd gives", href, ErrSizeMismatch, d.Size)
	case n > limit:
		return nil, fmt.Errorf("%s: more than %d bytes: %w", href, maxBytes, ErrTooLarge)
	case d.Size > 0 && n != d.Size:
		return nil, fmt.Errorf("%s: %w: got %d bytes, repomd gives %d", href, ErrSizeMismatch, n, d.Size)
	case mismatch != nil:
		return nil, fmt.Errorf("%s: %w", href, mismatch)
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("spool %s: %w", href, err)
	}
	s.size = n
	ok = true
	return s, nil
}
