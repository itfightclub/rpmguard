package repo

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// commonNamespace is the default namespace of primary.xml. The root <metadata>
// and each <package> must be in it; same-named elements from other namespaces
// are not packages.
const commonNamespace = "http://linux.duke.edu/metadata/common"

// xmlPackage is the subset of a primary.xml <package> element that rpmguard
// decodes. Everything else, including the large <format> block with file lists
// and dependencies, is skipped by DecodeElement. Child tags omit the namespace,
// like repomd.go.
//
// Every field is a slice so that a repeated element is detected instead of the
// last one silently winning: real metadata has exactly one of each.
type xmlPackage struct {
	Name     []string      `xml:"name"`
	Arch     []string      `xml:"arch"`
	Version  []xmlVersion  `xml:"version"`
	Checksum []xmlChecksum `xml:"checksum"`
	Size     []xmlSize     `xml:"size"`
	Location []xmlLocation `xml:"location"`
}

type xmlVersion struct {
	Epoch string `xml:"epoch,attr"`
	Ver   string `xml:"ver,attr"`
	Rel   string `xml:"rel,attr"`
}

type xmlChecksum struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

type xmlSize struct {
	// A string, not int64, so a missing attribute ("" -> size unknown) can be
	// told apart from an invalid one (an error).
	Package string `xml:"package,attr"`
}

type xmlLocation struct {
	Href string `xml:"href,attr"`
	// The "xml:" prefix always maps to this namespace, so this is how
	// encoding/xml names the xml:base attribute.
	Base string `xml:"http://www.w3.org/XML/1998/namespace base,attr"`
}

// ErrPackageCount means the number of packages isn't the one the metadata
// declares. dnf doesn't look at it.
var ErrPackageCount = errors.New("wrong package count in the primary metadata")

// ReadPackages streams the <package> entries of primary metadata (already
// decompressed) and calls visit once per package, in document order. It holds
// one package at a time, so memory use doesn't grow with the repository.
//
// It stops at, and returns, the first error from visit unchanged. These are also
// errors, because a broken or cut-off download must never look like a valid,
// shorter package list:
//   - malformed or truncated XML, including an empty body;
//   - a root element other than <metadata> in the primary namespace;
//   - a non-UTF-8 encoding (ErrUnsupported);
//   - a packages="N" attribute on the root that isn't the number of packages
//     (ErrPackageCount, only after every package was visited);
//   - a package without exactly one name, arch, version (ver and rel) and
//     <location href>, with a repeated element, or with an invalid size.
func ReadPackages(r io.Reader, visit func(Package) error) error {
	budget := &budgetReader{r: r, left: maxElement}
	br := bufio.NewReader(budget)
	if head, _ := br.Peek(2); isUTF16(head) { // a read error comes back below
		return fmt.Errorf("%w: encoding UTF-16: primary metadata must be UTF-8", ErrUnsupported)
	}
	dec := xml.NewDecoder(br)
	// Called only when the XML declares a non-UTF-8 encoding.
	dec.CharsetReader = func(label string, _ io.Reader) (io.Reader, error) {
		return nil, fmt.Errorf("%w: encoding %q: primary metadata must be UTF-8", ErrUnsupported, label)
	}
	n := 0           // packages seen, for error messages
	declared := ""   // packages="N" on the root
	sawRoot := false // an empty or cut-off file may have no root element at all

	for {
		budget.left = maxElement
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			if !sawRoot {
				return errors.New("no <metadata> element: empty or truncated primary metadata")
			}
			if declared != "" && !sameCount(declared, n) {
				return fmt.Errorf("%w: it says it lists %.20q, but has %d", ErrPackageCount, declared, n)
			}
			return nil
		}
		if err != nil && strings.HasPrefix(err.Error(), "xml: unsupported version") { // XML 1.1; no error type
			return fmt.Errorf("%w: %w", ErrUnsupported, err)
		}
		if err != nil {
			return fmt.Errorf("reading primary metadata after %d packages: %w", n, err)
		}

		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if !sawRoot {
			// An error page or the wrong file must not look like an empty repository.
			if start.Name.Local != "metadata" || start.Name.Space != commonNamespace {
				return fmt.Errorf("not primary metadata: root element is <%s> in namespace %q, want <metadata> in %q",
					start.Name.Local, start.Name.Space, commonNamespace)
			}
			sawRoot = true
			for _, a := range start.Attr {
				if a.Name.Space == "" && a.Name.Local == "packages" {
					declared = strings.TrimSpace(a.Value)
				}
			}
			continue
		}
		if start.Name.Local != "package" || start.Name.Space != commonNamespace {
			continue // unknown or foreign elements are ignored
		}
		n++

		// DecodeElement reads from this start element to its matching end
		// element, filling only the fields xmlPackage declares.
		var xp xmlPackage
		if err := dec.DecodeElement(&xp, &start); err != nil {
			return fmt.Errorf("reading package %d: %w", n, err)
		}

		p, err := xp.toPackage()
		if err != nil {
			return fmt.Errorf("package %d (%s): %w", n, xp.describe(), err)
		}
		if err := visit(p); err != nil {
			return err
		}
	}
}

