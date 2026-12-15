//go:build integration

package repo

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

var record = flag.Bool("record", false, "download testdata/recorded again from the public mirrors")

var recordURLs = map[string]string{
	"almalinux9": "https://repo.almalinux.org/almalinux/9/BaseOS/x86_64/os/",
	"epel9":      "https://dl.fedoraproject.org/pub/epel/9/Everything/x86_64/",
	"epel10":     "https://dl.fedoraproject.org/pub/epel/10/Everything/x86_64/",
}

const (
	recordFirst   = 15       // packages from the start
	recordCaret   = 5        // and later ones with a "^" in the version, the rarest character
	recordMaxSize = 32 << 10 // bytes per package entry, to keep the fixtures small
)

// TestRecord refreshes the fixtures of TestRecorded*:
//
//	go test -tags integration ./internal/repo -run TestRecord$ -record
//	go test ./internal/repo -run TestRecorded -update
func TestRecord(t *testing.T) {
	if !*record {
		t.Skip("needs -record")
	}
	for name, base := range recordURLs {
		repomd := fetch(t, base+"repodata/repomd.xml")
		doc, err := ReadRepomd(bytes.NewReader(repomd))
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(recordedDir, name, "repodata")
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		save := func(href string, b []byte) {
			if err := os.WriteFile(filepath.Join(dir, path.Base(href)), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, d := range doc.Data {
			switch {
			case d.Type == "primary":
				b := fetch(t, base+d.Location.Href)
				if _, err := d.Checksum.Verify(bytes.NewReader(b), maxDownload); err != nil {
					t.Fatal(err)
				}
				open := trim(t, b, d.Location.Href)
				packed := compress(t, open, d.Location.Href)
				save(d.Location.Href, packed)
				repomd = describePrimary(t, repomd, packed, open)
			case d.Type == "group" && path.Ext(d.Location.Href) != ".xml":
				save(d.Location.Href, fetch(t, base+d.Location.Href))
			}
		}
		save("repomd.xml", repomd)
	}
}

const maxDownload = 64 << 20

func fetch(t *testing.T, url string) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("User-Agent", "rpmguard-tests (+https://github.com/itfightclub/rpmguard)")
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s, %v", url, resp.Status, err)
	}
	return b
}

// trim decompresses a primary and keeps a few packages, byte for byte.
func trim(t *testing.T, packed []byte, href string) []byte {
	t.Helper()
	rc, err := Decompress(bytes.NewReader(packed), href, 8<<30)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	const end = "</package>"
	sc := bufio.NewScanner(rc)
	sc.Buffer(nil, maxElement)
	sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.Index(data, []byte(end)); i >= 0 {
			return i + len(end), data[:i+len(end)], nil
		}
		if atEOF && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	var out bytes.Buffer
	first, caret := 0, 0
	for n := 0; sc.Scan(); n++ {
		entry := sc.Bytes()
		if n == 0 { // the document's start, up to the first package
			i := bytes.Index(entry, []byte("<package "))
			if i < 0 {
				t.Fatalf("%s: no packages", href)
			}
			out.Write(entry[:i])
			entry = entry[i:]
		}
		switch {
		case !bytes.HasSuffix(entry, []byte(end)): // the rest, after the last package
			out.Write(entry)
		case len(entry) > recordMaxSize:
		case first < recordFirst:
			first++
			out.Write(entry)
		case caret < recordCaret && regexp.MustCompile(`<location href="[^"]*\^`).Match(entry):
			caret++
			out.Write(entry)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return replaceOne(t, out.Bytes(), `packages="\d+"`, fmt.Sprintf(`packages="%d"`, first+caret))
}

func compress(t *testing.T, open []byte, href string) []byte {
	t.Helper()
	var b bytes.Buffer
	var w io.WriteCloser
	var err error
	switch path.Ext(href) {
	case ".gz":
		w = gzip.NewWriter(&b)
	case ".xz":
		w, err = xz.NewWriter(&b)
	case ".zst":
		w, err = zstd.NewWriter(&b)
	default:
		t.Fatalf("cannot compress %s", href)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(open); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// describePrimary corrects the sizes and checksums of the primary in
// repomd.xml, and changes nothing else.
func describePrimary(t *testing.T, repomd, packed, open []byte) []byte {
	t.Helper()
	start := bytes.Index(repomd, []byte(`<data type="primary">`))
	if start < 0 {
		t.Fatal("repomd.xml has no primary")
	}
	end := start + bytes.Index(repomd[start:], []byte("</data>"))
	e := repomd[start:end]
	e = replaceOne(t, e, `<checksum type="sha256">\w+<`, fmt.Sprintf(`<checksum type="sha256">%x<`, sha256.Sum256(packed)))
	e = replaceOne(t, e, `<open-checksum type="sha256">\w+<`, fmt.Sprintf(`<open-checksum type="sha256">%x<`, sha256.Sum256(open)))
	e = replaceOne(t, e, `<size>\d+<`, fmt.Sprintf(`<size>%d<`, len(packed)))
	e = replaceOne(t, e, `<open-size>\d+<`, fmt.Sprintf(`<open-size>%d<`, len(open)))
	return []byte(string(repomd[:start]) + string(e) + string(repomd[end:]))
}

func replaceOne(t *testing.T, b []byte, pattern, with string) []byte {
	t.Helper()
	re := regexp.MustCompile(pattern)
	if n := len(re.FindAll(b, -1)); n != 1 {
		t.Fatalf("%s: %d matches, want 1", pattern, n)
	}
	return []byte(re.ReplaceAllString(string(b), strings.ReplaceAll(with, "$", "$$")))
}
