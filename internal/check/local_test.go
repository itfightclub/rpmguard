package check

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/source"
)

// writeRPM creates a sparse file of the given size under root.
func writeRPM(t *testing.T, root, rel string, size int64) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func pkg(path string, size int64) repo.Package {
	return repo.Package{Name: "bash", Arch: "x86_64", Version: "5.1.8", Release: "9.el9", Path: path, Size: size}
}

const bashPath = "Packages/b/bash-5.1.8-9.el9.x86_64.rpm"

// check runs one Check and enforces the Result invariants every test relies on.
func check(t *testing.T, c Checker, p repo.Package) Result {
	t.Helper()
	r := c.Check(context.Background(), p)
	if (r.Err != nil) != (r.Status == Error) {
		t.Errorf("Status = %v with Err = %v: Err must be set exactly when Status is Error", r.Status, r.Err)
	}
	if r.Package.Path != p.Path {
		t.Errorf("Package.Path = %q, want %q", r.Package.Path, p.Path)
	}
	return r
}

func TestLocalOK(t *testing.T) {
	root := t.TempDir()
	writeRPM(t, root, bashPath, 1_747_423)
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 1_747_423))
	if r.Status != OK {
		t.Errorf("Status = %v, want %v (Err %v)", r.Status, OK, r.Err)
	}
	if r.Size != 1_747_423 {
		t.Errorf("Size = %d, want 1747423", r.Size)
	}
	if !r.Exists() {
		t.Error("Exists() = false, want true")
	}
}

// Metadata without <size> (Package.Size == -1): the file exists, nothing to compare.
func TestLocalSizeUnknown(t *testing.T) {
	root := t.TempDir()
	writeRPM(t, root, bashPath, 100)
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, -1))
	if r.Status != SizeUnknown {
		t.Errorf("Status = %v, want %v", r.Status, SizeUnknown)
	}
	if r.Size != 100 {
		t.Errorf("Size = %d, want 100", r.Size)
	}
}

func TestLocalSizeMismatch(t *testing.T) {
	root := t.TempDir()
	writeRPM(t, root, bashPath, 99)
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 100))
	if r.Status != SizeMismatch {
		t.Errorf("Status = %v, want %v", r.Status, SizeMismatch)
	}
	if r.Size != 99 {
		t.Errorf("Size = %d, want 99", r.Size)
	}
}

func TestLocalMissing(t *testing.T) {
	root := t.TempDir()
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 100))
	if r.Status != Missing {
		t.Errorf("Status = %v, want %v (Err %v)", r.Status, Missing, r.Err)
	}
	if r.Exists() {
		t.Error("Exists() = true, want false")
	}
}

// Unsafe hrefs are Error, never Missing, and are refused before any stat:
// a file planted at the escaped location must not be found.
func TestLocalUnsafePath(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	writeRPM(t, root, bashPath, 100)
	writeRPM(t, parent, "outside.rpm", 100) // reachable via ../ if the check were missing
	c := &LocalChecker{Root: root}
	for _, href := range []string{
		"../outside.rpm",
		"Packages/../../outside.rpm",
		"%2e%2e/outside.rpm",
		"/etc/passwd",
		filepath.ToSlash(filepath.Join(parent, "outside.rpm")),
		"https://evil.example.com/bash.rpm",
		"",
	} {
		r := check(t, c, pkg(href, 100))
		if r.Status != Error || !errors.Is(r.Err, source.ErrUnsafePath) {
			t.Errorf("href %q: Status = %v, Err = %v; want %v wrapping ErrUnsafePath", href, r.Status, r.Err, Error)
		}
	}
}

// A file whose name really contains "%" is refused, not decoded: decoding
// would stat litA.rpm and report a present package as Missing (M3 review).
func TestLocalPercentInName(t *testing.T) {
	root := t.TempDir()
	writeRPM(t, root, "Packages/lit%41.rpm", 100)
	r := check(t, &LocalChecker{Root: root}, pkg("Packages/lit%41.rpm", 100))
	if r.Status != Error || !errors.Is(r.Err, source.ErrUnsafePath) {
		t.Errorf("Status = %v, Err = %v; want %v wrapping ErrUnsafePath", r.Status, r.Err, Error)
	}
}

func TestLocalSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	writeRPM(t, parent, "outside.rpm", 100)
	writeRPM(t, root, "Packages/placeholder", 0)
	if err := os.Symlink(filepath.Join(parent, "outside.rpm"), filepath.Join(root, "Packages", "link.rpm")); err != nil {
		t.Fatal(err)
	}
	// A symlinked directory that leads out, too.
	if err := os.Symlink(parent, filepath.Join(root, "up")); err != nil {
		t.Fatal(err)
	}
	c := &LocalChecker{Root: root}
	for _, href := range []string{"Packages/link.rpm", "up/outside.rpm"} {
		r := check(t, c, pkg(href, 100))
		if r.Status != Error {
			t.Errorf("href %q: Status = %v, want %v: a symlink out of the root must not be followed", href, r.Status, Error)
		}
	}
}

// A symlink inside the root is followed (mirrors use them for shared files).
func TestLocalSymlinkInside(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	root := t.TempDir()
	writeRPM(t, root, "pool/bash.rpm", 100)
	if err := os.MkdirAll(filepath.Join(root, "Packages", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../pool/bash.rpm", filepath.Join(root, filepath.FromSlash(bashPath))); err != nil {
		t.Fatal(err)
	}
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 100))
	if r.Status != OK {
		t.Errorf("Status = %v, want %v (Err %v)", r.Status, OK, r.Err)
	}
}

// A symlink to nothing: the package file is not there.
func TestLocalDanglingSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "Packages", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("gone.rpm", filepath.Join(root, filepath.FromSlash(bashPath))); err != nil {
		t.Fatal(err)
	}
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 100))
	if r.Status != Missing {
		t.Errorf("Status = %v, want %v (Err %v)", r.Status, Missing, r.Err)
	}
}

func TestLocalNotRegular(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(bashPath)), 0o755); err != nil {
		t.Fatal(err)
	}
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 100))
	if r.Status != Error || r.Err == nil || !strings.Contains(r.Err.Error(), "not a regular file") {
		t.Errorf("Status = %v, Err = %v; want %v, not a regular file", r.Status, r.Err, Error)
	}
}

// "Packages" is a file, so "Packages/b/bash.rpm" can't be opened. Kept as
// Error, not Missing: only a definite "no such file" is Missing.
func TestLocalNotADirectory(t *testing.T) {
	root := t.TempDir()
	writeRPM(t, root, "Packages", 1)
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 100))
	if r.Status != Error {
		t.Errorf("Status = %v, want %v (Err %v)", r.Status, Error, r.Err)
	}
}

func TestLocalPermissionDenied(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs Unix permissions and a non-root user")
	}
	root := t.TempDir()
	writeRPM(t, root, bashPath, 100)
	dir := filepath.Join(root, "Packages", "b")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) }) // so t.TempDir can remove it
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 100))
	if r.Status != Error || !errors.Is(r.Err, os.ErrPermission) {
		t.Errorf("Status = %v, Err = %v; want %v wrapping a permission error", r.Status, r.Err, Error)
	}
}

func TestLocalRootMissing(t *testing.T) {
	r := check(t, &LocalChecker{Root: filepath.Join(t.TempDir(), "rpeo")}, pkg(bashPath, 100))
	if r.Status != Error {
		t.Errorf("Status = %v, want %v: a missing repository is not a missing package", r.Status, Error)
	}
}

// xml:base points elsewhere; a local check can't follow it (plan D4).
func TestLocalXMLBase(t *testing.T) {
	root := t.TempDir()
	writeRPM(t, root, bashPath, 100) // present locally, but the metadata says it lives elsewhere
	p := pkg(bashPath, 100)
	p.Base = "https://mirror.example.com/almalinux/9/BaseOS/x86_64/os/"
	r := check(t, &LocalChecker{Root: root}, p)
	if r.Status != Error || r.Err == nil || !strings.Contains(r.Err.Error(), "xml:base") {
		t.Errorf("Status = %v, Err = %v; want %v naming xml:base", r.Status, r.Err, Error)
	}
}

func TestLocalCanceled(t *testing.T) {
	root := t.TempDir()
	writeRPM(t, root, bashPath, 100)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := (&LocalChecker{Root: root}).Check(ctx, pkg(bashPath, 100))
	if r.Status != Error || !errors.Is(r.Err, context.Canceled) {
		t.Errorf("Status = %v, Err = %v; want %v wrapping context.Canceled", r.Status, r.Err, Error)
	}
}

func TestStatusZeroIsNotOK(t *testing.T) {
	var r Result
	if r.Status == OK || r.Exists() {
		t.Errorf("zero Result: Status = %v, Exists() = %v; must not read as OK", r.Status, r.Exists())
	}
	for s := Unchecked; s <= Error; s++ {
		if strings.HasPrefix(s.String(), "Status(") {
			t.Errorf("Status %d has no name", int(s))
		}
	}
}
