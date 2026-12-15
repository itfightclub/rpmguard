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
		r.files(b, "MISSING", check.Missing)
		r.files(b, "WRONG SIZE", check.SizeMismatch)
		r.groups(b, "COULD NOT CHECK", check.Error, func(p check.Result) string { return check.Cause(p.Err) })
		r.groups(b, "SIZE UNKNOWN", check.SizeUnknown, func(p check.Result) string {
			if p.Package.Size < 0 {
				return "the metadata gives no size"
			}
			return "the server sent no size"
		})
		fmt.Fprintln(b)
	}
	fmt.Fprintln(b, r.summary())
	return b.Flush()
}

func (r *Report) header(b *bufio.Writer) {
	fmt.Fprintf(b, "Repository: %s\n", clean(r.Repo))
	if m := r.Metadata; m != nil {
		var parts []string
		if m.Revision != "" {
			parts = append(parts, "revision "+clean(m.Revision))
		}
		sum := map[string]string{ChecksumOK: "checksum OK", ChecksumMismatch: "checksum MISMATCH"}[m.Checksum]
		sum = cmp.Or(sum, "checksum not verified")
		if m.ChecksumType != "" {
			sum += " (" + clean(m.ChecksumType) + ")"
		}
		parts = append(parts, sum)
		fmt.Fprintf(b, "Metadata:   %s\n", strings.Join(parts, ", "))
	}
	if len(r.Hosts) > 1 { // one host is just the repository's
		fmt.Fprintf(b, "Hosts:      %s\n", clean(strings.Join(r.Hosts, ", ")))
	}
}

// files lists every package with status s.
func (r *Report) files(b *bufio.Writer, title string, s check.Status) {
	ps := r.sorted(s)
	if len(ps) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s (%d)\n", title, len(ps))
	for _, p := range ps {
		fmt.Fprintf(b, "  %s", clean(p.Package.Path))
		if s == check.SizeMismatch {
			fmt.Fprintf(b, ": expected %d bytes, found %d", p.Package.Size, p.Size)
		}
		fmt.Fprintln(b)
		switch {
		case p.Redirected:
			fmt.Fprintf(b, "    redirected to %s\n", clean(p.URL))
		case p.Package.Base != "":
			fmt.Fprintf(b, "    at %s\n", clean(p.URL))
		}
	}
}

// groups lists the packages with status s by cause, the most common first,
// with only a few examples of each.
func (r *Report) groups(b *bufio.Writer, title string, s check.Status, cause func(check.Result) string) {
	ps := r.sorted(s)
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
		fmt.Fprintf(b, "  %s (%s)\n", clean(c), packages(len(group)))
		for _, p := range group[:min(listed, len(group))] {
			fmt.Fprintf(b, "    %s\n", clean(p.Package.Path))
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
		what = fmt.Sprintf("checked %d of %s", r.checked, packages(total))
	case r.Interrupted || r.Err != nil:
		what = "no packages checked"
	case r.limited():
		what = fmt.Sprintf("Checked the first %s only (-limit)", packages(r.checked))
	default:
		what = "Checked " + packages(r.checked)
	}
	switch {
	case r.Interrupted:
		what = "INTERRUPTED: " + what
	case r.Err != nil:
		what = "INCOMPLETE: " + what
	}

	var counts []string
	for _, c := range []struct {
		s    check.Status
		text string
	}{
		{check.OK, "ok"}, {check.Missing, "missing"}, {check.SizeMismatch, "wrong size"},
		{check.Error, "could not be checked"}, {check.SizeUnknown, "size unknown"},
	} {
		if n := r.counts[c.s]; n > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", n, c.text))
		}
	}
	if len(counts) == 0 {
		return what
	}
	return what + ": " + strings.Join(counts, ", ")
}

func packages(n int) string {
	if n == 1 {
		return "1 package"
	}
	return fmt.Sprintf("%d packages", n)
}

// clean escapes everything that isn't printable (control characters, escape
// sequences, text direction overrides): names and errors come from the
// repository and must not be able to control the terminal or fake a line.
func clean(s string) string {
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
