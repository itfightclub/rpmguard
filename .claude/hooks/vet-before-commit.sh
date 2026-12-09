#!/usr/bin/env bash
# PreToolUse hook (Bash): before Claude runs `git commit`, run `go vet ./...`.
# If vet fails, exit 2: the commit is blocked and the vet output goes to Claude.
set -euo pipefail

cmd=$(python3 -c 'import json,sys; print(json.load(sys.stdin).get("tool_input",{}).get("command",""))')

# Match `git commit` anywhere in the command, including `git -C dir commit`
# and chains like `go test ./... && git commit -m ...`.
if ! grep -Eq '(^|[;&|(]|\s)git(\s+-C\s+\S+)?\s+commit(\s|$)' <<<"$cmd"; then
  exit 0
fi

cd "${CLAUDE_PROJECT_DIR:-.}"
if ! out=$(go vet ./... 2>&1); then
  echo "go vet failed, commit blocked:" >&2
  echo "$out" >&2
  exit 2
fi
