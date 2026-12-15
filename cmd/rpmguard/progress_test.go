package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestProgress(t *testing.T) {
	var b bytes.Buffer
	now := time.Unix(0, 0)
	p := &progress{w: &b, now: func() time.Time { return now }}
	p.update(1, 26838, 0)
	p.update(2, 26838, 0) // too soon to redraw
	now = now.Add(time.Second)
	p.update(1200, 26838, 2)
	if got, want := b.String(), "\rchecked 1 of 26838, problems: 0\rchecked 1200 of 26838, problems: 2"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	b.Reset()
	p.clear()
	if want := "\r" + strings.Repeat(" ", len("checked 1200 of 26838, problems: 2")) + "\r"; b.String() != want {
		t.Errorf("clear wrote %q, want %q", b.String(), want)
	}
}

// A log file or a pipe must not fill up with progress lines.
func TestProgressOnlyOnTerminal(t *testing.T) {
	var b bytes.Buffer
	p := newProgress(&b, false)
	p.update(1, 2, 0)
	p.clear()
	if b.Len() != 0 {
		t.Errorf("wrote %q to something that is not a terminal", b.String())
	}
}
