# AI workflow log

How rpmguard is built with Claude Code: one short entry per milestone. Each entry records what was asked, how it
was planned, **what the AI got wrong and how that was caught**, and what the author decided themselves. The
mistakes are kept on purpose. They are the useful part.

Conventions: "the author" is the human maintainer; "Claude" is Claude Code (model noted per entry). Commits made
by Claude carry a `Co-Authored-By` trailer; the author's own commits don't.

Entry template:

```markdown
## YYYY-MM-DD: Mn, title  (model)
**Asked:** ...
**Planned:** ...
**Built:** commits a..b
**AI got wrong, and how it was caught:** ...
**Review pass:** who reviewed, what it found, what happened to each finding
**Author decided:** ...
```

---

## 2026-12-09: Step 0 + plan + M0 workflow setup  (Claude Opus 5.5)

**Asked:** survey the existing scaffold without changing anything, check the dev container toolchain, write a v0.1
plan in plan mode and stop for approval; after approval, set up the AI workflow (CLAUDE.md, hooks, skills, this
log, ADRs, CI).

**Planned:** read-only survey first (every file, git state, toolchain), plus a check of real public mirrors'
`repomd.xml`. That check changed the plan: AlmaLinux uses gzip, EPEL 9 xz, EPEL 10 and Fedora zstd, and the
standard library only reads gzip. The plan listed seven open questions, and the author answered them in the plan
file itself. The answers are kept verbatim in [PLAN.md](PLAN.md).

