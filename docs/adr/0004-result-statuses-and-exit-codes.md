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
| `Error` | Could not check | timeout, DNS, 5xx, 403, permission denied, unsafe path, unexpected redirect |

The zero value of `Status` is a sixth, internal one, `Unchecked` (added in M3): no checker set a status. It is
never OK, and reports count it as `Error`, so a checker bug can't make a broken repository look healthy.
`Result.Err` is set exactly when the status is `Error`.

Process exit code:

| Exit | Meaning |
| --- | --- |
| 0 | Everything checked and OK |
| 1 | Definite problems: missing, size mismatch, or metadata checksum mismatch |
| 2 | Usage error, or the run could not start (e.g. repomd.xml unreachable) |
| 3 | No definite problems, but some packages could not be checked |

If a run has both definite problems and errors, it exits 1: definite problems take priority.

Settled in M5:

- **Interrupted** (Ctrl-C, SIGTERM): a partial report; exit 1 if a definite problem was already found, else 3.
  Checks cut off by the signal are not counted as checked. A second Ctrl-C ends the program at once.
- **Metadata that contradicts itself** (`<checksum>`, `<size>` or `<open-size>` in repomd.xml) is definite: exit 1.
  Metadata that can't be fetched or parsed is exit 2, including a primary that repomd.xml names but the server
  doesn't have (404).
- **The report can't be written** (stdout closed, disk full): exit 2, unless the run would exit 1.
- If fewer packages were checked than listed and nobody interrupted, that is an error, never a smaller success.

## Consequences

- `rpmguard ... || alert` works; scripts can treat 3 as "retry later" rather than "page someone".
- The exit codes are a public interface: change them only with an ADR. The author wants room to add more later.
- 403 counts as `Error`, not `Missing`: some mirrors return 403 for paths they don't have, but treating it as
  missing would break the core rule.

## Alternatives considered

- **Fold "could not check" into 1:** simpler, but loses exactly the distinction the project exists to make.
