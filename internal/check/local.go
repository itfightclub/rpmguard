package check

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/source"
)

// LocalChecker checks package files in a repository on the local disk.
type LocalChecker struct {
	Root string
}

// Check stats pkg.Path under Root and compares the size with pkg.Size.
//
// Path safety comes first: the href must pass source.ParseHref (relative, no
// "..", no other host) before anything touches the disk, and the stat goes
// through an os.Root, so a symlink inside the repository can't lead outside
// it. Relative symlinks that stay within the root are followed; os.Root
// refuses every absolute symlink, even one pointing inside the root, so
// those are Error (a known limitation, documented in the README).
//
// Only "no such file" (fs.ErrNotExist, including a symlink to nothing) is
// Missing. Permission errors, a path component that is a file, a
// non-regular file and a package with xml:base are Error.
func (c *LocalChecker) Check(ctx context.Context, pkg repo.Package) Result {
	res := Result{Package: pkg, Size: -1}
	fail := func(err error) Result {
		res.Status, res.Err = Error, err
		return res
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if pkg.Base != "" {
		return fail(badBase(pkg.Base, "a package stored elsewhere can't be checked in a local repository"))
	}
	u, err := source.ParseHref(pkg.Path)
	if err != nil {
		return fail(err)
	}
	name := filepath.FromSlash(u.Path)

	// One os.Root per check costs an extra open per package; that's small
	// next to the stat, and keeps LocalChecker a plain struct that is safe
	// for concurrent use.
	root, err := os.OpenRoot(c.Root)
	if err != nil {
		return fail(fmt.Errorf("open repository directory: %w", err))
	}
	defer root.Close()

	fi, err := root.Stat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		res.Status = Missing
		return res
	case err != nil:
		return fail(err)
	case !fi.Mode().IsRegular():
		return fail(&causeError{
			cause: "not a regular file",
			err:   fmt.Errorf("%s: not a regular file (%s)", pkg.Path, fi.Mode().Type()),
		})
	}

	res.Size = fi.Size()
	switch {
	case pkg.Size < 0:
		res.Status = SizeUnknown
	case res.Size != pkg.Size:
		res.Status = SizeMismatch
	default:
		res.Status = OK
	}
	return res
}
