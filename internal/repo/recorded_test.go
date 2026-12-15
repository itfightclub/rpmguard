package repo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itfightclub/rpmguard/internal/golden"
)

// recordedDir holds metadata recorded from public repositories; see the
// README there for what was changed. TestRecord (build tag integration)
// refreshes it.
const recordedDir = "testdata/recorded"

// Each kind of compression, as real repositories use it.
var recordedRepos = []struct{ name, suffix string }{
	{"almalinux9", ".gz"}, {"epel9", ".xz"}, {"epel10", ".zst"},
}

func readRecorded(t *testing.T, name string) Repomd {
	t.Helper()
	f, err := os.Open(filepath.Join(recordedDir, name, "repodata", "repomd.xml"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	doc, err := ReadRepomd(f)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func spoolRecorded(t *testing.T, name string, d Data) *SpooledFile {
	t.Helper()
	f, err := os.Open(filepath.Join(recordedDir, name, filepath.FromSlash(d.Location.Href)))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s, err := Spool(f, d, t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// Real metadata goes through the whole chain: repomd.xml, size and checksum,
// decompression, every package.
func TestRecordedPrimary(t *testing.T) {
	for _, r := range recordedRepos {
		t.Run(r.name, func(t *testing.T) {
			d, ok := readRecorded(t, r.name).Primary()
			if !ok || !strings.HasSuffix(d.Location.Href, r.suffix) {
				t.Fatalf("primary = %q, %v; want a %s file", d.Location.Href, ok, r.suffix)
			}
			p, err := LoadPrimary(t.Context(), spoolRecorded(t, r.name, d), d, 1<<24, false)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			var got strings.Builder
			err = p.Packages(func(p Package) error {
				fmt.Fprintf(&got, "%s %d %s %s:%s\n", p.NEVRA(), p.Size, p.Path, p.ChecksumType, p.Checksum)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			golden.Assert(t, "recorded/"+r.name, []byte(got.String()))
		})
	}
}

// The group files are exactly what the mirror served, so these streams come
// from the real compressors, not from the Go libraries that read them.
func TestRecordedOriginals(t *testing.T) {
	for _, r := range recordedRepos {
		if r.name == "almalinux9" {
			continue // its group file is not compressed
		}
		found := false
		for _, d := range readRecorded(t, r.name).Data {
			if d.Type != "group" {
				continue
			}
			found = true
			if !strings.HasSuffix(d.Location.Href, r.suffix) {
				t.Errorf("%s: group = %q, want a %s file", r.name, d.Location.Href, r.suffix)
			}
			rc, err := Decompress(spoolRecorded(t, r.name, d), d.Location.Href, 1<<24)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := d.OpenChecksum.Verify(rc, 1<<24); err != nil || n != d.OpenSize {
				t.Errorf("%s: group decompressed to %d bytes, %v; want %d", r.name, n, err, d.OpenSize)
			}
			_ = rc.Close()
		}
		if !found {
			t.Errorf("%s: no group file recorded", r.name)
		}
	}
}
