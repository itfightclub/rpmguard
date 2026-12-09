#!/usr/bin/env bash
# PreToolUse hook (Bash): never let Claude push or tag, whatever the spelling.
# The deny rules in settings.json only match the plain command (`git push ...`);
# this also catches `git -C . push`, `git -c k=v push`, `/usr/bin/git tag`, chains, etc.
# Exit 2 blocks the command and tells Claude why. Pushing is done by the author.
set -euo pipefail

if ! cmd=$(python3 -c 'import json,sys; print((json.load(sys.stdin) or {}).get("tool_input",{}).get("command") or "")' 2>&1); then
  echo "block-push-tag: could not parse hook input: $cmd" >&2
  exit 2
fi

if grep -Eq '(^|[;&|(]|\s)(\S*/)?git(\s+(-[cC]\s+\S+|--\S+))*\s+(push|tag)(\s|$)' <<<"$cmd"; then
  echo "Blocked: Claude never runs git push or git tag in this repo (CLAUDE.md guardrails). Ask the author to do it." >&2
  exit 2
fi
