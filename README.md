# rpmguard

RPMGuard checks RPM repository metadata and package files for availability and basic validity, using HTTP HEAD requests
for remote repositories or direct filesystem checks for local repositories—without downloading the RPMs.

> **Status:** v0.1 is ready but not released yet. See the [changelog](CHANGELOG.md) for what it does and doesn't do, and
> the [plan](docs/PLAN.md) for what may come later.

## Why

A yum/dnf repository can look healthy (its `repomd.xml` loads fine) while the packages it lists are missing,
truncated, or out of sync with the metadata. Finding this by downloading every RPM is slow and wasteful.
rpmguard reads the repository metadata and confirms that each listed package exists and has the expected size,
fetching only headers or file stats.

## How it works

1. Read `repodata/repomd.xml` and find the location of the **primary** metadata.
2. Check that the other files it lists (`filelists`, `other`, `updateinfo` and so on) exist with the right size. The
   small ones dnf always uses are also downloaded, to compare their checksum.
3. Fetch the primary metadata, check its size and checksum against `repomd.xml` before using it, then decompress
   it (gzip, xz, zstd or bzip2) and stream it, so large repositories are never held in memory all at once.
4. For each package entry, check the file:
   - **Remote repositories:** send an HTTP `HEAD` request and compare `Content-Length` with the size in the metadata.
   - **Local repositories:** `stat` the file under the repository root and compare its size. Nothing outside the
     root is ever looked at. Symlinks are followed only if they are relative and stay inside the root: a symlink with
     an absolute target is reported as "could not check", even if it points into the repository.
5. Print a report as plain text or JSON.

Every result separates **"missing"** (the package is definitely absent) from **"could not check"** (a network
error, a timeout, permission denied, and so on), so a failed check is never reported as a missing file.

Package checksums are not verified in v0.1, because that needs the full file and some metadata leaves them out.
The metadata's own checksum is verified.

## Usage

```sh
go install github.com/itfightclub/rpmguard/cmd/rpmguard@latest

# Remote repository: the URL of the directory that contains repodata/
rpmguard -repo https://repo.almalinux.org/almalinux/9/BaseOS/x86_64/os/

# A quick look at the first 25 packages
rpmguard -repo https://repo.almalinux.org/almalinux/9/BaseOS/x86_64/os/ -limit 25

# Local repository, JSON output
rpmguard -repo /srv/repos/myrepo -format json
```

| Flag | Default | Description |
| --- | --- | --- |
| `-repo` | (required) | Repository URL (`http`, `https`, `file`) or local directory. Credentials in the URL are refused |
| `-format` | `text` | `text` or `json` |
| `-limit` | `0` | Check only the first N packages; 0 means all. The metadata files are always checked |
| `-quiet` | off | Print only the summary line (text format), and no progress |
| `-version` | | Print the version and exit |
| `-rate` | `10` | Most requests per second to any one host, or `unlimited` |
| `-concurrency` | `3` | Checks to run at the same time, at most 32 |
| `-allow-high-concurrency` | off | Allow more than 32 (up to 1024). Only for servers you run yourself |
| `-timeout` | `30s` | How long to wait for an answer to one request, or for more data in a download |
| `-retries` | `1` | How often to repeat a package or file check after a timeout or server error, 0 to 10. Metadata downloads are not retried |
| `-max-redirects` | `6` | Redirects to follow for one request, 0 to 20 |
| `-require-checksum` | off | Refuse primary metadata without a checksum in `repomd.xml`, or with only md5 |
| `-strict` | on | `-strict=false` leaves out what dnf ignores, see below |

The defaults are deliberately gentle, because most mirrors are run by volunteers
([ADR 0003](docs/adr/0003-bounded-concurrency.md)). At 10 requests per second, AlmaLinux 9 BaseOS takes about
3 minutes and EPEL 9 about 40. rpmguard slows down when a server asks it to, and stops calling one that keeps failing.

### Compared with dnf

rpmguard follows dnf's rules, so a repository that dnf can't use is reported as an error: the same redirect limit and
timeout, and the same checksum types. By default it also reports metadata that contradicts itself, such as a wrong
size or package count, and missing files that dnf 4 only downloads when needed, such as `filelists`. Use
`-strict=false` to leave those out. The primary and the small files dnf always
downloads (`updateinfo`, `group`, `modules`, `prestodelta`) are downloaded and compared with their checksum. The others
are only checked for existence and size. [ADR 0007](docs/adr/0007-follow-dnf.md) has the full comparison.

### Exit codes

Higher means the run got further:

