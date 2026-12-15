# 0004: Result statuses and exit codes

- Status: Accepted (plan question Q3)
- Date: 2026-12-09

## Context

The author's core rule: a check that *failed* must never be reported as a *missing* file. Scripts and CI jobs
using rpmguard need to tell "the mirror is broken" apart from "rpmguard couldn't tell" without parsing output.

## Decision

Per-package `Status`:

| Status | Meaning | Examples |
| --- | --- | --- |
| `OK` | Exists, size matches | 200 + matching Content-Length; `stat` size matches |
| `SizeUnknown` | Exists, size not reported | 200 with no Content-Length. Counted as OK, noted in output |
| `Missing` | Definitely absent | 404, 410, `fs.ErrNotExist` |
| `SizeMismatch` | Exists, wrong size | Content-Length or `stat` size differs from `<size package>` |
| `ChecksumMismatch` | Exists, content damaged | Only metadata files that are downloaded (added after M5, ADR 0007) |
| `Error` | Could not check | timeout, DNS, 5xx, 403, permission denied, unsafe path, unexpected redirect |

The zero value of `Status` is an internal one, `Unchecked` (added in M3): no checker set a status. It is
never OK, and reports count it as `Error`, so a checker bug can't make a broken repository look healthy.
`Result.Err` is set exactly when the status is `Error`, or `ChecksumMismatch` (with both checksums).

Process exit code, revised by the author in M5 before any release so that a higher code means the run got further:

| Exit | Meaning |
| --- | --- |
| 0 | Everything checked and OK |
| 1 | Wrong usage |
| 2 | `repomd.xml` could not be used: missing, unreachable or not valid |
| 3 | Broken metadata: a file `repomd.xml` lists is missing, has the wrong size or checksum, or can't be parsed |
| 4 | Incomplete: something after `repomd.xml` could not be checked, or the run was interrupted |
| 5 | Broken packages: missing or wrong size |

**Definite problems win over incomplete**: 5, then 3, then 4. "Highest code wins" would be simpler, but one timeout
would then hide a missing `filelists` file.

Details:

- A 404 for `repomd.xml` is 2, not 3: a mistyped `-repo` looks exactly the same. A repository argument that is refused
  (credentials, unknown scheme, no such directory) is also 2.
- Every file `repomd.xml` lists is checked for existence and size, because dnf needs more than the primary, and the ones
  dnf always downloads also by checksum (ADR 0007). They are
  checked before the packages, also if the primary is unusable, and `-limit` doesn't apply to them.
- A primary that rpmguard can't read for its own reasons (over its size cap, unsupported compression or encoding)
  is 4. Verified bytes that aren't a valid package list, or whose `packages="N"` is not the number of
  packages, are 3.
- A metadata download cut off by a server that sent no `Content-Length` can't be told apart from a short file: 3.
- **Interrupted** (Ctrl-C, SIGTERM): a partial report; 3 or 5 if such a problem was already found, else 4. Checks cut
  off by the signal are not counted as checked. A second Ctrl-C ends the program at once.
- **The report can't be written** (disk full, closed pipe): 4 instead of 0; other codes stay. Not detected if stdout is
  closed outright (`>&-`), because Go then opens `/dev/null` in its place.
- If fewer files were checked than listed and nobody interrupted, that is an error (4), never a smaller success.

The first version was 1 for all definite problems, 2 for usage errors and runs that couldn't start, and 3 for
incomplete runs.

## Consequences

- `rpmguard ... || alert` works; scripts can treat 4 as "retry later" rather than "page someone".
- The exit codes are a public interface: change them only with an ADR. The author wants room to add more later.
- 403 counts as `Error`, not `Missing`: some mirrors return 403 for paths they don't have, but treating it as
  missing would break the core rule.

## Alternatives considered

- **Fold "could not check" into the definite problems:** simpler, but loses exactly the distinction the project exists to make.
