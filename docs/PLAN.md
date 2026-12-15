# rpmguard v0.1 plan

> Approved 2026-12-09. Written by Claude Code in plan mode, then revised with the "Human Answers" below. Kept as a record; later changes go in ADRs and AI-WORKFLOW.md.

## Context

rpmguard is a Go CLI that confirms the packages listed in a yum/dnf repository's metadata really exist with the
expected size, without downloading them. It is also a public portfolio piece that shows how the work was planned,
built, tested and reviewed with Claude Code. This plan covers v0.1 and the AI-workflow setup that comes before it.

## Step 0: what is in the repo today (read-only survey, 2026-12-09)

**Code (scaffold, builds, 1 test file passes):**

| File | State |
| --- | --- |
| `internal/repo/repomd.go` | Works. Decodes `<revision>` and `<data type>` with checksum, location and size; `Primary()`. Tested with `testdata/repomd.xml` and an inline XML test. Does not decode `<timestamp>` or `<open-checksum>` yet. |
| `internal/repo/primary.go` | Stub: token loop, never decodes `<package>` or calls `visit`. |
| `internal/repo/types.go` | `Package{Path, Size, Checksum, ChecksumType}`. |
| `internal/check/checker.go` | `Result{Path, Exists, Size, Err}`, `Checker.Check(ctx, path, expectedSize)`. |
| `internal/check/http.go`, `local.go` | Stubs that return an empty `Result`. |
| `internal/report/{text,json}.go` | `package report` only. |
| `cmd/rpmguard/main.go` | Declares `-repo` and `-format`, prints "not implemented", exits 2. |

