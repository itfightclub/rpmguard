#!/usr/bin/env bash
# PostToolUse hook (Edit|Write): format the Go file Claude just changed.
# Input: hook JSON on stdin. A gofmt failure (usually a syntax error) exits 2,
# which shows the error to Claude so it fixes the file straight away.
set -euo pipefail

file=$(python3 -c 'import json,sys; print(json.load(sys.stdin).get("tool_input",{}).get("file_path",""))')
case "$file" in
  *.go) ;;
  *) exit 0 ;;
esac
[ -f "$file" ] || exit 0

if ! out=$(gofmt -l -w "$file" 2>&1); then
  echo "gofmt failed on $file:" >&2
  echo "$out" >&2
  exit 2
fi

# golangci-lint fmt also runs goimports (import grouping); skipped until the
# dev container is rebuilt with golangci-lint installed.
if command -v golangci-lint >/dev/null 2>&1; then
  cd "${CLAUDE_PROJECT_DIR:-.}"
  golangci-lint fmt "$file" >&2 || exit 2
fi