**Built:** `ae52801..` (see `git log`): baseline scaffold commit (the author's files, unchanged), line-ending
normalization, PLAN.md, dev container (Go 1.27.5, pinned golangci-lint), lint config, Claude settings and hooks,
two skills, CLAUDE.md update, ADRs 0001-0005, CI.

**AI got wrong, and how it was caught:**

- *Internal inconsistency in the plan.* The CI section said "Go version comes from `go.mod`", while decision D5
  set `go.mod` to 1.26.0 and the toolchain to 1.27.5. Caught by Claude while writing the workflow; CI now tests
  both (1.27.5 on amd64/arm64, 1.26.x as the minimum).
- *Unverified claim stated as fact.* The plan said the two decompression libraries have "no further transitive
  dependencies". Nobody had checked. ADR 0002 turns it into a check to do when they are added, in M2.
- *A wrong guess about git state.* After the line-ending commit, `git status` still showed 13 modified files with
  an empty diff. It was stale stat data on the Windows bind mount, not real changes; `git add -u` cleared it.
  Checked with `git diff` and `git ls-files --eol` before moving on, rather than committing blindly.
- *A pinning trap avoided.* `git ls-remote` on an annotated tag returns the tag object, not the commit; pinning
  `golangci-lint-action` to that SHA would have been wrong. Caught by resolving `^{}`.
- *Lint found a real issue in existing code:* `err == io.EOF` in the `primary.go` stub (errorlint). Fixed in the
  lint commit, with the reason given.

**Not verified (honest gaps):**

- The format hook was pipe-tested (formatting, syntax error, non-Go file) and so was the vet hook (chained
  commands, `git -C`, a failing module). Neither fired live in this session, because Claude Code only watches
  `.claude/` if it existed at startup. They need a restart to load.
- The CI workflow has never run: there is no YAML/actionlint tool in the container and nothing has been pushed.
  The commands it runs pass locally.
- The new Dockerfile was not rebuilt (that can't be done from inside the container). Its golangci-lint install
  step was dry-run on its own in a scratch directory: download, sha256 check and `version` all passed.

**Review pass:** a fresh general-purpose subagent (no shared context) reviewed `5230adc..7815f63`.
It reran build, vet, race tests and lint (all pass) and checked the golangci-lint checksum. Findings, and what
happened to each:

1. *AI-WORKFLOW.md missing, and CLAUDE.md said "M0 done"*: true at review time. This entry fixes the first part;
   the status line now says M0 is pending a container rebuild and a live hook check.
2. *CLAUDE.md said "the dev container runs Go 1.27.5"*: an over-claim, since the running container is still 1.26.0
   with no golangci-lint. Reworded.
3. *The vet hook's regex missed `git -c k=v commit`, `git --no-pager commit` and `/usr/bin/git commit`, and the hook
   failed open on bad input*: reproduced, then fixed (broader regex, exit 2 when input can't be parsed) and
   retested: 6 commit variants blocked, 3 non-commits allowed.
4. *The deny rules for `git push`/`git tag` are prefix matches, so `git -C . push` gets past them; `go env *` allows
   `go env -w`*: true. Left for the author, because it changes the guardrails/permissions. **The author approved
   the fix:** a PreToolUse hook (`block-push-tag.sh`) blocks every spelling of `git push`/`git tag` (tested:
   8 forms blocked, 4 look-alikes allowed, bad input blocked), and `go env *` was narrowed to `go env` and
   `go env GO*`.
5. *CLAUDE.md listed `-update` and the integration command as if they worked, and said the README holds the exit
   codes*: reproduced (`flag provided but not defined: -update`; README has no table). Marked as planned.
6. *CI*: no go.sum yet, so the setup-go cache may warn; arm64 runners are free only on public repos; the action
   SHAs couldn't be checked offline (Claude had resolved them with `git ls-remote`). No change yet; check the
   first run.
7. *ADR 0003 was vague about retries*: it now says at most one, for timeouts and 5xx only.
8. *Nits* (format hook fails open if python3 is missing, base image not pinned by digest): accepted for now.
9. *Guardrail scan* (hostnames, emails): no findings.

**Author decided:**

- xz/zstd via `klauspost/compress` and `ulikunitz/xz` (option A).
- **Staleness / `-max-age` is out of v0.1**, even though the original brief asked for it: "programs should be
  really good at one thing". It will be discussed later.
- Keep separate exit codes (0/1/2/3), with room for more.
- Follow `xml:base` for remote checks; local checks don't.
- Go 1.27.5.
- Baseline commit: left to Claude. It chose to commit the scaffold as-is, with nothing cut, so the "before" state
  stays visible.
- No `gh` or credentials in the dev container, because the container definition is public. Commits happen in the
  container; pushes happen from the Windows host.
- Conventional commits.

**Verified after the author rebuilt the container and restarted Claude Code (same day):**

- `go version` reports go1.27.5; `golangci-lint version` reports 2.16.0.
- Format hook, live: a badly spaced line written with the Edit tool was gofmt'd immediately.
- Vet hook, live: a temporary file with a `Printf` type mismatch made `git commit` fail with the vet error and no
  commit was created. The file was then removed.
- Push guard, live: both `git -C . push --dry-run` and `git push --dry-run` were blocked by `block-push-tag.sh`.
  The hook runs before the deny rule, so the deny rule itself wasn't exercised; it is now a backup.
- The remote is HTTPS, and VS Code's credential helper is forwarded into the container, so the author can push
  from the container terminal. Claude can't.
- The author pushed from the container terminal (HTTPS with VS Code's forwarded credential helper).
- First CI run ([48341594789](https://github.com/itfightclub/rpmguard/actions/runs/48341594789)): all four jobs
  passed (amd64 and arm64 on Go 1.27.5, amd64 on Go 1.26.x, lint), with no warnings. The setup-go cache warning the
  reviewer predicted didn't happen.
- *Small AI mistake:* the script Claude used to watch the CI run had a Python quoting error, so the watch reported
  "failed" even though CI passed. Caught by reading the output instead of trusting the exit status.

---

## 2026-12-09: M1, primary.xml parsing  (Claude Opus 5.5)

**Asked:** implement `ReadPackages` (stream `<package>` entries, `xml:base`, fuzz tests), tests first.

**Planned:** before coding, Claude listed four design questions and the author decided them (below). Claude
looked at the real AlmaLinux 9 BaseOS primary.xml (1,661 packages) to get the structure right, then built a
4-package fixture from it, documenting which entries are real and which were edited.

**Built:** `2265140..bec6b05`. Fixture + 9 tests → `feat(repo)` → fuzz tests → two `fix(repo)` commits after the
review → doc updates (ADR 0001 note, `xml:base` policy, ADR 0003 revision).

**Tests first, honestly:** 7 of the 9 initial tests failed against the stub for the expected reasons. Two
(`Empty`, `TruncatedBetweenPackages`) already passed, because the stub visits nothing and `encoding/xml` already
rejects an unclosed root. They guard against regressions; they didn't drive the code.

**AI got wrong, and how it was caught:**

- **A real bug:** an empty body, a body cut off before the root element, or an HTML error page parsed as "OK, 0
  packages", so a mirror serving a 404 page would have looked healthy. That breaks the project's core rule, and
  Claude's own commit message ("malformed or truncated XML are errors") over-claimed. **Caught by the review
  subagent**, which cut the fixture at every byte offset; Claude reproduced it (5 bad offsets of 2,511) before
  fixing it, and the reproduction became a permanent test.
- **Weak spots:** repeated `<checksum>`/`<location>` were merged silently (a checksum value could end up with
  the wrong type), and `<package>` was matched by local name in any namespace. Caught by the review; fixed after
  the author decided.
- **Dead code:** a constant meant for the `xml:base` struct tag, which Go can't use there. Caught by lint
  (`unused`) before the first commit.
- **Overstated fuzzing:** the reviewer suggested a fuzz property that "would have found" the bug. As written, it
  only checks cutting the last byte of a document, so it would not have caught a cut before the root element.
  The every-prefix unit test is what covers that, and that's how it's recorded here.
- **Tests that would have lost their meaning:** making name/arch/version required would have left older tests
  failing, or passing, for the wrong reason (e.g. the invalid-size test). Their fixtures were completed first.

**Verified beyond unit tests:** throwaway (not committed) tests parsed the full AlmaLinux 9 BaseOS file after
each change: 1,661 packages, 2 MiB peak heap. Fuzzing: about 4.4M + 0.45M inputs over several runs, no failures.

**Review pass:** a fresh general-purpose subagent. Findings: 1 bug (above, fixed), 2 risks (repeated elements,
namespaces: fixed), 1 risk deferred to M4 (`xml:base` can point anywhere: policy recorded in the plan), and nits
(weak tests strengthened; size `+5`, missing version, non-UTF-8, memory per text node: decided as below).

**Author decided:**

- `Package` gets name, arch, epoch/version/release and `NEVRA()` (rpm -q style: a zero epoch is left out).
- Missing `<size>`: size unknown, shown as a warning, not a failure. Missing `href`: error naming the package.
- Read every `<package>`, whatever its type. rpmguard checks files, not dependency closure; that's
  `dnf repoclosure`'s job.
- Repeated elements and foreign namespaces: errors / ignored, as above. Name, arch and version are required,
  because every RPM has them. The epoch is optional. Size `+5` stays accepted (unambiguous, never seen in real
  repos). Non-UTF-8 fails with a clear message.
- `xml:base`: follow it over http/https by default; stricter policies per repo in the future config file.
- **Responsible load** (raised by the author during the review): concurrency 3 (dnf's default), ceiling 32 with an
  override flag, per-host rate limit of 10 requests/second (`unlimited` only when given explicitly), back off on
  429/503, stop calling a host after 20 consecutive failures (its packages become "could not check", exit 3),
  per-repo limits under a global budget later. ADR 0003 was rewritten before any of it was implemented.
- Later milestones added: multi-repo config file, listing-based backends (Artifactory API, S3, Pulp).

## 2026-12-09: M2, sources, decompression, metadata verification  (Claude Opus 5.5)

**Asked:** open metadata from a directory, `file://` or HTTP; decompress gzip, xz and zstd; verify the primary
metadata's checksum. Before M2 started, the author also asked to switch the push/tag guardrail from "deny" to
"ask", so they could approve a push instead of always doing it themselves.

**Planned:** check the two approved libraries (versions, licences, transitive deps, cgo) in a scratch module
before adding them. Write each piece tests-first: decompress, verifying reader, spool, source. One design question
went to the author: verify while parsing, or verify first (below).

**Built:** `ff5a7e9..` (see `git log`): `feat(repo)` decompress, verify and spool; `feat(source)`; ADR 0002
update and ADR 0006; seven `fix:` commits after the review. Before that, outside the milestone: `35b634a`
(guardrail to "ask") and `28d3cce`.

**Tests first, honestly:** most new tests failed against stubs for the right reasons. Some passed against the stub
because a stub that rejects everything or passes everything through also passes them: `Truncated`, `Corrupt`
and `RequiresLimit` (decompress), `Match` and `ReadError` (verify), `BadInput` (spool), and three in `source`.
They guard behaviour, but they didn't drive the code. Two of them were made stricter after the review.

**AI got wrong, and how it was caught:**

- **The guardrail hook blocked Claude's own work:** the first block hook matched "git push" in any command text,
  including the hook's own test cases and commit messages. Claude worked around it at the time; with "ask", the
  author approves instead.
- **A gap during the hook rename:** settings briefly pointed at a script that didn't exist yet, and by default a
  hook that can't start lets the command through. Caught by Claude while testing; fixed with `onFailure: block`.
- **"The author gets a prompt" was never true in this session:** CLAUDE.md said each push/tag shows an approval
  prompt. In auto mode an `ask` is refused without any prompt. Claude only asked about it afterwards; **the
  author's "nothing came up"** confirmed it with a harmless `git tag -l`. The guardrail held (it failed closed),
  and CLAUDE.md now says so.
- **The same overflow twice:** with a `math.MaxInt64` limit, the "read one byte past the limit" check overflowed.
  In decompress it panicked; in spool it silently returned an empty file and **skipped the checksum**. Claude
  caught both while writing the code, and each got a test that fails without the guard (checked by removing it).
- **Removed a check that had a second job:** a mutation test showed the `..` check in `parseHref` never decided
  anything about escaping the root (`filepath.IsLocal` covers that), so Claude removed it as dead code. **The
  review found its other job:** `a/b/../../repodata/x` stays inside the root, but a local repo reported it as
  "not found" while HTTP found the file. Same metadata, different verdict. Restored, with a test across both
  sources. Lesson: a passing mutation only shows that the tests didn't need the code, not that the code was useless.
- **Dependency docs were slightly wrong:** ADR 0002 said "BSD-licensed"; one linked part of klauspost/compress
  (vendored xxhash) is MIT. Caught by the dependency check, corrected.
- **Lint catches:** an unused test helper; `nilerr` on "not a URL means a path", which was intended but read like a
  bug, so it was restructured; `gosec` on `os.Stat` of the user's own `-repo` argument (annotated).

**Verified beyond unit tests:** throwaway tests (never committed) ran the real AlmaLinux 9 (gz, 12.4 MB), EPEL 9
(xz) and EPEL 10 (zst) primaries through spool → verify → decompress → parse: 1,661 / 26,838 / 26,111 packages.
The size and checksum matched repomd in every case, the decompressed size equalled `<open-size>`, and no temp
files were left. One live run against the AlmaLinux 9 mirror (2 requests). After the decoder cap, the real files
were checked again: they declare 8 MiB (xz) and 4 MiB (zstd) windows, well under the 64 MiB cap.

**Review pass:** a fresh general-purpose subagent. It found 7 problems; all fixed, each with a test that
failed first:

1. A FIFO in a local repo hung `Open` forever; the context couldn't stop it.
2. The `..` inconsistency above.
3. Uncompressed XML with more than 8 bytes of leading whitespace was called "not XML".
4. A tiny xz/zstd file could make the decoder allocate up to 512 MiB, whatever the output limit.
5. A panic while spooling leaked the temp file handle (on Windows, the file).
6. A mistyped `-repo` directory would have read as a missing `repomd.xml` (exit 1, not 2).
7. Double-encoded dots (`%252e`) passed the href check.

Smaller items were fixed: odd `file:` URLs, a nil-URL panic in `String()`, weaker tests made stricter, and a new
test that a cut-off download is a read error. Deferred: two `ErrTooLarge` sentinels (to M5, with the exit-code
mapping); redirects (below). Claude reproduced findings 2 and 3 before triage, and every fix started with a
test that failed (the FIFO test, for example, timed out after 2 s).

**Author decided:**

- Push/tag: "ask" instead of "deny", and Claude may show commit messages inline instead of writing them to a file.
- Verify first (ADR 0006): spool the compressed primary to a temp file, check its exact size and checksum, then
  decompress and parse. Temp files must always be cleaned up.
- md5 checksums are refused. Repo URLs with credentials, a query or a fragment are refused (credentials will come
  from the config file or the environment, never the URL).
- Redirects (including to other hosts) are followed for now; which hosts rpmguard may talk to (redirects and
  `xml:base`) is decided together in M4. Recorded in ADR 0006.
- All review findings fixed as listed.

**Still open from M2:** the decompressed size is only capped at `<open-size>`, not required to equal it; that
goes in with the pipeline in M5.

## 2026-12-09: M3, LocalChecker and path safety  (Claude Opus 5.5)

**Asked:** implement `LocalChecker` with path safety, tests first.

**Planned:** following the `add-check` skill, Claude wrote down every local case and its status before any code
(OK, SizeUnknown, SizeMismatch, Missing only for "no such file", Error for everything else). Two questions changed the
author's scaffold, so they went to the author first (below). Claude reused `source`'s href check rather than writing a
second one, because two path checks that disagreed caused M2's `..` bug.

**Built:** `b8d2b96..` (see `git log`): export `ParseHref` → `feat(check)` (types and `LocalChecker`) → docs →
after the review, `fix(source)` (`%`), `test(check)`, README.

**Tests first, honestly:** all 14 `LocalChecker` tests failed against the stub. That was partly the design: the zero
`Status` is `Unchecked`, so the stub's empty `Result` failed every assertion instead of passing some as "OK". The
tests added after the review pin behaviour that was already correct. To make sure they can fail, Claude reran the
"plain `os.Stat` instead of `os.Root`" mutation: three tests now catch it, where only one did before.

**AI got wrong, and how it was caught:**

- **A present file could be reported Missing:** `ParseHref` percent-decoded hrefs, so a file named `lit%41.rpm` was
  looked up as `litA.rpm`. That is the core rule broken. In M2 Claude had treated percent-encoding as a way to
  *attack* the path check, not as a way to check the *wrong file*. **Caught by the review subagent.** Before fixing
  it, Claude scanned 55,000+ real hrefs (AlmaLinux 9, EPEL 9, EPEL 10): none contains `%` (the only unusual character
  is `^`, from caret versions). So refusing `%` costs nothing in practice.
- **A mutation that proved nothing, again:** the third mutation didn't compile (an unused import), the same slip as in
  M2. Caught by reading the output ("build failed" is not "test failed"); redone properly.
- **Weak tests:** two tests asserted only `Status == Error`, which an unrelated setup failure would also satisfy.
  Caught by the review; they now check the reason.
- **An undocumented limit:** the doc comment said "symlinks within the root are followed", but `os.Root` refuses every
  absolute symlink, even one pointing inside the root. Caught by the review; now documented (README, comment) and
  pinned by a test.

**Verified beyond unit tests:** a throwaway test built a fake mirror from the real EPEL 9 and AlmaLinux 9 metadata,
with an empty placeholder file at each package's path and size, then checked every package: all 26,838 + 1,661 real
hrefs pass the path check. The one deleted file came back as `missing` and the one resized file as `size-mismatch`.
EPEL 9 took 0.5 s with a fresh `os.Root` per check.

**Review pass:** a fresh general-purpose subagent. 1 bug (the `%` decoding, fixed), and 2 points to document or
decide: absolute symlinks (documented and pinned), and the JSON form of `Status` plus the meaning of `Size` (`Size`
documented now; JSON strings deferred to M5). Nits: N identical errors when the root is unreadable (M5: `source.New`
already rejects a missing root, and the report will merge repeats), and a confusing message for `bash:1.rpm` (fixed).
6 missing tests, all added. It tried symlink chains, loops, absolute directory links, a symlinked root, a relative
root, a FIFO and 64 concurrent goroutines without finding an escape or a race.

**Author decided:**

- `Checker.Check(ctx, repo.Package)` replaces the scaffold's `(ctx, path, size)`, so results carry the package and
  each checker applies the `xml:base` rule itself.
- `Result.Status` replaces `Exists bool`; `Exists()` stays as a method.
- `%` in hrefs is refused; absolute symlinks stay Error and are documented; the rest of the review as listed.

## 2026-12-09: M4, HTTP checks, responsible load and the worker pool  (Claude Opus 5.5)

**Asked:** `HTTPChecker` with classification, the per-host rate limits and backoff from ADR 0003, and a bounded
`Run`. Tests first.

**Planned:** five steps, each tested and committed on its own: classification with a fake server
(`internal/testrepo`), the rate limit, politeness (429/503, one retry, circuit breaker), `Run`, then the review.
Time is injected, so limiter tests use a fake clock and never sleep. One question went to the author: redirects.

**Built:** `e2c81d0..` (see `git log`): refactor → `testrepo` → four `feat(check)` commits → docs → four `fix(check)`
commits after the review.

**Tests first, honestly:** each step's new tests failed against a stub, apart from those that check an absence:
"waits 0 s on another host", "unlimited never waits", "404 is never retried" and "the breaker doesn't trip on
non-consecutive failures" pass when the feature doesn't exist at all. Every feature was then mutated (removed or
broken on purpose) to confirm a test fails: 20 mutations across the milestone.

**AI got wrong, and how it was caught:**

- **A hang in the token bucket:** with rates like 2.7/s, float rounding left 0.9999999 tokens and a wait that
  truncated to 0 ns, so the loop spun forever (a CPU-burning hang in production after any 429). **Caught by
  Claude's own recovery test**, which hung; a mutation confirms the test catches it.
- **A test that couldn't fail:** Go's transport never asks for gzip on HEAD, so the "compressed length" test passed
  even with the `Accept-Encoding: identity` protection removed. Caught by a mutation; the test now simulates a proxy
  that adds gzip.
- **A missing test:** nothing checked that idle time can't exceed the burst (a quiet minute would have allowed 600
  requests at once). Caught by a mutation before the review.
- **Tests tied to real time:** after the limiter landed, the classification tests really slept and the package
  took 4.7 s. Fixed by making their helper unlimited with no backoff; the limiter has its own fake-clock tests.
- **A test that didn't reproduce the bug it was written for:** the first "`Run` waits for the producer" test
  passed against the broken code, because the workers only quit early when a queued package is waiting.
  Caught by running it before the fix; rewritten to fill the queue first.
- **Formatting outside the hook:** files edited by script skip the format-on-edit hook; lint (`gofmt`) caught it.

**Verified beyond unit tests:** one manual run of the real `HTTPChecker` and `Run` at default settings against the
AlmaLinux 9 mirror: 25 real packages `ok`, 1 made-up path `missing`, 26 requests in 2.33 s, which is exactly
3 burst + 23 at 10/s.

**Review pass:** a fresh general-purpose subagent. It confirmed that only 404/410 lead to Missing and that `Err`
and `Status` agree on every path, then found:

1. **Health was recorded only for the final host after redirects:** a redirector with occasional 503s was stopped
   after 20 retried-but-fine requests, and a throttled redirector never recovered.
2. **A huge `Retry-After` overflowed** to a negative pause, so the 429 was ignored.
3. **`Run` could return while the parser was still reading** (after a cancel): a data race for the caller.
4. **The rate-limit wait on a redirect hop used up Go's client timeout,** so our own politeness caused timeouts
   that counted against the host.

All four were reproduced by a failing test, then fixed; 1 and 4 by following redirects one hop at a time. Nits
fixed: host keys normalised, a minimum rate of 0.01/s (smaller ones spun), no saved-up burst after a pause
(requests resume at the halved rate). Documented: `emit` must not panic. Deferred to M5: show the final URL
when a redirect led to a mirror.

**Author decided:**

- Redirects: follow to any http(s) host, including https→http, at most 5 hops.
- All review findings fixed as proposed.

## 2026-12-15: M5, reports, exit codes, CLI  (Claude Opus 5.5)

**Asked:** text and JSON reports, exit codes, a testable `run()`, golden files, README usage.

**Planned:** Claude showed samples of both formats, with made-up numbers, before writing code, and three behaviours
to decide: what Ctrl-C prints, JSON when a run can't start, and when progress is shown. The author approved all of it.

**Built:** `7110791..` (see `git log`): `repo.LoadPrimary` (parse everything once before the first request); causes,
URLs and hosts in `check`; `report`; the CLI; then the review fixes, new exit codes and metadata file checks.

**Tests first, honestly:** the first tests for `LoadPrimary`, `report` and the CLI failed against stubs before the
code existed. In the first round of review fixes, tests and code were written in one go; there, removing the fix and
seeing a test fail is the evidence instead. The second round was tests-first again.

**AI got wrong, and how it was caught:**

- **The worst one:** a primary that declares 1,661 packages but contains none was reported as healthy, exit 0.
  Caught by the review.
- **Secrets in output:** Claude used Go's `URL.Redacted()`, which hides only passwords. A redirect to a signed URL
  would have put its signature in a CI log. Caught by the review; the second review then found more mistyped forms.
- **"At most 10 requests per second to any host" wasn't true:** limits were per port, so a mirror redirecting http to
  https got twice the rate. Caught by the review.
- **Ctrl-C was ignored while metadata was parsed, and could hide a problem already found.** Caught by the review.
- **Interrupted checks could be reported as failures:** Go's signal context has its own cancel cause. Caught by
  Claude on rereading, after its tests had passed.
- **Weak tests:** one passed with the size cap removed (found by mutation), one could not fail for the reason in its
  name (found by Claude), and seven protections had no test at all (found by the second review).
- **The test run opened so many local servers** that VS Code warned the author about 20+ forwarded ports. Harmless.

**Verified beyond unit tests:** the built binary against AlmaLinux 9 (gz), EPEL 9 (xz) and EPEL 10 (zst) with
`-limit 25`: exit 0, 7 of 7 other metadata files OK in each. Ctrl-C on a pseudo-terminal: partial report, no temp
files left.

**Review pass:** two fresh general-purpose subagents, the second only on the changes since the first. The first found
7 defects, the second 4 rare ones; neither found a failed check reported as missing. All were fixed. Kept as documented
limits: stdout closed with `>&-`, a resend by Go's HTTP client that the rate limiter doesn't see, and a cut-off
download without `Content-Length`.

**Author decided:**

- **Exit codes in process order.** The author asked whether the codes followed the run's stages. They didn't. They
  also gave `repomd.xml` its own code, and put broken metadata (3) before incomplete (4). Claude pointed out that
  "highest code wins" would then hide a known problem, so definite problems win over 4.
- **Check every file `repomd.xml` lists,** not only the primary. Claude had only asked about a missing primary.
- Count the rate limit per host name.

## 2026-12-15: After M5, follow dnf's rules  (Claude Opus 5.5)

**Asked:** the author asked what dnf's own rules are: "if dnf won't work, this should have an error too". Then: match
dnf, and make the settings flags.

**Planned:** read the source of librepo, libdnf and libsolv instead of answering from memory, and compare rule by rule.

**AI got wrong, and how it was caught:** by that comparison, after the author's question. Claude had picked limits that
sounded reasonable and never checked what dnf does. Packages got 5 redirects and metadata 10 (dnf: 6). rpmguard refused
repositories dnf accepts (no checksum, md5, bzip2, a primary stored elsewhere).

**Built:** dnf's redirect limit, timeout, checksum types and bzip2; `-max-redirects`, `-retries`, `-require-checksum`
and `-strict`; ADR 0007 with the comparison and links to the exact commits read. Tests first, then mutation checks.

**Review pass:** the author asked to test this before M6, so a fresh subagent compared it with dnf's source. 9
findings. The worst two were in the new flags: `-strict=false` passed a truncated `updateinfo` that dnf refuses (Claude's
own test asserted the wrong result), and `-retries 10` let three bad packages stop a healthy host, which hid a missing
package. Also: retries could block a worker for 17 minutes, a 438-byte bzip2 file could use 1 GB of memory, and four
things dnf refuses were accepted. Fixed with failing tests first; what is left is listed in ADR 0007 as known gaps.
Claude's comment that packages take "well under 1 MiB" was wrong too: measured, the largest is 1.2 MB.

**Author decided (2026-12-15):** also download the small files dnf always uses and compare their checksums, so a
damaged `updateinfo` of the right size is found. Built as its own change before M6.

**Author decided:** follow dnf by default, with flags for the settings. Claude proposed, and the author accepted, two
exceptions: fewer retries than dnf, and reporting metadata that contradicts itself.

## 2026-12-15: M6, real mirrors, recorded metadata, release notes  (Claude Opus 5.5)

**Asked:** first the checksum check of the small metadata files, then M6 from the plan.

**Built:** `6dc24cf..`: the checksum check (new status `checksum_mismatch`); recorded metadata from AlmaLinux 9, EPEL 9
and EPEL 10; `TestPublicMirrors`, which is opt-in and has a workflow started by hand; CHANGELOG.md; `-version`. The
recorded package lists were compared with a separate parser (Python), because golden files written by the code under test
only prove that it doesn't change. A full run over AlmaLinux 9 BaseOS found 1740 of 1740 packages OK in 3 min 18 s.

**Review pass:** a fresh subagent reviewed both. 4 medium and 7 low findings, no release blocker. Claude reproduced the
main ones and proposed a fix or a documented gap for each, and the author agreed to all.

**AI got wrong, and how it was caught (by that review):**

- **The new downloads ignored the project's own politeness rules.** They skipped the rate limit (21 requests per second
  instead of 10 with many files) and carried on after a 429, while the release notes written the same day said rpmguard
  honours `Retry-After`. They now share the limits of the checks.
- **The real-mirror test was nearly useless.** "Don't fail because a mirror is unhealthy" had become "pass with half the
  packages missing", and with every checksum wrong. The reviewer broke the program on purpose to show it. The test now
  fails for that, checked the same way.
- A server could send 1 GB for a file listed as 3 bytes, and the result was then "could not check", not "wrong size".
- Two entries of one type with different checksums passed, but dnf refuses them.
- A stalled download could hang for ten minutes, the primary included.
- `go install` builds called themselves `rpmguard/dev`, so a mirror admin couldn't tell the version.
- Four deliberate breakages passed all tests; each now has one that fails. One of Claude's own follow-up sabotages
  matched nothing and so proved nothing; it was noticed because the test passed.

**Author decided:** download and verify the small files, so a damaged one is found; add a `-version` flag. Tagging v0.1
is left to the author.

**Released:** the author tagged v0.1.0 (`e1bd407`) on 2026-12-15, after CI and the mirror workflow passed on GitHub.
Claude then installed the public version and ran it against AlmaLinux 9.
