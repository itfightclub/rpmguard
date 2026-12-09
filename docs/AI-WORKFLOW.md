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
