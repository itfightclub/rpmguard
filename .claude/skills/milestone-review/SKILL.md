---
name: milestone-review
description: Close out an rpmguard milestone - run the checks, get an independent review from a fresh subagent, fix or log what it finds, and add the dated entry to docs/AI-WORKFLOW.md. Use when the user says a milestone (M1, M2, ...) is done or asks for a review pass.
---

# Milestone review

## 1. Prove the current state

Run and show the output, unedited:

```sh
go build ./... && go vet ./... && golangci-lint run ./... && go test -race ./...
```

If anything fails, stop and fix that first. Don't review red code.

## 2. Independent review

Spawn a **fresh** general-purpose subagent (not a fork, so it doesn't share the author's assumptions). Give it:

- The milestone's goal from `docs/PLAN.md`, and the commit range (`git log --oneline <base>..HEAD`).
- CLAUDE.md's design rules, and an explicit list to check: missing vs could-not-check, streaming (no slices of all
  packages), context passed to requests, path safety before `os.Stat`, resource cleanup (`resp.Body.Close`),
  tests that could pass without testing anything, and network access in unit tests.
- The instruction to report findings only, ranked, with file:line and a concrete failing scenario, and to say
  "no findings" rather than invent some.

## 3. Triage with the user

For each finding: fix it (with a test that would have caught it), or record why not. Don't fix silently. The
user decides on anything that changes scope or interfaces.

## 4. Log it

Append to `docs/AI-WORKFLOW.md`, using the template at the top of that file:
what was asked, how it was planned, **what the AI got wrong and how it was caught** (review findings count; so do
mistakes the user caught), and what the user decided. Short and honest; no marketing.

## 5. Commit

`docs: log Mn review` plus any `fix:` commits, kept separate. Local commits only; never push or tag.
