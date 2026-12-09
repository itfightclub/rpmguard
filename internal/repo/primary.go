package repo

import (
	"encoding/xml"
	"io"
)

// stream package entries from primary metadata rather than loading the whole document.

func ReadPackages(r io.Reader, visit func(Package) error) error {
	dec := xml.NewDecoder(r)

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		// Detect a package element, decode one package, then call visit
		_ = tok
	}
}

// The visit callback lets the caller check each package as it is parsed,
// without accumulating every entry in a slice. Later, repomd.go can open
// or fetch the primary metadata and wrap its reader in gzip.NewReader when appropriate.
