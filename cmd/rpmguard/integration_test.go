//go:build integration

package main

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/itfightclub/rpmguard/internal/report"
)

// TestPublicMirrors runs the program against real repositories, one per kind
// of compression. It needs the network, so it is opt-in twice:
//
//	RPMGUARD_INTEGRATION=1 go test -tags integration ./cmd/rpmguard -run TestPublicMirrors -v
//
// The runs must complete, with every size and checksum right. A mirror can be
// in the middle of a sync, so two missing packages are only logged, and other
// problems are forgiven if the repository changed during the test. Default
// limits, 25 packages each: about 35 requests per repository.
func TestPublicMirrors(t *testing.T) {
	if os.Getenv("RPMGUARD_INTEGRATION") != "1" {
		t.Skip("set RPMGUARD_INTEGRATION=1 to send requests to public mirrors")
	}
	for name, url := range map[string]string{
		"AlmaLinux 9 (gz)": "https://repo.almalinux.org/almalinux/9/BaseOS/x86_64/os/",
		"EPEL 9 (xz)":      "https://dl.fedoraproject.org/pub/epel/9/Everything/x86_64/",
		"EPEL 10 (zst)":    "https://dl.fedoraproject.org/pub/epel/10/Everything/x86_64/",
	} {
		t.Run(name, func(t *testing.T) {
			doc, out := checkMirror(t, url, 25)
			m, s := doc.Metadata, doc.Summary
			t.Logf("exit %d, %d packages listed, %d of %d checked are ok", doc.ExitCode, m.Packages, s.OK, s.Checked)
			problem := ""
			switch {
			case !doc.Complete || m.Checksum != report.ChecksumOK || m.Files.Error+s.Error > 0:
				problem = "the run or a check did not complete"
			case m.Packages < 1000 || m.Files.Checked < 3 || s.Checked != 25:
				problem = "implausible counts"
			case m.Files.OK != m.Files.Checked:
				problem = "a metadata file is not ok"
			case s.SizeMismatch > 0 || s.SizeUnknown > 0 || s.Missing > 2:
				problem = "too many packages are not ok"
			case s.Missing > 0:
				t.Logf("the mirror has problems:\n%s", out)
			}
			if problem == "" {
				return
			}
			if again, _ := checkMirror(t, url, 1); again.Metadata.Revision != m.Revision {
				t.Skipf("%s, but the repository changed during the test: run it again\n%s", problem, out)
			}
			t.Errorf("%s:\n%s", problem, out)
		})
	}
}

type mirrorReport struct {
	Complete bool
	ExitCode int `json:"exit_code"`
	Metadata struct {
		Revision, Checksum string
		Packages           int
		Files              struct{ Checked, OK, Error int }
	}
	Summary struct {
		Checked, OK, Missing, Error int
		SizeMismatch                int `json:"size_mismatch"`
		SizeUnknown                 int `json:"size_unknown"`
	}
}

func checkMirror(t *testing.T, url string, limit int) (doc mirrorReport, out string) {
	t.Helper()
	_, out, errOut := rpmguard(t.Context(), "-repo", url, "-limit", strconv.Itoa(limit), "-format", "json")
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("stdout is not JSON: %v\nstderr: %s", err, errOut)
	}
	return doc, out
}
