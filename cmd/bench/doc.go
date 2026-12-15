// Command bench measures a running MangaHub stack from the outside, as a
// client, over the public wire formats in docs/CONTRACTS.md:
//
//	go run ./cmd/bench [flags]
//
// It reports the Redis cache hit rate and HIT/MISS latency of
// GET /api/manga/:id under a skewed (Zipf) read workload with chapter
// releases mixed in, and the delivery latency of TCP progress sync, UDP
// new-chapter notifications and WebSocket chat. Results print as Markdown
// tables. The run registers users, adds library entries, releases chapters
// and posts chat, so point it at a throwaway stack (scripts/bench.sh), not the
// demo databases. See docs/BENCHMARKS.md.
//
// Owner: Van Tran.
package main
