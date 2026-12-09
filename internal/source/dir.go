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
// then opened with os.OpenInRoot, so a symlink inside the repository cannot
// lead outside it either. Only regular files are opened.
func (d DirSource) Open(ctx context.Context, href string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	u, err := parseHref(href)
	if err != nil {
		return nil, err
	}
	name := filepath.FromSlash(u.Path)
	f, err := os.OpenInRoot(d.Root, name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w: %w", filepath.Join(d.Root, name), ErrNotFound, err)
		}
		return nil, fmt.Errorf("%s: %w", filepath.Join(d.Root, name), err)
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = fmt.Errorf("not a regular file (%s)", fi.Mode().Type())
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%s: %w", filepath.Join(d.Root, name), err)
	}
	return f, nil
}

func (d DirSource) String() string { return d.Root }
