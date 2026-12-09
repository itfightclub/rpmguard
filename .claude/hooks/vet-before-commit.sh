#!/usr/bin/env bash
# PreToolUse hook (Bash): before Claude runs `git commit`, run `go vet ./...`.
# If vet fails, exit 2: the commit is blocked and the vet output goes to Claude.
set -euo pipefail

# Fail closed: if the hook input can't be parsed, block (exit 2) rather than let
# a commit through unchecked.
if ! cmd=$(python3 -c 'import json,sys; print((json.load(sys.stdin) or {}).get("tool_input",{}).get("command") or "")' 2>&1); then
  echo "vet-before-commit: could not parse hook input: $cmd" >&2
  exit 2
fi

# Match `git commit` anywhere in the command: chains (`a && git commit`), a path
# to git (`/usr/bin/git`), and global options before the subcommand
# (`git -C dir`, `git -c k=v`, `git --no-pager`). Not `git commit-tree`.
if ! grep -Eq '(^|[;&|(]|\s)(\S*/)?git(\s+(-[cC]\s+\S+|--\S+))*\s+commit(\s|$)' <<<"$cmd"; then
  exit 0
fi

cd "${CLAUDE_PROJECT_DIR:-.}"
if ! out=$(go vet ./... 2>&1); then
  echo "go vet failed, commit blocked:" >&2
  echo "$out" >&2
  exit 2
fi
