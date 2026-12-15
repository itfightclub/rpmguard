package report

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/itfightclub/rpmguard/internal/check"
)

// listed is how many packages of one group are shown. A stopped host can put
// thousands in one; -format json lists them all.
const listed = 3

// Text prints the report for people: a header, the problems, and a summary
// line. quiet prints only the summary line. Err is not printed: the caller
// reports it on stderr.
func (r *Report) Text(w io.Writer, quiet bool) error {
	b := bufio.NewWriter(w) // keeps the first write error until Flush
	if !quiet {
		r.header(b)
		r.files.print(b, "METADATA ", "file", "files")
		r.packages.print(b, "", "package", "packages")
		fmt.Fprintln(b)
	}
	fmt.Fprintln(b, r.summary())
	return b.Flush()
}

func (r *Report) header(b *bufio.Writer) {
	fmt.Fprintf(b, "Repository: %s\n", Clean(r.Repo))
	if m := r.Metadata; m != nil {
		var parts []string
		if m.Revision != "" {
			parts = append(parts, "revision "+Clean(m.Revision))
		}
		sum := map[string]string{ChecksumOK: "checksum OK", ChecksumMismatch: "checksum MISMATCH"}[m.Checksum]
		sum = cmp.Or(sum, "checksum not verified")
		if m.ChecksumType != "" {
			sum += " (" + Clean(m.ChecksumType) + ")"
		}
		parts = append(parts, sum)
		fmt.Fprintf(b, "Metadata:   %s\n", strings.Join(parts, ", "))
	}
	if len(r.Hosts) > 1 { // one host is just the repository's
		fmt.Fprintf(b, "Hosts:      %s\n", Clean(strings.Join(r.Hosts, ", ")))
	}
}

// print lists the problems by kind. prefix goes before each title.
func (t *tally) print(b *bufio.Writer, prefix, one, many string) {
	t.list(b, prefix+"MISSING", check.Missing)
	t.list(b, prefix+"WRONG SIZE", check.SizeMismatch)
	t.list(b, prefix+"WRONG CHECKSUM", check.ChecksumMismatch)
	noun := func(n int) string { return plural(n, one, many) }
	t.groups(b, prefix+"COULD NOT CHECK", check.Error, noun, func(p check.Result) string { return check.Cause(p.Err) })
	t.groups(b, prefix+"SIZE UNKNOWN", check.SizeUnknown, noun, func(p check.Result) string {
		if p.Package.Size < 0 {
			return "the metadata gives no size"
		}
		return "the server sent no size"
	})
}

// list shows every result with status s.
func (t *tally) list(b *bufio.Writer, title string, s check.Status) {
	ps := t.sorted(s)
	if len(ps) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s (%d)\n", title, len(ps))
	for _, p := range ps {
		fmt.Fprintf(b, "  %s", Clean(p.Package.Path))
		switch {
		case s == check.SizeMismatch && p.Size < 0:
			fmt.Fprintf(b, ": expected %d bytes, found more", p.Package.Size)
		case s == check.SizeMismatch:
			fmt.Fprintf(b, ": expected %d bytes, found %d", p.Package.Size, p.Size)
		}
		fmt.Fprintln(b)
		if s == check.ChecksumMismatch && p.Err != nil {
			fmt.Fprintf(b, "    %s\n", Clean(p.Err.Error()))
		}
		switch {
		case p.Redirected:
			fmt.Fprintf(b, "    redirected to %s\n", Clean(p.URL))
		case p.Package.Base != "":
			fmt.Fprintf(b, "    at %s\n", Clean(p.URL))
		}
	}
}

// groups lists the results with status s by cause, the most common first,
// with only a few examples of each.
func (t *tally) groups(b *bufio.Writer, title string, s check.Status, noun func(int) string, cause func(check.Result) string) {
	ps := t.sorted(s)
	if len(ps) == 0 {
		return
	}
	byCause := map[string][]check.Result{}
	var causes []string
	for _, p := range ps {
		c := cause(p)
		if byCause[c] == nil {
			causes = append(causes, c)
		}
		byCause[c] = append(byCause[c], p)
	}
	slices.SortFunc(causes, func(x, y string) int {
		return cmp.Or(cmp.Compare(len(byCause[y]), len(byCause[x])), cmp.Compare(x, y))
	})
	fmt.Fprintf(b, "\n%s (%d)\n", title, len(ps))
	for _, c := range causes {
		group := byCause[c]
		fmt.Fprintf(b, "  %s (%s)\n", Clean(c), noun(len(group)))
		for _, p := range group[:min(listed, len(group))] {
			fmt.Fprintf(b, "    %s\n", Clean(p.Package.Path))
		}
		if more := len(group) - listed; more > 0 {
			fmt.Fprintf(b, "    ... and %d more (-format json lists all)\n", more)
		}
	}
}

func (r *Report) summary() string {
	total := r.total()
	var what string
	switch {
	case (r.Interrupted || r.Err != nil) && total >= 0:
		what = fmt.Sprintf("checked %d of %s", r.packages.checked, packages(total))
	case r.Interrupted || r.Err != nil:
		what = "no packages checked"
	case r.limited():
		what = fmt.Sprintf("Checked the first %s only (-limit)", packages(r.packages.checked))
	default:
		what = "Checked " + packages(r.packages.checked)
	}
	switch {
	case r.Interrupted:
		what = "INTERRUPTED: " + what
	case r.Err != nil:
		what = "INCOMPLETE: " + what
	}

	what += r.packages.countText()
	if f := &r.files; f.broken()+f.counts[check.Error] > 0 {
		what += "; metadata files" + f.countText()
	}
	return what
}

// countText is ": 3 ok, 1 missing", leaving out zeros, or "".
func (t *tally) countText() string {
	var counts []string
	for _, c := range []struct {
		s    check.Status
		text string
	}{
		{check.OK, "ok"}, {check.Missing, "missing"}, {check.SizeMismatch, "wrong size"},
		{check.ChecksumMismatch, "wrong checksum"},
		{check.Error, "could not be checked"}, {check.SizeUnknown, "size unknown"},
	} {
		if n := t.counts[c.s]; n > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", n, c.text))
		}
	}
	if len(counts) == 0 {
		return ""
	}
	return ": " + strings.Join(counts, ", ")
}

func packages(n int) string { return plural(n, "package", "packages") }

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Clean escapes everything that isn't printable (control characters, escape
// sequences, text direction overrides): names and errors come from the
// repository and must not be able to control the terminal or fake a line.
func Clean(s string) string {
	var b strings.Builder
	for _, c := range s {
		if unicode.IsPrint(c) {
			b.WriteRune(c)
			continue
		}
		q := strconv.QuoteRune(c)
		b.WriteString(q[1 : len(q)-1])
	}
	return b.String()
}
