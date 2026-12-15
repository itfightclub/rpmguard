# Recorded metadata

Public repository metadata, recorded on 2026-12-15, so the tests can read real files without the network:

| Directory | Source | Compression |
| --- | --- | --- |
| `almalinux9` | <https://repo.almalinux.org/almalinux/9/BaseOS/x86_64/os/> | gzip |
| `epel9` | <https://dl.fedoraproject.org/pub/epel/9/Everything/x86_64/> | xz |
| `epel10` | <https://dl.fedoraproject.org/pub/epel/10/Everything/x86_64/> | zstd |

What is original and what isn't:

- **`*-primary.xml.*`: cut down.** The first 15 packages, and up to 5 later ones with a `^` in the version,
  leaving out any whose entry is over 32 KiB. The entries
  are copied byte for byte; `packages="N"` is corrected, and the file is compressed again with a Go library. The hash in
  the file name is still the original's.
- **`repomd.xml`: original, except the primary's** checksums and sizes, which match the cut-down file. It also lists files
  that are not recorded here.
- **`*-comps-*`: original,** so the xz and zstd streams come from the real compressors.

`<name>.golden` next to each directory lists the packages as rpmguard reads them. When they were recorded, the lists
were compared with a separate parser (Python's `xml.etree`).

To record again, then review the diff and correct the date above:

```sh
go test -tags integration ./internal/repo -run 'TestRecord$' -record
go test ./internal/repo -run TestRecorded -update
```
