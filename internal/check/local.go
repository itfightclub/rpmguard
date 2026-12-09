package check

import (
	"context"
	"path/filepath"
)

type LocalChecker struct {
	Root string
}

func (c *LocalChecker) Check(
	ctx context.Context,
	packagePath string,
	expectedSize int64,
) Result {
	fullPath := filepath.Join(c.Root, packagePath)
	_ = fullPath // Add path-safety validation before calling os.Stat.
	return Result{Path: packagePath}
}
