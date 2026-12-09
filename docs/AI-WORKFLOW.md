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
