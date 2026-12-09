package check

import "context"

// define the result type and the small shared interface. Keep “could not check” distinct from “missing.”

type Result struct {
	Path   string
	Exists bool
	Size   int64
	Err    error
}

type Checker interface {
	Check(ctx context.Context, packagePath string, expectedSize int64) Result
}
