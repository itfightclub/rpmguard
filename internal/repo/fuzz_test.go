package repo

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Fuzz tests: random input must never panic, and anything the parsers accept
// must satisfy the invariants the checkers rely on. Run longer with e.g.
//
//	go test ./internal/repo -run '^$' -fuzz FuzzReadPackages -fuzztime 60s
//
// Failing inputs are saved under testdata/fuzz/ and then run as normal tests.

func FuzzReadPackages(f *testing.F) {
	if b, err := os.ReadFile("testdata/primary.xml"); err == nil {
		f.Add(b)
	}
	f.Add([]byte(`<metadata packages="0"></metadata>`))
	f.Add([]byte(`<metadata><package><name>a</name><size package="1"/><location href="a.rpm"/></package></metadata>`))
	f.Add([]byte(`<metadata><package><location xml:base="https://mirror.example.com/" href="a.rpm"/></package></metadata>`))
	f.Add([]byte(`<metadata><package><size package="-5"/><location href="a.rpm"/></package></metadata>`))
	f.Add([]byte(`<metadata><package><location href="a.rpm"/></package>`))

	f.Fuzz(func(t *testing.T, data []byte) {
		ok := func(Package) error { return nil }

		// A document that ends with </metadata> and parses must fail once its
		// last byte is cut off: truncation never looks like success.
		trimmed := bytes.TrimRight(data, " \t\r\n")
		if bytes.HasSuffix(trimmed, []byte("</metadata>")) && ReadPackages(bytes.NewReader(data), ok) == nil {
			if ReadPackages(bytes.NewReader(trimmed[:len(trimmed)-1]), ok) == nil {
				t.Errorf("truncated input parsed without error: %q", trimmed[:len(trimmed)-1])
			}
		}

		_ = ReadPackages(bytes.NewReader(data), func(p Package) error {
			if p.Path == "" {
				t.Errorf("visited a package with an empty Path: %+v", p)
			}
			if p.Size < -1 {
				t.Errorf("visited a package with Size %d, want >= -1", p.Size)
			}
			if p.Checksum == "" && p.ChecksumType != "" {
				t.Errorf("ChecksumType %q set without a Checksum", p.ChecksumType)
			}
			return nil
		})
	})
}

func FuzzReadRepomd(f *testing.F) {
	if b, err := os.ReadFile("testdata/repomd.xml"); err == nil {
		f.Add(b)
	}
	for _, r := range recordedRepos {
		b, err := os.ReadFile(filepath.Join(recordedDir, r.name, "repodata", "repomd.xml"))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Add([]byte(`<repomd><data type="primary"><location href="repodata/p.xml.gz"/></data></repomd>`))

	f.Fuzz(func(t *testing.T, data []byte) {
		doc, err := ReadRepomd(bytes.NewReader(data))
		if err != nil {
			return
		}
		_, _ = doc.Primary()
	})
}
