package repo

import (
	"encoding/xml"
	"io"
	"strconv"
	"strings"
)

// Read repodata/repomd.xml and find the primary metadata location.
// Only the subset of the document rpmguard needs is decoded; unknown
// elements (timestamp, database_version, ...) are ignored.
//
// Struct tags omit the namespace, so encoding/xml matches these elements in
// any namespace, including the default http://linux.duke.edu/metadata/repo.

type Repomd struct {
	XMLName  xml.Name `xml:"repomd"`
	Revision string   `xml:"revision"`
	Data     []Data   `xml:"data"`
}

// Data is one <data> entry, such as primary, filelists or other.
type Data struct {
	Type     string   `xml:"type,attr"`
	Checksum Checksum `xml:"checksum"`
	Location Location `xml:"location"`
	Size     int64    `xml:"-"` // compressed size; 0 if absent, -1 if not a valid number

	// Size and checksum of the decompressed content.
	OpenSize     int64    `xml:"-"` // like Size
	OpenChecksum Checksum `xml:"open-checksum"`
}

// UnmarshalXML decodes the sizes as text first, so that a bad number is left
// to the caller to judge: dnf doesn't look at them.
func (d *Data) UnmarshalXML(dec *xml.Decoder, start xml.StartElement) error {
	type plain Data // without this method
	x := struct {
		*plain
		SizeText     string `xml:"size"`
		OpenSizeText string `xml:"open-size"`
	}{plain: (*plain)(d)}
	if err := dec.DecodeElement(&x, &start); err != nil {
		return err
	}
	d.Size, d.OpenSize = parseSize(x.SizeText), parseSize(x.OpenSizeText)
	return nil
}

func parseSize(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

type Checksum struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

// Given reports whether there is a checksum at all. It is optional in practice.
func (c Checksum) Given() bool { return strings.TrimSpace(c.Value) != "" }

// Location.Href is relative to the repository root, e.g.
// "repodata/<hash>-primary.xml.gz".
type Location struct {
	Href string `xml:"href,attr"`
	Base string `xml:"http://www.w3.org/XML/1998/namespace base,attr"` // rare; see Package.Base
}

// Primary returns the data entry of type "primary", if there is one.
func (r Repomd) Primary() (Data, bool) {
	for _, d := range r.Data {
		if d.Type == "primary" {
			return d, true
		}
	}
	return Data{}, false
}

func ReadRepomd(r io.Reader) (Repomd, error) {
	dec := xml.NewDecoder(r)
	var doc Repomd
	err := dec.Decode(&doc)
	return doc, err
}