| Code | Meaning |
| --- | --- |
| 0 | Everything checked and OK |
| 1 | Wrong usage, such as a mistyped flag |
| 2 | `repomd.xml` could not be used: missing, unreachable, not valid, or refused by `-require-checksum`. Check `-repo` first |
| 3 | Broken metadata: a file `repomd.xml` lists is missing, has the wrong size or checksum, or can't be parsed |
| 4 | Incomplete: something could not be checked, or the run was interrupted |
| 5 | Broken packages: missing or wrong size |

Definite problems win over 4: with a missing `filelists` file and a package that timed out, the exit code is 3. So 3 and
5 mean the repository is broken, and 4 means rpmguard could not tell; trying again later often helps. The report lists everything found, whatever the code.

If stdout is closed outright (`rpmguard ... >&-`), the report is lost without an error.

### Output

The text report lists missing and wrong-size packages in full. Packages that could not be checked are grouped by
cause, with three examples each:

```text
Repository: https://mirror.example.com/almalinux/9/BaseOS/x86_64/os/
Metadata:   revision 1765360000, checksum OK (sha256)

MISSING (1)
  Packages/bash-5.1.8-9.el9.x86_64.rpm

WRONG SIZE (1)
  Packages/curl-7.76.1-31.el9.x86_64.rpm: expected 300421 bytes, found 1024

Checked 1661 packages: 1659 ok, 1 missing, 1 wrong size
```

`-format json` prints one document with every problem, also when the run could not start (then with an `error`
field). Packages that are OK are only counted. Errors also go to stderr.

```json
{
  "schema_version": 1,
  "repo": "https://mirror.example.com/almalinux/9/BaseOS/x86_64/os/",
  "complete": true,
  "metadata": { "revision": "1765360000", "checksum": "ok", "checksum_type": "sha256", "packages": 1661,
    "files": { "checked": 7, "ok": 7, "size_unknown": 0, "size_mismatch": 0, "missing": 0, "error": 0,
      "checksum_mismatch": 0 },
    "problems": [] },
  "hosts": ["mirror.example.com:443"],
  "summary": { "checked": 1661, "ok": 1660, "size_unknown": 0, "size_mismatch": 1, "missing": 0, "error": 0 },
  "problems": [
    {
      "package": "curl-7.76.1-31.el9.x86_64",
      "path": "Packages/curl-7.76.1-31.el9.x86_64.rpm",
      "url": "https://mirror.example.com/almalinux/9/BaseOS/x86_64/os/Packages/curl-7.76.1-31.el9.x86_64.rpm",
      "status": "size_mismatch",
      "expected_size": 300421,
      "actual_size": 1024
    }
  ],
  "exit_code": 5
}
```

`metadata.files` and `metadata.problems` are about the other files `repomd.xml` lists; each problem there has a `type`
(such as `filelists`) instead of a `package`. The primary file is described by `metadata.checksum` (`ok`, `mismatch` or
`not_verified`) and `error`. `not_verified` in a run without an error means `repomd.xml` gives no checksum.

`complete` is `false` if the run was interrupted or stopped by an error. With `-limit` it stays `true`, and a
`limit` field gives the number: compare `summary.checked` with `metadata.packages`. New fields may be added; anything else raises `schema_version`.

## Project layout

```text
cmd/rpmguard/        CLI: flags, wiring, progress line
internal/repo/       repomd.xml and primary metadata: verify, decompress, stream the packages
internal/source/     opens metadata files over HTTP or from a directory; checks every path
internal/check/      package checks: HTTP HEAD or stat, rate limits, backoff, worker pool
internal/report/     text and JSON reports, exit codes
internal/testrepo/   fake repositories for tests
internal/golden/     golden-file helper for tests
```

## Development

The repository includes a dev container (`.devcontainer/`) based on the official `golang:1.27.5` image, with the
Go and Code Spell Checker extensions for VS Code. Open the folder in VS Code and choose **Reopen in Container**.
Docker and Podman both work.

Build and test from the repository root:

```sh
go build ./...
go vet ./...
go test ./...
# after an intended change to the output, rewrite the golden files and review the diff
go test ./internal/report ./cmd/rpmguard -update
# opt-in: run against public mirrors (25 packages each, with the default rate limit)
RPMGUARD_INTEGRATION=1 go test -tags integration ./cmd/rpmguard -run TestPublicMirrors -v
```

The other tests never use the network. They read [recorded metadata](internal/repo/testdata/recorded/README.md) from
AlmaLinux and EPEL.

Contribution guidelines:

- Keep repository parsing out of `main`; the CLI should only coordinate the pieces.
- Inject dependencies such as `*http.Client`, so tests can use `httptest` with short timeouts.
- Validate paths in `LocalChecker` so a package location like `../../etc/passwd` cannot escape the repository root.
- Add small XML fixtures (`repomd.xml`, `primary.xml`) for parser tests.

## License

[MIT](LICENSE) © 2026 IT Fight Club
