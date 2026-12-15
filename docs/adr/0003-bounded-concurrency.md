# 0003: Responsible load: concurrency, rate limits and backoff

- Status: Accepted. Revised 2026-12-09 before implementation, after the author asked for responsible defaults;
  the first version only capped concurrency (8 workers) and had no rate limit.
- Date: 2026-12-09

## Context

rpmguard sends one `HEAD` request per package to servers it doesn't own. Many of them are volunteer-run
mirrors. A concurrency cap alone isn't enough: against a fast, nearby mirror, a few workers can still make hundreds
of requests per second, which floods logs, trips CDN or WAF bans and looks like a scan. The author's goal:
**nobody should be able to hurt a host serving a repository by running rpmguard with its defaults.**

## Decision

All of this applies to HTTP checks. Local checks have no rate limit (concurrency still applies, e.g. for NFS).

| Setting | Default | Limit / override |
| --- | --- | --- |
| `-concurrency` (workers; also the max open connections per host) | **3**, the same as dnf's `max_parallel_downloads` | Hard ceiling **32**; above it requires `-allow-high-concurrency` |
| `-rate` (requests per second, **per host**, small burst allowed) | **10** | Any positive number; `-rate unlimited` turns it off. `0` is rejected, never "unlimited" |
| `-timeout` (per request) | 30s, the same as dnf (15s until ADR 0007) | |
| `-retries` | 1 (0 to 10), only for timeouts and 5xx, exponential backoff with jitter | |
| Consecutive failures before giving up on a host | 20 | |

Behaviour:

- **Per-host limits.** `xml:base` and redirects can spread packages over several hosts; each host gets its own
  rate limiter and connection cap. Redirect hops count against the limit.
- **Respect the server.** On `429 Too Many Requests`, or `503` with `Retry-After`, the whole host pauses for the
  requested time (capped), and its rate is halved, recovering slowly. The affected packages are `Error`, never
  `Missing` (ADR 0004).
- **Circuit breaker.** After 20 consecutive failures (timeouts, 5xx, connection errors) from one host, rpmguard
  sends that host no more requests. Its remaining packages are reported as `Error` ("host stopped responding") and
  the run exits 4. Other hosts continue.
- **Identify ourselves.** User-Agent: `rpmguard/<version> (+https://github.com/itfightclub/rpmguard)`, so mirror
  admins can see what is calling them and block or contact us.
- **Streaming is kept** (ADR 0001): a small buffered channel feeds the workers, so the parser waits when workers
  are busy. Cancelling the context (Ctrl-C, or a fatal metadata error) stops everything, with no goroutine leaks
  (tested with `-race`).
- **Standard library only.** The token bucket is a few lines over `time`; no `golang.org/x/time/rate` dependency.
- **Multi-repo config (later):** limits can be set per repo, under a global budget. Repos on the same host share
  that host's limiter, so splitting one mirror into many entries doesn't multiply the load.

## As built (M4)

- Token bucket per host, burst 3. Host keys are normalised (lower case, no trailing dot, default port filled in),
  so `example.com` and `example.com:80` share a bucket. `Rate` 0 in code means the default; the CLI will reject
  `0` from users. Rates below 0.01/s are refused (smaller ones overflow the wait).
- 429: pause the host for `Retry-After` (seconds or HTTP date; 5 s if missing or unreadable; capped at 60 s),
  halve its rate (never below 0.1/s), and report the package as `Error` without retrying it. 503 with
  `Retry-After`: the same pause and halving, then the one retry. The pause empties the bucket, so requests resume
  at the halved rate instead of with a burst saved up during the pause (M4 review).
- Other 5xx and timeouts: one retry after 1 s times a jitter in [0.5, 1.5).
- Recovery: each definite answer (any status but 429 and 5xx) raises a throttled rate by 1/50 of the configured
  rate, so about 50 successes get it back from half.
- With more `-retries`, the wait doubles each time up to 30 s, and a package gets only one retry after a
  `Retry-After` pause, so one bad package can't hold the whole host.
- Downloads of metadata (the primary and the small files, ADR 0007) share the rate limit, pauses and circuit breaker
  with the checks (M6 review: they ignored a 429 at first). They are not retried. The small files are only downloaded
  after their `HEAD` check passed. Only `repomd.xml`, the first request of a run, is outside the limiter.
- Circuit breaker: the first two failed attempts of a package count, so many retries of a few bad packages don't stop
  a healthy host; a definite answer resets the
  count. A stopped host also refuses redirects to it.
- Redirects: any http(s) host, at most 6 hops, the same as dnf (`-max-redirects`; author's decision, ADR 0007). rpmguard follows them itself, one request per
  hop: each hop waits for its host's token outside the request timeout, gets the full timeout, and is counted as
  a success or failure for its own host. A redirect loop or a non-http(s) target is `Error` but not a host
  failure (M4 review: with Go's built-in following, a healthy redirector could be stopped).
- Cancellation is never retried and never counts as a failure.
- **The rate limit goes by host name, not host:port** (M5 review): a mirror that redirects every request from http to
  https got twice the rate. The circuit breaker stays per host:port, or the answers of a healthy http port would keep
  resetting the failures of a dead https one.
- Known gap: if a server closes a reused connection without answering, Go's HTTP client sends the HEAD again by
  itself, which the limiter doesn't see. Preventing that needs a new connection per request, which is harder on the
  server.
- The CLI (M5) enforces the ceiling of 32 (1024 with the override) and refuses `-rate 0` and `-rate inf`; only the word `unlimited` turns the
  limit off.
- `-timeout` bounds connecting and waiting for an answer. Downloading a metadata file may take up to 10 minutes,
  since a large primary on a slow link takes longer than any one answer should, but ends when no data arrives for
  `-timeout` (M6 review).

## Consequences

- Gentle by default: at 10 requests/second, AlmaLinux 9 BaseOS (~1,700 packages) takes about 3 minutes and EPEL 9
  (~25,000) about 40 minutes. Server owners can raise the limits; `-limit N` gives a quick spot check; listing-based
  backends (Artifactory, S3; see PLAN later milestones) avoid per-package requests altogether.
- Results arrive out of order; reports sort the (small) problem list for deterministic output.
- More code to test: limiter, backoff and circuit breaker need fake clocks or short durations with `httptest`.

## Alternatives considered

- **Concurrency cap only (the first version of this ADR):** doesn't bound request rate on fast links.
- **Goroutine per package with a semaphore:** same effect as a pool, but more goroutines and harder cancellation.
- **`errgroup.SetLimit` / `golang.org/x/time/rate`:** clean, but dependencies, and errgroup cancels everything on
  the first error, which is not wanted.
- **Abort the whole run when a host fails:** rejected by the author; stopping only that host keeps the results
  from healthy hosts.
