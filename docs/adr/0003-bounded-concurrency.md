# 0003: Bounded worker pool for package checks

- Status: Accepted (to be confirmed when M4 is implemented)
- Date: 2026-12-09

## Context

One `HEAD` request per package, done serially, takes hours on a large repository. Unbounded concurrency would
hammer volunteer-run mirrors and run out of file descriptors.

## Decision

- A fixed pool of N workers (`-concurrency`, default 8) reads packages from a small buffered channel. The parser
  callback feeds the channel, so backpressure stops the parser when workers are busy (streaming is preserved,
  ADR 0001).
- One shared `*http.Client` with a per-request timeout (`-timeout`, default 15s) and `MaxIdleConnsPerHost` equal
  to N, so connections are reused rather than reopened.
- Cancelling the context (Ctrl-C, or a fatal metadata error) stops the producer and the workers; no goroutine leaks.
  This is tested with `-race`.
- At most one retry per package in v0.1, and only for timeouts and 5xx (PLAN: "retries beyond one" are out of
  scope); a check that still fails is reported as `Error`, never
  `Missing` (ADR 0004).

## Consequences

- The default is gentle on mirrors; users who own the server can raise it.
- Results arrive out of order; reports sort the (small) problem list for deterministic output.

## Alternatives considered

- **Goroutine per package with a semaphore:** same effect, but more goroutines alive at once and harder cancellation.
- **`errgroup.SetLimit`:** clean, but it is in `golang.org/x/sync`, a dependency, and the first error cancels
  everything, which is not wanted (one failed package must not stop the run).
- **Per-host rate limiting:** useful later if `xml:base` spreads packages across hosts; not needed for v0.1.
