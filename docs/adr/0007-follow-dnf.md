# 0007: Follow dnf's rules

- Status: Accepted (author's decision, after M5)
- Date: 2026-12-15

## Context

rpmguard should answer "will this repository work?", and for most people that means "will dnf accept it?". Until now its
limits were our own choices, so it could call a repository broken that dnf uses happily, or follow a redirect chain
that dnf gives up on.

The facts below come from the source of librepo (downloads) and libsolv (parsing), which dnf 4 and dnf5 both use, and
libdnf (dnf 4's settings), as of 2026-12-15:
[librepo df18c0c](https://github.com/rpm-software-management/librepo/tree/df18c0c34554e8f110c142ce009e3ea49a6bc2c7),
[libdnf 8c2ea0b](https://github.com/rpm-software-management/libdnf/tree/8c2ea0b8ff4d1756116420334599835fdbdcdf9c),
[libsolv 4a1b700](https://github.com/openSUSE/libsolv/tree/4a1b700822a0e957f01b3cf92a951e9533414d48).

## Decision

**If dnf would fail, rpmguard reports an error.** By default it also reports metadata that contradicts itself, even
where dnf carries on. Differences can be set with flags.

| Rule | dnf | rpmguard | Flag |
| --- | --- | --- | --- |
| Redirects | 6 (librepo `handle.c`) | 6, for metadata and packages | `-max-redirects` (0 to 20) |
| Wait for an answer | 30 s (libdnf `timeout`) | 30 s | `-timeout` |
| Retries | up to 10, for package downloads ([dnf 8b68b9c](https://github.com/rpm-software-management/dnf/blob/8b68b9c0a4b1a50d38bdc7dc681e7ecbb4cb5187/dnf/base.py), `conf.retries`) | **1**, to go easy on servers in trouble (ADR 0003) | `-retries` (0 to 10); package and file checks only, not `repomd.xml` or the primary |
| Primary without a checksum | accepted (librepo `yum.c`) | accepted, reported as "not verified" | `-require-checksum` refuses it |
| md5 metadata checksum | accepted (librepo `checksum.c`) | accepted | `-require-checksum` refuses it |
| Text of the metadata checksum | compared exactly, so upper-case hex or spaces never match | the same: broken metadata (exit 3) | |
| Package `<checksum>` with an unknown type or invalid value | libsolv refuses the whole primary | the same: broken metadata (exit 3) | |
| Location of files dnf downloads | must be in `repodata/` or the repository root (librepo `yum.c`) | the same: `repomd.xml` is not valid (exit 2) | |
| Two entries of one type, different checksums | one file is compared with both, so it fails (librepo `yum.c`, `lr_yum_check_repo_checksums`) | the same: broken metadata (exit 3) | |
| Download that stalls | ends after `timeout` (below 1,000 bytes per second) | ends after `-timeout` without any data | `-timeout` |
| Compression | gz, xz, zst, bz2, lzma, zck, depending on the build | gz, xz, zst, bz2; others are "could not check" | |
| `xml:base` on the primary | followed | followed for remote repositories | |
| Package size differs from `Content-Length` | the download fails | wrong size (exit 5) | |
| `<size>`, `<open-size>`, `packages="N"` in the metadata | ignored | **wrong ones are broken metadata (exit 3)** | `-strict=false` ignores them |
| Files other than the primary | dnf 4 downloads `group_gz` (or else `group`), `modules`, `prestodelta` and `updateinfo` by default, or their `_zck` versions, others when needed | **all are checked** | `-strict=false` checks only those |
| Checksum of those default files | compared | compared: rpmguard downloads them, 1 to 4 MB in AlmaLinux 9 and EPEL (author's decision). A wrong one is broken metadata (exit 3) | |
| Encoding | UTF-8, UTF-16, Latin-1 and more (libxml2 in Fedora's build) | UTF-8; others are "could not check" | |

The strict checks stay on by default because dnf is silent about the worst case: a primary that declares 1,661 packages
and contains none is just an empty repository to it.

## Known gaps

Cases where dnf fails and rpmguard doesn't say so, or the other way round:

- **A damaged `_zck` file with the right size.** These are only checked for existence and size. With `-strict=false`,
  another size is "could not check": the size in `repomd.xml` may be what's wrong.
- Two entries of one type whose checksums are of different kinds (sha1 and sha256), or where only one has a checksum.
- A location that starts with `/`, such as `/repodata/x`: librepo seems to accept it, rpmguard refuses it. No tool is
  known to write these.
- Damaged files that dnf only downloads when needed, such as `filelists`, if the size is right. They are the largest
  ones, so they are not downloaded.
- A file named `.gz` that isn't compressed: libsolv reads it, rpmguard calls it broken.
- One XML element over 16 MiB is "could not check": reading it could use gigabytes of memory.

## Consequences

- Without a checksum, nothing proves that the primary is the one the repository meant (ADR 0006 assumed there always
  is one). The report says so, and `-require-checksum` restores the old rule.
- md5 finds damage, not tampering.
- "Could not check" (exit 4) still covers things dnf can read and rpmguard can't. They are never called broken.
- dnf also has mirror lists, and tries another mirror when one fails. rpmguard checks one server at a time, so it can
  report an error where dnf would get the file elsewhere.
- These are dnf's rules on one day. Check the sources again when something doesn't match.
