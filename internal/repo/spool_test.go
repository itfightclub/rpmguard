package repo

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	d := spoolEntry(spoolData)
	d.Checksum.Type = "md5"
	if _, err := Spool(strings.NewReader(spoolData), d, dir, 1<<20); err == nil {
		t.Error("md5 checksum: error = nil, want an error")
	}
	d = spoolEntry(spoolData)
	d.Size = -5
	if _, err := Spool(strings.NewReader(spoolData), d, dir, 1<<20); err == nil {
		t.Error("negative size: error = nil, want an error")
	}
	if _, err := Spool(strings.NewReader(spoolData), spoolEntry(spoolData), dir, 0); err == nil {
		t.Error("maxBytes 0: error = nil, want an error")
	}
	assertEmpty(t, dir, "bad input")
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
