package repo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
)

// PrimaryFile is primary metadata that has been verified and read through
// once, so its packages can be acted on.
type PrimaryFile struct {
	spool *SpooledFile
	href  string
	limit int64 // most decompressed bytes to read
	count int

	ignoreCount bool // don't compare count with the metadata's own
}

// ErrMalformed means verified metadata can't be read as a package list, so
// the repository is broken: the bytes are the ones repomd.xml describes.
var ErrMalformed = errors.New("malformed metadata")

// LoadPrimary parses all of the primary metadata in spool (see Spool), which
// is described by d, once without acting on it. So before any package is
// checked, it is known that the decompressed size matches repomd and that
// every entry is well formed: a bad entry at the end of a large repository
// is found now, not after an hour of requests (ADR 0006).
//
// Contradicting <open-size> is ErrSizeMismatch and unreadable content is
// ErrMalformed: both mean the repository is broken. More than maxOpenBytes
// is ErrTooLarge, and what this program can't read is ErrUnsupported; those,
// disk errors and a cancelled ctx say nothing about the repository.
//
// ignoreCount accepts a wrong packages="N" (ErrPackageCount), as dnf does. To
// ignore the sizes too, leave them out of d.
//
// LoadPrimary takes over spool: the caller must Close the result, and on an
// error spool is already closed.
func LoadPrimary(ctx context.Context, spool *SpooledFile, d Data, maxOpenBytes int64, ignoreCount bool) (*PrimaryFile, error) {
	p := &PrimaryFile{spool: spool, href: d.Location.Href, limit: maxOpenBytes, ignoreCount: ignoreCount}
	if err := p.load(ctx, d.OpenSize, maxOpenBytes); err != nil {
		_ = spool.Close() // the error that matters is the one being returned
		return nil, err
	}
	return p, nil
}

func (p *PrimaryFile) load(ctx context.Context, openSize, maxOpenBytes int64) error {
	switch {
	case openSize < 0:
		return fmt.Errorf("%s: repomd open-size %d is negative", p.href, openSize)
	case openSize > maxOpenBytes:
		return fmt.Errorf("%s: repomd says %d bytes decompressed, over the %d-byte limit: %w",
			p.href, openSize, maxOpenBytes, ErrTooLarge)
	case openSize > 0:
		p.limit = openSize
	}
	n, err := p.read(ctx, func(Package) error { p.count++; return nil })
	var disk *fs.PathError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case openSize > 0 && errors.Is(err, ErrTooLarge) && !errors.Is(err, errElementTooLarge):
		return fmt.Errorf("%s: %w: more than the %d decompressed bytes repomd gives", p.href, ErrSizeMismatch, openSize)
	case errors.Is(err, ErrTooLarge), errors.Is(err, ErrUnsupported), errors.As(err, &disk):
		return err
	case err != nil:
		return fmt.Errorf("%s: %w: %w", p.href, ErrMalformed, err)
	case openSize > 0 && n != openSize:
		return fmt.Errorf("%s: %w: got %d decompressed bytes, repomd gives %d", p.href, ErrSizeMismatch, n, openSize)
	}
	return nil
}

// Count is the number of packages.
func (p *PrimaryFile) Count() int { return p.count }

// Packages streams the packages to visit, like ReadPackages. It can be
// called again, but not concurrently.
func (p *PrimaryFile) Packages(visit func(Package) error) error {
	_, err := p.read(context.Background(), visit) // visit can stop it
	return err
}

// Close removes the temporary file.
func (p *PrimaryFile) Close() error { return p.spool.Close() }

// read parses from the start and returns the decompressed bytes read.
func (p *PrimaryFile) read(ctx context.Context, visit func(Package) error) (int64, error) {
	if err := p.spool.rewind(); err != nil {
		return 0, fmt.Errorf("%s: %w", p.href, err)
	}
	dec, err := Decompress(WithContext(ctx, p.spool), p.href, p.limit)
	if err != nil {
		return 0, err
	}
	defer dec.Close()
	c := &countingReader{r: WithContext(ctx, dec)}
	err = ReadPackages(c, visit)
	if p.ignoreCount && errors.Is(err, ErrPackageCount) {
		err = nil
	}
	return c.n, err
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n += int64(n)
	return n, err
}

// WithContext returns r, but failing with ctx's error once ctx is done, so
// that Ctrl-C works while a large file is copied or parsed.
func WithContext(ctx context.Context, r io.Reader) io.Reader { return &ctxReader{ctx, r} }

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}
