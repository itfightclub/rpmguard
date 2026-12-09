# CLAUDE.md

rpmguard is a Go CLI that checks whether the packages listed in an RPM (yum/dnf) repository's metadata actually
exist with the expected size, using HTTP `HEAD` for remote repos or `stat` for local ones, without downloading RPMs.
See [README.md](README.md) for the user-facing design.

## Status: scaffold, mostly unimplemented

Only `repo.ReadRepomd` / `Repomd.Primary` work and are tested. Everything else is a stub:

- `cmd/rpmguard/main.go` declares the `-repo` and `-format` flags, then prints `rpmguard: not implemented` and exits 2.
- `repo.ReadPackages` walks XML tokens but never decodes `<package>` elements or calls `visit`.
- `HTTPChecker.Check` and `LocalChecker.Check` return an empty `Result`.
- `internal/report/{text,json}.go` contain only `package report`.

The comments in the stubs are the author's TODO notes and describe the intended design. Read them before
implementing a piece, and replace them once the code is written. This looks like a learning project, so keep
changes small and explain non-obvious Go idioms when asked.

## Commands

```sh
go build ./...
go vet ./...
go test ./...
go test ./internal/repo -run TestReadRepomd -v   # single test
go run ./cmd/rpmguard -repo <url-or-dir> [-format text|json]
```

Module `github.com/itfightclub/rpmguard`, `go 1.25.0` in go.mod; the dev container runs Go 1.26.0.
Standard library only, no third-party dependencies: keep it that way unless the user agrees otherwise.

## Architecture

```text
cmd/rpmguard      main: parse flags, pick a checker (URL vs directory), run, print. No parsing logic here.
internal/repo     repomd.xml -> primary metadata location; stream <package> entries via a visit callback
internal/check    Checker interface + Result; HTTPChecker (HEAD) and LocalChecker (os.Stat)
internal/report   text and JSON output
```

Intended flow: read `repodata/repomd.xml` -> `Primary().Location.Href` (relative to repo root, usually `.xml.gz`) ->
open/fetch it, wrap in `gzip.NewReader` when compressed -> `ReadPackages(r, visit)` -> `Checker.Check` per package ->
report.

## Design rules (from the author)

- **"Missing" is different from "could not check."** A network error, timeout, permission error or unexpected status
  goes in `Result.Err`; only a definite absence (e.g. 404, `fs.ErrNotExist`) means `Exists == false` with no error.
  Never report a failed check as a missing file.
- **Stream, don't accumulate.** `ReadPackages` decodes one package at a time and hands it to `visit`. Don't collect
  all packages into a slice.
- **Inject dependencies.** `HTTPChecker` takes a `*http.Client` so tests can use `httptest.Server` with short timeouts.
  Pass `context.Context` through to requests.
- **Path safety in `LocalChecker`.** Validate that the joined path stays under `Root`, so a location like
  `../../etc/passwd` cannot escape. Do this before `os.Stat`.
- **No checksum verification in the first milestone.** It needs the full file and some metadata omits checksums;
  `Package.Checksum` is optional.

## Metadata notes

- Struct tags in `repomd.go` deliberately omit XML namespaces, so they match the default
  `http://linux.duke.edu/metadata/repo` namespace. Only the needed subset is decoded; unknown elements are ignored.
- In primary.xml (namespace `http://linux.duke.edu/metadata/common`), each `<package type="rpm">` has
  `<location href="..."/>` (relative to the repo root, sometimes with an `xml:base` attribute), and
  `<size package="..." installed="..." archive="..."/>`. The `package` attribute is the `.rpm` file size to compare.
  `<checksum type="sha256" pkgid="YES">` holds the optional checksum.
- An HTTP `HEAD` response may have no `Content-Length` (`resp.ContentLength == -1`). Treat that as "size unknown",
  not as a mismatch.

## Testing conventions

- Table-free, standard `testing` package; fixtures live in `testdata/` next to the package (e.g.
  `internal/repo/testdata/repomd.xml`). Add small `primary.xml` fixtures for parser tests; tiny inline XML strings
  are fine for edge cases (see `TestPrimaryMissing`).
- Tests use `t.Fatal` for setup failures and `t.Errorf` for field comparisons, in the form `got = %q, want %q`.

## Repo housekeeping

- `SCRATCHPAD.md` is the author's gitignored scratch file; don't edit it or treat it as documentation.
- New domain words that trip the spell checker go in `.vscode/settings.json` under `cSpell.words`.
- The dev container (`.devcontainer/`) runs as user `rpmguard` with `/workspace` bind-mounted; `towncrier` is installed
  but there is no changelog config yet.
