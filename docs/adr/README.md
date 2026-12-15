# Architecture decision records

Short records of real choices: what was decided, why, and what it costs. Format: context, decision,
consequences, and the alternatives considered. A superseded ADR stays in place and links to the one that
replaces it.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](0001-streaming-xml.md) | Stream primary.xml with `encoding/xml` | Accepted |
| [0002](0002-decompression-dependencies.md) | Decompression: gzip from stdlib, zstd and xz from two libraries | Accepted |
| [0003](0003-bounded-concurrency.md) | Responsible load: concurrency, rate limits and backoff | Accepted (revised) |
| [0004](0004-result-statuses-and-exit-codes.md) | Result statuses and exit codes | Accepted (revised) |
| [0005](0005-output-formats.md) | Output formats: text for people, versioned JSON for machines | Accepted |
| [0006](0006-verify-metadata-before-use.md) | Verify primary metadata before using it | Accepted |
| [0007](0007-follow-dnf.md) | Follow dnf's rules | Accepted |
