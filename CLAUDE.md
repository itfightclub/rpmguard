# CLAUDE.md

rpmguard is a Go CLI that checks whether the packages listed in an RPM (yum/dnf) repository's metadata actually
exist with the expected size, using HTTP `HEAD` for remote repos or `stat` for local ones, without downloading RPMs.
See [README.md](README.md) for the user-facing design, [docs/PLAN.md](docs/PLAN.md) for the v0.1 plan and
milestones, and [docs/adr/](docs/adr/) for decisions. The project is also a public record of AI-assisted development:
[docs/AI-WORKFLOW.md](docs/AI-WORKFLOW.md) logs each milestone honestly, mistakes included.

## Status: v0.1.0 released 2026-12-15 (M0-M6 done); next milestone not chosen yet, see "Later milestones" in PLAN.md

The CLI works end to end: `cmd/rpmguard` (`run` in main.go, flags.go, progress.go) wires `source` -> `repo.Spool`,
`repo.LoadPrimary` -> `check.Run` -> `report.Report`. This looks like a learning project, so keep changes small and
explain non-obvious Go idioms when asked.

## Commands

```sh
go build ./...
go vet ./...
golangci-lint run ./...                          # config: .golangci.yml (v2)
golangci-lint fmt                                # gofmt + goimports
go test -race ./...
go test ./internal/repo -run TestReadRepomd -v   # single test
go test ./internal/report ./cmd/rpmguard -update # regenerate golden files, then review the diff
RPMGUARD_INTEGRATION=1 go test -tags integration ./cmd/rpmguard -run TestPublicMirrors -v   # opt-in, public mirrors
go run ./cmd/rpmguard -repo <url-or-dir> [-format text|json] [-limit N]
```

Module `github.com/itfightclub/rpmguard`, `go 1.26.0` in go.mod. The dev container and CI use Go 1.27.5 and
golangci-lint v2.16.0.

**Dependencies:** standard library, plus two approved for decompression (ADR 0002):
`github.com/klauspost/compress` (zstd) and `github.com/ulikunitz/xz`. Ask before adding any other.

## Definition of done (every change)

1. Tests first where practical; new behaviour has a test that failed before the change.
2. `go build ./... && go vet ./... && golangci-lint run ./... && go test -race ./...` all pass, and the **output is
   shown** to the user. Never claim something works without running it.
3. Docs updated: README if user-visible, an ADR for a real design choice, CLAUDE.md if a convention changed.
4. Small conventional commit (`feat:`, `fix:`, `test:`, `docs:`, `chore:`, `ci:`, `build:`, `refactor:`), with a
   scope when useful (`feat(check): ...`). Commits are made in the dev container, local only.
5. At the end of a milestone, use the `milestone-review` skill: independent review subagent, then an entry in
   `docs/AI-WORKFLOW.md`.

## Guardrails

- **Public sources only.** Fixtures, examples and tests use public distros and mirrors (AlmaLinux, Rocky, Fedora,
  EPEL) or `example.com`. No employer code, internal hostnames, configs or names, anywhere.
- **No network in unit tests.** Use `httptest` via `internal/testrepo` (fake package server with
  per-path faults and a request log). Real mirrors only in the opt-in
  `integration` build tag, with `-limit` to stay polite.
- **Never push, tag or publish a release** without the user's explicit go-ahead. Enforced for Claude by `ask`
  rules in `.claude/settings.json` and by `.claude/hooks/ask-before-push-tag.sh`, which also catches `git -C . push`,
  `git -c k=v push`, `/usr/bin/git tag` and chains: each one shows the author an approval prompt with the exact
  command. It errs on the safe side (even `git tag -l`, or a command merely containing the text, asks). `gh release`
  is denied outright. PreToolUse hooks use `onFailure: block`, so a missing or broken hook blocks instead of letting
  the command through. A commit message that mentions those commands also triggers the prompt; that's fine, the
  author approves it after reading the message.
- **In auto mode there is no prompt** (tested 2026-12-09: `git tag -l` was refused and the author saw nothing).
  An `ask` is then simply denied, which keeps the guardrail but means the author can't say yes. The author pushes
  from the container terminal; if Claude should push, the author switches out of auto mode first. In auto mode,
  keep the words "git push" and "git tag" out of commit messages, or the commit is refused too.
- Don't rewrite or delete the author's work without asking; say why a change is needed.

## Architecture

