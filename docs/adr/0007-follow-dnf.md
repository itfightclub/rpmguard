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
| Retries | 10 (libdnf `retries`) | **1**, to go easy on servers in trouble (ADR 0003) | `-retries` (0 to 10) |
| Primary without a checksum | accepted (librepo `yum.c`) | accepted, reported as "not verified" | `-require-checksum` refuses it |
| md5 metadata checksum | accepted (librepo `checksum.c`) | accepted | `-require-checksum` refuses it |
| Compression | gz, xz, zst, bz2, lzma, zck, depending on the build | gz, xz, zst, bz2; others are "could not check" | |
| `xml:base` on the primary | followed | followed for remote repositories | |
| Package size differs from `Content-Length` | the download fails | wrong size (exit 5) | |
| `<size>`, `<open-size>`, `packages="N"` in the metadata | ignored | **wrong ones are broken metadata (exit 3)** | `-strict=false` ignores them |
| Files other than the primary | dnf 4 downloads `group`, `modules`, `prestodelta` and `updateinfo` by default, others when needed | **all are checked** | `-strict=false` checks only those |
| Encoding | UTF-8, UTF-16, Latin-1 and more (libxml2 in Fedora's build) | UTF-8; others are "could not check" | |

The strict checks stay on by default because dnf is silent about the worst case: a primary that declares 1,661 packages
and contains none is just an empty repository to it.

## Consequences

- Without a checksum, nothing proves that the primary is the one the repository meant (ADR 0006 assumed there always
  is one). The report says so, and `-require-checksum` restores the old rule.
- md5 finds damage, not tampering.
- "Could not check" (exit 4) still covers things dnf can read and rpmguard can't. They are never called broken.
- dnf also has mirror lists, and tries another mirror when one fails. rpmguard checks one server at a time, so it can
  report an error where dnf would get the file elsewhere.
- These are dnf's rules on one day. Check the sources again when something doesn't match.