func sameCount(declared string, n int) bool {
	d, err := strconv.Atoi(declared)
	return err == nil && d == n
}

// maxElement caps one element or run of text in the primary metadata:
// encoding/xml keeps it in memory, and a few hundred compressed bytes can
// hold gigabytes of spaces. The largest package in
// AlmaLinux 9 BaseOS takes 1.2 MB (2026-12-15).
const maxElement = 16 << 20

var errElementTooLarge = fmt.Errorf("one element is over %d bytes: %w", maxElement, ErrTooLarge)

// isUTF16 reports whether head starts with a UTF-16 byte order mark.
func isUTF16(head []byte) bool {
	return bytes.HasPrefix(head, []byte{0xff, 0xfe}) || bytes.HasPrefix(head, []byte{0xfe, 0xff})
}

// budgetReader fails with ErrTooLarge once left bytes have been read.
type budgetReader struct {
	r    io.Reader
	left int64
}

func (b *budgetReader) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, errElementTooLarge
	}
	n, err := b.r.Read(p)
	b.left -= int64(n)
	return n, err
}

func (xp xmlPackage) toPackage() (Package, error) {
	for _, c := range []struct {
		elem  string
		count int
	}{
		{"name", len(xp.Name)}, {"arch", len(xp.Arch)}, {"version", len(xp.Version)},
		{"checksum", len(xp.Checksum)}, {"size", len(xp.Size)}, {"location", len(xp.Location)},
	} {
		if c.count > 1 {
			return Package{}, fmt.Errorf("%d <%s> elements, want at most one", c.count, c.elem)
		}
	}

	if len(xp.Location) == 0 || xp.Location[0].Href == "" {
		return Package{}, errors.New("no <location href>")
	}
	loc := xp.Location[0]

	// Every RPM has a name, version and release; createrepo_c always writes them
	// and the arch. The epoch is optional.
	if len(xp.Name) == 0 || strings.TrimSpace(xp.Name[0]) == "" {
		return Package{}, errors.New("no <name>")
	}
	if len(xp.Arch) == 0 || strings.TrimSpace(xp.Arch[0]) == "" {
		return Package{}, errors.New("no <arch>")
	}
	if len(xp.Version) == 0 || xp.Version[0].Ver == "" || xp.Version[0].Rel == "" {
		return Package{}, errors.New("no <version ver rel>")
	}
	v := xp.Version[0]

	size := int64(-1) // no size in the metadata: reported as "size unknown"
	if len(xp.Size) == 1 && xp.Size[0].Package != "" {
		s := xp.Size[0].Package
		parsed, err := strconv.ParseInt(s, 10, 64)
		if err != nil || parsed < 0 {
			return Package{}, fmt.Errorf("invalid <size package=%q>", s)
		}
		size = parsed
	}

	checksum, checksumType := "", ""
	if len(xp.Checksum) == 1 {
		// libsolv refuses the whole file for one checksum it can't read, so
		// dnf couldn't use the repository.
		c := Checksum{Type: xp.Checksum[0].Type, Value: xp.Checksum[0].Value}
		if _, err := NewVerifyingReader(nil, c); err != nil || c.Value != strings.TrimSpace(c.Value) {
			return Package{}, fmt.Errorf("invalid %.20q checksum %.140q", c.Type, c.Value)
		}
		checksum, checksumType = c.Value, c.Type
	}

	return Package{
		Name:         strings.TrimSpace(xp.Name[0]),
		Arch:         strings.TrimSpace(xp.Arch[0]),
		Epoch:        v.Epoch,
		Version:      v.Ver,
		Release:      v.Rel,
		Path:         loc.Href,
		Base:         loc.Base,
		Size:         size,
		Checksum:     checksum,
		ChecksumType: checksumType,
	}, nil
}

// describe identifies a package in an error message, even when its metadata is
// incomplete: by name if it has one, else by location.
func (xp xmlPackage) describe() string {
	if len(xp.Name) > 0 && strings.TrimSpace(xp.Name[0]) != "" {
		return strings.TrimSpace(xp.Name[0])
	}
	if len(xp.Location) > 0 && xp.Location[0].Href != "" {
		return xp.Location[0].Href
	}
	return "unnamed"
}
