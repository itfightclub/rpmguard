package repo

// Adjust the fields as learning shows what the metadata actually provides.
// For example, the checksum may be absent, so don’t make checksum verification a requirement for the first milestone.

type Package struct {
	Path         string
	Size         int64
	Checksum     string
	ChecksumType string
}
