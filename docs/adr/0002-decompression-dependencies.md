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

Both libraries are widely used and pure Go (no cgo). No other dependency may be added without asking.

**Checked on 2026-12-09, when they were added in M2** (in a scratch module, before touching the repo):

| Module | Version | Transitive deps | Licence of the code rpmguard links |
| --- | --- | --- | --- |
| `github.com/klauspost/compress` | v1.20.5 (needs Go ≥ 1.25) | none | BSD-3-Clause; vendored `zstd/internal/xxhash` is MIT |
| `github.com/ulikunitz/xz` | v0.5.18 | none | BSD-3-Clause |

- `klauspost/compress` also contains Apache-2.0 (`gzhttp`) and other MIT code (`s2/cmd/...`) that rpmguard does not
  import, so it isn't linked.
- No cgo; `CGO_ENABLED=0` builds work. `klauspost/compress` has optional assembly fast paths and one small
  internal package using `unsafe`, which is normal for a compression library.
- The first version of this ADR said "BSD-licensed": not quite, since one linked package is MIT. Both are
  permissive and compatible with rpmguard's MIT licence.
- **Redistribution:** BSD-3-Clause and MIT require keeping the copyright notices with binaries, so release
  artifacts (RPM, container image) must ship a third-party notices file.

## Consequences

- rpmguard handles current EL and Fedora repositories as a single static binary.
- Two supply-chain dependencies to watch; `go.sum` pins them, and the CI vulnerability check (when added) should
  cover them.
- Tests need fixtures in all three formats. The libraries can also write them, so `internal/testrepo` can generate
  fixtures instead of storing opaque binaries.

Since ADR 0007, bzip2 is read too (standard library), because dnf does.

## Alternatives considered

- **Shell out to `xz` and `zstd`:** no Go dependencies, but a runtime requirement on the host, harder tests, and
  process handling on every run.
- **gzip only in v0.1:** would fail on EPEL and Fedora, which are among the most common things to check.
