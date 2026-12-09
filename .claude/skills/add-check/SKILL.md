---
name: add-check
description: Add or change a package check or result status in rpmguard (internal/check), tests first. Use when a new failure mode must be detected or classified, e.g. "treat 410 as missing", "flag redirects to another host", "add a LocalChecker case for symlinks".
---

# Add a check, tests first

rpmguard's core promise: **"missing" is never confused with "could not check."** Every change here must keep that.

## 1. Pin down the behaviour (before any code)

Write down, in your reply to the user:

- The trigger (HTTP status, header, `fs` error, path shape).
- The `Status` it maps to: `OK`, `Missing`, `SizeMismatch`, `SizeUnknown` or `Error`. Only a *definite* absence
  is `Missing`. If in doubt, it is `Error` with a useful `Err`.
- The exit code it leads to (ADR 0004 holds the table; the README too, from M5). If the exit code table must change, stop and
  ask: it is a public interface.

## 2. Write the failing test

- HTTP: add a fault to `internal/testrepo` if one doesn't exist, and a test in `internal/check/http_test.go` using
  `httptest.Server`, an injected `*http.Client` with a timeout in milliseconds, and no real network.
- Local: use `t.TempDir()`, never paths outside it. For path safety cases, assert that `os.Stat` is never reached
  (the result is `Error`, and the escaping path is in the message).
- Style: standard `testing`, `t.Fatal` for setup, `t.Errorf("Status = %v, want %v", got, want)`.

Run it and show that it fails for the right reason:

```sh
go test ./internal/check -run TestNewName -v
```

## 3. Implement

Make the smallest change that passes the test. Wrap errors with `%w` so callers can use `errors.Is`. Pass the
`ctx` through to requests.

## 4. Surface it

- If it adds a status or field: update `internal/report` text and JSON, then regenerate goldens with
  `go test ./internal/report ./cmd/rpmguard -update` and **review the golden diff** before keeping it.
- Update the README (statuses and exit codes) if user-visible.

## 5. Definition of done

```sh
go build ./... && go vet ./... && golangci-lint run ./... && go test -race ./...
```

Show the output. Then propose a conventional commit, e.g. `feat(check): classify 410 Gone as missing`.
