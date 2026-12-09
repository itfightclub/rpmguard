//go:build unix

package source

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Opening a FIFO for reading blocks until a writer appears, so Open must
// refuse non-regular files before opening them (M2 review).
func TestDirFIFO(t *testing.T) {
	root := newDir(t)
	if err := syscall.Mkfifo(filepath.Join(root, "repodata", "pipe.xml"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := DirSource{Root: root}.Open(context.Background(), "repodata/pipe.xml")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("error = %v, want a not-a-regular-file error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Open blocked on a FIFO")
	}
}