```text
cmd/rpmguard      main: parse flags, pick a checker (URL vs directory), run, print. No parsing logic here.
internal/repo     repomd.xml; Spool (verify size + checksum into a temp file); Decompress; ReadPackages (visit callback)
internal/source   open metadata files: DirSource (os.OpenInRoot) or HTTPSource (GET, raw bytes); New picks one
internal/check    Checker.Check(ctx, repo.Package) Result; Status; HTTPChecker (HEAD) and LocalChecker (os.Root stat);
                  limit.go (per-host token bucket, backoff, breaker; fake clock in tests); transport.go (the same limits for downloads); Run (worker pool)
internal/testrepo test-only fake repository server (httptest) or directory, with metadata; faults per path
internal/report   Report: collects results; Text, JSON, ExitCode
internal/golden   test-only golden-file helper (-update)
```

Every href from metadata goes through `source`'s check (relative, stays inside the root) before any file or
request; 404/410 and `fs.ErrNotExist` wrap `source.ErrNotFound`, anything else is "could not fetch".

Flow: read `repodata/repomd.xml` -> `Primary().Location.Href` (relative to repo root; `.xml.gz`, `.xml.xz`
or `.xml.zst` in real repos) -> spool it to a temp file and verify its size and checksum (ADR 0006), then decompress ->
parse once as a dry run (`repo.LoadPrimary`) -> `PrimaryFile.Packages(visit)` -> bounded worker pool calls `Checker.Check` per package -> report.

## Design rules (from the author)

- **"Missing" is different from "could not check."** A network error, timeout, permission error or unexpected status
  goes in `Result.Err`; only a definite absence (e.g. 404, `fs.ErrNotExist`) means `Exists == false` with no error.
  Never report a failed check as a missing file.
- **Stream, don't accumulate.** `ReadPackages` decodes one package at a time and hands it to `visit`. Don't collect
  all packages into a slice.
- **Inject dependencies.** `HTTPChecker` takes a `*http.Client` so tests can use `httptest.Server` with short timeouts.
  Pass `context.Context` through to requests.
- **Path safety in `LocalChecker`.** Every href goes through `source.ParseHref` before the disk is touched, so a
  location like `../../etc/passwd` is refused (Error, never Missing), and the stat goes through an `os.Root`, so a
  symlink can't escape `Root` either. Don't add a second, separate path check: the two would drift (M2 review).
- **No *package* checksum verification in v0.1.** It needs the full file and some metadata omits checksums;
  `Package.Checksum` is optional. *Metadata* checksums are verified (repomd `<checksum>` of the primary file,
  hashed while streaming), and so are the small files dnf always downloads (`updateinfo`, `group`, `modules`,
  `prestodelta`; author's decision, ADR 0007).
- **Be gentle with other people's servers** (ADR 0003): per-host rate limit (default 10/s), concurrency 3 (ceiling
  32 without `-allow-high-concurrency`), honour 429/`Retry-After`, stop calling a host after 20 consecutive
  failures. Never make a default more aggressive without asking.
- **Follow dnf** (ADR 0007): what stops dnf is an error here. Look dnf's rule up in librepo/libdnf/libsolv instead of
  guessing, and make a deliberate difference settable with a flag.
- **Exit codes are an interface:** 0 OK, 1 usage, 2 repomd.xml unusable, 3 broken metadata, 4 incomplete,
  5 broken packages; definite problems (5, 3) win over 4 (ADR 0004; table in the README). Don't change them without asking.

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
- Golden files (`testdata/*.golden`) pin report and CLI output.
- Recorded metadata from real public repos is in `internal/repo/testdata/recorded/`; its README says what was changed and
  how to record again (`TestRecord`, build tag `integration`, `-record`).
- User-visible changes go in `CHANGELOG.md`.

## Repo housekeeping

- `SCRATCHPAD.md` is the author's gitignored scratch file; don't edit it or treat it as documentation.
- New domain words that trip the spell checker go in `.vscode/settings.json` under `cSpell.words`.
- The dev container (`.devcontainer/`) runs as user `rpmguard` with `/workspace` bind-mounted; `towncrier` is installed
  but there is no changelog config yet. No `gh` or credentials in the container, by the author's choice.
- `.gitattributes` forces LF; the host is Windows, so don't reintroduce CRLF.
- Claude Code hooks (`.claude/hooks/`): Go files are formatted after each edit; `go vet` runs before `git commit`
  and blocks it on failure; any `git push` / `git tag` asks the author first.
