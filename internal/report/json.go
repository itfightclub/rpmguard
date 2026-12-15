package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/itfightclub/rpmguard/internal/check"
)

// schemaVersion goes up when a field is removed, renamed or changes meaning,
// not when one is added (ADR 0005).
const schemaVersion = 1

type jsonReport struct {
	SchemaVersion int           `json:"schema_version"`
	Repo          string        `json:"repo"`
	Complete      bool          `json:"complete"`        // false: interrupted, or stopped by error
	Error         string        `json:"error,omitempty"` // why the run could not start or finish
	Limit         int           `json:"limit,omitempty"`
	Metadata      *jsonMetadata `json:"metadata,omitempty"`
	Hosts         []string      `json:"hosts,omitempty"`
	Summary       jsonSummary   `json:"summary"`
	Problems      []jsonProblem `json:"problems"` // includes size_unknown notes
	ExitCode      int           `json:"exit_code"`
}

type jsonMetadata struct {
	Revision     string `json:"revision"`
	Checksum     string `json:"checksum"`
	ChecksumType string `json:"checksum_type"`
	Packages     *int   `json:"packages,omitempty"` // a pointer, so 0 is shown but unknown isn't

	// The other files repomd.xml lists. The primary is described by
	// checksum and the document's error.
	Files    jsonFiles     `json:"files"`
	Problems []jsonProblem `json:"problems"`
}

type jsonSummary struct {
	Checked      int `json:"checked"`
	OK           int `json:"ok"`
	SizeUnknown  int `json:"size_unknown"`
	SizeMismatch int `json:"size_mismatch"`
	Missing      int `json:"missing"`
	Error        int `json:"error"`
}

// jsonFiles adds what is only checked for metadata files.
type jsonFiles struct {
	jsonSummary
	ChecksumMismatch int `json:"checksum_mismatch"`
}

type jsonProblem struct {
	Package      string       `json:"package,omitempty"`
	Type         string       `json:"type,omitempty"` // of a metadata file, e.g. "filelists"
	Path         string       `json:"path"`
	URL          string       `json:"url,omitempty"` // the one checked, after redirects
	Status       check.Status `json:"status"`
	ExpectedSize *int64       `json:"expected_size,omitempty"`
	ActualSize   *int64       `json:"actual_size,omitempty"`
	Error        string       `json:"error,omitempty"`
}

// JSON prints the report as one indented JSON document.
func (r *Report) JSON(w io.Writer) error {
	doc := jsonReport{
		SchemaVersion: schemaVersion,
		Repo:          r.Repo,
		Complete:      !r.Interrupted && r.Err == nil,
		Limit:         r.Limit,
		Hosts:         r.Hosts,
		Summary:       r.packages.jsonSummary(),
		Problems:      r.packages.jsonProblems(),
		ExitCode:      r.ExitCode(),
	}
	if r.Err != nil {
		doc.Error = r.Err.Error()
	}
	if m := r.Metadata; m != nil {
		doc.Metadata = &jsonMetadata{
			Revision: m.Revision, Checksum: m.Checksum, ChecksumType: m.ChecksumType,
			Files:    jsonFiles{r.files.jsonSummary(), r.files.counts[check.ChecksumMismatch]},
			Problems: r.files.jsonProblems(),
		}
		for i := range doc.Metadata.Problems {
			p := &doc.Metadata.Problems[i]
			p.Type, p.Package = p.Package, ""
		}
		if m.Loaded {
			doc.Metadata.Packages = &m.Packages
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false) // URLs stay readable
	if err := enc.Encode(doc); err != nil {
		return err
	}
	_, err := w.Write(escapeUnprintable(b.Bytes()))
	return err
}

// escapeUnprintable writes characters that could control a terminal or
// change the text direction as \u escapes. encoding/json does that only
// below U+0020. Anything outside ASCII is inside a string, where an escape
// means the same.
func escapeUnprintable(doc []byte) []byte {
	out := make([]byte, 0, len(doc))
	for _, c := range string(doc) {
		switch {
		case c < 0x7f || unicode.IsPrint(c):
			out = utf8.AppendRune(out, c)
		case c > 0xffff:
			hi, lo := utf16.EncodeRune(c)
			out = fmt.Appendf(out, `\u%04x\u%04x`, hi, lo)
		default:
			out = fmt.Appendf(out, `\u%04x`, c)
		}
	}
	return out
}

func (t *tally) jsonSummary() jsonSummary {
	return jsonSummary{
		Checked: t.checked, OK: t.counts[check.OK], SizeUnknown: t.counts[check.SizeUnknown],
		SizeMismatch: t.counts[check.SizeMismatch], Missing: t.counts[check.Missing], Error: t.counts[check.Error],
	}
}

func (t *tally) jsonProblems() []jsonProblem {
	out := []jsonProblem{} // [] rather than null
	for _, p := range t.sorted() {
		name := p.Package.Name
		if p.Package.Version != "" { // a metadata file has only a name
			name = p.Package.NEVRA()
		}
		j := jsonProblem{
			Package: name, Path: p.Package.Path, URL: p.URL, Status: p.Status,
			ExpectedSize: known(p.Package.Size), ActualSize: known(p.Size),
		}
		if p.Status == check.ChecksumMismatch && p.Err != nil {
			j.Error = p.Err.Error()
		}
		if p.Status == check.Error {
			j.Error = "no result from the checker (a bug in rpmguard)"
			if p.Err != nil {
				j.Error = p.Err.Error()
			}
		}
		out = append(out, j)
	}
	return out
}

func known(size int64) *int64 {
	if size < 0 {
		return nil
	}
	return &size
}
