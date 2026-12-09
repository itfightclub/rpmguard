# rpmguard

RPMGuard checks RPM repository metadata and package files for availability and basic validity, using HTTP HEAD requests
for remote repositories or direct filesystem checks for local repositories—without downloading the RPMs.

> **Status: early development.** The project structure and core types are in place, but most functionality is not
> yet implemented. The CLI currently exits with `rpmguard: not implemented`. Everything below describes the intended
> design.

## Why

A yum/dnf repository can look healthy (its `repomd.xml` loads fine) while the packages it lists are missing,
truncated, or out of sync with the metadata. Finding this by downloading every RPM is slow and wasteful.
rpmguard reads the repository metadata and confirms that each listed package exists and has the expected size,
fetching only headers or file stats.

## How it works

1. Read `repodata/repomd.xml` and find the location of the **primary** metadata.
2. Fetch the primary metadata, check its size and checksum against `repomd.xml` before using it, then decompress
   it (gzip, xz or zstd) and stream it, so large repositories are never held in memory all at once.
3. For each package entry, check the file:
   - **Remote repositories:** send an HTTP `HEAD` request and compare `Content-Length` with the size in the metadata.
   - **Local repositories:** `stat` the file under the repository root and compare its size. Nothing outside the
     root is ever looked at. Symlinks are followed only if they are relative and stay inside the root: a symlink with
     an absolute target is reported as "could not check", even if it points into the repository.
4. Print a report as plain text or JSON.

Every result separates **"missing"** (the package is definitely absent) from **"could not check"** (a network
error, a timeout, permission denied, and so on), so a failed check is never reported as a missing file.

Package checksums are not verified in v0.1, because that needs the full file and some metadata leaves them out.
The metadata's own checksum is verified.

## Usage (planned)

```sh
# Remote repository
rpmguard -repo https://mirror.example.com/rocky/9/BaseOS/x86_64/os/

# Local repository, JSON output
rpmguard -repo /srv/repos/myrepo -format json
```

| Flag      | Default | Description                         |
| --------- | ------- | ----------------------------------- |
| `-repo`   | —       | Repository URL or local directory   |
| `-format` | `text`  | Output format: `text` or `json`     |

## Project layout

```text
cmd/rpmguard/        CLI entry point: parses flags, picks a checker, runs the checks, prints the report
internal/repo/       Metadata parsing
  repomd.go            reads repodata/repomd.xml to find the primary metadata
  primary.go           streams package entries from primary metadata through a visit callback
  types.go             Package type (path, size, optional checksum)
internal/check/      Package availability checks
  checker.go           Checker interface and Result type
  http.go              HTTPChecker: HEAD requests against a base URL (takes an injected *http.Client)
  local.go             LocalChecker: filesystem checks under a root directory
internal/report/     Output formatting (text, JSON)
```

## Development

The repository includes a dev container (`.devcontainer/`) based on the official `golang:1.26.0` image, with the
Go and Code Spell Checker extensions for VS Code. Open the folder in VS Code and choose **Reopen in Container**.
Docker and Podman both work.

Build and test from the repository root:

```sh
go build ./...
go vet ./...
go test ./...
```

Contribution guidelines:

- Keep repository parsing out of `main`; the CLI should only coordinate the pieces.
- Inject dependencies such as `*http.Client`, so tests can use `httptest` with short timeouts.
- Validate paths in `LocalChecker` so a package location like `../../etc/passwd` cannot escape the repository root.
- Add small XML fixtures (`repomd.xml`, `primary.xml`) for parser tests.

## License

[MIT](LICENSE) © 2026 IT Fight Club
