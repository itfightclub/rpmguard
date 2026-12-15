package report

import (
	"encoding/json"
	"io"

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
}

type jsonSummary struct {
	Checked      int `json:"checked"`
	OK           int `json:"ok"`
	SizeUnknown  int `json:"size_unknown"`
	SizeMismatch int `json:"size_mismatch"`
	Missing      int `json:"missing"`
	Error        int `json:"error"`
}

type jsonProblem struct {
	Package      string       `json:"package"`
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
		Summary: jsonSummary{
			Checked: r.checked, OK: r.counts[check.OK], SizeUnknown: r.counts[check.SizeUnknown],
			SizeMismatch: r.counts[check.SizeMismatch], Missing: r.counts[check.Missing], Error: r.counts[check.Error],
		},
		Problems: []jsonProblem{}, // [] rather than null
		ExitCode: r.ExitCode(),
	}
	if r.Err != nil {
		doc.Error = r.Err.Error()
	}
	if m := r.Metadata; m != nil {
		doc.Metadata = &jsonMetadata{Revision: m.Revision, Checksum: m.Checksum, ChecksumType: m.ChecksumType}
		if m.Checksum == ChecksumOK {
			doc.Metadata.Packages = &m.Packages
		}
	}
	for _, p := range r.sorted() {
		j := jsonProblem{
			Package: p.Package.NEVRA(), Path: p.Package.Path, URL: p.URL, Status: p.Status,
			ExpectedSize: known(p.Package.Size), ActualSize: known(p.Size),
		}
		if p.Status == check.Error {
			j.Error = "no result from the checker (a bug in rpmguard)"
			if p.Err != nil {
				j.Error = p.Err.Error()
			}
		}
		doc.Problems = append(doc.Problems, j)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false) // URLs stay readable
	return enc.Encode(doc)
}

func known(size int64) *int64 {
	if size < 0 {
		return nil
	}
	return &size
}
