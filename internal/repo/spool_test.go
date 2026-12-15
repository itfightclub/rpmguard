package repo

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"strings"
	"testing"
)

const spoolData = "compressed primary bytes, pretend"

func spoolEntry(data string) Data {
	sum := sha256.Sum256([]byte(data))
	return Data{
		Type:     "primary",
		Checksum: Checksum{Type: "sha256", Value: hex.EncodeToString(sum[:])},
		Location: Location{Href: "repodata/abc-primary.xml.gz"},
		Size:     int64(len(data)),
	}
}

// assertEmpty fails if dir holds anything: Spool must never leave files behind.
func assertEmpty(t *testing.T, dir, when string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 0 {
		t.Errorf("%s: temp dir holds %d entries (first %q), want none", when, len(ents), ents[0].Name())
	}
}

func TestSpoolVerified(t *testing.T) {
	dir := t.TempDir()
	f, err := Spool(strings.NewReader(spoolData), spoolEntry(spoolData), dir, 1<<20)
	if err != nil {
		t.Fatalf("Spool: %v", err)
	}
	if runtime.GOOS != "windows" {
		// Unlinked straight away, so even a killed process leaves nothing.
		assertEmpty(t, dir, "while open")
	}
	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != spoolData {
		t.Errorf("data = %q, want %q", got, spoolData)
	}
	if err := f.Close(); err != nil {
		t.Errorf("Close error = %v, want nil", err)
	}
	assertEmpty(t, dir, "after Close")
}

func TestSpoolSizeMismatch(t *testing.T) {
	d := spoolEntry(spoolData)
	for name, data := range map[string]string{
		"longer":  spoolData + "x",
		"shorter": spoolData[:len(spoolData)-1],
		"empty":   "",
	} {
		dir := t.TempDir()
		_, err := Spool(strings.NewReader(data), d, dir, 1<<20)
		if !errors.Is(err, ErrSizeMismatch) {
			t.Errorf("%s: error = %v, want ErrSizeMismatch", name, err)
		}
		assertEmpty(t, dir, name)
	}
}

func TestSpoolChecksumMismatch(t *testing.T) {
	dir := t.TempDir()
	d := spoolEntry(spoolData)
	data := strings.Replace(spoolData, "pretend", "PRETEND", 1) // same length
	_, err := Spool(strings.NewReader(data), d, dir, 1<<20)
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Errorf("error = %v, want ErrChecksumMismatch", err)
	}
	assertEmpty(t, dir, "after mismatch")
}

func TestSpoolReadError(t *testing.T) {
	dir := t.TempDir()
	boom := errors.New("connection reset")
	r := io.MultiReader(strings.NewReader("abc"), errReader{boom})
	_, err := Spool(r, spoolEntry(spoolData), dir, 1<<20)
	if !errors.Is(err, boom) || errors.Is(err, ErrChecksumMismatch) || errors.Is(err, ErrSizeMismatch) {
		t.Errorf("error = %v, want %v and not a mismatch", err, boom)
	}
	assertEmpty(t, dir, "after read error")
}

// Old repomd files can omit <size>. Then maxBytes is the only cap, and the
// checksum is still verified.
func TestSpoolSizeUnknown(t *testing.T) {
	d := spoolEntry(spoolData)
	d.Size = 0

	dir := t.TempDir()
	f, err := Spool(strings.NewReader(spoolData), d, dir, int64(len(spoolData)))
	if err != nil {
		t.Fatalf("Spool at exactly maxBytes: %v", err)
	}
	_ = f.Close()

	_, err = Spool(strings.NewReader(spoolData), d, dir, int64(len(spoolData)-1))
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("over maxBytes: error = %v, want ErrTooLarge", err)
	}
	assertEmpty(t, dir, "size unknown")
}

