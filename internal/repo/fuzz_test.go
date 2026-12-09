package repo

import (
	"bytes"
	"os"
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
	f.Add([]byte(`<repomd><data type="primary"><location href="repodata/p.xml.gz"/></data></repomd>`))

	f.Fuzz(func(t *testing.T, data []byte) {
		doc, err := ReadRepomd(bytes.NewReader(data))
		if err != nil {
			return
		}
		_, _ = doc.Primary()
	})
}
