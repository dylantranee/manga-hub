# Benchmarks

Measured cache hit rate and delivery latency of the running system. The harness is `cmd/bench`, a client that speaks only the public wire formats in [CONTRACTS.md](CONTRACTS.md), so it changes no server code and measures what a TUI would see.

## How to run

```sh
scripts/bench.sh                  # medium run, about 45 s
scripts/bench.sh -reads 1000      # flags go to cmd/bench; see go run ./cmd/bench -h
```

Run it from the repository root, with `redis-server` on `PATH`. The script builds the catalog, backend and bench binaries, then starts a throwaway stack: its own Redis on 26379, the backend on 28080 (HTTP and WebSocket), 29090 (TCP) and 29091 (UDP), the catalog on 29092, and fresh databases under `var/bench`. It runs the bench, prints Markdown to stdout and stops the stack. Server logs stay in `var/bench/*.log`. The demo databases, the demo Redis and a demo stack on the default ports are not touched, so both can run at once.

On Windows, start the same stack by hand with the variables from `scripts/bench.sh`, then run `go run ./cmd/bench`.

## Method

Setup: log in as the admin, register two fresh users (`bench-a-…`, `bench-b-…`) and take the first 50 catalog titles (`GET /api/manga?limit=50`).

**Cache.** 5,000 `GET /api/manga/:id` requests from 10 concurrent clients with keep-alive connections. Titles are drawn from a Zipf distribution (s = 1.1, fixed seed), so a few popular titles take most reads; the hottest takes 26%. HIT or MISS is read from the `X-Cache` header, and latency is timed per request, body included. There are two scenarios, each starting with an empty cache; the bench waits `CACHE_TTL` + 1 s between them:

1. Reads only.
2. The same reads, with an admin chapter release of the title about to be read before every 100th read (50 releases in total).

**Delivery.** 500 sequential round trips per protocol, one at a time on an otherwise idle backend. Each is timed from sending the trigger to the receiving client reading the event. The receive time is taken by a reader goroutine as the bytes arrive, not after the trigger's response.

| Protocol | Trigger | Receiver |
|---|---|---|
| TCP progress sync | `PUT /api/library/:id/progress` from session A, with A's `X-Session-ID` | Session B of the same user, `progress_updated` with the new `version` |
| UDP notification | `POST /api/admin/manga/:id/release` (+1 chapter) | A subscribed socket, `new_chapter` with the new count |
| WebSocket chat | `chat` sent by user A | User B in the same fresh room |

An event not seen within 2 s counts as lost. The bench also counts TCP pushes that reach the originating session A, which should be 0.

## Results

Machine: Apple M1 (8 cores), 8 GB RAM, macOS 14.0, Go 1.27.4, Redis 8.10.1, everything on localhost. Run on 15 Dec 2026, medium run (the defaults). Three runs gave the same hit rates (±0.1 point) and percentiles within about 0.1 ms; the table shows the first run.

### Cache

| Scenario | Releases | Hit rate | Errors | Throughput |
|---|---|---|---|---|
| Reads only | 0 | 98.8% (4942 / 5000) | 0 | 17,595 reads/s |
| 1 release per 100 reads | 50 | 39.0% (1951 / 5000) | 0 | 8,973 reads/s |

| Scenario | X-Cache | Count | p50 | p95 | p99 | Max |
|---|---|---|---|---|---|---|
| Reads only | HIT | 4942 | 0.48 ms | 0.93 ms | 1.29 ms | 4.79 ms |
| Reads only | MISS | 58 | 1.49 ms | 8.95 ms | 9.03 ms | 9.03 ms |
| 1 release per 100 reads | HIT | 1951 | 0.48 ms | 1.12 ms | 1.73 ms | 2.61 ms |
| 1 release per 100 reads | MISS | 3049 | 1.24 ms | 2.75 ms | 4.22 ms | 9.97 ms |

### Delivery latency

| Protocol | Count | p50 | p95 | p99 | Max | Lost |
|---|---|---|---|---|---|---|
| TCP progress sync | 500 | 0.43 ms | 0.58 ms | 0.82 ms | 0.98 ms | 0 |
| UDP notification | 500 | 0.34 ms | 0.50 ms | 0.70 ms | 1.33 ms | 0 |
| WebSocket chat | 500 | 0.08 ms | 0.15 ms | 0.31 ms | 3.54 ms | 0 |

The trigger's own HTTP response time:

| Request | p50 | p95 | p99 | Max |
|---|---|---|---|---|
| `PUT /api/library/:id/progress` | 0.44 ms | 0.59 ms | 0.82 ms | 1.00 ms |
| `POST /api/admin/manga/:id/release` | 0.38 ms | 0.56 ms | 0.75 ms | 1.39 ms |

The originating TCP session received 0 of 500 pushes, as the contract requires.

## Reading the results

- **Reads only, 98.8% hits.** 50 of the 58 misses are compulsory, the first read of each title. The other 8 come from concurrent first reads of a title before its first copy is stored. With a warm cache, every read of a popular title is a hit.
- **A MISS costs about 1 ms more than a HIT at the median.** A MISS adds the gRPC call to the catalog, a SQLite read and the Redis write. The MISS p95 of about 9 ms in the first scenario most likely comes from the cold start: nearly all of those misses happen in the first milliseconds, while connections to the catalog and Redis are still opening (not instrumented separately).
- **Releases make the hit rate fall to 39%.** A release does not just delete the cached copy: `RedisCache.Delete` leaves a 2 s tombstone (`tombstoneTTL` in `internal/catalog/infra/redis_cache.go`) so that a read that started before the release cannot put the old chapter count back. Until the tombstone expires, every read of that title is a MISS. Here the 50 releases fall within about half a second, mostly on the hot titles, so those titles stay uncacheable for the whole run. This is a stress case. Real releases are minutes or days apart, so the cost is about 2 s of misses per release, and the hit rate stays close to the reads-only figure. The trade-off is deliberate: correctness (no stale chapter count) over hit rate right after a release.
- **Sync and notification arrive before the HTTP response.** Both are triggered inside the request, after the commit and before the response is written: the release sends the UDP datagram directly, and the progress update puts the push on each session's queue, which a writer goroutine sends at once. Delivery latency is therefore about the same as the request's own response time, under 1 ms at p99.
- **WebSocket chat is the fastest path (0.08 ms at p50).** A chat message never touches HTTP or gRPC: the hub delivers it, then writes it to SQLite.
- **No events were lost.** This includes UDP, which guarantees nothing. On loopback, nothing drops datagrams; over a real network, losses can happen and the client is built to tolerate them.

## Limits

- Everything runs on one machine over loopback, so the numbers show server overhead, not network latency. Add the round-trip time between machines for a real deployment.
- Delivery is measured with one round trip at a time, without fan-out to many subscribers or load from other clients.
- The bench and the servers share the 8 cores, which affects throughput most.
- `CACHE_TTL` (30 s) never expires an entry during a scenario, since each takes under a second. TTL expiry is covered by F07-3 in [TEST-MATRIX.md](TEST-MATRIX.md), not here.