func TestSpoolDeclaredSizeOverLimit(t *testing.T) {
	dir := t.TempDir()
	d := spoolEntry(spoolData)
	_, err := Spool(strings.NewReader(spoolData), d, dir, d.Size-1)
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("error = %v, want ErrTooLarge", err)
	}
	assertEmpty(t, dir, "declared size over limit")
}

func TestSpoolBadInput(t *testing.T) {
	dir := t.TempDir()
	check := func(name string, d Data, maxBytes int64, want string) {
		t.Helper()
		_, err := Spool(strings.NewReader(spoolData), d, dir, maxBytes)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want one containing %q", name, err, want)
		}
	}
	d := spoolEntry(spoolData)
	d.Checksum.Type = "crc32"
	check("unknown checksum", d, 1<<20, `unsupported checksum type "crc32"`)
	d = spoolEntry(spoolData)
	d.Size = -5
	check("negative size", d, 1<<20, "is negative")
	check("maxBytes 0", spoolEntry(spoolData), 0, "must be > 0")
	assertEmpty(t, dir, "bad input")
}

// A download cut short (Content-Length promised more) is "could not read",
// not a size mismatch.
func TestSpoolUnexpectedEOF(t *testing.T) {
	dir := t.TempDir()
	r := io.MultiReader(strings.NewReader(spoolData[:5]), errReader{io.ErrUnexpectedEOF})
	_, err := Spool(r, spoolEntry(spoolData), dir, 1<<20)
	if !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, ErrSizeMismatch) || errors.Is(err, ErrChecksumMismatch) {
		t.Errorf("error = %v, want io.ErrUnexpectedEOF and not a mismatch", err)
	}
	assertEmpty(t, dir, "after unexpected EOF")
}

type panicReader struct{}

func (panicReader) Read([]byte) (int, error) { panic("reader bug") }

// A panic while copying must still close the temp file (and on Windows
// remove it): the cleanup used to run only when err != nil (M2 review).
func TestSpoolPanicClosesFile(t *testing.T) {
	countFDs := func() int {
		ents, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Skip("no /proc/self/fd on this system")
		}
		return len(ents)
	}
	dir := t.TempDir()
	before := countFDs()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("Spool did not pass the panic on")
			}
		}()
		_, _ = Spool(panicReader{}, spoolEntry(spoolData), dir, 1<<20)
	}()
	if after := countFDs(); after != before {
		t.Errorf("open file descriptors = %d after the panic, want %d", after, before)
	}
	assertEmpty(t, dir, "after panic")
}

// maxBytes of math.MaxInt64 must not overflow the "one byte over" probe
// (the same bug Decompress had): the file must still be read in full.
func TestSpoolHugeLimit(t *testing.T) {
	d := spoolEntry(spoolData)
	d.Size = 0
	f, err := Spool(strings.NewReader(spoolData), d, t.TempDir(), math.MaxInt64)
	if err != nil {
		t.Fatalf("Spool: %v", err)
	}
	defer f.Close()
	got, err := io.ReadAll(f)
	if err != nil || string(got) != spoolData {
		t.Errorf("data = %q, %v, want %q, nil", got, err, spoolData)
	}
}

// Like dnf: md5 is compared, and no checksum at all is accepted.
func TestSpoolLikeDnf(t *testing.T) {
	d := spoolEntry(spoolData)
	for name, sum := range map[string]Checksum{
		"md5": {Type: "md5", Value: fmt.Sprintf("%x", md5.Sum([]byte(spoolData)))}, "none": {}, "no value": {Type: "sha256"},
	} {
		d.Checksum = sum
		f, err := Spool(strings.NewReader(spoolData), d, t.TempDir(), 1<<20)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		_ = f.Close()
	}
	d.Checksum = Checksum{Type: "md5", Value: strings.Repeat("0", 32)}
	if _, err := Spool(strings.NewReader(spoolData), d, t.TempDir(), 1<<20); !errors.Is(err, ErrChecksumMismatch) {
		t.Errorf("wrong md5: error = %v, want ErrChecksumMismatch", err)
	}
}
