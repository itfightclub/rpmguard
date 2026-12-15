package repo

import (
	"bytes"
	"context"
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

// load is Spool followed by LoadPrimary, as the CLI does it.
func load(gz []byte, d Data, dir string, maxBytes, maxOpenBytes int64) (*PrimaryFile, error) {
	s, err := Spool(bytes.NewReader(gz), d, dir, maxBytes)
	if err != nil {
		return nil, err
	}
	return LoadPrimary(context.Background(), s, d, maxOpenBytes, false)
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
	p, err := load(gz, d, dir, 1<<20, 1<<20)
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
		_, err := load(gz, d, dir, 1<<20, 1<<20)
		if !errors.Is(err, ErrSizeMismatch) || errors.Is(err, ErrTooLarge) {
			t.Errorf("open-size off by %d: error = %v, want ErrSizeMismatch only", delta, err)
		}
		assertEmpty(t, dir, "after a wrong open-size")
	}
	// Older repomd files can omit it: nothing to compare.
	d, gz := loadEntry(t, fixture(t))
	d.OpenSize = 0
	p, err := load(gz, d, t.TempDir(), 1<<20, 1<<20)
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
		_, err := load(gz, d, t.TempDir(), 1<<20, tooSmall)
		if !errors.Is(err, ErrTooLarge) || errors.Is(err, ErrSizeMismatch) || errors.Is(err, ErrMalformed) {
			t.Errorf("open-size %d: error = %v, want ErrTooLarge only", openSize, err)
		}
	}
	d.OpenSize = -1
	if _, err := load(gz, d, t.TempDir(), 1<<20, 1<<20); err == nil || !strings.Contains(err.Error(), "negative") {
		t.Errorf("negative open-size: error = %v, want one saying so", err)
	}
}

// A bad entry at the very end is reported by LoadPrimary, before the caller
// has acted on any of the good packages in front of it.
func TestLoadPrimaryValidatesFirst(t *testing.T) {
	bad := strings.Replace(string(fixture(t)), "</metadata>", `<package type="rpm"><name>broken</name></package></metadata>`, 1)
	dir := t.TempDir()
	d, gz := loadEntry(t, []byte(bad))
	_, err := load(gz, d, dir, 1<<20, 1<<20)
	if !errors.Is(err, ErrMalformed) || !strings.Contains(err.Error(), "broken") {
		t.Errorf("error = %v, want ErrMalformed naming the broken package", err)
	}
	assertEmpty(t, dir, "after a malformed package")
}

func TestLoadPrimaryChecksum(t *testing.T) {
	d, gz := loadEntry(t, fixture(t))
	gz[len(gz)-1] ^= 1
	if _, err := load(gz, d, t.TempDir(), 1<<20, 1<<20); !errors.Is(err, ErrChecksumMismatch) {
		t.Errorf("error = %v, want ErrChecksumMismatch", err)
	}
}

// Verified bytes that can't be read as a package list are broken metadata.
// Something this program refuses or doesn't support is not.
func TestLoadPrimaryMalformed(t *testing.T) {
	const ns = `xmlns="http://linux.duke.edu/metadata/common"`
	for name, tc := range map[string]struct {
		data string
		want error
	}{
		"truncated":          {`<metadata ` + ns + `>`, ErrMalformed},
		"HTML":               {`<html></html>`, ErrMalformed},
		"says 1661, has 0":   {`<metadata ` + ns + ` packages="1661"></metadata>`, ErrMalformed},
		"count not a number": {`<metadata ` + ns + ` packages="many"></metadata>`, ErrMalformed},
		"XML 1.1":            {`<?xml version="1.1"?><metadata ` + ns + `></metadata>`, ErrUnsupported},
		"UTF-16":             {"\xff\xfe<\x00m\x00", ErrUnsupported},
		"encoding":           {`<?xml version="1.0" encoding="latin1"?><metadata ` + ns + `></metadata>`, ErrUnsupported},
	} {
		d, gz := loadEntry(t, []byte(tc.data))
		_, err := load(gz, d, t.TempDir(), 1<<20, 1<<20)
		if !errors.Is(err, tc.want) || (errors.Is(tc.want, ErrUnsupported) && errors.Is(err, ErrMalformed)) {
			t.Errorf("%s: error = %v, want %v", name, err, tc.want)
		}
	}
	d, gz := loadEntry(t, fixture(t))
	d.Location.Href = "repodata/primary.xml.zck"
	if _, err := load(gz, d, t.TempDir(), 1<<20, 1<<20); !errors.Is(err, ErrUnsupported) || errors.Is(err, ErrMalformed) {
		t.Errorf("zck: error = %v, want ErrUnsupported only", err)
	}
	// No count at all is fine.
	d, gz = loadEntry(t, []byte(`<metadata `+ns+`></metadata>`))
	p, err := load(gz, d, t.TempDir(), 1<<20, 1<<20)
	if err != nil {
		t.Fatalf("no packages attribute: %v", err)
	}
	_ = p.Close()
}