**Docs and config:** README.md (accurate "intended design" page), CLAUDE.md (accurate, describes the scaffold), MIT
LICENSE, `.vscode/settings.json` (cSpell words), `SCRATCHPAD.md` (gitignored notes; I read it but don't treat it as a spec).

**Git:** one commit (`Initial commit`). Everything else is uncommitted. The whole-file `LICENSE` diff is **only a
line-ending change** (no content change if you ignore CR at EOL). `.gitignore` adds the `SCRATCHPAD.md` entry and has
the same line-ending churn. This is probably CRLF/LF switching between Windows and WSL.

**Dev container toolchain:**

| Tool | Status |
| --- | --- |
| Go | 1.26.0 (`golang:1.26.0` image). **Latest stable is 1.27.5.** `go.mod` says `go 1.25.0`. |
| golangci-lint | **Missing.** Latest is v2.16.0. |
| goimports | Missing. Not needed: `golangci-lint fmt` (v2) runs the gofmt and goimports formatters. |
| git | 2.47.3, OK. |
| gopls | Present. |
| gh | Missing. Only needed for PRs or reading CI; optional. |

**Proposed dev container change** (I'll make it after approval; nothing gets installed by hand):
- Dockerfile: `FROM docker.io/library/golang:1.27.5`, and install a pinned golangci-lint v2.16.0 release binary,
  checksum-verified, in its own `RUN` layer.
- devcontainer.json: switch `"dockerFile"` to the current `"build": {"dockerfile": ..., "context": ".."}` form. No
  other changes.
- After that, rebuild the container (you do this; I can't).

**Real-world metadata I checked** (public mirrors, `repomd.xml` only):

| Repo | Primary compression |
| --- | --- |
| AlmaLinux 9 and 10 BaseOS | `.xml.gz` |
| EPEL 9 | `.xml.xz` |
| EPEL 10, Fedora 43 | `.xml.zst` |

All of them use sha256 metadata checksums. **The Go standard library has gzip but not xz or zstd**, so the v0.1
scope needs a decision (see Q1).

**Small things I'd change, with reasons** (none of them rewrites your work):
- Add `.gitattributes` with `* text=auto eol=lf` to stop the CRLF churn above.
- Add `.claude/settings.local.json` to `.gitignore`.
- Make the first commit your scaffold exactly as it is now (`chore: add project scaffold`), so the AI-assisted
  changes start from a clean, attributable baseline.
- CLAUDE.md's rule "no checksum verification in the first milestone" is about **package** checksums. v0.1 verifies
  **metadata** checksums (repomd → primary). I'll reword the rule to make that clear rather than drop it.

## v0.1 scope

1. **Metadata:** fetch `repodata/repomd.xml` and the primary metadata it points to, decompressing gzip, xz or zstd
   (chosen by the href suffix, then confirmed by magic bytes).
2. **Metadata integrity:** hash the compressed primary while streaming it and compare the result with repomd's
   `<checksum>` (sha256/sha512/sha1). Optionally also check `<open-checksum>` on the decompressed stream. A mismatch
   is a failure.
3. **Package checks:** for each `<package>`, send an HTTP `HEAD` request for remote repos, or `os.Stat` for a local
   path or `file://` URL. Compare with `<size package=...>`.
4. **Output:** `-format text|json` and the exit codes below.

**Out of v0.1:** staleness/`-max-age` (deferred by you, see D2), package checksum verification (needs a download),
metalink/mirrorlist, filelists/other/modules, GPG signatures, retries beyond one, and a GET fallback for servers that
reject HEAD.

### CLI

```text
rpmguard -repo <url|dir|file://...> [-format text|json] [-concurrency 3] [-rate 10] [-timeout 30s]
         [-limit 0 (all)] [-quiet]
```

`-limit N` checks only the first N packages. It is useful for a quick look, and it keeps the integration test polite.

### Result model and exit codes

`Status`: `OK`, `Missing` (404/410 or `fs.ErrNotExist`), `SizeMismatch`, `SizeUnknown` (no Content-Length; counted
as OK with a note), `Error` (could not check: timeout, 5xx, 403, permission, unsafe path, unexpected redirect).
`Result` gains `Status` and `Expected`, and `Size == -1` means unknown. The `Checker` signature stays as it is.

| Exit | Meaning |
| --- | --- |
| 0 | Everything checked and OK |
| 1 | Definite problems: missing, size mismatch, or metadata checksum mismatch |
| 2 | Usage error, or the run could not start (for example repomd unreachable) |
| 3 | No definite problems, but some packages could not be checked |

(This keeps "missing" separate from "could not check" all the way out to the exit code. More codes can be added
later, D3. The codes are documented in the README and ADR 0004 and treated as a stable interface.)

## Package layout and key interfaces

```text
cmd/rpmguard        main → run(ctx, args, stdout, stderr) int   (testable without os.Exit)
internal/repo       repomd.go     Repomd (+open-checksum), Primary()
                    primary.go    ReadPackages(r, visit) — token loop + DecodeElement per <package>
                    decompress.go Decompress(r, href) (io.ReadCloser, error)
                    verify.go     NewVerifyingReader(r, Checksum) — hashes while streaming; error at EOF on mismatch
internal/source     Source interface { Open(ctx, href string) (io.ReadCloser, error) }
                    HTTPSource{Base *url.URL, Client *http.Client, MaxBytes}; DirSource{Root}
internal/check      Checker (existing), HTTPChecker, LocalChecker (path safety: filepath.IsLocal + Rel check)
                    run.go        Run(ctx, packages iter.Seq2[repo.Package, error], Checker, n) → results
internal/report     Summary; Text(w, ...), JSON(w, ...)  — streaming per-result + final summary
internal/testrepo   test-only helper: builds a fake repo in t.TempDir() and serves it from httptest.Server
```

- **Streaming:** `ReadPackages` keeps its visit callback. `run` adapts it into a bounded channel feeding N workers, so
  memory use stays flat however large the repo is. Results go to the reporter as they arrive, and the summary is
  printed at the end. Output order is made deterministic by sorting only the problem list, which is small.
- **`xml:base`:** when a package's `<location xml:base=...>` is set, HTTP resolves the href against it, but only if
  the base is http(s). Local repos report `Error` ("remote base, cannot stat"). (D4)
- **Safety:** cap repomd at 10 MiB and cap primary at repomd's `<size>` plus some slack. Never follow redirects to a
  non-http(s) scheme. The User-Agent is `rpmguard/<version> (+https://github.com/itfightclub/rpmguard)`.
- **Responsible load** (ADR 0003, revised): per-host rate limit (10/s), concurrency 3 (dnf's default, ceiling 32),
  backoff on 429/503, and a per-host circuit breaker.

## Testable HTTP without the network

- **`internal/testrepo`** builds a repo from Go values: package list → primary.xml → compressed → repomd.xml with
  correct checksums, plus the `.rpm` files as sparse files of the right size. It serves the repo from
  `httptest.NewServer`. It can also inject faults per path: 404, 410, 403, 500, a slow response (beyond the client
  timeout), no Content-Length, a redirect, a wrong size, or a corrupted primary.
- **Recorded fixtures:** trimmed real metadata from AlmaLinux 9 (gz), EPEL 9 (xz) and EPEL 10 (zst): the real
  `repomd.xml` plus a primary cut to about 20 packages and re-compressed, with the checksums recomputed. These live in
  `internal/repo/testdata/recorded/` with a README that says where each one came from and when. They are refreshed by
  the opt-in integration test with `-record`. Public data only.
- Unit tests only ever use `httptest` URLs. Clients are injected, with timeouts in milliseconds.

## Testing strategy

| Layer | What |
| --- | --- |
| Unit | Parser fixtures and inline edge cases (missing size, `xml:base`, unknown elements, namespaces); decompress for each format plus a bad magic number; verifying reader for match, mismatch and truncation; checker classification for every status; path escape (`../`, absolute, symlink out of root). |
| Fuzz | `FuzzReadPackages`, `FuzzReadRepomd` (stdlib `testing.F`); the seed corpus is the fixtures. |
| Golden | `internal/report/testdata/*.golden` for text and JSON; CLI end-to-end goldens in `cmd/rpmguard/testdata/` against a `testrepo` server (exit code + stdout). Regenerate them with `go test ./... -update`. |
| Race | `go test -race ./...` everywhere, mainly for the worker pool. |
| Integration (opt-in) | `//go:build integration` + `RPMGUARD_INTEGRATION=1`: runs the CLI with `-limit 25` against public AlmaLinux 9, EPEL 9 and EPEL 10 mirrors (covering gz, xz and zst). It asserts that the run completes, the metadata checksums pass, and there are no `Error` results. It does not assert that mirrors are healthy. It is not run in the default CI; a separate `workflow_dispatch` job (and maybe a weekly schedule) runs it. |

## Steps (each one is small, tested and reviewed separately)

- **M0, workflow setup (Step 2):** `docs/PLAN.md`, the dev container change, `.gitattributes`, CLAUDE.md update
  (conventions, commands, definition of done, guardrails), `.claude/settings.json` (hooks: PostToolUse on Edit/Write
  of `*.go` → `gofmt -w` + `golangci-lint fmt`; PreToolUse on `git commit` → `go vet ./...`, blocking on failure;
  narrow allow-list: go build/test/vet, golangci-lint, read-only git; deny `git push` and `git tag`),
  `.golangci.yml`, two skills (`add-check`: tests first, then the implementation, report, docs; `milestone-review`:
  run a review subagent and log the result in AI-WORKFLOW.md), `docs/AI-WORKFLOW.md` (entry for this planning step,
  including what I got wrong), the first ADRs, the CI workflow, and new `cSpell.words` (EPEL, zstd, metalink,
  mirrorlist, filelists, reposync, golangci, klauspost, ulikunitz, testrepo, stdlib, goldens).
- **M1** primary parsing (`ReadPackages`, `xml:base`) + fuzz.
- **M2** sources (dir/file/http) + decompression + verifying reader.
- **M3** `LocalChecker` + path safety.
- **M4** `HTTPChecker` + classification + bounded `Run`. `xml:base` policy (author, 2026-12-09): default is
  to follow it over http/https only and report which hosts it points to; in the multi-repo config each repo
  can choose a stricter policy (same host only, or an allow-list).
- **M5** reports, exit codes, `run()`, CLI goldens, README usage. Carried over from the M2/M3 reviews: map both
  `ErrTooLarge` sentinels; require decompressed size == `<open-size>`; fixed, tested JSON strings for `Status`
  (`MarshalText`); `Unchecked` counts as Error (exit 4) on purpose; collapse repeated identical errors in reports;
  show the final URL when a redirect led to a mirror (a 404 there is reported as Missing for the repo).
- **M6** integration test + recorded fixtures + v0.1 release notes (tagging only when you say so).

Each step: tests first → implementation → `go build`, `go vet`, `go test -race`, `golangci-lint run`, with the output
shown to you → review subagent → AI-WORKFLOW entry → a small conventional commit (`feat:`, `fix:`, `test:`, `docs:`,
`chore:`, `ci:`, `build:`). Commits are local only; no pushes or tags (see D7 for how commits happen).

**ADRs (`docs/adr/`):** 0001 streaming XML via token loop + `DecodeElement`; 0002 decompression with
`klauspost/compress/zstd` + `ulikunitz/xz` (D1); 0003 responsible load (concurrency 3, per-host rate limit 10/s, backoff, circuit breaker); 0004 result statuses and exit
codes; 0005 output formats (text for humans; JSON with a `schema_version` for machines).

**CI (`.github/workflows/ci.yml`):** matrix `ubuntu-24.04` + `ubuntu-24.04-arm` (free for public repos, so arm64
is cheap); runs `go build`, `go vet` and `go test -race`. golangci-lint runs on amd64 via `golangci/golangci-lint-action`,
pinned by SHA. Go version comes from `go.mod`.

## Later milestones (not v0.1)

v0.1.0 was released on 2026-12-15. None of these has been started, and the author chooses the next one.

Staleness by metadata age (`-max-age`), to be discussed first so rpmguard stays focused on one job. Prometheus
metrics (`-metrics` text exposition, or a `serve` mode), scheduled checks around `dnf reposync`, an RPM
package (spec file), a container image (both must ship a third-party licence notices file, ADR 0002), a GitHub Action, package checksum verification (download mode),
metalink/mirrorlist support, and comparing a mirror against an upstream reference.

Added 2026-12-09 after discussing M1 with the author:

- **Multi-repo config file** passed with a flag: a list of repos, each with its own URL or path, backend type and
  settings (auth, concurrency). JSON needs no dependency; YAML would need one (ask first). v0.1 prepares for it by
  having `run()` take a single repo setting, so that multi-repo becomes a loop.
- **Listing-based backends**: fetch one inventory per repo instead of a HEAD per package. Artifactory (File List API
  or AQL, with sha256, so checksums are checked without downloads; must know whether a repo is local, remote or
  virtual, because absence from a remote repo's listing means "not cached", not "missing"), S3 (`ListObjectsV2`),
  Pulp. Each is a new backend file behind the existing `Checker` interface. Needs an ADR on holding the inventory
  in memory.
- **Dependency closure** (do all dependencies resolve across repos?) is a different job, done by `dnf repoclosure`,
  and is out of scope unless the author decides otherwise.

## Decisions (from your answers below)

- **D1** Add `github.com/klauspost/compress` (zstd) and `github.com/ulikunitz/xz`: approved. These are the only new
  dependencies. CLAUDE.md's "standard library only" rule becomes "stdlib only, except these two; ask before adding more."
- **D2** Staleness/`-max-age` is **removed from v0.1** and moved to later milestones for discussion. Note: this
  changes the scope from your original brief, which asked for it. AI-WORKFLOW.md will record that decision as yours.
- **D3** Keep exit codes 0/1/2/3; more can be added later.
- **D4** Follow `xml:base` for remote checks (http/https only); report `Error` for local checks.
- **D5** Dev container image goes to `golang:1.27.5`. My reading for `go.mod`: set `go 1.26.0`, so the module still
  builds with both supported Go releases, while CI and the container run 1.27.5. Say if you'd rather have `go 1.27.0`.
- **D6** Baseline commit, my call as you asked: **don't cut anything back.** The scaffold builds, its test passes,
  and the README is honest that it isn't implemented yet. Trimming it would rewrite your work and blur the "before"
  picture readers will want to see. So two commits, authored by you, with no AI trailer:
  1. `chore: add project scaffold`: your files exactly as they are (SCRATCHPAD.md stays ignored).
  2. `chore: normalize line endings`: add `.gitattributes`, then `git add --renormalize .`. This is where the
     whole-file LICENSE diff goes, keeping it separate from real changes.
- **D7** No gh in the container: agreed, and your security reasoning is right (the container definition is
  committed, so credentials don't belong in it). A smoother way that keeps that property:
  - **Commit inside the container, push from Windows.** Commits need no credentials. Committing in the container
    means the Claude Code `go vet` hook runs, and line endings are LF. I'll make local commits once each milestone
    is reviewed, and you push from your Windows checkout (or GitHub Desktop) whenever you like.
  - Optional: VS Code Dev Containers already forwards your Windows Git Credential Manager (and ssh-agent, if you
    use one) into the container, so `git push` from the container terminal also works without storing anything in
    the image. Claude would still never push.
  - The CRLF churn probably came from committing on the Windows side with `core.autocrlf=true`; `.gitattributes`
    fixes this whichever side you commit from.
- **Conventional commits** confirmed; they go in CLAUDE.md as a rule.

## Open questions (answered)

1. **xz/zstd decompression.** The standard library has neither, and EPEL and Fedora need them. Options:
   (a) **recommended:** add `github.com/klauspost/compress/zstd` and `github.com/ulikunitz/xz`, both widely used,
   pure Go and BSD-licensed, with no further transitive dependencies;
   (b) shell out to the `xz`/`zstd` binaries (no Go dependencies, but a runtime requirement that is harder to test);
   (c) gzip only in v0.1. Which one?
2. **Staleness.** Is a `-max-age` threshold enough for v0.1, or do you also want "compare with a reference/upstream
   mirror's revision" now? (I'd defer that.)
3. **Exit code 3** for "could not check", separate from 1. Do you want that, or would you rather fold it into 1?
4. **`xml:base` pointing to another host.** Follow it (current plan), or report it as `Error`?
5. **Go version.** Move the image to 1.27.5 and `go.mod` to `go 1.26.0` (the two supported releases)? Or keep
   `go 1.25.0`?
6. **Baseline commit.** OK to commit your current scaffold as-is first, with you as the author and no AI
   attribution?
7. **gh CLI** in the dev container: add it now (for CI and PR work later), or leave it out?

## Human Answers

1. option A
2. I would like a max age option, but that is further down the road. programs should be really good a one thing and not a swiss army knife. so future discussion.
3. I do like different error/exit codes based on the problem that happened. we can keep these now and potentially add more in the future.
4. Well if we are checking a remote, then we would need to follow it, if a local file check we wouldn't. so it should probably be followed.
5. we can me to 1.27.5
6. Yes, I guess we can do a commit now. maybe we need to cut some things back first to make that step will leave it up to you. 
7. i tried to add it to the container before, but the auth gets tricky as i am on windows 11. and as my dev container is part of my code, i think it would be unwise to add it there for security reasons. what I have been doing is working in the dev container then re-opening in my local path to do commits. let me know if you have a better way. 

Additional:
* I use conventional commits

## Verification

- After M0: you rebuild the container; `go version` shows 1.27.5; `golangci-lint version` shows 2.16.0;
  `go build ./... && go vet ./... && golangci-lint run && go test -race ./...` passes; editing a `.go` file triggers
  the format hook; a deliberately broken `go vet` blocks `git commit`.
- Per milestone: the outputs of the commands above are pasted in the conversation and summarized in AI-WORKFLOW.md.
- v0.1 end-to-end: `go run ./cmd/rpmguard -repo https://repo.almalinux.org/almalinux/9/BaseOS/x86_64/os/ -limit 25`
  exits 0; EPEL 9 (xz) and EPEL 10 (zst) with `-limit 25` exit 0; the same against a `testrepo` with one injected 404 exits 5 and shows that package as Missing; one
  injected timeout exits 4 and shows Error, not Missing. (Exit codes as revised in M5, see ADR 0004.)
