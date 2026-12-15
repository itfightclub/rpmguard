package repo

import (
	"encoding/xml"
	"io"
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
	Size     int64    `xml:"size"` // compressed size; 0 if absent

	// Size and checksum of the decompressed content.
	OpenSize     int64    `xml:"open-size"` // 0 if absent
	OpenChecksum Checksum `xml:"open-checksum"`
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
