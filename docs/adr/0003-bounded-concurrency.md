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
| `-timeout` (per request) | 15s | |
| Retries | 1, only for timeouts and 5xx, exponential backoff with jitter | |
| Consecutive failures before giving up on a host | 20 | |

Behaviour:

- **Per-host limits.** `xml:base` and redirects can spread packages over several hosts; each host gets its own
  rate limiter and connection cap. Redirect hops count against the limit.
- **Respect the server.** On `429 Too Many Requests`, or `503` with `Retry-After`, the whole host pauses for the
  requested time (capped), and its rate is halved, recovering slowly. The affected packages are `Error`, never
  `Missing` (ADR 0004).
- **Circuit breaker.** After 20 consecutive failures (timeouts, 5xx, connection errors) from one host, rpmguard
  sends that host no more requests. Its remaining packages are reported as `Error` ("host stopped responding") and
  the run exits 3. Other hosts continue.
- **Identify ourselves.** User-Agent: `rpmguard/<version> (+https://github.com/itfightclub/rpmguard)`, so mirror
  admins can see what is calling them and block or contact us.
- **Streaming is kept** (ADR 0001): a small buffered channel feeds the workers, so the parser waits when workers
  are busy. Cancelling the context (Ctrl-C, or a fatal metadata error) stops everything, with no goroutine leaks
  (tested with `-race`).
- **Standard library only.** The token bucket is a few lines over `time`; no `golang.org/x/time/rate` dependency.
- **Multi-repo config (later):** limits can be set per repo, under a global budget. Repos on the same host share
  that host's limiter, so splitting one mirror into many entries doesn't multiply the load.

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
