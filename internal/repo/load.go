package repo

import (
	"errors"
	"fmt"
	"io"
)

// PrimaryFile is primary metadata that has been verified and read through
// once, so its packages can be acted on.
type PrimaryFile struct {
	spool *SpooledFile
	href  string
	limit int64 // most decompressed bytes to read
	count int
}

// LoadPrimary spools the primary metadata described by d from r (see Spool),
// then parses all of it once without acting on it. So before any package is
// checked, it is known that the checksum and both sizes match repomd and
// that every entry is well formed: a bad entry at the end of a large
// repository is found now, not after an hour of requests (ADR 0006).
//
// maxBytes and maxOpenBytes cap the compressed and decompressed size. Going
// over them is ErrTooLarge; contradicting repomd's own <size> or <open-size>
// is ErrSizeMismatch. The caller must Close the result.
func LoadPrimary(r io.Reader, d Data, dir string, maxBytes, maxOpenBytes int64) (*PrimaryFile, error) {
	href := d.Location.Href
	switch {
	case d.OpenSize < 0:
		return nil, fmt.Errorf("%s: repomd open-size %d is negative", href, d.OpenSize)
	case d.OpenSize > maxOpenBytes:
		return nil, fmt.Errorf("%s: repomd says %d bytes decompressed, over the %d-byte limit: %w",
			href, d.OpenSize, maxOpenBytes, ErrTooLarge)
	}
	spool, err := Spool(r, d, dir, maxBytes)
	if err != nil {
		return nil, err
	}
	p := &PrimaryFile{spool: spool, href: href, limit: maxOpenBytes}
	if d.OpenSize > 0 {
		p.limit = d.OpenSize
	}
	n, err := p.read(func(Package) error { p.count++; return nil })
	switch {
	case d.OpenSize > 0 && errors.Is(err, ErrTooLarge):
		err = fmt.Errorf("%s: %w: more than the %d decompressed bytes repomd gives", href, ErrSizeMismatch, d.OpenSize)
	case err == nil && d.OpenSize > 0 && n != d.OpenSize:
		err = fmt.Errorf("%s: %w: got %d decompressed bytes, repomd gives %d", href, ErrSizeMismatch, n, d.OpenSize)
	}
	if err != nil {
		_ = spool.Close() // the error that matters is the one being returned
		return nil, err
	}
	return p, nil
}

// Count is the number of packages.
func (p *PrimaryFile) Count() int { return p.count }

// Packages streams the packages to visit, like ReadPackages. It can be
// called again, but not concurrently.
func (p *PrimaryFile) Packages(visit func(Package) error) error {
	_, err := p.read(visit)
	return err
}

// Close removes the temporary file.
func (p *PrimaryFile) Close() error { return p.spool.Close() }

// read parses from the start and returns the decompressed bytes read.
func (p *PrimaryFile) read(visit func(Package) error) (int64, error) {
	if err := p.spool.rewind(); err != nil {
		return 0, fmt.Errorf("%s: %w", p.href, err)
	}
	dec, err := Decompress(p.spool, p.href, p.limit)
	if err != nil {
		return 0, err
	}
	defer dec.Close()
	c := &countingReader{r: dec}
	err = ReadPackages(c, visit)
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
