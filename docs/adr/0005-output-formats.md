# 0005: Output formats: text for people, versioned JSON for machines

- Status: Accepted (details settled in M5)
- Date: 2026-12-09

## Context

rpmguard is run by people at a terminal and by scripts, cron and CI. Both need the same facts in different shapes.

## Decision

- `-format text` (default): a header (repo, revision, metadata checksum result), then **only problems** (`Missing`,
  `SizeMismatch`, `Error`, `SizeUnknown` notes) sorted by path, then a one-line summary with counts. `-quiet`
  prints the summary only. Plain text, no colour in v0.1.
- `-format json`: one JSON document with `schema_version: 1`, `repo`, `metadata` (revision, checksum result),
  `summary` (counts per status), `problems` (array of results with path, status, expected/actual size, error
  text) and `exit_code`. OK results are not listed; a large repo would produce megabytes of noise.
- Errors are stored as strings in JSON (Go `error` values don't marshal).
- Both formats are pinned by golden-file tests.

Settled in M5 (the author approved samples of both formats first):

- Text groups `Error` and `SizeUnknown` results by cause and shows three examples of each, so one dead host doesn't
  print thousands of lines. Missing and wrong-size packages are always listed in full. JSON lists everything.
- JSON is printed for every run that gets past flag parsing, also if it can't start; `error` says why and `complete`
  is false. A mistyped flag only prints to stderr.
- Both formats name the hosts contacted (for packages, and since M6 also for metadata files) and the final URL of a redirected one: rpmguard follows
  redirects and `xml:base` to any http(s) host, so the reader should see where the answer came from.
- Metadata files other than the primary have their own sections in text, and `metadata.files` and
  `metadata.problems` in JSON, so `summary` and `problems` stay about packages.
- Printed URLs never include credentials, a query or a fragment: redirects can lead to signed URLs (M5 review).
- Both formats escape unprintable characters, because names and errors come from the repository and could otherwise control
  the terminal or fake a line of the report.
- Progress goes to stderr, only if that is a terminal, and never with `-quiet`.

## Consequences

- JSON consumers can depend on `schema_version`; adding fields is compatible, but renaming or removing one means
  bumping it.
- Not listing OK packages means JSON can't be used as a full inventory; a `-all` flag can be added later if anyone
  needs that.

## Alternatives considered

- **JSON Lines, one result per package:** good for streaming, but awkward for the summary and for `jq` one-liners
  in CI. Could be added later as a third format.
- **Prometheus exposition:** planned as a later milestone, not v0.1.
