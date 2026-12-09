# 0001: Stream primary.xml with `encoding/xml`

- Status: Accepted
- Date: 2026-12-09

## Context

primary.xml lists every package in a repository. For EPEL or Fedora Everything it is tens of thousands of
`<package>` entries, and hundreds of MB once decompressed. rpmguard only needs `location`, `size` and the optional
`checksum` of each package.

## Decision

Use the standard library's `xml.Decoder` in a token loop. When a `<package>` start element is seen, call
`DecodeElement` into a small struct with just the needed fields, hand the result to a `visit(Package) error`
callback, and move on. Nothing accumulates. `xml:base` on `<location>` is decoded and kept on the `Package`.

## Consequences

- Memory use is flat, whatever the repository size; packages can be checked while the file is still downloading.
- `encoding/xml` is slower than specialised parsers, but rpmguard is bound by network round trips, not parsing.
- The callback style is less convenient than a slice. Adapting it to an iterator or a channel is the caller's job
  (see ADR 0003).
- No dependencies.
- Memory is bounded per package, not per byte: `encoding/xml` buffers one text node whole, so a single huge
  element (even one rpmguard ignores, like `<description>`) is held in memory. Real metadata doesn't do this, and
  the metadata checksum (M2) means rpmguard only fully trusts files that match repomd.xml.
- The parser is strict: a missing root, a wrong namespace, a repeated element or a missing name/arch/version is an
  error, never a silently shorter or merged result.

## Alternatives considered

- **Decode the whole document into a struct:** simplest, but unbounded memory.
- **Third-party repo-metadata libraries:** they exist, but they add dependencies and scope (filelists, other) that
  v0.1 doesn't need.
- **Reading packages from the SQLite metadata:** many repos no longer publish it, and it would need a cgo or
  large pure-Go dependency.
