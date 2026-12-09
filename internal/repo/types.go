package repo

// Package is one <package> entry from primary.xml: what rpmguard needs to check
// that the file exists with the right size, plus name and version for reports.
//
// The checksum may be absent, so checksum verification is not a requirement for
// v0.1 (see CLAUDE.md design rules).
type Package struct {
	Name    string
	Arch    string
	Epoch   string // "0" or "" when there is no epoch
	Version string
	Release string

	// Path is the <location href>, relative to Base if set, else to the repository root.
	Path string
	// Base is the <location xml:base> attribute, usually empty. When set, the
	// package lives at Base + Path instead of under the repository root.
	Base string

	// Size is the expected .rpm file size in bytes (<size package>), or -1 if the
	// metadata doesn't say. -1 is reported as "size unknown", never as a mismatch.
	Size int64

	Checksum     string // optional
	ChecksumType string // e.g. "sha256"; empty when Checksum is empty
}

// NEVRA returns the package in name-[epoch:]version-release.arch form, the way
// `rpm -q` prints it: a zero or missing epoch is left out.
func (p Package) NEVRA() string {
	evr := p.Version + "-" + p.Release
	if p.Epoch != "" && p.Epoch != "0" {
		evr = p.Epoch + ":" + evr
	}
	return p.Name + "-" + evr + "." + p.Arch
}
