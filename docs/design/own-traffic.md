# Own traffic: noticing GitHub's trouble from octoscope's own requests — design

How octoscope tells you that GitHub is failing its requests, and why it is
built the way it is. Shipped in **v0.42.0** (#140, planned in #272).

Referenced from `internal/github/own_traffic.go` and
`internal/ui/own_traffic.go`.

## The problem

Since v0.30.0 (#119) octoscope asks GitHub's status page whether a failure
is GitHub's. A status page is written by people: an incident is often
posted after the first failures, and a partial degradation is sometimes
never posted at all. Meanwhile octoscope is already receiving the
evidence, one response at a time, and throwing it away once the retry
absorbs it.

## Facts, never a verdict

The line says what GitHub did to octoscope's requests, as a count with
GitHub as the subject:

```text
⚠ GitHub answered 3 of your last 41 requests with a server error in the last 5 min
  GitHub's status page does not report it
```

A count needs no baseline. "Slower than usual" or "more errors than
usual" would need one, and a first run, a new account or a new network has
none. So octoscope never compares against a norm, never says "GitHub is
degraded", and never says "GitHub is fine": the #119 contract, that
octoscope does not issue a clean bill of health it has not verified,
applies here too.

## What counts as GitHub's

The recorder is an `http.RoundTripper` around the one transport GraphQL
and REST share (`New` in `client.go`), so it sees every request octoscope
sends to `api.github.com`, each retry attempt included, and sends none of
its own. It keeps when each outcome was known and what it was: no URL, no
query, no header.

| Outcome | Meaning | GitHub-side |
| --- | --- | --- |
| server error | a 5xx that came back before the gateway clock | yes |
| reset | an HTTP/2 stream or connection reset by GitHub (`RST_STREAM`, `GOAWAY`) | yes |
| throttled | a secondary rate limit: a 403 with `Retry-After`, or a 429 | yes |
| gateway timeout | a 5xx at the gateway's 10-second clock | no |
| rate limited | the hourly primary budget spent | no |
| no answer | DNS, TCP, TLS, a deadline: no response at all | no |
| answered | anything else, 404 and scope 403 included | no |
| cancelled | octoscope cancelling its own request | not counted |

Three of the exclusions are the point of the design:

- **The gateway clock.** GitHub's gateway kills any request not done in
  10 s and answers 502/504. On a large account that is usually the weight
  of octoscope's own query (`repoFields` alone spends ~6.5 s on a 91-repo
  account), not GitHub being unwell. Over 28 hours of a large account's
  daily use (2026-12-04/05, 7,249 requests), all 33 gateway 502/504s
  arrived at 10.56–11.39 s, each carrying GitHub's `X-GitHub-Request-Id`
  (so GitHub's gateway, not a proxy), and 32 of them on the repositories
  query; the slowest success took 10.54 s. So a 5xx at or after 9 s
  (`gatewayClock`) is a gateway timeout and does not count. A fast 5xx
  does.
- **The primary rate limit** is the account's own consumption. It has its
  own screen and its own panel (`%`).
- **No answer** says nothing about GitHub either way: the request may
  never have left the machine. That includes a proxy refusing the
  `CONNECT`: Go reports it as an error whose text is the proxy's status
  ("Bad Gateway"), which `classifyErr` files with server errors for the
  retry's sake, but the request never reached GitHub; and net/http's own
  HTTP/2 errors (`http2: client connection lost`, `… force closed`,
  `… could not be established`). Only an HTTP/2 error from the peer — a
  stream error "received from peer", or a GOAWAY — counts as a reset,
  matched before the rest of the text, since "stream ID 401" is not a
  401.

An answer that is not already a failure is recorded when its body ends,
not when its headers arrive, because HTTP/2 delivers a reset that lands
mid-body as a read error after a `200`; a body that ends in an error is
recorded as what the error was. A 5xx or a throttle is GitHub's answer as
soon as its status line arrives, and is recorded then.

## When it shows

Two or more GitHub-side failures inside the last ten minutes
(`ownTrafficThreshold`, `OwnTrafficWindow`). One is a blip the retry
already absorbed; two inside ten minutes is a pattern worth a glance. This
is a display threshold, not a measurement of normal. In the same 28 hours
there was no GitHub-side failure at all (no fast 5xx, reset or secondary
throttle; four requests with no answer, all at one instant), so the line
never showed: it stays quiet on an ordinary day. The window keeps at
most 4096 observations, so a runaway loop cannot grow it without limit; past
that the counts are a lower bound, which only ever understates.

The span in the sentence is rounded up and clamped to the window, so it
stays true: failures that began 4 min 10 s ago are all "in the last 5 min".

## The status page attributes it

The count speaks first; the status page, asked at that moment, says whose
problem it is. While the line is on, the one-second clock asks the page,
at most every two minutes (the existing TTL and in-flight guard), so the
answer is about the trouble and not about the morning.

- **The page reports an incident**: #119's note stays the conclusion, and
  the count goes into it as evidence.
- **The page was asked after the first failure, answered within the last
  15 minutes, and reports nothing**: a second line says
  *GitHub's status page does not report it*. "Asked" is when the request
  left, not when the answer landed: an all-clear asked for a second before
  the trouble is still from before it. "Nothing" is no impaired component
  and no unresolved incident: an incident in monitoring, or one with no
  component listed (15 of 50 measured), may be this one. Not "yet", which would be a
  forecast a two-request blip may never meet; never "fine".
- **Not asked** (opted out with `check_service_status = false`), not
  answered yet, or the fetch failed: the count stands alone.

## The error screen

The error screen carries one warn block about GitHub's health, gated like
#119's on a failure an outage could cause: a rejected token or a spent
budget already says what happened. Without an incident on the page the
block leads with *Not your connection —* only when the failed fetch was
itself a server error and every request in the window got an answer or a
reset from GitHub: then the network did reach it. Under a network error
the last attempt got no answer, and that lead would contradict the title;
a request in the window that got none (a proxy refusing the `CONNECT` is
filed with server errors by `classifyErr`) leaves the connection in
question.

## Scripting

`--json` always carries `own_traffic`, the run's counts, additive and so
without a `schema_version` bump. `--plain` ends with one line when GitHub
failed any of the run's requests, and says nothing when it failed none. A
failed run prints nothing on standard output, so the counts only describe
runs that succeeded, retries included.

## `--public-only`

The tapes and the release stills are recorded under `--public-only`, so
the dashboard line and the `--plain` line stay off there, as the status
note does: a blip during a recording must not paint a warning into a
screenshot meant to be reproducible. `--json` keeps the object, which holds
counts and nothing about any repository.

## Deliberately not done

- No baseline, trend or "more than usual". See *Facts, never a verdict*.
- No persistence: the counts live in memory for the session and are never
  written or sent anywhere.
- No per-endpoint breakdown on screen. The sentence is for deciding whose
  problem it is, not for profiling octoscope.
