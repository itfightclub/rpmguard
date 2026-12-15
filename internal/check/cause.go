package check

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"

	"github.com/itfightclub/rpmguard/internal/source"
)

// causeError gives an error a short cause for grouping in reports. The full
// text is unchanged.
type causeError struct {
	cause string
	err   error
}

// badBase is the error for a package whose xml:base can't be used. The text
// leaves out any password.
func badBase(base, why string) error {
	if u, err := url.Parse(base); err == nil {
		base = u.Redacted()
	} else {
		base = "(not a URL)"
	}
	return &causeError{cause: "unusable xml:base", err: fmt.Errorf("location has xml:base %q: %s", base, why)}
}

func (e *causeError) Error() string { return e.err.Error() }
func (e *causeError) Unwrap() error { return e.err }

// Cause describes in a few words why a check could not be completed. It
// leaves out the package, URL and port, so packages that failed for the same
// reason have the same cause and reports can group them.
func Cause(err error) string {
	var (
		ce *causeError
		de *net.DNSError
		pe *fs.PathError
		oe *net.OpError
		ue *url.Error
	)
	switch {
	case err == nil:
		return "unknown"
	case errors.As(err, &ce):
		return ce.cause
	case errors.Is(err, context.Canceled):
		return "interrupted"
	case isTimeout(err):
		return "timed out"
	case errors.Is(err, source.ErrUnsafePath):
		return "unsafe path in the metadata"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.As(err, &de):
		return "cannot resolve host " + de.Name
	case errors.As(err, &pe):
		return pe.Err.Error()
	case errors.As(err, &oe): // its own text has the addresses and local port
		return "connection failed: " + oe.Err.Error()
	case errors.As(err, &ue):
		return ue.Err.Error()
	}
	return err.Error()
}
