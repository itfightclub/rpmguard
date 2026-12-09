package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// DirSource reads a repository from a local directory.
type DirSource struct {
	Root string
}

// Open opens href under Root. The href is checked first (see parseHref),
// then everything goes through an os.Root, so a symlink inside the
// repository cannot lead outside it either.
//
// Only regular files are opened, and that is checked before opening:
// opening a FIFO for reading would block until something writes to it.
// (A file swapped for a FIFO between the check and the open could still
// block; for a local directory that is an accepted risk.)
func (d DirSource) Open(ctx context.Context, href string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	u, err := parseHref(href)
	if err != nil {
		return nil, err
	}
	name := filepath.FromSlash(u.Path)
	full := filepath.Join(d.Root, name)

	root, err := os.OpenRoot(d.Root)
	if err != nil {
		// Not ErrNotFound: a missing repository directory is not a missing file.
		return nil, fmt.Errorf("open repository directory: %w", err)
	}
	defer root.Close()

	fi, err := root.Stat(name) // follows symlinks, but only within the root
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w: %w", full, ErrNotFound, err)
		}
		return nil, fmt.Errorf("%s: %w", full, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file (%s)", full, fi.Mode().Type())
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", full, err)
	}
	return f, nil // the open file stays valid after root is closed
}

func (d DirSource) String() string { return d.Root }
