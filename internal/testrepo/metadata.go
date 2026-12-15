package testrepo

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/itfightclub/rpmguard/internal/repo"
)

// Where Metadata puts its files.
const (
	RepomdPath  = "repodata/repomd.xml"
	PrimaryPath = "repodata/primary.xml.gz"
	OtherPath   = "repodata/filelists.xml.gz" // listed, but not a real one
	Revision    = "1765360000"
)

// Metadata returns a valid repomd.xml and gzipped primary.xml listing pkgs,
// and a filelists file, by path.
func Metadata(t testing.TB, pkgs ...repo.Package) map[string][]byte {
	t.Helper()
	var primary bytes.Buffer
	fmt.Fprintf(&primary, "<metadata xmlns=\"http://linux.duke.edu/metadata/common\" packages=\"%d\">\n", len(pkgs))
	for _, p := range pkgs {
		base, size := "", ""
		if p.Base != "" {
			base = fmt.Sprintf(" xml:base=\"%s\"", escape(p.Base))
		}
		if p.Size >= 0 {
			size = fmt.Sprintf("<size package=\"%d\"/>", p.Size)
		}
		fmt.Fprintf(&primary, "<package type=\"rpm\"><name>%s</name><arch>%s</arch><version epoch=\"0\" ver=\"%s\" rel=\"%s\"/>%s<location%s href=\"%s\"/></package>\n",
			escape(p.Name), escape(p.Arch), escape(p.Version), escape(p.Release), size, base, escape(p.Path))
	}
	primary.WriteString("</metadata>\n")

	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	if _, err := w.Write(primary.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	other := []byte("filelists")
	repomd := fmt.Sprintf(`<repomd xmlns="http://linux.duke.edu/metadata/repo">
<revision>%s</revision>
<data type="primary"><checksum type="sha256">%x</checksum><location href="%s"/><size>%d</size><open-size>%d</open-size></data>
<data type="filelists"><checksum type="sha256">00</checksum><location href="%s"/><size>%d</size></data>
</repomd>
`, Revision, sha256.Sum256(gz.Bytes()), PrimaryPath, gz.Len(), primary.Len(), OtherPath, len(other))
	return map[string][]byte{RepomdPath: []byte(repomd), PrimaryPath: gz.Bytes(), OtherPath: other}
}

func escape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s)) // a Buffer never fails
	return b.String()
}

// Publish serves metadata listing pkgs, and each package file with its
// listed size. Use Handle afterwards to break something.
func (r *Repo) Publish(t testing.TB, pkgs ...repo.Package) {
	t.Helper()
	for path, content := range Metadata(t, pkgs...) {
		r.Handle(path, Content(content))
	}
	for _, p := range pkgs {
		if p.Base == "" && p.Size >= 0 {
			r.AddFile(p.Path, p.Size)
		}
	}
}

// WriteDir writes the same repository to a new temporary directory.
func WriteDir(t testing.TB, pkgs ...repo.Package) string {
	t.Helper()
	root := t.TempDir()
	files := Metadata(t, pkgs...)
	for _, p := range pkgs {
		files[p.Path] = make([]byte, max(p.Size, 0))
	}
	for path, content := range files {
		name := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Content answers 200 with body.
func Content(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }
}
