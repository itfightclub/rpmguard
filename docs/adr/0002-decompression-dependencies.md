# 0002: Decompression: gzip from stdlib, zstd and xz from two libraries

- Status: Accepted (approved by the author, plan question Q1)
- Date: 2026-12-09

## Context

A survey of public mirrors on 2026-12-09 found the primary metadata compressed in three formats: `.xml.gz`
(AlmaLinux 9/10), `.xml.xz` (EPEL 9) and `.xml.zst` (EPEL 10, Fedora 43). The Go standard library only reads gzip.
The project otherwise uses only the standard library.

## Decision

- gzip: `compress/gzip`.
- zstd: `github.com/klauspost/compress/zstd`.
- xz: `github.com/ulikunitz/xz`.

The format is chosen from the href suffix and confirmed by magic bytes; a mismatch or unknown format is an error,
not a guess. Uncompressed `.xml` is passed through.

Both libraries are widely used, pure Go (no cgo) and BSD-licensed. Before adding them, check that they bring in no
further transitive dependencies. No other dependency may be added without asking.

## Consequences

- rpmguard handles current EL and Fedora repositories as a single static binary.
- Two supply-chain dependencies to watch; `go.sum` pins them, and the CI vulnerability check (when added) should
  cover them.
- Tests need fixtures in all three formats. The libraries can also write them, so `internal/testrepo` can generate
  fixtures instead of storing opaque binaries.

## Alternatives considered

- **Shell out to `xz` and `zstd`:** no Go dependencies, but a runtime requirement on the host, harder tests, and
  process handling on every run.
- **gzip only in v0.1:** would fail on EPEL and Fedora, which are among the most common things to check.
