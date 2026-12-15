package repo

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// Compressed fixtures are generated from testdata/primary.xml, so the repo holds no
// opaque binary test files.

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func xzBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zstdBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	w, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	return w.EncodeAll(data, nil)
}

func readFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/primary.xml")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// decompressAll runs Decompress and reads everything, as ReadPackages would.
func decompressAll(data []byte, href string, maxBytes int64) ([]byte, error) {
	rc, err := Decompress(bytes.NewReader(data), href, maxBytes)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func TestDecompressFormats(t *testing.T) {
	plain := readFixture(t)
	bz, err := os.ReadFile("testdata/primary.xml.bz2") // Go can't write bzip2; made with Python's bz2
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		href string
		data []byte
	}{
		{"repodata/abc-primary.xml.gz", gzipBytes(t, plain)},
		{"repodata/abc-primary.xml.xz", xzBytes(t, plain)},
		{"repodata/abc-primary.xml.zst", zstdBytes(t, plain)},
		{"repodata/abc-primary.xml", plain},
		{"repodata/abc-primary.xml.bz2", bz},
	} {
		got, err := decompressAll(c.data, c.href, 1<<20)
		if err != nil {
			t.Errorf("%s: %v", c.href, err)
			continue
		}
		if !bytes.Equal(got, plain) {
			t.Errorf("%s: got %d bytes, want the %d bytes of the fixture", c.href, len(got), len(plain))
		}
	}
}

// The suffix picks the format; the magic bytes must agree. A mismatch usually means
// the mirror is serving the wrong file (or an error page), so it is an error, not a guess.
func TestDecompressMagicMismatch(t *testing.T) {
	gz := gzipBytes(t, readFixture(t))
	for _, href := range []string{"repodata/p.xml.zst", "repodata/p.xml.xz", "repodata/p.xml"} {
		_, err := decompressAll(gz, href, 1<<20)
		if err == nil {
			t.Errorf("%s with gzip content: got nil error", href)
			continue
		}
		if !strings.Contains(err.Error(), "gzip") {
			t.Errorf("%s: err = %q, want it to say the content looks like gzip", href, err)
		}
	}

	html := []byte("<html><body>404</body></html>")
	if _, err := decompressAll(html, "repodata/p.xml.gz", 1<<20); err == nil {
		t.Error("HTML page served as .xml.gz: got nil error")
	}
}

func TestDecompressUnsupportedFormat(t *testing.T) {
	_, err := decompressAll([]byte("whatever"), "repodata/p.xml.lz4", 1<<20)
	if err == nil {
		t.Fatal("got nil error for .lz4")
	}
	if !strings.Contains(err.Error(), "unsupported") {
		t.Errorf("err = %q, want it to say the format is unsupported", err)
	}
}

// A cut-off download must fail while decompressing, never yield shorter XML that
// happens to parse.
func TestDecompressTruncated(t *testing.T) {
	plain := readFixture(t)
	for _, c := range []struct {
		href string
		data []byte
	}{
		{"p.xml.gz", gzipBytes(t, plain)},
		{"p.xml.xz", xzBytes(t, plain)},
		{"p.xml.zst", zstdBytes(t, plain)},
	} {
		for _, cut := range []int{len(c.data) / 2, len(c.data) - 1} {
			if _, err := decompressAll(c.data[:cut], c.href, 1<<20); err == nil {
				t.Errorf("%s cut to %d of %d bytes: got nil error", c.href, cut, len(c.data))
			}
		}
	}
}

func TestDecompressCorrupt(t *testing.T) {
	plain := readFixture(t)
	for _, c := range []struct {
		href string
		data []byte
	}{
		{"p.xml.gz", gzipBytes(t, plain)},
		{"p.xml.xz", xzBytes(t, plain)},
		{"p.xml.zst", zstdBytes(t, plain)},
	} {
		bad := bytes.Clone(c.data)
		bad[len(bad)/2] ^= 0xff // flip one byte in the middle of the compressed stream
		if got, err := decompressAll(bad, c.href, 1<<20); err == nil && bytes.Equal(got, plain) {
			t.Errorf("%s with a flipped byte: decompressed to the original without error", c.href)
		} else if err == nil {
			t.Errorf("%s with a flipped byte: got nil error (and %d bytes of wrong output)", c.href, len(got))
		}
	}
}

// A small file that expands to far more than repomd.xml's open-size must stop at
// the limit, not fill memory or disk.
func TestDecompressLimit(t *testing.T) {
	big := bytes.Repeat([]byte("<metadata/>"), 1<<17) // ~1.4 MB, compresses to a few KB
	for _, c := range []struct {
		href string
		data []byte
	}{
		{"p.xml.gz", gzipBytes(t, big)},
		{"p.xml.xz", xzBytes(t, big)},
		{"p.xml.zst", zstdBytes(t, big)},
		{"p.xml", big},
	} {
		_, err := decompressAll(c.data, c.href, 64<<10)
		if !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: err = %v, want ErrTooLarge", c.href, err)
		}
		if _, err := decompressAll(c.data, c.href, int64(len(big))); err != nil {
			t.Errorf("%s with limit == exact size: %v", c.href, err)
		}
	}
}

func TestDecompressRequiresLimit(t *testing.T) {
	if _, err := Decompress(bytes.NewReader(nil), "p.xml", 0); err == nil {
		t.Error("maxBytes 0: got nil error, want an error (a limit is required)")
	}
}

// The limit arithmetic must not overflow for huge limits.
func TestDecompressHugeLimit(t *testing.T) {
	plain := readFixture(t)
	got, err := decompressAll(plain, "p.xml", math.MaxInt64)
	if err != nil {
		t.Fatalf("maxBytes MaxInt64: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Errorf("got %d bytes, want %d", len(got), len(plain))
	}
}

// Leading whitespace longer than the 8-byte peek is still XML (M2 review).
func TestDecompressLongLeadingWhitespace(t *testing.T) {
	for name, in := range map[string]string{
		"newlines":         strings.Repeat("\n", 9) + "<metadata/>",
		"BOM, then spaces": "\xef\xbb\xbf     <metadata/>",
		"only whitespace":  strings.Repeat(" ", 20),
	} {
		rc, err := Decompress(strings.NewReader(in), "repodata/x-primary.xml", 1<<10)
		if err != nil {
			t.Errorf("%s: Decompress error = %v, want nil", name, err)
			continue
		}
		got, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil || string(got) != in {
			t.Errorf("%s: read %q, %v; want the input unchanged", name, got, err)
		}
	}
	// Non-XML after the whitespace is caught by the parser instead.
	rc, err := Decompress(strings.NewReader(strings.Repeat(" ", 9)+"PK\x03\x04"), "repodata/x-primary.xml", 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if err := ReadPackages(rc, func(Package) error { return nil }); err == nil {
		t.Error("ReadPackages on whitespace + zip bytes: error = nil, want an error")
	}
}

// Compression this program can't decode isn't a broken file, whatever words
// the library uses for it.
func TestDecodeError(t *testing.T) {
	if err := decodeError("x.xz", errors.New("xz: unsupported filter count")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("filter: error = %v, want ErrUnsupported", err)
	}
	if err := decodeError("x.xz", errors.New("xz: checksum error for block")); errors.Is(err, ErrUnsupported) {
		t.Errorf("corrupt: error = %v, must not be ErrUnsupported", err)
	}
}
