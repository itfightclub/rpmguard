#!/usr/bin/env bash
# PreToolUse hook (Bash): every git push or git tag from Claude needs the author's
# approval, whatever the spelling. The "ask" rules in settings.json only match the
# plain command (`git push ...`); this also catches `git -C . push`,
# `git -c k=v push`, `/usr/bin/git tag`, chains, etc. It errs on the safe side:
# any command whose text contains such a git invocation (even inside a string)
# asks too.
#
# On a match it answers "ask": Claude Code shows the author the exact command and
# runs it only if they approve. If the hook input can't be parsed, it blocks
# (exit 2) rather than asking about something it couldn't read.
set -euo pipefail

if ! cmd=$(python3 -c 'import json,sys; print((json.load(sys.stdin) or {}).get("tool_input",{}).get("command") or "")' 2>&1); then
  echo "ask-before-push-tag: could not parse hook input: $cmd" >&2
  exit 2
fi

if grep -Eq '(^|[;&|(]|\s)(\S*/)?git(\s+(-[cC]\s+\S+|--\S+))*\s+(push|tag)(\s|$)' <<<"$cmd"; then
  cat <<'JSON'
{"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "ask",
 "permissionDecisionReason": "git push / git tag publishes to GitHub: rpmguard guardrail requires the author's approval."}}
JSON
fi
