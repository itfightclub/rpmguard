package repo

import (
	"os"
	"strings"
	"testing"
)

func TestReadRepomd(t *testing.T) {
	f, err := os.Open("testdata/repomd.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	doc, err := ReadRepomd(f)
	if err != nil {
		t.Fatalf("ReadRepomd: %v", err)
	}

	if doc.Revision != "1712345678" {
		t.Errorf("Revision = %q, want %q", doc.Revision, "1712345678")
	}
	if len(doc.Data) != 3 {
		t.Fatalf("len(Data) = %d, want 3", len(doc.Data))
	}

	p, ok := doc.Primary()
	if !ok {
		t.Fatal("Primary() found no primary entry")
	}
	if want := "repodata/aaaa1111-primary.xml.gz"; p.Location.Href != want {
		t.Errorf("Location.Href = %q, want %q", p.Location.Href, want)
	}
	if p.Checksum.Type != "sha256" || p.Checksum.Value != "aaaa1111" {
		t.Errorf("Checksum = %+v, want {Type:sha256 Value:aaaa1111}", p.Checksum)
	}
	if p.Size != 1234 {
		t.Errorf("Size = %d, want 1234", p.Size)
	}
	if p.OpenSize != 5678 {
		t.Errorf("OpenSize = %d, want 5678", p.OpenSize)
	}
	if p.OpenChecksum.Type != "sha256" || p.OpenChecksum.Value != "bbbb2222" {
		t.Errorf("OpenChecksum = %+v, want {Type:sha256 Value:bbbb2222}", p.OpenChecksum)
	}
}

func TestPrimaryMissing(t *testing.T) {
	const xml = `<repomd xmlns="http://linux.duke.edu/metadata/repo">
  <data type="other"><location href="repodata/other.xml.gz"/></data>
</repomd>`

	doc, err := ReadRepomd(strings.NewReader(xml))
	if err != nil {
		t.Fatalf("ReadRepomd: %v", err)
	}
	if _, ok := doc.Primary(); ok {
		t.Error("Primary() reported a primary entry where there is none")
	}
}
