# 0006: Verify primary metadata before using it

- Status: Accepted (author's decision, M2)
- Date: 2026-12-09

## Context

repomd.xml publishes a checksum and size for the compressed primary metadata. A checksum can only be checked once
the last byte has been read. If rpmguard parsed the primary while downloading it, it would start checking packages,
and following `xml:base` to whatever hosts the file names, before knowing whether the file was intact. A corrupt,
truncated or tampered file could send requests to hosts the real metadata never mentions. A mismatch found at the
end would also throw away a run that was half done.

## Decision

Verify first, then use:

1. Copy the compressed primary into a temporary file (`repo.Spool`), reading at most repomd's `<size>` (plus one
   byte, to detect more), and never more than a hard cap.
2. Require exactly `<size>` bytes and a matching `<checksum>` (sha1/"sha", sha224, sha256, sha384, sha512, md5; since
   ADR 0007 a missing checksum is accepted too, unless `-require-checksum` is given). A mismatch is a definite problem (exit 3); a read or disk error means "could not check"
   and is reported as such.
3. Only then decompress (limit: `<open-size>` when given) and parse.

**Cleanup.** The temporary file is removed from its directory right after it is created, which on Linux and macOS
keeps it readable through the open handle and frees it on close, so nothing is left even if rpmguard is killed.
Windows doesn't allow that, so there `Close` removes it; every error path closes it too. Files are named
`rpmguard-metadata-*` so a leftover is easy to recognise.

## Consequences

- Disk use of one compressed primary per run: 4.6 MB for EPEL 9, 12.4 MB for AlmaLinux 9 BaseOS (2026-12-09).
  Memory use stays flat.
- The file is read twice, once from the network and once from local disk; negligible next to the HEAD requests.
- A bad primary stops the run before any package request is made.
- `<open-checksum>` is decoded but not checked: decompression of verified bytes is deterministic, so it would only
  catch a decompressor bug.
- **The whole primary is parsed once before the first package request** (`repo.LoadPrimary`, M5), without acting on
  it. A malformed entry at the end, or a decompressed size other than `<open-size>`, is then found up front, not
  after an hour of requests. It also gives the package count. It costs about 2 s of CPU for EPEL 9.

- **Redirects** (M2 review): `HTTPSource` follows the HTTP client's redirect policy, including to other hosts,
  which mirror redirectors rely on. The "stays under the base URL" check therefore covers the first request only.
  Which hosts rpmguard may talk to (redirect targets and `xml:base`) is decided together in M4.

## Alternatives considered

- **Verify while parsing** (stream through a hashing reader): no temporary file, but packages are checked before the
  data is trusted, and a mismatch cancels the run halfway. Rejected.
- **Buffer in memory**: simple, but EPEL-sized files would cost several MB of RAM each, and that grows with repo size.
