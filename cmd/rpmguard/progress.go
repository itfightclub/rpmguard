package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// progress keeps one line on the terminal up to date. With no writer it does
// nothing.
type progress struct {
	w    io.Writer
	now  func() time.Time
	last time.Time
	len  int // characters on the line now
}

// newProgress shows progress only if stderr is a terminal and quiet is off.
func newProgress(stderr io.Writer, quiet bool) *progress {
	p := &progress{now: time.Now}
	if f, ok := stderr.(*os.File); ok && !quiet {
		// Good enough without a dependency: a terminal is a character device.
		// So is /dev/null, where the output does no harm.
		if fi, err := f.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
			p.w = f
		}
	}
	return p
}

// update redraws the line, at most five times a second.
func (p *progress) update(checked, total, problems int) {
	now := p.now()
	if p.w == nil || (p.len > 0 && now.Sub(p.last) < 200*time.Millisecond) {
		return
	}
	// The numbers only grow, so a new line always covers the old one.
	line := fmt.Sprintf("checked %d of %d, problems: %d", checked, total, problems)
	fmt.Fprint(p.w, "\r"+line)
	p.last, p.len = now, len(line)
}

// clear removes the line, so the report starts on a clean one.
func (p *progress) clear() {
	if p.w == nil || p.len == 0 {
		return
	}
	fmt.Fprint(p.w, "\r"+strings.Repeat(" ", p.len)+"\r")
	p.len = 0
}
