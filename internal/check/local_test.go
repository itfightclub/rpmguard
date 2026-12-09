package check

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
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
		if r.Status != Error || !isEscape(r.Err) {
			t.Errorf("href %q: Status = %v, Err = %v; want %v from os.Root's escape check", href, r.Status, r.Err, Error)
		}
	}
}

// isEscape reports whether err is os.Root refusing a path that leads out of
// the root, as opposed to some other failure (the href check, or the test's
// own setup) that would also give Error.
func isEscape(err error) bool {
	return err != nil && !errors.Is(err, source.ErrUnsafePath) && strings.Contains(err.Error(), "escapes")
}

// A dangling symlink that would point outside is Error, not Missing:
// os.Root refuses it before finding out that the target doesn't exist.
func TestLocalDanglingSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	root := t.TempDir()
	writeRPM(t, root, "Packages/placeholder", 0)
	for name, target := range map[string]string{
		"relative.rpm": "../../nowhere.rpm",
		"absolute.rpm": filepath.Join(t.TempDir(), "nowhere.rpm"),
	} {
		if err := os.Symlink(target, filepath.Join(root, "Packages", name)); err != nil {
			t.Fatal(err)
		}
		r := check(t, &LocalChecker{Root: root}, pkg("Packages/"+name, 100))
		if r.Status != Error || !isEscape(r.Err) {
			t.Errorf("%s -> %s: Status = %v, Err = %v; want %v (escape), not %v", name, target, r.Status, r.Err, Error, Missing)
		}
	}
}

// Known limitation, pinned here: os.Root refuses every absolute symlink, even
// one whose target is inside the root. Such a repository reads as Error
// (exit 3), never as Missing or OK. See the README's local repository notes
// and LocalChecker's doc comment.
func TestLocalAbsoluteSymlinkInsideRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	root := t.TempDir()
	writeRPM(t, root, "pool/bash.rpm", 100)
	if err := os.MkdirAll(filepath.Join(root, "Packages", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "pool", "bash.rpm"), filepath.Join(root, filepath.FromSlash(bashPath))); err != nil {
		t.Fatal(err)
	}
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 100))
	if r.Status != Error || !isEscape(r.Err) {
		t.Errorf("Status = %v, Err = %v; want %v (escape)", r.Status, r.Err, Error)
	}
}

func TestLocalSymlinkLoop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "Packages")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("b.rpm", filepath.Join(dir, "a.rpm")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.rpm", filepath.Join(dir, "b.rpm")); err != nil {
		t.Fatal(err)
	}
	r := check(t, &LocalChecker{Root: root}, pkg("Packages/a.rpm", 100))
	if r.Status != Error || errors.Is(r.Err, source.ErrUnsafePath) {
		t.Errorf("Status = %v, Err = %v; want %v from the loop", r.Status, r.Err, Error)
	}
}

func TestLocalZeroBytes(t *testing.T) {
	root := t.TempDir()
	writeRPM(t, root, bashPath, 0)
	if r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 0)); r.Status != OK || r.Size != 0 {
		t.Errorf("expected 0: Status = %v, Size = %d; want %v, 0", r.Status, r.Size, OK)
	}
	if r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 100)); r.Status != SizeMismatch {
		t.Errorf("expected 100: Status = %v, want %v", r.Status, SizeMismatch)
	}
}

// One LocalChecker shared by many goroutines, as the worker pool will use it.
// Run with -race.
func TestLocalConcurrent(t *testing.T) {
	root := t.TempDir()
	for i := range 20 {
		writeRPM(t, root, fmt.Sprintf("Packages/p%d.rpm", i), int64(i))
	}
	c := &LocalChecker{Root: root}
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Go(func() {
			for i := range 20 {
				want := OK
				if (i+g)%5 == 0 {
					want = SizeMismatch
				}
				size := int64(i)
				if want == SizeMismatch {
					size++
				}
				if r := c.Check(context.Background(), pkg(fmt.Sprintf("Packages/p%d.rpm", i), size)); r.Status != want {
					t.Errorf("p%d: Status = %v, want %v (Err %v)", i, r.Status, want, r.Err)
				}
			}
		})
	}
	wg.Wait()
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
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports a file used as a directory as path-not-found")
	}
	root := t.TempDir()
	writeRPM(t, root, "Packages", 1)
	r := check(t, &LocalChecker{Root: root}, pkg(bashPath, 100))
	if r.Status != Error || !errors.Is(r.Err, syscall.ENOTDIR) {
		t.Errorf("Status = %v, Err = %v; want %v wrapping ENOTDIR", r.Status, r.Err, Error)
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