// Ctrl-C must work while a huge primary is being copied or parsed.
func TestLoadCanceled(t *testing.T) {
	dir := t.TempDir()
	d, gz := loadEntry(t, fixture(t))
	ctx, cancel := context.WithCancel(context.Background())
	s, err := Spool(WithContext(ctx, bytes.NewReader(gz)), d, dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := LoadPrimary(ctx, s, d, 1<<20, false); !errors.Is(err, context.Canceled) || errors.Is(err, ErrMalformed) {
		t.Errorf("parse: error = %v, want context.Canceled only", err)
	}
	if _, err := Spool(WithContext(ctx, bytes.NewReader(gz)), d, dir, 1<<20); !errors.Is(err, context.Canceled) {
		t.Errorf("copy: error = %v, want context.Canceled", err)
	}
	assertEmpty(t, dir, "after a cancelled load")
}

// A disk error says nothing about the repository, and a failed load must not
// leak the open file (on Windows: the file itself).
func TestLoadPrimaryDiskErrorAndCleanup(t *testing.T) {
	d, gz := loadEntry(t, fixture(t))
	s, err := Spool(bytes.NewReader(gz), d, t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.f.Close() // every read fails from now on
	if _, err := LoadPrimary(t.Context(), s, d, 1<<20, false); err == nil || errors.Is(err, ErrMalformed) {
		t.Errorf("disk error: error = %v, want one that isn't ErrMalformed", err)
	}

	if s, err = Spool(bytes.NewReader(gz), d, t.TempDir(), 1<<20); err != nil {
		t.Fatal(err)
	}
	d.OpenSize++
	if _, err := LoadPrimary(t.Context(), s, d, 1<<20, false); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("error = %v, want ErrSizeMismatch", err)
	}
	if _, err := s.f.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("after a failed load: Stat error = %v, want the file closed", err)
	}
}

// dnf ignores the packages attribute, so a caller can choose to.
func TestLoadPrimaryIgnoreCount(t *testing.T) {
	for _, n := range []string{"1661", "many"} {
		d, gz := loadEntry(t, []byte(strings.Replace(string(fixture(t)), `packages="4"`, `packages="`+n+`"`, 1)))
		s, err := Spool(bytes.NewReader(gz), d, t.TempDir(), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		p, err := LoadPrimary(t.Context(), s, d, 1<<20, true)
		if err != nil {
			t.Fatalf("packages=%q: %v", n, err)
		}
		if err := p.Packages(func(Package) error { return nil }); err != nil || p.Count() != 4 {
			t.Errorf("packages=%q: Packages error %v, Count %d; want nil, 4", n, err, p.Count())
		}
		_ = p.Close()
	}
}

// The compressed file can be small enough for one read while its content is
// huge, so the content side must notice Ctrl-C, too.
func TestLoadCanceledWhileParsing(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<metadata xmlns="http://linux.duke.edu/metadata/common">`)
	for range 20000 {
		b.WriteString(`<package type="rpm"><name>a</name><arch>x</arch><version ver="1" rel="1"/><location href="a.rpm"/></package>`)
	}
	b.WriteString(`</metadata>`)
	d, gz := loadEntry(t, []byte(b.String()))
	s, err := Spool(bytes.NewReader(gz), d, t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(t.Context())
	p := &PrimaryFile{spool: s, href: d.Location.Href, limit: d.OpenSize}
	seen := 0
	_, err = p.read(ctx, func(Package) error {
		if seen++; seen == 10 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || seen > 1000 {
		t.Errorf("error = %v after %d packages, want context.Canceled soon after 10", err, seen)
	}
}

// Our cap on one element is our limit, also when repomd gives an open-size.
func TestLoadPrimaryHugeElement(t *testing.T) {
	d, gz := loadEntry(t, []byte(`<metadata xmlns="http://linux.duke.edu/metadata/common">`+strings.Repeat(" ", 2*maxElement)+`</metadata>`))
	_, err := load(gz, d, t.TempDir(), 1<<20, 1<<30)
	if !errors.Is(err, ErrTooLarge) || errors.Is(err, ErrSizeMismatch) || errors.Is(err, ErrMalformed) {
		t.Errorf("error = %v, want ErrTooLarge only", err)
	}
}
