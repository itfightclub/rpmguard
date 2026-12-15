package repo

import (
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// ErrTooLarge is returned when decompressed metadata exceeds the allowed size.
var ErrTooLarge = errors.New("decompressed metadata exceeds the size limit")

// ErrUnsupported means the metadata may be fine but this program can't read
// it: another compression format or encoding, or a decoder window over the cap.
var ErrUnsupported = errors.New("unsupported metadata")

// format is a metadata compression format: chosen by the href suffix, then
// confirmed by the first bytes of the content (ADR 0002).
type format struct {
	name   string
	suffix string
	magic  []byte // nil for uncompressed XML, checked separately
}

var formats = []format{
	{"gzip", ".gz", []byte{0x1f, 0x8b}},
	{"xz", ".xz", []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}},
	{"zstd", ".zst", []byte{0x28, 0xb5, 0x2f, 0xfd}},
	{"bzip2", ".bz2", []byte("BZh")}, // only old repositories
	{"uncompressed XML", ".xml", nil},
}

// Decompress returns a reader of the decompressed metadata at href, read from r.
// The format comes from href's suffix (.gz, .xz, .zst, .bz2 or plain .xml), and the
// content's magic bytes must agree: a mismatch usually means the server sent the
// wrong file or an error page. Reading more than maxBytes of decompressed data
// fails with ErrTooLarge, which stops "decompression bombs"; callers derive the
// limit from repomd.xml's open-size. maxBytes must be positive.
//
// Truncated or corrupt input fails while reading, never as shorter output.
// Close the returned reader to release decoder resources; it does not close r.
// maxDecoderWindow caps the window (zstd) or dictionary (xz) a file may
// declare. The decoder allocates that much up front, so without a cap a tiny
// hostile file could make it reserve hundreds of MiB, whatever maxBytes
// says. It is fixed rather than derived from maxBytes because encoders
// declare their window regardless of the data size: xz -9 declares 64 MiB.
// createrepo_c's defaults use 8 MiB.
const maxDecoderWindow = 64 << 20

func Decompress(r io.Reader, href string, maxBytes int64) (io.ReadCloser, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("decompress %s: maxBytes must be positive, got %d", href, maxBytes)
	}

	f, ok := formatFor(href)
	if !ok {
		return nil, fmt.Errorf("decompress %s: %w: format (want .xml, .gz, .xz, .zst or .bz2)", href, ErrUnsupported)
	}

	// Peek doesn't consume, so the decoder still sees the whole stream.
	br := bufio.NewReader(r)
	head, err := br.Peek(8)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("decompress %s: %w", href, err)
	}
	if err := checkMagic(f, head); err != nil {
		return nil, fmt.Errorf("decompress %s: %w", href, err)
	}

	var dec io.Reader
	closeFn := func() error { return nil }
	switch f.name {
	case "gzip":
		zr, err := gzip.NewReader(br)
		if err != nil {
			return nil, decodeError(href, err)
		}
		dec, closeFn = zr, zr.Close
	case "xz":
		xr, err := xz.ReaderConfig{DictCap: maxDecoderWindow}.NewReader(br)
		if err != nil {
			return nil, decodeError(href, err)
		}
		dec = xr
	case "zstd":
		// One decoder goroutine: metadata is read once, front to back.
		// The output size is capped by limitedReadCloser, which reports
		// ErrTooLarge; WithDecoderMaxMemory would report its own error.
		zr, err := zstd.NewReader(br, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(maxDecoderWindow))
		if err != nil {
			return nil, decodeError(href, err)
		}
		dec = zr
		closeFn = func() error { zr.Close(); return nil }
	case "bzip2":
		dec = bzip2.NewReader(br)
	default: // uncompressed XML
		dec = br
	}

	return &limitedReadCloser{r: dec, remaining: maxBytes, close: closeFn, href: href}, nil
}

func formatFor(href string) (format, bool) {
	for _, f := range formats {
		if strings.HasSuffix(href, f.suffix) {
			return f, true
		}
	}
	return format{}, false
}

// checkMagic confirms the content looks like the format the suffix promised.
func checkMagic(f format, head []byte) error {
	if f.magic == nil {
		// Uncompressed XML: optional UTF-8 BOM and whitespace, then '<'. If
		// the peek holds only BOM and whitespace (or nothing), the '<' may
		// come later: let ReadPackages judge, it reports "empty or truncated"
		// or a syntax error.
		trimmed := bytes.TrimLeft(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")), " \t\r\n")
		if len(trimmed) == 0 || trimmed[0] == '<' || isUTF16(head) { // ReadPackages names UTF-16
			return nil
		}
		return fmt.Errorf("content doesn't look like XML%s", looksLike(head))
	}
	if bytes.HasPrefix(head, f.magic) {
		return nil
	}
	return fmt.Errorf("name says %s, but the content doesn't start with %s magic bytes%s", f.name, f.name, looksLike(head))
}

// looksLike names the format the content actually appears to be, for error messages.
func looksLike(head []byte) string {
	for _, f := range formats {
		if f.magic != nil && bytes.HasPrefix(head, f.magic) {
			return fmt.Sprintf(" (it looks like %s)", f.name)
		}
	}
	if t := bytes.TrimSpace(head); len(t) > 0 && t[0] == '<' {
		return " (it looks like uncompressed XML or HTML)"
	}
	return ""
}

// limitedReadCloser fails with ErrTooLarge once more than remaining bytes have
// been read. Unlike io.LimitReader, it reports the overflow instead of silently
// stopping, which would look like a truncated file.
type limitedReadCloser struct {
	r         io.Reader
	remaining int64
	close     func() error
	href      string
}

func (l *limitedReadCloser) Read(p []byte) (int, error) {
	if l.remaining < 0 {
		return 0, fmt.Errorf("decompress %s: %w", l.href, ErrTooLarge)
	}
	// Allow one byte past the limit, so reaching exactly the limit is fine but
	// anything beyond it is detected. Compare before adding 1: remaining+1 would
	// overflow for a limit of math.MaxInt64.
	if l.remaining < int64(len(p)) {
		p = p[:l.remaining+1]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	if l.remaining < 0 {
		return n + int(l.remaining), fmt.Errorf("decompress %s: %w", l.href, ErrTooLarge)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		err = decodeError(l.href, err)
	}
	return n, err
}

func (l *limitedReadCloser) Close() error { return l.close() }

// decodeError wraps an error from a decoder, as ErrUnsupported if the data
// may be fine but is over our window cap or uses a filter the library lacks.
func decodeError(href string, err error) error {
	var dict *lzma.ErrDictSize
	if errors.Is(err, zstd.ErrWindowSizeExceeded) || errors.As(err, &dict) ||
		strings.Contains(err.Error(), "unsupported filter") { // the xz library has no error type for it
		return fmt.Errorf("decompress %s: %w: %w", href, ErrUnsupported, err)
	}
	return fmt.Errorf("decompress %s: %w", href, err)
}
