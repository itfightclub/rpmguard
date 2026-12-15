# Changelog

Versions follow [semantic versioning](https://semver.org). Exit codes and the JSON format are interfaces: until 1.0 they
can change between minor versions, and the change is listed here.

## 0.1.0 (not released yet)

First release. rpmguard checks that the packages an RPM (yum/dnf) repository lists really exist with the right size,
without downloading them.

### What it does

- Checks remote repositories with HTTP `HEAD` and local ones with `stat`.
- Reads gzip, xz, zstd and bzip2 metadata, and verifies its size and checksum before using it.
- Checks every other file `repomd.xml` lists, and compares the checksum of the small ones dnf always uses (`updateinfo`,
  `group`, `modules`, `prestodelta`).
- Keeps "missing" apart from "could not check", in the report and in the exit code.
- Prints text for people or JSON for scripts. `-version` prints the version.
- Goes easy on servers: 10 requests per second, 3 at a time, honours `Retry-After`, and stops calling a host that keeps
  failing.
- Follows dnf's rules for redirects, timeouts and checksums ([ADR 0007](docs/adr/0007-follow-dnf.md)).

### What it doesn't do yet

- Verify package checksums or signatures: that needs the full files. A damaged package of the right size is not found.
- Verify GPG signatures of the metadata (`repomd.xml.asc`).
- Read mirror lists or metalinks. Give it one mirror's URL.
- Log in to a server: URLs with credentials are refused.
- Read lzma or zchunk metadata, or XML that isn't UTF-8. Those are reported as "could not check".

### Tested with

AlmaLinux 9, EPEL 9 and EPEL 10 (x86_64), on Linux amd64 and arm64. It compiles for Windows, but the tests don't run
there.
