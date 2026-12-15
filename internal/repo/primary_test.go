package repo

import (
	"bytes"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
)

// collect runs ReadPackages and returns what visit received. Tests only: real
// callers must not accumulate packages (CLAUDE.md, "stream, don't accumulate").
func collect(t *testing.T, xml string) ([]Package, error) {
	t.Helper()
	var got []Package
	err := ReadPackages(strings.NewReader(xml), func(p Package) error {
		got = append(got, p)
		return nil
	})
	return got, err
}

func TestReadPackages(t *testing.T) {
	f, err := os.Open("testdata/primary.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var got []Package
	err = ReadPackages(f, func(p Package) error {
		got = append(got, p)
		return nil
	})
	if err != nil {
		t.Fatalf("ReadPackages: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("visited %d packages, want 4", len(got))
	}

	bash := got[0]
	if bash.Name != "bash" {
		t.Errorf("Name = %q, want %q", bash.Name, "bash")
	}
	if bash.Arch != "x86_64" {
		t.Errorf("Arch = %q, want %q", bash.Arch, "x86_64")
	}
	if bash.Epoch != "0" || bash.Version != "5.1.8" || bash.Release != "9.el9" {
		t.Errorf("EVR = %q:%q-%q, want %q:%q-%q", bash.Epoch, bash.Version, bash.Release, "0", "5.1.8", "9.el9")
	}
	if want := "Packages/bash-5.1.8-9.el9.x86_64.rpm"; bash.Path != want {
		t.Errorf("Path = %q, want %q", bash.Path, want)
	}
	if bash.Base != "" {
		t.Errorf("Base = %q, want empty", bash.Base)
	}
	if bash.Size != 1738587 {
		t.Errorf("Size = %d, want 1738587", bash.Size)
	}
	if want := "05dc1b806bd5456d40e3d7f882ead037aaf480c596e83fbfb6ab86be74a2d8d1"; bash.Checksum != want {
		t.Errorf("Checksum = %q, want %q", bash.Checksum, want)
	}
	if bash.ChecksumType != "sha256" {
		t.Errorf("ChecksumType = %q, want %q", bash.ChecksumType, "sha256")
	}

	if nm := got[1]; nm.Epoch != "1" || nm.Size != 2484174 {
		t.Errorf("NetworkManager Epoch, Size = %q, %d, want %q, %d", nm.Epoch, nm.Size, "1", 2484174)
	}

	tz := got[2]
	if want := "https://mirror.example.com/almalinux/9/BaseOS/x86_64/os/"; tz.Base != want {
		t.Errorf("tzdata Base = %q, want %q", tz.Base, want)
	}
	if want := "Packages/tzdata-2026f-1.el9_9.noarch.rpm"; tz.Path != want {
		t.Errorf("tzdata Path = %q, want %q", tz.Path, want)
	}

	src := got[3]
	if src.Arch != "src" {
		t.Errorf("source package Arch = %q, want %q", src.Arch, "src")
	}
	if src.Size != -1 {
		t.Errorf("source package Size = %d, want -1 (no <size> element)", src.Size)
	}
	if src.Checksum != "" || src.ChecksumType != "" {
		t.Errorf("source package Checksum = %q/%q, want empty", src.ChecksumType, src.Checksum)
	}
}

func TestNEVRA(t *testing.T) {
	p := Package{Name: "bash", Epoch: "0", Version: "5.1.8", Release: "9.el9", Arch: "x86_64"}
	if got, want := p.NEVRA(), "bash-5.1.8-9.el9.x86_64"; got != want {
		t.Errorf("NEVRA() = %q, want %q", got, want)
	}

	p.Epoch = ""
	if got, want := p.NEVRA(), "bash-5.1.8-9.el9.x86_64"; got != want {
		t.Errorf("NEVRA() with empty epoch = %q, want %q", got, want)
	}

	nm := Package{Name: "NetworkManager", Epoch: "1", Version: "1.54.4", Release: "3.el9", Arch: "x86_64"}
	if got, want := nm.NEVRA(), "NetworkManager-1:1.54.4-3.el9.x86_64"; got != want {
		t.Errorf("NEVRA() = %q, want %q", got, want)
	}
}

func TestReadPackagesEmpty(t *testing.T) {
	got, err := collect(t, `<metadata xmlns="http://linux.duke.edu/metadata/common" packages="0"></metadata>`)
	if err != nil {
		t.Fatalf("ReadPackages: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("visited %d packages, want 0", len(got))
	}
}

func TestReadPackagesIgnoresUnknownElements(t *testing.T) {
	const xml = `<metadata xmlns="http://linux.duke.edu/metadata/common">
  <future-element><package-like/></future-element>
  <package type="rpm">
    <name>a</name><arch>noarch</arch><version epoch="0" ver="1" rel="1"/>
    <new-field>ignored</new-field>
    <size package="10"/><location href="Packages/a-1-1.noarch.rpm"/>
  </package>
</metadata>`
	got, err := collect(t, xml)
	if err != nil {
		t.Fatalf("ReadPackages: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("visited %d packages, want 1", len(got))
	}
	if got[0].Path != "Packages/a-1-1.noarch.rpm" {
		t.Errorf("Path = %q, want %q", got[0].Path, "Packages/a-1-1.noarch.rpm")
	}
}

func TestReadPackagesVisitErrorStops(t *testing.T) {
	f, err := os.Open("testdata/primary.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	stop := errors.New("stop here")
	calls := 0
	err = ReadPackages(f, func(Package) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) {
		t.Errorf("err = %v, want the error returned by visit", err)
	}
	if calls != 1 {
		t.Errorf("visit called %d times, want 1 (parsing must stop at the first error)", calls)
	}
}

func TestReadPackagesMissingHref(t *testing.T) {
	const xml = `<metadata xmlns="http://linux.duke.edu/metadata/common">
  <package type="rpm"><name>nohref</name><arch>noarch</arch><version epoch="0" ver="1" rel="1"/><size package="10"/><location/></package>
</metadata>`
	got, err := collect(t, xml)
	if err == nil {
		t.Fatal("ReadPackages: got nil error for a package without <location href>")
	}
	if !strings.Contains(err.Error(), "nohref") {
		t.Errorf("err = %q, want it to name the package %q", err, "nohref")
	}
	if len(got) != 0 {
		t.Errorf("visited %d packages, want 0", len(got))
	}
}

func TestReadPackagesInvalidSize(t *testing.T) {
	const xml = `<metadata xmlns="http://linux.duke.edu/metadata/common">
  <package type="rpm"><name>badsize</name><arch>noarch</arch><version epoch="0" ver="1" rel="1"/><size package="12x"/><location href="Packages/b.rpm"/></package>
</metadata>`
	_, err := collect(t, xml)
	if err == nil {
		t.Fatal("ReadPackages: got nil error for a non-numeric size")
	}
	if !strings.Contains(err.Error(), "badsize") {
		t.Errorf("err = %q, want it to name the package %q", err, "badsize")
	}
}

// A download cut off mid-file must be an error, not a silently shorter package
// list; packages read before the cut are still visited.
func TestReadPackagesTruncated(t *testing.T) {
	const xml = `<metadata xmlns="http://linux.duke.edu/metadata/common">
  <package type="rpm"><name>a</name><arch>noarch</arch><version epoch="0" ver="1" rel="1"/><size package="1"/><location href="Packages/a.rpm"/></package>
  <package type="rpm"><name>b</name><size pack`
	got, err := collect(t, xml)
	if err == nil {
		t.Fatal("ReadPackages: got nil error for truncated XML")
	}
	if len(got) != 1 || got[0].Name != "a" {
		t.Errorf("visited %v, want just package a", got)
	}
}

// Truncation exactly between two packages leaves well-formed elements but an
// unclosed <metadata>: still an error.
func TestReadPackagesTruncatedBetweenPackages(t *testing.T) {
	const xml = `<metadata xmlns="http://linux.duke.edu/metadata/common">
  <package type="rpm"><name>a</name><arch>noarch</arch><version epoch="0" ver="1" rel="1"/><size package="1"/><location href="Packages/a.rpm"/></package>
`
	got, err := collect(t, xml)
	if err == nil {
		t.Fatal("ReadPackages: got nil error for metadata without a closing </metadata>")
	}
	if len(got) != 1 || got[0].Name != "a" {
		t.Errorf("visited %v, want just package a", got)
	}
}

// Every cut-off version of a valid file must be an error, including cuts before
// the root element (an empty body, just the <?xml?> line or a comment), which
// otherwise look like a valid repository with no packages.
func TestReadPackagesEveryPrefixIsAnError(t *testing.T) {
	b, err := os.ReadFile("testdata/primary.xml")
	if err != nil {
		t.Fatal(err)
	}
	end := strings.LastIndex(string(b), "</metadata>") + len("</metadata>")
	for i := 0; i < end; i++ {
		if err := ReadPackages(bytes.NewReader(b[:i]), func(Package) error { return nil }); err == nil {
			t.Errorf("first %d of %d bytes: got nil error, want an error", i, end)
		}
	}
	if err := ReadPackages(bytes.NewReader(b), func(Package) error { return nil }); err != nil {
		t.Errorf("complete file: %v", err)
	}
}

// A mirror that answers with an error page must not look like an empty repository.
func TestReadPackagesWrongRootElement(t *testing.T) {
	_, err := collect(t, `<html><body><h1>404 Not Found</h1></body></html>`)
	if err == nil {
		t.Fatal("ReadPackages: got nil error for an HTML page")
	}
	if !strings.Contains(err.Error(), "html") {
		t.Errorf("err = %q, want it to name the unexpected root element", err)
	}
}

// More than one <checksum> or <location> in a package means broken metadata; the
// last one must not silently win (a checksum could end up with the wrong type).
func TestReadPackagesRepeatedElements(t *testing.T) {
	for _, dup := range []string{
		`<checksum type="sha256">AAA</checksum><checksum>BBB</checksum>`,
		`<location href="Packages/a.rpm"/><location href="Packages/b.rpm"/>`,
		`<size package="1"/><size package="2"/>`,
		`<version epoch="0" ver="1" rel="1"/><version epoch="0" ver="2" rel="1"/>`,
	} {
		xml := `<metadata xmlns="http://linux.duke.edu/metadata/common"><package type="rpm">
  <name>dup</name><arch>noarch</arch><version epoch="0" ver="1" rel="1"/>
  <size package="1"/><location href="Packages/a.rpm"/>` + dup + `</package></metadata>`
		// The base element is also present, so each case has at least two of one kind.
		_, err := collect(t, xml)
		if err == nil {
			t.Errorf("%s: got nil error, want an error for the repeated element", dup)
			continue
		}
		if !strings.Contains(err.Error(), "dup") {
			t.Errorf("%s: err = %q, want it to name the package %q", dup, err, "dup")
		}
	}
}

// Only <package> in the primary metadata namespace is a package; an element from
// another namespace that happens to be called "package" is ignored.
func TestReadPackagesForeignNamespaceIgnored(t *testing.T) {
	const xml = `<metadata xmlns="http://linux.duke.edu/metadata/common" xmlns:x="urn:example:other">
  <x:package><location href="evil.rpm"/></x:package>
  <package type="rpm"><name>a</name><arch>noarch</arch><version epoch="0" ver="1" rel="1"/>
    <size package="1"/><location href="Packages/a.rpm"/></package>
</metadata>`
	got, err := collect(t, xml)
	if err != nil {
		t.Fatalf("ReadPackages: %v", err)
	}
	if len(got) != 1 || got[0].Path != "Packages/a.rpm" {
		t.Errorf("visited %v, want only Packages/a.rpm", got)
	}
}

func TestReadPackagesWrongRootNamespace(t *testing.T) {
	_, err := collect(t, `<metadata xmlns="urn:example:other"></metadata>`)
	if err == nil {
		t.Fatal("ReadPackages: got nil error for <metadata> in the wrong namespace")
	}
}

// Name, arch, version and release are required: every RPM has them and
// createrepo_c always writes them. Epoch is optional.
func TestReadPackagesRequiredFields(t *testing.T) {
	full := map[string]string{
		"name":    `<name>req</name>`,
		"arch":    `<arch>noarch</arch>`,
		"version": `<version epoch="0" ver="1" rel="1"/>`,
	}
	for _, missing := range []string{"name", "arch", "version", "ver", "rel"} {
		parts := ""
		for _, k := range []string{"name", "arch", "version"} {
			if k == missing {
				continue
			}
			parts += full[k]
		}
		switch missing {
		case "ver":
			parts = `<name>req</name><arch>noarch</arch><version epoch="0" rel="1"/>`
		case "rel":
			parts = `<name>req</name><arch>noarch</arch><version epoch="0" ver="1"/>`
		}
		xml := `<metadata xmlns="http://linux.duke.edu/metadata/common"><package type="rpm">` + parts +
			`<size package="1"/><location href="Packages/req.rpm"/></package></metadata>`
		_, err := collect(t, xml)
		if err == nil {
			t.Errorf("missing %s: got nil error", missing)
			continue
		}
		// Without a name, the error must still identify the package, by its href.
		if want := "req"; !strings.Contains(err.Error(), want) {
			t.Errorf("missing %s: err = %q, want it to identify the package", missing, err)
		}
	}

	noEpoch := `<metadata xmlns="http://linux.duke.edu/metadata/common"><package type="rpm">
  <name>e</name><arch>noarch</arch><version ver="1" rel="1"/><size package="1"/><location href="Packages/e.rpm"/>
</package></metadata>`
	got, err := collect(t, noEpoch)
	if err != nil {
		t.Fatalf("package without epoch: %v", err)
	}
	if got[0].NEVRA() != "e-1-1.noarch" {
		t.Errorf("NEVRA() = %q, want %q", got[0].NEVRA(), "e-1-1.noarch")
	}
}

// A leading "+" never appears in real repositories but is unambiguous; it is
// accepted on purpose rather than by accident.
func TestReadPackagesSizeWithPlusSign(t *testing.T) {
	got, err := collect(t, `<metadata xmlns="http://linux.duke.edu/metadata/common"><package type="rpm">
  <name>p</name><arch>noarch</arch><version epoch="0" ver="1" rel="1"/><size package="+5"/><location href="Packages/p.rpm"/>
</package></metadata>`)
	if err != nil {
		t.Fatalf("ReadPackages: %v", err)
	}
	if got[0].Size != 5 {
		t.Errorf("Size = %d, want 5", got[0].Size)
	}
}

// createrepo_c always writes UTF-8; anything else fails with a message a user can act on.
func TestReadPackagesNonUTF8(t *testing.T) {
	_, err := collect(t, `<?xml version="1.0" encoding="ISO-8859-1"?><metadata xmlns="http://linux.duke.edu/metadata/common"></metadata>`)
	if err == nil {
		t.Fatal("ReadPackages: got nil error for ISO-8859-1 metadata")
	}
	if !strings.Contains(err.Error(), "must be UTF-8") {
		t.Errorf("err = %q, want a message saying the metadata must be UTF-8", err)
	}
}

// libsolv refuses the whole primary for a checksum it can't read, so dnf
// can't use the repository at all (ADR 0007).
func TestReadPackagesBadChecksum(t *testing.T) {
	hex64 := strings.Repeat("a", 64)
	for elem, ok := range map[string]bool{
		"": true, // none
		`<checksum type="sha256" pkgid="YES">` + hex64 + `</checksum>`:       true,
		`<checksum type="SHA256">` + strings.ToUpper(hex64) + `</checksum>`:  true,
		`<checksum type="bogus">` + hex64 + `</checksum>`:                    false,
		`<checksum>` + hex64 + `</checksum>`:                                 false,
		`<checksum type="sha256">` + strings.Repeat("z", 64) + `</checksum>`: false,
		`<checksum type="sha256">` + hex64[1:] + `</checksum>`:               false,
		`<checksum type="sha256">` + hex64 + ` </checksum>`:                  false,
	} {
		_, err := collect(t, `<metadata xmlns="http://linux.duke.edu/metadata/common"><package type="rpm">
<name>a</name><arch>noarch</arch><version ver="1" rel="1"/>`+elem+`<location href="a.rpm"/></package></metadata>`)
		if (err == nil) != ok {
			t.Errorf("%q: error = %v, want ok = %v", elem, err, ok)
		}
	}
}

// encoding/xml keeps a whole run of text in memory, so a tiny compressed
// file could use gigabytes.
func TestReadPackagesHugeText(t *testing.T) {
	r := io.MultiReader(strings.NewReader(`<metadata xmlns="http://linux.duke.edu/metadata/common">`),
		io.LimitReader(spaces{}, 4*maxElement), strings.NewReader(`</metadata>`))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err := ReadPackages(r, func(Package) error { return nil })
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("error = %v, want ErrTooLarge", err)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 8*maxElement {
		t.Errorf("allocated %d MiB", used>>20)
	}
}

type spaces struct{}

func (spaces) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}
