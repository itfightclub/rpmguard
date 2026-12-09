package repo

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// xmlPackage is the subset of a primary.xml <package> element that rpmguard
// decodes. Everything else, including the large <format> block with file lists
// and dependencies, is skipped by DecodeElement. Like repomd.go, the tags omit
// the metadata namespace, so they match http://linux.duke.edu/metadata/common.
type xmlPackage struct {
	Name    string `xml:"name"`
	Arch    string `xml:"arch"`
	Version struct {
		Epoch string `xml:"epoch,attr"`
		Ver   string `xml:"ver,attr"`
		Rel   string `xml:"rel,attr"`
	} `xml:"version"`
	Checksum struct {
		Type  string `xml:"type,attr"`
		Value string `xml:",chardata"`
	} `xml:"checksum"`
	Size struct {
		// A string, not int64, so a missing attribute ("" -> size unknown) can be
		// told apart from an invalid one (an error).
		Package string `xml:"package,attr"`
	} `xml:"size"`
	Location struct {
		Href string `xml:"href,attr"`
		// The "xml:" prefix always maps to this namespace, so this is how
		// encoding/xml names the xml:base attribute.
		Base string `xml:"http://www.w3.org/XML/1998/namespace base,attr"`
	} `xml:"location"`
}

// ReadPackages streams the <package> entries of primary metadata (already
// decompressed) and calls visit once per package, in document order. It holds
// one package at a time, so memory use doesn't grow with the repository.
//
// It stops at, and returns, the first error from visit unchanged. Malformed or
// truncated XML (including an empty body), a root element other than
// <metadata>, a package without <location href>, or an invalid size is also an
// error: a cut-off download must never look like a shorter package list.
func ReadPackages(r io.Reader, visit func(Package) error) error {
	dec := xml.NewDecoder(r)
	n := 0           // packages seen, for error messages
	sawRoot := false // an empty or cut-off file may have no root element at all

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			if !sawRoot {
				return errors.New("no <metadata> element: empty or truncated primary metadata")
			}
			return nil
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
			if start.Name.Local != "metadata" {
				return fmt.Errorf("not primary metadata: root element is <%s>, want <metadata>", start.Name.Local)
			}
			sawRoot = true
			continue
		}
		if start.Name.Local != "package" {
			continue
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

func (xp xmlPackage) toPackage() (Package, error) {
	if xp.Location.Href == "" {
		return Package{}, errors.New("no <location href>")
	}

	size := int64(-1) // no size in the metadata: reported as "size unknown"
	if s := xp.Size.Package; s != "" {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v < 0 {
			return Package{}, fmt.Errorf("invalid <size package=%q>", s)
		}
		size = v
	}

	checksum := strings.TrimSpace(xp.Checksum.Value)
	checksumType := ""
	if checksum != "" {
		checksumType = xp.Checksum.Type
	}

	return Package{
		Name:         xp.Name,
		Arch:         xp.Arch,
		Epoch:        xp.Version.Epoch,
		Version:      xp.Version.Ver,
		Release:      xp.Version.Rel,
		Path:         xp.Location.Href,
		Base:         xp.Location.Base,
		Size:         size,
		Checksum:     checksum,
		ChecksumType: checksumType,
	}, nil
}

// describe names a package in an error message, even if its metadata is incomplete.
func (xp xmlPackage) describe() string {
	if xp.Name == "" {
		return "unnamed"
	}
	return xp.Name
}
