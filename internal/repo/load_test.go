package repo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
)

// loadEntry describes the gzipped form of data, as repomd.xml would.
func loadEntry(t *testing.T, data []byte) (Data, []byte) {
	t.Helper()
	gz := gzipBytes(t, data)
	sum := sha256.Sum256(gz)
	return Data{
		Type:     "primary",
		Checksum: Checksum{Type: "sha256", Value: hex.EncodeToString(sum[:])},
		Location: Location{Href: "repodata/x-primary.xml.gz"},
		Size:     int64(len(gz)),
		OpenSize: int64(len(data)),
	}, gz
}

func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/primary.xml")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLoadPrimary(t *testing.T) {
	dir := t.TempDir()
	d, gz := loadEntry(t, fixture(t))
	p, err := LoadPrimary(bytes.NewReader(gz), d, dir, 1<<20, 1<<20)
	if err != nil {
		t.Fatalf("LoadPrimary: %v", err)
	}
	if p.Count() != 4 {
		t.Errorf("Count() = %d, want 4", p.Count())
	}
	for round := range 2 { // can be read more than once
		n := 0
		if err := p.Packages(func(Package) error { n++; return nil }); err != nil || n != 4 {
			t.Errorf("round %d: Packages visited %d, error %v; want 4, nil", round, n, err)
		}
	}
	stop := errors.New("stop")
	if err := p.Packages(func(Package) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("Packages error = %v, want the visit error", err)
	}
	if err := p.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	assertEmpty(t, dir, "after Close")
}

// <open-size> must match exactly, in both directions.
func TestLoadPrimaryOpenSize(t *testing.T) {
	for _, delta := range []int64{-1, 1} {
		dir := t.TempDir()
		d, gz := loadEntry(t, fixture(t))
		d.OpenSize += delta
		_, err := LoadPrimary(bytes.NewReader(gz), d, dir, 1<<20, 1<<20)
		if !errors.Is(err, ErrSizeMismatch) || errors.Is(err, ErrTooLarge) {
			t.Errorf("open-size off by %d: error = %v, want ErrSizeMismatch only", delta, err)
		}
		assertEmpty(t, dir, "after a wrong open-size")
	}
	// Older repomd files can omit it: nothing to compare.
	d, gz := loadEntry(t, fixture(t))
	d.OpenSize = 0
	p, err := LoadPrimary(bytes.NewReader(gz), d, t.TempDir(), 1<<20, 1<<20)
	if err != nil {
		t.Fatalf("no open-size: %v", err)
	}
	_ = p.Close()
}

func TestLoadPrimaryLimits(t *testing.T) {
	data := fixture(t)
	d, gz := loadEntry(t, data)
	tooSmall := int64(len(data) - 1)
	// Over our own cap is "refused", not "the metadata is wrong".
	for _, openSize := range []int64{d.OpenSize, 0} {
		d.OpenSize = openSize
		_, err := LoadPrimary(bytes.NewReader(gz), d, t.TempDir(), 1<<20, tooSmall)
		if !errors.Is(err, ErrTooLarge) || errors.Is(err, ErrSizeMismatch) {
			t.Errorf("open-size %d: error = %v, want ErrTooLarge only", openSize, err)
		}
	}
	d.OpenSize = -1
	if _, err := LoadPrimary(bytes.NewReader(gz), d, t.TempDir(), 1<<20, 1<<20); err == nil || !strings.Contains(err.Error(), "negative") {
		t.Errorf("negative open-size: error = %v, want one saying so", err)
	}
}

// A bad entry at the very end is reported by LoadPrimary, before the caller
// has acted on any of the good packages in front of it.
func TestLoadPrimaryValidatesFirst(t *testing.T) {
	bad := strings.Replace(string(fixture(t)), "</metadata>", `<package type="rpm"><name>broken</name></package></metadata>`, 1)
	dir := t.TempDir()
	d, gz := loadEntry(t, []byte(bad))
	_, err := LoadPrimary(bytes.NewReader(gz), d, dir, 1<<20, 1<<20)
	if err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("error = %v, want one naming the broken package", err)
	}
	assertEmpty(t, dir, "after a malformed package")
}

func TestLoadPrimaryChecksum(t *testing.T) {
	d, gz := loadEntry(t, fixture(t))
	gz[len(gz)-1] ^= 1
	if _, err := LoadPrimary(bytes.NewReader(gz), d, t.TempDir(), 1<<20, 1<<20); !errors.Is(err, ErrChecksumMismatch) {
		t.Errorf("error = %v, want ErrChecksumMismatch", err)
	}
}
