//go:build integration

package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/itfightclub/rpmguard/internal/report"
)

// TestPublicMirrors runs the program against real repositories, one per kind
// of compression. It needs the network, so it is opt-in twice:
//
//	RPMGUARD_INTEGRATION=1 go test -tags integration ./cmd/rpmguard -run TestPublicMirrors -v
//
// It proves that rpmguard can read them and gets answers, not that they are
// healthy: a mirror in the middle of a sync is not a bug in rpmguard, so a
// missing package is only logged. Default limits, 25 packages each: about 35
// requests per repository.
func TestPublicMirrors(t *testing.T) {
	if os.Getenv("RPMGUARD_INTEGRATION") != "1" {
		t.Skip("set RPMGUARD_INTEGRATION=1 to send requests to public mirrors")
	}
	const limit = 25
	for name, url := range map[string]string{
		"AlmaLinux 9 (gz)": "https://repo.almalinux.org/almalinux/9/BaseOS/x86_64/os/",
		"EPEL 9 (xz)":      "https://dl.fedoraproject.org/pub/epel/9/Everything/x86_64/",
		"EPEL 10 (zst)":    "https://dl.fedoraproject.org/pub/epel/10/Everything/x86_64/",
	} {
		t.Run(name, func(t *testing.T) {
			code, out, errOut := rpmguard(t.Context(), "-repo", url, "-limit", "25", "-format", "json")
			var doc struct {
				Complete bool
				Metadata struct {
					Checksum string
					Packages int
					Files    struct{ Checked, OK, Error int }
				}
				Summary struct{ Checked, OK, Error int }
			}
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("stdout is not JSON: %v\nstderr: %s", err, errOut)
			}
			m, s := doc.Metadata, doc.Summary
			switch {
			case !doc.Complete || m.Checksum != report.ChecksumOK || m.Files.Error+s.Error > 0:
				t.Errorf("exit %d: the run or a check did not complete\nstderr: %s\n%s", code, errOut, out)
			case m.Packages < 1000 || m.Files.Checked < 3 || s.Checked != limit:
				t.Errorf("implausible: %+v, %+v", m, s)
			case s.OK < limit/2 || m.Files.OK == 0:
				t.Errorf("most checks failed, which is more likely a bug here than a broken mirror:\n%s", out)
			case code != report.ExitOK:
				t.Logf("the mirror has problems (exit %d):\n%s", code, out)
			}
			t.Logf("exit %d, %d packages listed, %d of %d checked are ok", code, m.Packages, s.OK, s.Checked)
		})
	}
}
